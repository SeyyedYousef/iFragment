package fragment

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/sony/gobreaker"
)

type Status string

const (
	StatusAvailable Status = "available"
	StatusAuction   Status = "on_auction"
	StatusSold      Status = "taken"
	StatusSale      Status = "on_sale"
	StatusUnknown   Status = "unknown"
)

type ParserConfidence string

const (
	ConfidenceExactSelector ParserConfidence = "exact_selector"
	ConfidenceOpenGraph     ParserConfidence = "opengraph"
	ConfidenceFallbackText  ParserConfidence = "fallback_text"
	ConfidenceNone          ParserConfidence = "none"
)

type CheckResult struct {
	Status     Status           `json:"status"`
	Confidence ParserConfidence `json:"confidence"`
	Source     string           `json:"source"`
	CheckedAt  time.Time        `json:"checked_at"`
}

type LiveUsernameSnapshot struct {
	Status          Status           `json:"status"`
	Confidence      ParserConfidence `json:"confidence"`
	Source          string           `json:"source"`
	BuyNowTON       float64          `json:"buy_now_ton,omitempty"`
	CurrentBidTON   float64          `json:"current_bid_ton,omitempty"`
	IsMinimumUnbid  bool             `json:"is_minimum_unbid,omitempty"`
	BidCount        int              `json:"bid_count,omitempty"`
	HistoricalSales []HistoricalSale `json:"historical_sales,omitempty"`
	CheckedAt       time.Time        `json:"checked_at"`
}

type snapCacheEntry struct {
	snap      *LiveUsernameSnapshot
	expiresAt time.Time
}

type Client struct {
	BaseURL    string
	HTTP       *http.Client
	fragmentCB *gobreaker.CircuitBreaker
	mu         sync.RWMutex
	snapCache  map[string]snapCacheEntry
}

func NewClient() *Client {
	cb := gobreaker.NewCircuitBreaker(gobreaker.Settings{
		Name:        "fragment-scraper",
		MaxRequests: 5,
		Interval:    60 * time.Second,
		Timeout:     15 * time.Second,
		ReadyToTrip: func(c gobreaker.Counts) bool {
			return c.ConsecutiveFailures > 12
		},
	})
	return &Client{
		BaseURL: "https://fragment.com",
		HTTP: &http.Client{
			Timeout: 4 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 25,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		fragmentCB: cb,
		snapCache:  make(map[string]snapCacheEntry),
	}
}

func (c *Client) CheckUsername(ctx context.Context, username string) (Status, error) {
	res, err := c.CheckUsernameWithConfidence(ctx, username)
	if err != nil {
		return StatusUnknown, err
	}
	return res.Status, nil
}

func (c *Client) CheckUsernameWithConfidence(ctx context.Context, username string) (CheckResult, error) {
	res, err := c.fragmentCB.Execute(func() (any, error) {
		return c.checkInternal(ctx, username)
	})
	if err != nil {
		return CheckResult{
			Status:     StatusUnknown,
			Confidence: ConfidenceNone,
			Source:     "fragment_scraper",
			CheckedAt:  time.Now().UTC(),
		}, err
	}
	return res.(CheckResult), nil
}

func (c *Client) newRequest(ctx context.Context, endpoint string) (*http.Request, error) {
	reqURL := fmt.Sprintf("%s%s", c.BaseURL, endpoint)
	req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	return req, nil
}

func (c *Client) checkInternal(ctx context.Context, username string) (CheckResult, error) {
	now := time.Now().UTC()
	endpoint := fmt.Sprintf("/username/%s", url.PathEscape(username))
	req, err := c.newRequest(ctx, endpoint)
	if err != nil {
		return CheckResult{Status: StatusUnknown, Confidence: ConfidenceNone, Source: "fragment_scraper", CheckedAt: now}, err
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return CheckResult{Status: StatusUnknown, Confidence: ConfidenceNone, Source: "fragment_scraper", CheckedAt: now}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		io.Copy(io.Discard, resp.Body)
		return CheckResult{
			Status:     StatusAvailable,
			Confidence: ConfidenceExactSelector,
			Source:     "fragment_http_404",
			CheckedAt:  now,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return CheckResult{
			Status:     StatusUnknown,
			Confidence: ConfidenceNone,
			Source:     "fragment_http_error",
			CheckedAt:  now,
		}, fmt.Errorf("fragment scraper returned status %d: %s", resp.StatusCode, resp.Status)
	}

	// Limit reader to 2MB to protect memory
	limitReader := io.LimitReader(resp.Body, 2*1024*1024)
	doc, err := goquery.NewDocumentFromReader(limitReader)
	if err != nil {
		return CheckResult{Status: StatusUnknown, Confidence: ConfidenceNone, Source: "fragment_html_parse_error", CheckedAt: now}, err
	}

	// Logic to determine status based on DOM elements
	// 1. Check for Auction (Exact Selector)
	if doc.Find(".tm-section-bid, .tm-auction-active").Length() > 0 {
		return CheckResult{Status: StatusAuction, Confidence: ConfidenceExactSelector, Source: "fragment_dom_bid", CheckedAt: now}, nil
	}

	// 2. Check for Sale (Fixed Price - Exact Selector)
	if doc.Find(".tm-section-buy, .tm-buy-fixed").Length() > 0 {
		return CheckResult{Status: StatusSale, Confidence: ConfidenceExactSelector, Source: "fragment_dom_buy", CheckedAt: now}, nil
	}

	// 3. Check for Taken (Owner present - Exact Selector)
	if doc.Find(".tm-owner, .tm-owner-address, .tm-main-owner").Length() > 0 {
		return CheckResult{Status: StatusSold, Confidence: ConfidenceExactSelector, Source: "fragment_dom_owner", CheckedAt: now}, nil
	}

	// 4. Check status labels (Exact Selector — matches live Fragment .tm-section-header-status)
	statusLabel := strings.ToLower(strings.TrimSpace(doc.Find(".tm-status-avail, .tm-status-unavail, .tm-section-header-status").Text()))
	if strings.Contains(statusLabel, "on auction") {
		return CheckResult{Status: StatusAuction, Confidence: ConfidenceExactSelector, Source: "fragment_dom_label", CheckedAt: now}, nil
	}
	if strings.Contains(statusLabel, "for sale") {
		return CheckResult{Status: StatusSale, Confidence: ConfidenceExactSelector, Source: "fragment_dom_label", CheckedAt: now}, nil
	}
	if strings.Contains(statusLabel, "sold") || strings.Contains(statusLabel, "taken") {
		return CheckResult{Status: StatusSold, Confidence: ConfidenceExactSelector, Source: "fragment_dom_label", CheckedAt: now}, nil
	}
	if strings.Contains(statusLabel, "available") && !strings.Contains(statusLabel, "unavailable") {
		return CheckResult{Status: StatusAvailable, Confidence: ConfidenceExactSelector, Source: "fragment_dom_label", CheckedAt: now}, nil
	}

	// 5. Fallback using OpenGraph meta tags (often more stable than UI layout)
	metaDesc, _ := doc.Find("meta[property='og:description']").Attr("content")
	metaTitle, _ := doc.Find("meta[property='og:title']").Attr("content")
	metaText := strings.ToLower(metaDesc + " " + metaTitle)

	if strings.Contains(metaText, "bid") || strings.Contains(metaText, "auction") {
		return CheckResult{Status: StatusAuction, Confidence: ConfidenceOpenGraph, Source: "fragment_meta_og", CheckedAt: now}, nil
	}
	if strings.Contains(metaText, "buy now") || strings.Contains(metaText, "for sale") {
		return CheckResult{Status: StatusSale, Confidence: ConfidenceOpenGraph, Source: "fragment_meta_og", CheckedAt: now}, nil
	}
	if strings.Contains(metaText, "owner") || strings.Contains(metaText, "taken") || strings.Contains(metaText, "sold") {
		return CheckResult{Status: StatusSold, Confidence: ConfidenceOpenGraph, Source: "fragment_meta_og", CheckedAt: now}, nil
	}
	if strings.Contains(metaText, "available") {
		return CheckResult{Status: StatusAvailable, Confidence: ConfidenceOpenGraph, Source: "fragment_meta_og", CheckedAt: now}, nil
	}

	// 6. Last resort Fallback strings.Contains checks on full text if selectors and meta did not match
	fullText := strings.ToLower(doc.Text())
	if strings.Contains(fullText, "bid") || strings.Contains(fullText, "auction") || strings.Contains(fullText, "ends in") {
		return CheckResult{Status: StatusAuction, Confidence: ConfidenceFallbackText, Source: "fragment_text_fallback", CheckedAt: now}, nil
	}
	if strings.Contains(fullText, "buy now") || strings.Contains(fullText, "for sale") || strings.Contains(fullText, "fixed price") {
		return CheckResult{Status: StatusSale, Confidence: ConfidenceFallbackText, Source: "fragment_text_fallback", CheckedAt: now}, nil
	}
	if strings.Contains(fullText, "owner") || strings.Contains(fullText, "taken") || strings.Contains(fullText, "sold") {
		return CheckResult{Status: StatusSold, Confidence: ConfidenceFallbackText, Source: "fragment_text_fallback", CheckedAt: now}, nil
	}
	if strings.Contains(fullText, "available") {
		return CheckResult{Status: StatusAvailable, Confidence: ConfidenceFallbackText, Source: "fragment_text_fallback", CheckedAt: now}, nil
	}

	// If we get here on an HTTP 200, the scraper could not parse any known DOM selectors.
	slog.Warn("Fragment scraper failed to determine status from DOM selectors on valid HTTP response",
		"username", username,
		"status_code", resp.StatusCode,
		"html_preview", truncateString(doc.Text(), 200),
	)

	return CheckResult{
		Status:     StatusUnknown,
		Confidence: ConfidenceNone,
		Source:     "fragment_unparsed",
		CheckedAt:  now,
	}, nil
}

func truncateString(s string, maxLen int) string {
	cleaned := strings.Join(strings.Fields(s), " ")
	runes := []rune(cleaned)
	if len(runes) <= maxLen {
		return cleaned
	}
	return string(runes[:maxLen]) + "..."
}

type HistoricalSale struct {
	PriceTON float64
	SaleDate time.Time
}

func (c *Client) GetHistoricalSales(ctx context.Context, username string) ([]HistoricalSale, error) {
	res, err := c.fragmentCB.Execute(func() (any, error) {
		return c.getHistoricalSalesInternal(ctx, username)
	})
	if err != nil {
		return nil, err
	}
	return res.([]HistoricalSale), nil
}

func (c *Client) getHistoricalSalesInternal(ctx context.Context, username string) ([]HistoricalSale, error) {
	endpoint := fmt.Sprintf("/username/%s", url.PathEscape(username))
	req, err := c.newRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("fragment scraper returned status %d", resp.StatusCode)
	}

	limitReader := io.LimitReader(resp.Body, 2*1024*1024)
	doc, err := goquery.NewDocumentFromReader(limitReader)
	if err != nil {
		return nil, err
	}

	var sales []HistoricalSale
	parseRow := func(_ int, s *goquery.Selection) {
		priceText := s.Find("td").Eq(0).Find(".tm-value").Text()
		priceText = strings.ReplaceAll(priceText, ",", "")
		priceText = strings.TrimSpace(priceText)
		if priceText == "" || strings.EqualFold(priceText, "transferred") {
			return
		}
		var price float64
		_, err := fmt.Sscanf(priceText, "%f", &price)
		if err != nil || price <= 0 {
			return
		}

		dateText, exists := s.Find("td").Eq(1).Find("time").Attr("datetime")
		if !exists {
			return
		}
		saleDate, err := time.Parse(time.RFC3339, dateText)
		if err != nil {
			saleDate, err = time.Parse("2006-01-02T15:04:05-07:00", dateText)
			if err != nil {
				return
			}
		}

		sales = append(sales, HistoricalSale{
			PriceTON: price,
			SaleDate: saleDate,
		})
	}

	// Prefer tables explicitly marked as Ownership History ("Sale price" / "Buyer") so Bid History rows are not conflated with completed sales.
	foundOwnershipTable := false
	doc.Find("table.tm-table").Each(func(_ int, tbl *goquery.Selection) {
		headText := strings.ToLower(tbl.Find("thead").Text())
		secText := strings.ToLower(tbl.Closest("section").Find(".tm-section-header-text").Text())
		if strings.Contains(headText, "sale price") || strings.Contains(headText, "buyer") || strings.Contains(secText, "ownership history") {
			foundOwnershipTable = true
			tbl.Find("tbody tr").Each(parseRow)
		}
	})

	if !foundOwnershipTable {
		doc.Find("table.tm-table").Each(func(_ int, tbl *goquery.Selection) {
			headText := strings.ToLower(tbl.Find("thead").Text())
			secText := strings.ToLower(tbl.Closest("section").Find(".tm-section-header-text").Text())
			// Skip explicit Bid History tables
			if strings.Contains(secText, "bid history") || (strings.Contains(headText, "from") && !strings.Contains(headText, "buyer")) {
				return
			}
			tbl.Find("tbody tr").Each(parseRow)
		})
	}

	return sales, nil
}

// FetchLiveSnapshot fetches status, Buy-Now ask, active auction bid (distinguishing unbid minimum reserve vs real bids),
// Bid History count, and Ownership History sales in a single cached HTTP pass over https://fragment.com/username/<username>.
func (c *Client) FetchLiveSnapshot(ctx context.Context, username string) (*LiveUsernameSnapshot, error) {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	if key == "" {
		return nil, fmt.Errorf("empty username")
	}

	c.mu.RLock()
	if c.snapCache != nil {
		if ent, ok := c.snapCache[key]; ok && time.Now().Before(ent.expiresAt) {
			c.mu.RUnlock()
			return ent.snap, nil
		}
	}
	c.mu.RUnlock()

	res, err := c.fragmentCB.Execute(func() (any, error) {
		return c.fetchSnapshotInternal(ctx, key)
	})
	if err != nil {
		return nil, err
	}
	snap := res.(*LiveUsernameSnapshot)

	c.mu.Lock()
	if c.snapCache == nil {
		c.snapCache = make(map[string]snapCacheEntry)
	}
	if len(c.snapCache) >= 4000 {
		c.snapCache = make(map[string]snapCacheEntry)
	}
	c.snapCache[key] = snapCacheEntry{
		snap:      snap,
		expiresAt: time.Now().Add(3 * time.Minute),
	}
	c.mu.Unlock()

	return snap, nil
}

func parseCleanTON(raw string) float64 {
	clean := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if clean == "" {
		return 0
	}
	// Extract leading float prefix (e.g. "179" from "179 TON" or "1,568")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func (c *Client) fetchSnapshotInternal(ctx context.Context, username string) (*LiveUsernameSnapshot, error) {
	now := time.Now().UTC()
	endpoint := fmt.Sprintf("/username/%s", url.PathEscape(username))
	req, err := c.newRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		io.Copy(io.Discard, resp.Body)
		return &LiveUsernameSnapshot{
			Status:     StatusAvailable,
			Confidence: ConfidenceExactSelector,
			Source:     "fragment_http_404",
			CheckedAt:  now,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("fragment scraper returned status %d", resp.StatusCode)
	}

	doc, err := goquery.NewDocumentFromReader(io.LimitReader(resp.Body, 1536*1024))
	if err != nil {
		return nil, err
	}

	snap := &LiveUsernameSnapshot{
		Status:     StatusUnknown,
		Confidence: ConfidenceNone,
		Source:     "fragment_live_snapshot",
		CheckedAt:  now,
	}

	// 1. Determine authoritative status from header badge & main auction/sale box
	statusLabel := strings.ToLower(strings.TrimSpace(doc.Find(".tm-section-header-status, .tm-status-avail, .tm-status-unavail").First().Text()))
	switch {
	case strings.Contains(statusLabel, "on auction") || doc.Find(".tm-section-bid, .tm-auction-active").Length() > 0:
		snap.Status = StatusAuction
		snap.Confidence = ConfidenceExactSelector
	case strings.Contains(statusLabel, "for sale") || doc.Find(".tm-section-buy, .tm-buy-fixed").Length() > 0:
		snap.Status = StatusSale
		snap.Confidence = ConfidenceExactSelector
	case strings.Contains(statusLabel, "sold") || strings.Contains(statusLabel, "taken") || strings.Contains(statusLabel, "unavailable"):
		snap.Status = StatusSold
		snap.Confidence = ConfidenceExactSelector
	case strings.Contains(statusLabel, "available"):
		snap.Status = StatusAvailable
		snap.Confidence = ConfidenceExactSelector
	case doc.Find(".tm-owner, .tm-owner-address, .tm-main-owner").Length() > 0:
		snap.Status = StatusSold
		snap.Confidence = ConfidenceExactSelector
	}

	// 2. Parse top-of-page Auction Bid / Fixed Buy-Now box (strictly outside History tables)
	doc.Find(".tm-section-auction-info, .tm-bid-info, section.tm-section").First().Find("table.tm-table-fixed tbody tr, .tm-value").Each(func(_ int, sel *goquery.Selection) {
		// Handled cleanly via header cells below
		_ = sel
	})

	// Fragment renders top summary metrics inside table.tm-table-fixed (thead has column headers like "Highest Bid", "Minimum Bid", "Price")
	doc.Find("table.tm-table-fixed").Each(func(_ int, tbl *goquery.Selection) {
		var headers []string
		tbl.Find("thead th").Each(func(_ int, th *goquery.Selection) {
			headers = append(headers, strings.ToLower(strings.TrimSpace(th.Text())))
		})
		tbl.Find("tbody tr").First().Find("td").Each(func(idx int, td *goquery.Selection) {
			valTON := parseCleanTON(td.Find(".tm-value").First().Text())
			if valTON <= 0 {
				return
			}
			hdr := ""
			if idx < len(headers) {
				hdr = headers[idx]
			}
			desc := strings.ToLower(strings.TrimSpace(td.Find(".table-cell-desc").Text()))
			combined := hdr + " " + desc

			if snap.Status == StatusSale {
				if snap.BuyNowTON == 0 && (strings.Contains(combined, "price") || strings.Contains(combined, "buy") || idx == 0) {
					snap.BuyNowTON = valTON
				}
			} else if snap.Status == StatusAuction {
				if strings.Contains(combined, "highest bid") || strings.Contains(combined, "current bid") {
					snap.CurrentBidTON = valTON
					snap.IsMinimumUnbid = false
				} else if strings.Contains(combined, "minimum bid") && snap.CurrentBidTON == 0 {
					snap.CurrentBidTON = valTON
					snap.IsMinimumUnbid = true
				}
			}
		})
	})

	// Fallback if BuyNowTON or CurrentBidTON sits in a button / main bid block outside tm-table-fixed
	if snap.Status == StatusSale && snap.BuyNowTON == 0 {
		btnVal := parseCleanTON(doc.Find(".js-buy-now-btn .tm-value, .tm-section-bid-info .tm-value").First().Text())
		if btnVal > 0 {
			snap.BuyNowTON = btnVal
		}
	}
	if snap.Status == StatusAuction && snap.CurrentBidTON == 0 {
		bidVal := parseCleanTON(doc.Find(".tm-section-bid-info .tm-value").First().Text())
		if bidVal > 0 {
			snap.CurrentBidTON = bidVal
		}
	}

	// 3. Parse Bid History count AND Ownership History realized sales
	parseSaleRow := func(_ int, s *goquery.Selection) {
		priceText := strings.ReplaceAll(strings.TrimSpace(s.Find("td").Eq(0).Find(".tm-value").Text()), ",", "")
		if priceText == "" || strings.EqualFold(priceText, "transferred") {
			return
		}
		price := parseCleanTON(priceText)
		if price <= 0 {
			return
		}
		dateText, exists := s.Find("td").Eq(1).Find("time").Attr("datetime")
		if !exists {
			dateText, exists = s.Find("time").First().Attr("datetime")
		}
		if !exists {
			return
		}
		saleDate, tErr := time.Parse(time.RFC3339, dateText)
		if tErr != nil {
			saleDate, tErr = time.Parse("2006-01-02T15:04:05-07:00", dateText)
			if tErr != nil {
				return
			}
		}
		snap.HistoricalSales = append(snap.HistoricalSales, HistoricalSale{
			PriceTON: price,
			SaleDate: saleDate,
		})
	}

	doc.Find("table.tm-table").Each(func(_ int, tbl *goquery.Selection) {
		if tbl.HasClass("tm-table-fixed") {
			return
		}
		headText := strings.ToLower(tbl.Find("thead").Text())
		secText := strings.ToLower(tbl.Closest("section").Find(".tm-section-header-text, h2").Text())
		if strings.Contains(secText, "bid history") || (strings.Contains(headText, "bid") && strings.Contains(headText, "from") && !strings.Contains(headText, "buyer")) {
			snap.BidCount += tbl.Find("tbody tr").Length()
			if snap.BidCount > 0 {
				snap.IsMinimumUnbid = false
			}
			return
		}
		if strings.Contains(headText, "sale price") || strings.Contains(headText, "buyer") || strings.Contains(secText, "ownership history") {
			tbl.Find("tbody tr").Each(parseSaleRow)
		}
	})

	return snap, nil
}
