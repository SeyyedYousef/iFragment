package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/repository"
)

const premiumInlineTTL = 48 * time.Hour

// premiumInlineBundle caches a freshly generated /premium promotional asset and its Telegram CDN
// photo file_ids so any team account can send it via Inline Mode (@iFragmentBot p_<token>)
// directly inside a recipient's DM with live clickable Inline Buttons intact.
type premiumInlineBundle struct {
	Token            string                 `json:"token"`
	AssetTitle       string                 `json:"asset_title"`
	FairSummary      string                 `json:"fair_summary"`
	Photo1FileID     string                 `json:"photo1_file_id"`
	Photo2FileID     string                 `json:"photo2_file_id"`
	InlineCaption1   string                 `json:"inline_caption_1"`
	InlineCaption2   string                 `json:"inline_caption_2"`
	Markup1          map[string]interface{} `json:"markup_1"`
	Markup2          map[string]interface{} `json:"markup_2"`
	AppURL           string                 `json:"app_url"`
	ExternalURL      string                 `json:"external_url"`
	CreatedAt        time.Time              `json:"created_at"`
}

var premiumInlineMem sync.Map // token -> premiumInlineBundle

func premiumInlineCacheKey(token string) string {
	return "prem:inline:v1:" + strings.ToLower(strings.TrimSpace(token))
}

func (h *WebhookHandler) savePremiumInlineBundle(ctx context.Context, bundle premiumInlineBundle) string {
	token := "p_" + generateShortToken()[:8]
	bundle.Token = token
	bundle.CreatedAt = time.Now().UTC()

	key := premiumInlineCacheKey(token)
	premiumInlineMem.Store(key, bundle)
	if h.cache != nil && h.cache.Client != nil {
		if b, err := json.Marshal(bundle); err == nil {
			h.cache.Client.Set(ctx, key, b, premiumInlineTTL)
		}
	}
	return token
}

func (h *WebhookHandler) getPremiumInlineBundle(ctx context.Context, rawToken string) (*premiumInlineBundle, bool) {
	token := strings.ToLower(strings.TrimSpace(rawToken))
	if !strings.HasPrefix(token, "p_") {
		return nil, false
	}
	key := premiumInlineCacheKey(token)
	if val, ok := premiumInlineMem.Load(key); ok {
		b := val.(premiumInlineBundle)
		if time.Since(b.CreatedAt) <= premiumInlineTTL {
			return &b, true
		}
		premiumInlineMem.Delete(key)
	}
	if h.cache != nil && h.cache.Client != nil {
		if raw, err := h.cache.Client.Get(ctx, key).Result(); err == nil && raw != "" {
			var b premiumInlineBundle
			if json.Unmarshal([]byte(raw), &b) == nil && b.Token != "" {
				premiumInlineMem.Store(key, b)
				return &b, true
			}
		}
	}
	return nil, false
}

func normalizeBotHandleForPromo(botHandle string) string {
	cleanBot := strings.TrimSpace(botHandle)
	if cleanBot == "" {
		return "@iFragmentBot"
	}
	if !strings.HasPrefix(cleanBot, "@") {
		return "@" + cleanBot
	}
	return cleanBot
}

// buildPremiumPromoCaption produces the flagship, luxury-formatted Telegram HTML caption for the
// 2-photo /premium album (Photo 1: live valuation poster + Photo 2: verified whale admin list).
func buildPremiumPromoCaption(targetHTML, botHandle string) string {
	escBot := telegram.EscapeHTML(normalizeBotHandleForPromo(botHandle))

	return fmt.Sprintf(
		"💎 <b>What is %s really worth right now?</b>\n\n"+
			"Above is its live market breakdown — alongside the actual whales &amp; OG collectors running <b>@FragmentInvestors</b>.\n\n"+
			"Before you buy, sell, or accept an offer on any Telegram username, <code>+888</code> number, or gift, see its true floor, trait rarity &amp; fair price in seconds.\n\n"+
			"<blockquote>🔎 <b>Instant Valuation:</b> %s\n"+
			"🏛 <b>Whale Lounge &amp; OTC:</b> @FragmentInvestors\n"+
			"📢 <b>Fragment Market News:</b> @FragmentsCommunity</blockquote>\n\n"+
			"⚡️ <b>Earn Free Credits:</b> <i>Chat or boost @FragmentInvestors to unlock free %s appraisals.</i>",
		targetHTML,
		escBot,
		escBot,
	)
}

// buildPremiumInlineValuationCaption formats the single-photo Inline Mode caption (paired with
// live clickable Inline Buttons directly beneath the valuation poster).
func buildPremiumInlineValuationCaption(targetHTML, botHandle string) string {
	escBot := telegram.EscapeHTML(normalizeBotHandleForPromo(botHandle))

	return fmt.Sprintf(
		"💎 <b>What is %s really worth right now?</b>\n\n"+
			"Above is its live institutional market breakdown. Before you buy, sell, or accept an offer on any Telegram username, <code>+888</code> number, or collectible gift — check its real floor, trait rarity &amp; fair value in seconds.\n\n"+
			"<blockquote>🔎 <b>Instant Appraisal:</b> %s\n"+
			"🏛 <b>Trade with Whales:</b> @FragmentInvestors\n"+
			"📢 <b>Fragment News:</b> @FragmentsCommunity</blockquote>\n\n"+
			"⚡️ <i>Chat or boost @FragmentInvestors to earn <b>free valuation credits</b>.</i>",
		targetHTML,
		escBot,
	)
}

// buildPremiumInlineWhalesCaption formats Inline Card #2 (Top Whales Admin Proof screenshot + live buttons).
func buildPremiumInlineWhalesCaption(targetHTML, botHandle string) string {
	escBot := telegram.EscapeHTML(normalizeBotHandleForPromo(botHandle))

	return fmt.Sprintf(
		"🏛 <b>Who actually runs @FragmentInvestors?</b>\n\n"+
			"Step inside and deal directly with the verified whales, OG <code>+888</code> holders, and serious collectors shown above — the buyers who understand the true value of assets like %s.\n\n"+
			"<blockquote>💬 <b>Whale Lounge &amp; Deals:</b> @FragmentInvestors\n"+
			"🔎 <b>Live Pricing Radar:</b> %s\n"+
			"📢 <b>Market Updates:</b> @FragmentsCommunity</blockquote>\n\n"+
			"⚡️ <i>Chat or boost the group to unlock <b>free %s credits</b>.</i>",
		targetHTML,
		escBot,
		escBot,
	)
}

// buildPremiumActionMarkup builds the 3-row high-converting Inline Keyboard for Valuation Card #1.
func buildPremiumActionMarkup(assetLabel, appURL, externalURL string, isGift bool, _ string) map[string]interface{} {
	cleanLabel := strings.TrimSpace(assetLabel)
	if len(cleanLabel) > 24 {
		cleanLabel = cleanLabel[:21] + "..."
	}
	btnExt := "🌐 View on Fragment"
	if isGift && cleanLabel != "" {
		btnExt = "🎁 View " + cleanLabel
	} else if isGift {
		btnExt = "🎁 View Collectible"
	} else if cleanLabel != "" {
		btnExt = "🌐 View " + cleanLabel
	}

	return map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": "📊 Full Market Valuation · iFragment", "url": appURL},
			},
			{
				{"text": "🏛 Join Whale Lounge", "url": "https://t.me/FragmentInvestors"},
				{"text": "📢 Fragment News", "url": "https://t.me/FragmentsCommunity"},
			},
			{
				{"text": btnExt, "url": externalURL},
			},
		},
	}
}

// buildPremiumWhalesActionMarkup builds the 2-row Inline Keyboard for Whales Proof Card #2.
func buildPremiumWhalesActionMarkup(appURL string) map[string]interface{} {
	return map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": "🏛 Join @FragmentInvestors (Whale Lounge)", "url": "https://t.me/FragmentInvestors"},
			},
			{
				{"text": "🔎 Check Asset Value", "url": appURL},
				{"text": "📢 Fragment News", "url": "https://t.me/FragmentsCommunity"},
			},
		},
	}
}

// sendPremiumInlineShareKit sends a compact Promoter Control Card right below the 2-photo album
// with a 1-tap Inline Mode launcher (carrying live clickable buttons!), copyable inline code,
// direct link to the recipient's chat, and a shareable deep-link.
func (h *WebhookHandler) sendPremiumInlineShareKit(
	ctx context.Context,
	tg *telegram.BotAPIClient,
	m *Message,
	token string,
	assetTitle string,
	fairSummary string,
	botHandle string,
	appURL string,
	recipients []string,
	lang string,
) {
	cleanBot := normalizeBotHandleForPromo(botHandle)
	inlineCmd := fmt.Sprintf("%s %s", cleanBot, token)
	shareText := fmt.Sprintf("💎 What is %s really worth right now? Check live valuation on %s & join @FragmentInvestors", assetTitle, cleanBot)
	shareURL := fmt.Sprintf("https://t.me/share/url?url=%s&text=%s", url.QueryEscape(appURL), url.QueryEscape(shareText))

	var text string
	var btnInline, btnOpenChat, btnShare string

	if normalizeLang(lang) == "fa" {
		text = fmt.Sprintf(
			"🚀 <b>ابزار ارسال حرفه‌ای اینلاین (با دکمه‌های شیشه‌ای فعال)</b>\n\n"+
				"📌 دارایی: <b>%s</b> (<code>%s</code>)\n"+
				"💡 آلبوم ۲ عکسی بالا آماده فوروارد است؛ اما برای ارسال <b>عکس + متن فرمت‌شده + دکمه‌های شیشه‌ای قابل کلیک</b> مستقیم داخل پیوی کاربر (بدون تگ Forward)، از دکمه زیر یا دستور اینلاین استفاده کنید:\n\n"+
				"<blockquote>📋 <b>کد اینلاین آماده کپی (قابل استفاده در تمام اکانت‌های تیم):</b>\n<code>%s</code></blockquote>\n"+
				"<i>با تایپ یا انتخاب این کد در چت هر کاربر، هم <b>کارت ارزش‌گذاری</b> و هم <b>کارت لیست نهنگ‌ها</b> همراه با ۳ ردیف دکمه شیشه‌ای زنده ارسال می‌شوند.</i>",
			telegram.EscapeHTML(assetTitle),
			telegram.EscapeHTML(fairSummary),
			telegram.EscapeHTML(inlineCmd),
		)
		btnInline = "📤 ارسال اینلاین با دکمه شیشه‌ای"
		btnOpenChat = "💬 باز کردن پیوی"
		btnShare = "🔗 لینک اشتراک‌گذاری"
	} else {
		text = fmt.Sprintf(
			"🚀 <b>Inline Promo Kit (Live Clickable Buttons)</b>\n\n"+
				"📌 Asset: <b>%s</b> (<code>%s</code>)\n"+
				"💡 Telegram albums cannot attach buttons — use the button or inline code below to send the <b>HD Card + Formatted Banner + Live Inline Buttons</b> directly inside any user's DM with zero Forward tag:\n\n"+
				"<blockquote>📋 <b>Copyable Inline Trigger (works on all team accounts):</b>\n<code>%s</code></blockquote>\n"+
				"<i>Provides both the <b>Valuation Card</b> and <b>Whale Admins Proof Card</b> with live clickable buttons.</i>",
			telegram.EscapeHTML(assetTitle),
			telegram.EscapeHTML(fairSummary),
			telegram.EscapeHTML(inlineCmd),
		)
		btnInline = "📤 Send Inline with Live Buttons"
		btnOpenChat = "💬 Open DM"
		btnShare = "🔗 Quick Share Link"
	}

	rows := [][]map[string]interface{}{
		{
			{"text": btnInline, "switch_inline_query": token},
		},
	}

	secondRow := []map[string]interface{}{}
	if len(recipients) == 1 && recipients[0] != "" {
		recUser := strings.TrimPrefix(strings.TrimSpace(recipients[0]), "@")
		secondRow = append(secondRow, map[string]interface{}{
			"text": fmt.Sprintf("%s @%s", btnOpenChat, recUser),
			"url":  "https://t.me/" + url.PathEscape(recUser),
		})
	}
	secondRow = append(secondRow, map[string]interface{}{
		"text": btnShare,
		"url":  shareURL,
	})
	rows = append(rows, secondRow)

	markup := map[string]interface{}{
		"inline_keyboard": rows,
	}

	_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, text, markup, m.MessageThreadID, "HTML")
}

// handlePremiumInlineQuery intercepts `@iFragmentBot p_<token>` inline queries and immediately
// returns the cached HD Valuation Card + Whale Admins Proof Card with live clickable buttons.
func (h *WebhookHandler) handlePremiumInlineQuery(
	ctx context.Context,
	bot *repository.ManagedBot,
	tg *telegram.BotAPIClient,
	iq *InlineQuery,
	query string,
) bool {
	trimmed := strings.TrimSpace(query)
	if !strings.HasPrefix(strings.ToLower(trimmed), "p_") {
		return false
	}

	bundle, ok := h.getPremiumInlineBundle(ctx, trimmed)
	if !ok || bundle == nil {
		return false
	}

	var results []interface{}

	// Card 1: Custom Valuation Poster + World-Class Formatted Banner + 3-Row Clickable Buttons
	if bundle.Photo1FileID != "" {
		results = append(results, map[string]interface{}{
			"type":          "photo",
			"id":            "prem1_" + bundle.Token,
			"photo_file_id": bundle.Photo1FileID,
			"title":         fmt.Sprintf("💎 %s — Valuation Card (%s)", bundle.AssetTitle, bundle.FairSummary),
			"description":   "HD Valuation Poster + Formatted Banner + Live Inline Buttons",
			"caption":       bundle.InlineCaption1,
			"parse_mode":    "HTML",
			"reply_markup":  bundle.Markup1,
		})
	} else {
		results = append(results, map[string]interface{}{
			"type":        "article",
			"id":          "prem1_" + bundle.Token,
			"title":       fmt.Sprintf("💎 %s — Valuation Banner (%s)", bundle.AssetTitle, bundle.FairSummary),
			"description": "Formatted Promo Banner + Live Inline Buttons",
			"input_message_content": map[string]interface{}{
				"message_text":             bundle.InlineCaption1,
				"parse_mode":               "HTML",
				"disable_web_page_preview": false,
			},
			"reply_markup": bundle.Markup1,
		})
	}

	// Card 2: Top Whales Admin Proof Photo + Invite Banner + Live Clickable Buttons
	if bundle.Photo2FileID != "" {
		results = append(results, map[string]interface{}{
			"type":          "photo",
			"id":            "prem2_" + bundle.Token,
			"photo_file_id": bundle.Photo2FileID,
			"title":         "🏛 Top Whales & Admins Proof — @FragmentInvestors",
			"description":   "Verified Whale Admin List + Live Join & Valuation Buttons",
			"caption":       bundle.InlineCaption2,
			"parse_mode":    "HTML",
			"reply_markup":  bundle.Markup2,
		})
	}

	_ = bot
	_ = tg.AnswerInlineQuery(ctx, iq.ID, results, 10, false)
	return true
}
