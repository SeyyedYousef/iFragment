package wallet

import (
	"context"
	"html"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TelegramHandleStatus captures whether an owned @username is actively assigned/registered
// to a live Telegram account, channel, group, or bot, verified via https://t.me/<username>.
type TelegramHandleStatus struct {
	Username      string `json:"username"`
	Probed        bool   `json:"probed"`
	IsRegistered  bool   `json:"is_registered"`
	EntityType    string `json:"entity_type"` // user | channel | group | bot | unassigned | unknown
	DisplayTitle  string `json:"display_title,omitempty"`
	ExtraText     string `json:"extra_text,omitempty"`
	MembersCount  int    `json:"members_count,omitempty"`
	IsVerified    bool   `json:"is_verified"`
	AvatarURL     string `json:"avatar_url,omitempty"`
	Bio           string `json:"bio,omitempty"`
	TelegramURL   string `json:"telegram_url"`
}

var (
	reTgTitle       = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*tgme_page_title[^"]*"[^>]*>(.*?)</div>`)
	reTgExtra       = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*tgme_page_extra[^"]*"[^>]*>(.*?)</div>`)
	reTgDesc        = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*tgme_page_description[^"]*"[^>]*>(.*?)</div>`)
	reTgActionBtn   = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*tgme_action_button_new[^"]*"[^>]*>(.*?)</a>`)
	reTgPhotoImg    = regexp.MustCompile(`(?is)<img[^>]*class="[^"]*tgme_page_photo_image[^"]*"[^>]*src="([^"]+)"`)
	reTgPhotoImgAlt = regexp.MustCompile(`(?is)<img[^>]*src="([^"]+)"[^>]*class="[^"]*tgme_page_photo_image[^"]*"`)
	reHTMLTags      = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiSpace    = regexp.MustCompile(`\s+`)
	reDigitsCount   = regexp.MustCompile(`(?i)(\d[\d\s,\.]*)\s*(subscribers?|members?)`)
)

type probeCacheEntry struct {
	status    TelegramHandleStatus
	expiresAt time.Time
}

var (
	tgProbeCache sync.Map // username -> probeCacheEntry
	tgProbeHTTP  = &http.Client{
		Timeout: 3500 * time.Millisecond,
		Transport: &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     60 * time.Second,
		},
	}
)

func stripHTMLText(s string) string {
	s = strings.ReplaceAll(s, "<br/>", " ")
	s = strings.ReplaceAll(s, "<br>", " ")
	s = strings.ReplaceAll(s, "<br />", " ")
	cleaned := reHTMLTags.ReplaceAllString(s, " ")
	cleaned = html.UnescapeString(cleaned)
	cleaned = reMultiSpace.ReplaceAllString(cleaned, " ")
	return strings.TrimSpace(cleaned)
}

func parseAudienceCount(extra string) int {
	m := reDigitsCount.FindStringSubmatch(extra)
	if len(m) < 2 {
		return 0
	}
	digits := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(m[1], " ", ""), ",", ""), ".", "")
	n, err := strconv.Atoi(digits)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ParseTelegramPageHTML extracts live Telegram assignment status, display title, entity type,
// audience size, verification status, avatar URL, and bio from https://t.me/<username> HTML.
func ParseTelegramPageHTML(username, body string) TelegramHandleStatus {
	clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	st := TelegramHandleStatus{
		Username:    clean,
		Probed:      true,
		EntityType:  "unassigned",
		TelegramURL: "https://t.me/" + clean,
	}

	titleMatch := reTgTitle.FindStringSubmatch(body)
	var titleHTML, titleText string
	if len(titleMatch) >= 2 {
		titleHTML = titleMatch[1]
		titleText = stripHTMLText(titleHTML)
	}

	extraText := ""
	if m := reTgExtra.FindStringSubmatch(body); len(m) >= 2 {
		extraText = stripHTMLText(m[1])
	}

	btnText := ""
	if m := reTgActionBtn.FindStringSubmatch(body); len(m) >= 2 {
		btnText = strings.ToLower(stripHTMLText(m[1]))
	}

	descText := ""
	if m := reTgDesc.FindStringSubmatch(body); len(m) >= 2 {
		descText = stripHTMLText(m[1])
	}

	avatar := ""
	if m := reTgPhotoImg.FindStringSubmatch(body); len(m) >= 2 {
		avatar = html.UnescapeString(strings.TrimSpace(m[1]))
	} else if m := reTgPhotoImgAlt.FindStringSubmatch(body); len(m) >= 2 {
		avatar = html.UnescapeString(strings.TrimSpace(m[1]))
	}

	// Unassigned / idle collectible usernames on Telegram render an empty tgme_page_title
	// and a generic "If you have Telegram, you can contact @handle right away" description.
	if titleText == "" {
		st.IsRegistered = false
		st.EntityType = "unassigned"
		return st
	}

	st.IsRegistered = true
	st.DisplayTitle = titleText
	st.ExtraText = extraText
	st.AvatarURL = avatar

	if strings.Contains(titleHTML, "verified-icon") || strings.Contains(titleText, "✔") {
		st.IsVerified = true
	}

	// Ignore Telegram's generic fallback placeholder descriptions
	lowerDesc := strings.ToLower(descText)
	if descText != "" && !strings.HasPrefix(lowerDesc, "if you have telegram, you can") {
		if len(descText) > 180 {
			descText = descText[:177] + "..."
		}
		st.Bio = descText
	}

	lowerExtra := strings.ToLower(extraText)
	switch {
	case strings.Contains(btnText, "start bot") || strings.Contains(btnText, "open bot") || strings.HasSuffix(clean, "bot"):
		if strings.Contains(btnText, "start bot") || strings.Contains(btnText, "open bot") || strings.Contains(lowerDesc, "bot") {
			st.EntityType = "bot"
		} else if strings.Contains(lowerExtra, "subscriber") {
			st.EntityType = "channel"
			st.MembersCount = parseAudienceCount(extraText)
		} else if strings.Contains(lowerExtra, "member") {
			st.EntityType = "group"
			st.MembersCount = parseAudienceCount(extraText)
		} else {
			st.EntityType = "user"
		}
	case strings.Contains(lowerExtra, "subscriber"):
		st.EntityType = "channel"
		st.MembersCount = parseAudienceCount(extraText)
	case strings.Contains(lowerExtra, "member"):
		st.EntityType = "group"
		st.MembersCount = parseAudienceCount(extraText)
	case strings.Contains(btnText, "send message"):
		st.EntityType = "user"
	default:
		st.EntityType = "user"
	}

	return st
}

// ProbeTelegramHandle fetches https://t.me/<username> with a 10-minute cache to determine
// whether a collectible username is currently active on Telegram.
func ProbeTelegramHandle(ctx context.Context, username string) TelegramHandleStatus {
	clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	if clean == "" {
		return TelegramHandleStatus{EntityType: "unknown"}
	}

	if cached, ok := tgProbeCache.Load(clean); ok {
		entry := cached.(probeCacheEntry)
		if time.Now().Before(entry.expiresAt) {
			return entry.status
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3200*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://t.me/"+clean, nil)
	if err != nil {
		return TelegramHandleStatus{Username: clean, EntityType: "unknown", TelegramURL: "https://t.me/" + clean}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := tgProbeHTTP.Do(req)
	if err != nil {
		return TelegramHandleStatus{Username: clean, EntityType: "unknown", TelegramURL: "https://t.me/" + clean}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return TelegramHandleStatus{Username: clean, EntityType: "unknown", TelegramURL: "https://t.me/" + clean}
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 96*1024))
	if err != nil {
		return TelegramHandleStatus{Username: clean, EntityType: "unknown", TelegramURL: "https://t.me/" + clean}
	}

	status := ParseTelegramPageHTML(clean, string(bodyBytes))
	tgProbeCache.Store(clean, probeCacheEntry{
		status:    status,
		expiresAt: time.Now().Add(10 * time.Minute),
	})
	return status
}

// ProbeTelegramHandlesBatch concurrently probes up to maxProbes usernames (max 8 in parallel).
func ProbeTelegramHandlesBatch(ctx context.Context, usernames []string, maxProbes int) map[string]TelegramHandleStatus {
	results := make(map[string]TelegramHandleStatus)
	if len(usernames) == 0 || maxProbes <= 0 {
		return results
	}

	limit := len(usernames)
	if limit > maxProbes {
		limit = maxProbes
	}
	targets := usernames[:limit]

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, 8)
	)

	for _, u := range targets {
		handle := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(u), "@"))
		if handle == "" {
			continue
		}
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			st := ProbeTelegramHandle(ctx, h)
			mu.Lock()
			results[h] = st
			mu.Unlock()
		}(handle)
	}

	wg.Wait()
	return results
}
