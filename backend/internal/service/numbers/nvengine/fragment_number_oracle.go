package nvengine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type LiveNumberSale struct {
	PriceTON float64
	SaleDate time.Time
}

type LiveFragmentNumberSnapshot struct {
	Status         string // "for_sale", "on_auction", "sold", "unknown"
	BuyNowTON      float64
	CurrentBidTON  float64
	IsMinimumUnbid bool
	BidCount       int
	Sales          []LiveNumberSale
	ObservedAt     time.Time
}

type numberSnapCacheEntry struct {
	snap      *LiveFragmentNumberSnapshot
	expiresAt time.Time
}

type FragmentNumberOracle struct {
	httpClient *http.Client
	mu         sync.RWMutex
	cache      map[string]numberSnapCacheEntry
}

var (
	globalFragNumberOracleOnce sync.Once
	globalFragNumberOracle     *FragmentNumberOracle

	reNumHeaderStatus = regexp.MustCompile(`(?is)<span class="tm-section-header-status[^"]*">([^<]+)</span>`)
	reNumCellBlock    = regexp.MustCompile(`(?is)<div class="table-cell-value tm-value icon-before icon-ton">([0-9,.]+)</div>\s*(?:<div class="table-cell-desc">([^<]*)</div>)?`)
	reNumSoldRow      = regexp.MustCompile(`(?is)<tr>\s*<td>\s*<div class="table-cell-value tm-value icon-before icon-ton">([0-9,.]+)</div>.*?<time datetime="([^"]+)"`)
)

func GetGlobalFragmentNumberOracle() *FragmentNumberOracle {
	globalFragNumberOracleOnce.Do(func() {
		globalFragNumberOracle = &FragmentNumberOracle{
			httpClient: &http.Client{
				Timeout: 2600 * time.Millisecond,
				Transport: &http.Transport{
					MaxIdleConns:        50,
					MaxIdleConnsPerHost: 20,
					IdleConnTimeout:     60 * time.Second,
				},
			},
			cache: make(map[string]numberSnapCacheEntry),
		}
	})
	return globalFragNumberOracle
}

// FetchLiveNumberSnapshot scrapes https://fragment.com/number/888... for real-time Buy-Now ask,
// active auction bids, and Ownership History sales (cached 3 minutes).
func (o *FragmentNumberOracle) FetchLiveNumberSnapshot(ctx context.Context, normNumber string) *LiveFragmentNumberSnapshot {
	if o == nil {
		return nil
	}
	digits := strings.TrimPrefix(strings.TrimSpace(normNumber), "+")
	if digits == "" {
		return nil
	}

	o.mu.RLock()
	if ent, ok := o.cache[digits]; ok && time.Now().Before(ent.expiresAt) {
		o.mu.RUnlock()
		return ent.snap
	}
	o.mu.RUnlock()

	qCtx, cancel := context.WithTimeout(ctx, 2600*time.Millisecond)
	defer cancel()

	pageURL := fmt.Sprintf("https://fragment.com/number/%s", digits)
	req, err := http.NewRequestWithContext(qCtx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")

	resp, err := o.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 384*1024))
	if err != nil {
		return nil
	}
	html := string(body)

	snap := &LiveFragmentNumberSnapshot{
		Status:     "unknown",
		ObservedAt: time.Now().UTC(),
	}

	if sm := reNumHeaderStatus.FindStringSubmatch(html); len(sm) >= 2 {
		st := strings.ToLower(strings.TrimSpace(sm[1]))
		switch {
		case strings.Contains(st, "for sale"):
			snap.Status = "for_sale"
		case strings.Contains(st, "auction"):
			snap.Status = "on_auction"
		case strings.Contains(st, "sold") || strings.Contains(st, "unavailable"):
			snap.Status = "sold"
		}
	}

	headerScope := html
	if idx := strings.Index(html, "Ownership History"); idx > 0 {
		headerScope = html[:idx]
	}
	if idx := strings.Index(headerScope, "Bid History"); idx > 0 {
		headerScope = headerScope[:idx]
	}

	blocks := reNumCellBlock.FindAllStringSubmatch(headerScope, 5)
	if snap.Status == "for_sale" && len(blocks) > 0 {
		if v, pErr := strconv.ParseFloat(strings.ReplaceAll(blocks[0][1], ",", ""), 64); pErr == nil && v > 0 {
			snap.BuyNowTON = v
		}
	} else if snap.Status == "on_auction" {
		lowerHdr := strings.ToLower(headerScope)
		isMin := strings.Contains(lowerHdr, "minimum bid") && !strings.Contains(lowerHdr, "highest bid")
		for _, bm := range blocks {
			if v, pErr := strconv.ParseFloat(strings.ReplaceAll(bm[1], ",", ""), 64); pErr == nil && v > 0 {
				snap.CurrentBidTON = v
				snap.IsMinimumUnbid = isMin
				break
			}
		}
	}

	if bidIdx := strings.Index(html, "Bid History"); bidIdx > 0 {
		bidEnd := len(html)
		if ownIdx := strings.Index(html[bidIdx:], "Ownership History"); ownIdx > 0 {
			bidEnd = bidIdx + ownIdx
		}
		bidSec := html[bidIdx:bidEnd]
		snap.BidCount = strings.Count(bidSec, "<tr") - 1
		if snap.BidCount > 0 {
			snap.IsMinimumUnbid = false
		}
	}

	if ownIdx := strings.Index(html, "Ownership History"); ownIdx > 0 {
		ownSec := html[ownIdx:]
		rows := reNumSoldRow.FindAllStringSubmatch(ownSec, 8)
		for _, r := range rows {
			if len(r) < 3 {
				continue
			}
			v, pErr := strconv.ParseFloat(strings.ReplaceAll(r[1], ",", ""), 64)
			if pErr != nil || v <= 0 {
				continue
			}
			dt, tErr := time.Parse(time.RFC3339, r[2])
			if tErr != nil {
				continue
			}
			snap.Sales = append(snap.Sales, LiveNumberSale{
				PriceTON: v,
				SaleDate: dt,
			})
		}
	}

	o.mu.Lock()
	if len(o.cache) >= 4000 {
		o.cache = make(map[string]numberSnapCacheEntry)
	}
	o.cache[digits] = numberSnapCacheEntry{
		snap:      snap,
		expiresAt: time.Now().Add(3 * time.Minute),
	}
	o.mu.Unlock()

	return snap
}
