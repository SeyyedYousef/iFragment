package venues

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LiveGiftTraitMarketSnapshot holds live orderbook & realized sale observations from Fragment.com
// for a specific gift collection, its exact 3D Model, its exact Backdrop, its Model+Backdrop combo,
// and the individual gift serial page itself.
type LiveGiftTraitMarketSnapshot struct {
	CollectionFloorTON float64   `json:"collection_floor_ton,omitempty"`
	ModelFloorTON      float64   `json:"model_floor_ton,omitempty"`
	ModelAskCount      int       `json:"model_ask_count,omitempty"`
	ModelRecentSoldTON float64   `json:"model_recent_sold_ton,omitempty"`
	BackdropFloorTON   float64   `json:"backdrop_floor_ton,omitempty"`
	BackdropAskCount   int       `json:"backdrop_ask_count,omitempty"`
	BackdropSoldTON    float64   `json:"backdrop_sold_ton,omitempty"`
	ComboFloorTON      float64   `json:"combo_floor_ton,omitempty"`
	ComboAskCount      int       `json:"combo_ask_count,omitempty"`
	DirectBuyNowTON    float64   `json:"direct_buy_now_ton,omitempty"`
	DirectHighestBid   float64   `json:"direct_highest_bid_ton,omitempty"`
	DirectLastSoldTON  float64   `json:"direct_last_sold_ton,omitempty"`
	DirectLastSoldAt   time.Time `json:"direct_last_sold_at,omitempty"`
	ObservedAt         time.Time `json:"observed_at"`
}

type traitFloorCacheEntry struct {
	floor     float64
	count     int
	soldMed   float64
	expiresAt time.Time
}

type directGiftCacheEntry struct {
	buyNow     float64
	highestBid float64
	lastSold   float64
	lastSoldAt time.Time
	expiresAt  time.Time
}

type FragmentGiftTraitOracle struct {
	httpClient  *http.Client
	mu          sync.RWMutex
	traitCache  map[string]traitFloorCacheEntry
	directCache map[string]directGiftCacheEntry
}

var (
	globalGiftTraitOracleOnce sync.Once
	globalGiftTraitOracle     *FragmentGiftTraitOracle

	reFragDirectStatus = regexp.MustCompile(`(?is)<span class="tm-section-header-status[^"]*">([^<]+)</span>`)
	reFragBidBlock     = regexp.MustCompile(`(?is)<div class="table-cell-value tm-value icon-before icon-ton">([0-9,.]+)</div>\s*<div class="table-cell-desc">([^<]*)</div>`)
	reFragSoldRow      = regexp.MustCompile(`(?is)<tr>\s*<td>\s*<div class="table-cell-value tm-value icon-before icon-ton">([0-9,.]+)</div>.*?<time datetime="([^"]+)"`)
)

func GetGlobalGiftTraitOracle() *FragmentGiftTraitOracle {
	globalGiftTraitOracleOnce.Do(func() {
		globalGiftTraitOracle = &FragmentGiftTraitOracle{
			httpClient: &http.Client{
				Timeout: 2600 * time.Millisecond,
				Transport: &http.Transport{
					MaxIdleConns:        60,
					MaxIdleConnsPerHost: 20,
					IdleConnTimeout:     60 * time.Second,
				},
			},
			traitCache:  make(map[string]traitFloorCacheEntry),
			directCache: make(map[string]directGiftCacheEntry),
		}
	})
	return globalGiftTraitOracle
}

// FetchLiveTraitSnapshot concurrently queries Fragment's public attribute-filtered orderbook & single-gift page.
func (o *FragmentGiftTraitOracle) FetchLiveTraitSnapshot(
	ctx context.Context,
	collectionID string,
	serial int,
	modelName string,
	backdropName string,
) *LiveGiftTraitMarketSnapshot {
	if o == nil || GetGlobalTrackerClient().disabled {
		return nil
	}
	normSlug := normalizeFragmentSlug(collectionID)
	if normSlug == "" {
		return nil
	}

	qCtx, cancel := context.WithTimeout(ctx, 2800*time.Millisecond)
	defer cancel()

	snap := &LiveGiftTraitMarketSnapshot{
		ObservedAt: time.Now().UTC(),
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	// 1. Direct gift item page (https://fragment.com/gift/<slug>-<serial>)
	if serial > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buyNow, highBid, lastSold, soldAt := o.fetchDirectGiftPage(qCtx, normSlug, serial)
			mu.Lock()
			snap.DirectBuyNowTON = buyNow
			snap.DirectHighestBid = highBid
			snap.DirectLastSoldTON = lastSold
			snap.DirectLastSoldAt = soldAt
			mu.Unlock()
		}()
	}

	// 2. Exact 3D Model Floor (attr[Model]=["<ModelName>"])
	cleanModel := strings.TrimSpace(modelName)
	if cleanModel != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fl, cnt, soldMed := o.fetchAttributeFloor(qCtx, normSlug, cleanModel, "")
			mu.Lock()
			snap.ModelFloorTON = fl
			snap.ModelAskCount = cnt
			snap.ModelRecentSoldTON = soldMed
			mu.Unlock()
		}()
	}

	// 3. Exact Backdrop Floor (attr[Backdrop]=["<BackdropName>"])
	cleanBackdrop := strings.TrimSpace(backdropName)
	if cleanBackdrop != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fl, cnt, soldMed := o.fetchAttributeFloor(qCtx, normSlug, "", cleanBackdrop)
			mu.Lock()
			snap.BackdropFloorTON = fl
			snap.BackdropAskCount = cnt
			snap.BackdropSoldTON = soldMed
			mu.Unlock()
		}()
	}

	// 4. Exact Model + Backdrop Combo Floor (critical for Black backdrop & color-matched twins!)
	if cleanModel != "" && cleanBackdrop != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fl, cnt, _ := o.fetchAttributeFloor(qCtx, normSlug, cleanModel, cleanBackdrop)
			mu.Lock()
			snap.ComboFloorTON = fl
			snap.ComboAskCount = cnt
			mu.Unlock()
		}()
	}

	wg.Wait()
	return snap
}

func (o *FragmentGiftTraitOracle) fetchAttributeFloor(ctx context.Context, normSlug, modelName, backdropName string) (float64, int, float64) {
	cacheKey := fmt.Sprintf("%s|m=%s|b=%s", normSlug, strings.ToLower(modelName), strings.ToLower(backdropName))
	o.mu.RLock()
	if ent, ok := o.traitCache[cacheKey]; ok && time.Now().Before(ent.expiresAt) {
		o.mu.RUnlock()
		return ent.floor, ent.count, ent.soldMed
	}
	o.mu.RUnlock()

	params := url.Values{}
	params.Set("filter", "sale")
	params.Set("sort", "price_asc")
	if modelName != "" {
		b, _ := json.Marshal([]string{modelName})
		params.Set("attr[Model]", string(b))
	}
	if backdropName != "" {
		b, _ := json.Marshal([]string{backdropName})
		params.Set("attr[Backdrop]", string(b))
	}

	saleURL := fmt.Sprintf("https://fragment.com/gifts/%s?%s", normSlug, params.Encode())
	salePrices := o.scrapeCardPrices(ctx, saleURL, normSlug)

	var effectiveFloor float64
	askCount := len(salePrices)
	if askCount >= 2 {
		sort.Float64s(salePrices)
		// Guard against an accidental misclick way below or vanity way above:
		// If p0 and p1 are consistent, clearing value is ~96% of lowest active Buy-Now ask.
		effectiveFloor = salePrices[0] * 0.96
	} else if askCount == 1 {
		// Single seller listing: discount slightly more (92%) and cross-check sold history if available
		effectiveFloor = salePrices[0] * 0.92
	}

	var soldMed float64
	if askCount <= 1 && (modelName == "" || backdropName == "") {
		params.Set("filter", "sold")
		params.Set("sort", "listed")
		soldURL := fmt.Sprintf("https://fragment.com/gifts/%s?%s", normSlug, params.Encode())
		soldPrices := o.scrapeCardPrices(ctx, soldURL, normSlug)
		if len(soldPrices) > 0 {
			limit := len(soldPrices)
			if limit > 5 {
				limit = 5
			}
			sub := append([]float64(nil), soldPrices[:limit]...)
			sort.Float64s(sub)
			soldMed = sub[len(sub)/2]
			// If single active listing is > 2.5x recent sold median, cap toward sold median
			if askCount == 1 && soldMed > 0 && effectiveFloor > soldMed*2.2 {
				effectiveFloor = math.Max(soldMed*1.15, math.Sqrt(effectiveFloor*soldMed))
			} else if askCount == 0 && soldMed > 0 {
				effectiveFloor = soldMed
			}
		}
	}

	o.mu.Lock()
	o.traitCache[cacheKey] = traitFloorCacheEntry{
		floor:     effectiveFloor,
		count:     askCount,
		soldMed:   soldMed,
		expiresAt: time.Now().Add(4 * time.Minute),
	}
	o.mu.Unlock()

	return effectiveFloor, askCount, soldMed
}

func (o *FragmentGiftTraitOracle) scrapeCardPrices(ctx context.Context, targetURL, normSlug string) []float64 {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := o.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil
	}
	html := string(body)

	cardMatches := reFragmentCard.FindAllStringSubmatch(html, -1)
	if len(cardMatches) == 0 {
		return nil
	}
	slugPrefix := "/gift/" + normSlug + "-"
	out := make([]float64, 0, len(cardMatches))
	for _, m := range cardMatches {
		if !strings.HasPrefix(strings.ToLower(m[1]), slugPrefix) {
			continue
		}
		pm := reFragmentFloor.FindStringSubmatch(m[2])
		if len(pm) < 2 {
			continue
		}
		clean := strings.ReplaceAll(pm[1], ",", "")
		if v, pErr := strconv.ParseFloat(clean, 64); pErr == nil && v > 0 && v != 16111.0 {
			out = append(out, v)
		}
	}
	return out
}

func (o *FragmentGiftTraitOracle) fetchDirectGiftPage(ctx context.Context, normSlug string, serial int) (buyNow, highestBid, lastSold float64, lastSoldAt time.Time) {
	cacheKey := fmt.Sprintf("%s-%d", normSlug, serial)
	o.mu.RLock()
	if ent, ok := o.directCache[cacheKey]; ok && time.Now().Before(ent.expiresAt) {
		o.mu.RUnlock()
		return ent.buyNow, ent.highestBid, ent.lastSold, ent.lastSoldAt
	}
	o.mu.RUnlock()

	pageURL := fmt.Sprintf("https://fragment.com/gift/%s-%d", normSlug, serial)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return 0, 0, 0, time.Time{}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")

	resp, err := o.httpClient.Do(req)
	if err != nil {
		return 0, 0, 0, time.Time{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, 0, time.Time{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 384*1024))
	if err != nil {
		return 0, 0, 0, time.Time{}
	}
	html := string(body)

	status := ""
	if sm := reFragDirectStatus.FindStringSubmatch(html); len(sm) >= 2 {
		status = strings.ToLower(strings.TrimSpace(sm[1]))
	}

	// Scope main listing price block strictly BEFORE "Ownership History" / "Bid History" tables
	headerScope := html
	if idx := strings.Index(html, "Ownership History"); idx > 0 {
		headerScope = html[:idx]
	}
	if idx := strings.Index(headerScope, "Bid History"); idx > 0 {
		headerScope = headerScope[:idx]
	}

	if strings.Contains(status, "for sale") {
		if bm := reFragBidBlock.FindStringSubmatch(headerScope); len(bm) >= 2 {
			if v, pErr := strconv.ParseFloat(strings.ReplaceAll(bm[1], ",", ""), 64); pErr == nil && v > 0 {
				buyNow = v
			}
		}
	} else if strings.Contains(status, "auction") {
		blocks := reFragBidBlock.FindAllStringSubmatch(headerScope, 4)
		for _, bm := range blocks {
			desc := strings.ToLower(bm[2])
			if strings.Contains(desc, "highest bid") || strings.Contains(desc, "current bid") {
				if v, pErr := strconv.ParseFloat(strings.ReplaceAll(bm[1], ",", ""), 64); pErr == nil && v > 0 {
					highestBid = v
					break
				}
			}
		}
	}

	if ownIdx := strings.Index(html, "Ownership History"); ownIdx > 0 {
		ownSection := html[ownIdx:]
		if sm := reFragSoldRow.FindStringSubmatch(ownSection); len(sm) >= 3 {
			if v, pErr := strconv.ParseFloat(strings.ReplaceAll(sm[1], ",", ""), 64); pErr == nil && v > 0 {
				lastSold = v
				if ts, tErr := time.Parse(time.RFC3339, sm[2]); tErr == nil {
					lastSoldAt = ts
				}
			}
		}
	}

	o.mu.Lock()
	o.directCache[cacheKey] = directGiftCacheEntry{
		buyNow:     buyNow,
		highestBid: highestBid,
		lastSold:   lastSold,
		lastSoldAt: lastSoldAt,
		expiresAt:  time.Now().Add(3 * time.Minute),
	}
	o.mu.Unlock()
	return buyNow, highestBid, lastSold, lastSoldAt
}
