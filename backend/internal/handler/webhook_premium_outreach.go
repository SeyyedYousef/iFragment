package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/repository"
)

const (
	premiumStepTTL  = 15 * time.Minute
	premiumForceTTL = 10 * time.Minute
)

// premiumPendingState represents Step 1 -> Step 2 state waiting for target recipient username(s).
type premiumPendingState struct {
	AssetType   string    `json:"asset_type"`
	AssetEntity string    `json:"asset_entity"`
	AssetLabel  string    `json:"asset_label"`
	AssetRaw    string    `json:"asset_raw"`
	CreatedAt   time.Time `json:"created_at"`
}

// premiumForcePayload holds a short-lived token payload when a promoter chooses to
// force-generate the banner even though all recipient(s) were contacted previously.
type premiumForcePayload struct {
	ChatID      int64     `json:"chat_id"`
	SenderID    int64     `json:"sender_id"`
	AssetType   string    `json:"asset_type"`
	AssetEntity string    `json:"asset_entity"`
	Recipients  []string  `json:"recipients"`
	CreatedAt   time.Time `json:"created_at"`
}

// PremiumOutreachRecord captures a logged promotional outreach to a target Telegram username.
type PremiumOutreachRecord struct {
	RecipientUsername string    `json:"recipient_username"`
	SenderTelegramID  int64     `json:"sender_telegram_id"`
	SenderUsername    string    `json:"sender_username"`
	AssetType         string    `json:"asset_type"`
	AssetEntity       string    `json:"asset_entity"`
	SentCount         int       `json:"sent_count"`
	LastSentAt        time.Time `json:"last_sent_at"`
}

var (
	premiumPendingMem sync.Map // "chatID:senderID" -> premiumPendingState
	premiumForceMem   sync.Map // token -> premiumForcePayload

	premiumOutreachMemMu sync.RWMutex
	premiumOutreachMem   = make(map[string][]PremiumOutreachRecord) // fallback when DB is nil (unit tests)
	premiumSchemaOnce    sync.Once
)

func premiumPendingKey(chatID, senderID int64) string {
	return fmt.Sprintf("prem:step2:%d:%d", chatID, senderID)
}

func premiumForceKey(token string) string {
	return fmt.Sprintf("prem:force:%s", token)
}

func generateShortToken() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *WebhookHandler) ensurePremiumOutreachTable(ctx context.Context) {
	if h.db == nil || h.db.Pool == nil {
		return
	}
	premiumSchemaOnce.Do(func() {
		ddlCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := h.db.Pool.Exec(ddlCtx, `
			CREATE TABLE IF NOT EXISTS premium_promo_outreach (
				id BIGSERIAL PRIMARY KEY,
				recipient_username TEXT NOT NULL,
				sender_telegram_id BIGINT NOT NULL DEFAULT 0,
				sender_username TEXT NOT NULL DEFAULT '',
				asset_type TEXT NOT NULL DEFAULT '',
				asset_entity TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT now()
			);
			CREATE INDEX IF NOT EXISTS idx_premium_promo_outreach_recipient
				ON premium_promo_outreach (LOWER(recipient_username), created_at DESC);
		`)
		if err != nil {
			slog.Warn("ensurePremiumOutreachTable warning", "error", err)
		}
	})
}

func (h *WebhookHandler) setPremiumPendingState(ctx context.Context, chatID, senderID int64, st premiumPendingState) {
	key := premiumPendingKey(chatID, senderID)
	premiumPendingMem.Store(key, st)
	if h.cache != nil && h.cache.Client != nil {
		if b, err := json.Marshal(st); err == nil {
			h.cache.Client.Set(ctx, key, b, premiumStepTTL)
		}
	}
}

func (h *WebhookHandler) getPremiumPendingState(ctx context.Context, chatID, senderID int64) (*premiumPendingState, bool) {
	key := premiumPendingKey(chatID, senderID)
	if val, ok := premiumPendingMem.Load(key); ok {
		st := val.(premiumPendingState)
		if time.Since(st.CreatedAt) <= premiumStepTTL {
			return &st, true
		}
		premiumPendingMem.Delete(key)
	}
	if h.cache != nil && h.cache.Client != nil {
		if raw, err := h.cache.Client.Get(ctx, key).Result(); err == nil && raw != "" {
			var st premiumPendingState
			if json.Unmarshal([]byte(raw), &st) == nil && st.AssetEntity != "" {
				return &st, true
			}
		}
	}
	return nil, false
}

func (h *WebhookHandler) clearPremiumPendingState(ctx context.Context, chatID, senderID int64) {
	key := premiumPendingKey(chatID, senderID)
	premiumPendingMem.Delete(key)
	if h.cache != nil && h.cache.Client != nil {
		h.cache.Client.Del(ctx, key)
	}
}

func (h *WebhookHandler) savePremiumForcePayload(ctx context.Context, payload premiumForcePayload) string {
	token := generateShortToken()
	key := premiumForceKey(token)
	premiumForceMem.Store(key, payload)
	if h.cache != nil && h.cache.Client != nil {
		if b, err := json.Marshal(payload); err == nil {
			h.cache.Client.Set(ctx, key, b, premiumForceTTL)
		}
	}
	return token
}

func (h *WebhookHandler) consumePremiumForcePayload(ctx context.Context, token string) (*premiumForcePayload, bool) {
	key := premiumForceKey(token)
	if val, ok := premiumForceMem.LoadAndDelete(key); ok {
		p := val.(premiumForcePayload)
		if time.Since(p.CreatedAt) <= premiumForceTTL {
			return &p, true
		}
	}
	if h.cache != nil && h.cache.Client != nil {
		if raw, err := h.cache.Client.Get(ctx, key).Result(); err == nil && raw != "" {
			h.cache.Client.Del(ctx, key)
			var p premiumForcePayload
			if json.Unmarshal([]byte(raw), &p) == nil && p.AssetEntity != "" {
				return &p, true
			}
		}
	}
	return nil, false
}

// parseOutreachRecipients extracts one or more normalized Telegram recipient usernames
// from user input (supports @user, bare user, t.me/user, separated by spaces, commas, or newlines).
func parseOutreachRecipients(raw string) []string {
	clean := stripInvisibleFormatChars(raw)
	fields := strings.FieldsFunc(clean, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ',' || r == ';' || r == '،'
	})

	seen := make(map[string]bool)
	var out []string
	for _, f := range fields {
		tok := strings.TrimSpace(f)
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		if strings.Contains(lower, "t.me/") || strings.Contains(lower, "telegram.me/") {
			uStr := tok
			if !strings.Contains(uStr, "://") {
				uStr = "https://" + uStr
			}
			if u, err := url.Parse(uStr); err == nil {
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) >= 2 && strings.EqualFold(parts[0], "s") && parts[1] != "" {
					tok = parts[1]
				} else if len(parts) > 0 && parts[0] != "" {
					tok = parts[0]
				}
			}
		}
		tok = strings.TrimPrefix(tok, "@")
		tok = strings.TrimRight(tok, "/.:!?")
		tok = strings.ToLower(strings.TrimSpace(tok))
		if len(tok) < 3 || len(tok) > 32 {
			continue
		}
		// Allow standard Telegram usernames (letters, digits, underscore)
		valid := true
		for i := 0; i < len(tok); i++ {
			c := tok[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
				valid = false
				break
			}
		}
		if !valid || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

// lookupOutreachHistory checks whether any of the given recipient usernames have EVER
// been sent a promotional banner before across ALL team accounts.
func (h *WebhookHandler) lookupOutreachHistory(ctx context.Context, recipients []string) map[string]PremiumOutreachRecord {
	res := make(map[string]PremiumOutreachRecord)
	if len(recipients) == 0 {
		return res
	}

	if h.db != nil && h.db.Pool != nil {
		h.ensurePremiumOutreachTable(ctx)
		rows, err := h.db.Pool.Query(ctx, `
			WITH counts AS (
				SELECT LOWER(recipient_username) AS r, COUNT(*)::int AS cnt
				FROM premium_promo_outreach
				WHERE LOWER(recipient_username) = ANY($1)
				GROUP BY LOWER(recipient_username)
			),
			latest AS (
				SELECT DISTINCT ON (LOWER(recipient_username))
					LOWER(recipient_username) AS r,
					sender_telegram_id,
					sender_username,
					asset_type,
					asset_entity,
					created_at
				FROM premium_promo_outreach
				WHERE LOWER(recipient_username) = ANY($1)
				ORDER BY LOWER(recipient_username), created_at DESC
			)
			SELECT l.r, l.sender_telegram_id, l.sender_username, l.asset_type, l.asset_entity, c.cnt, l.created_at
			FROM latest l
			JOIN counts c ON c.r = l.r`, recipients)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var rec PremiumOutreachRecord
				if scanErr := rows.Scan(
					&rec.RecipientUsername,
					&rec.SenderTelegramID,
					&rec.SenderUsername,
					&rec.AssetType,
					&rec.AssetEntity,
					&rec.SentCount,
					&rec.LastSentAt,
				); scanErr == nil {
					res[rec.RecipientUsername] = rec
				}
			}
			return res
		}
		slog.Warn("lookupOutreachHistory DB error, falling back to memory", "error", err)
	}

	// In-memory fallback (unit tests or DB unavailable)
	premiumOutreachMemMu.RLock()
	defer premiumOutreachMemMu.RUnlock()
	for _, r := range recipients {
		if list := premiumOutreachMem[r]; len(list) > 0 {
			last := list[len(list)-1]
			last.SentCount = len(list)
			res[r] = last
		}
	}
	return res
}

// recordOutreachSent persists newly contacted recipients globally so no teammate contacts them twice.
func (h *WebhookHandler) recordOutreachSent(
	ctx context.Context,
	recipients []string,
	senderID int64,
	senderUsername, assetType, assetEntity string,
) {
	if len(recipients) == 0 {
		return
	}
	now := time.Now().UTC()
	cleanSender := strings.TrimPrefix(strings.TrimSpace(senderUsername), "@")

	if h.db != nil && h.db.Pool != nil {
		h.ensurePremiumOutreachTable(ctx)
		for _, r := range recipients {
			_, err := h.db.Pool.Exec(ctx, `
				INSERT INTO premium_promo_outreach (
					recipient_username, sender_telegram_id, sender_username, asset_type, asset_entity, created_at
				) VALUES ($1, $2, $3, $4, $5, $6)`,
				r, senderID, cleanSender, assetType, assetEntity, now,
			)
			if err != nil {
				slog.Warn("recordOutreachSent insert failed", "recipient", r, "error", err)
			}
		}
		return
	}

	premiumOutreachMemMu.Lock()
	defer premiumOutreachMemMu.Unlock()
	for _, r := range recipients {
		premiumOutreachMem[r] = append(premiumOutreachMem[r], PremiumOutreachRecord{
			RecipientUsername: r,
			SenderTelegramID:  senderID,
			SenderUsername:    cleanSender,
			AssetType:         assetType,
			AssetEntity:       assetEntity,
			SentCount:         len(premiumOutreachMem[r]) + 1,
			LastSentAt:        now,
		})
	}
}

func formatSenderLabel(rec PremiumOutreachRecord) string {
	if rec.SenderUsername != "" {
		return "@" + telegram.EscapeHTML(rec.SenderUsername)
	}
	if rec.SenderTelegramID > 0 {
		return fmt.Sprintf("ID:%d", rec.SenderTelegramID)
	}
	return "تیم تبلیغات"
}

func formatOutreachDateShort(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04")
}

func buildPremiumStep2Prompt(assetLabel, lang string) string {
	escAsset := telegram.EscapeHTML(assetLabel)
	switch normalizeLang(lang) {
	case "fa":
		return fmt.Sprintf(
			"🎯 <b>مرحله ۲ از ۲ — ثبت گیرنده تبلیغ</b>\n\n"+
				"💎 دارایی انتخاب‌شده: <b>%s</b>\n\n"+
				"حالا <b>نام کاربری شخص (یا لیست نام‌های کاربری)</b> که می‌خواهید تبلیغ را برایش بفرستید ارسال کنید:\n"+
				"مثال تکی: <code>@buyer</code>\n"+
				"مثال چندتایی: <code>@user1 @user2 @user3</code>\n\n"+
				"🔍 <i>ربات به‌صورت خودکار بررسی می‌کند که آیا قبلاً توسط شما یا سایر اکانت‌ها به این افراد تبلیغ ارسال شده یا خیر.</i>",
			escAsset,
		)
	case "ru":
		return fmt.Sprintf(
			"🎯 <b>Шаг 2 из 2 — Укажите получателя рекламы</b>\n\n"+
				"💎 Выбранный актив: <b>%s</b>\n\n"+
				"Отправьте <b>@username получателя</b> (или несколько через пробел/перенос строки):\n"+
				"Пример: <code>@buyer</code> или <code>@user1 @user2</code>\n\n"+
				"🔍 <i>Бот проверит по общей базе, отправлялась ли реклама этим людям ранее.</i>",
			escAsset,
		)
	case "zh":
		return fmt.Sprintf(
			"🎯 <b>第 2 / 2 步 — 输入推广接收人用户名</b>\n\n"+
				"💎 已选资产：<b>%s</b>\n\n"+
				"请发送接收人的 <b>@用户名</b>（支持一次发送多个，用空格或换行分隔）：\n"+
				"示例：<code>@buyer</code> 或 <code>@user1 @user2</code>\n\n"+
				"🔍 <i>系统将自动检查团队是否已向该用户发送过推广。</i>",
			escAsset,
		)
	default:
		return fmt.Sprintf(
			"🎯 <b>Step 2 of 2 — Target Recipient Username</b>\n\n"+
				"💎 Selected Asset: <b>%s</b>\n\n"+
				"Reply with the <b>@username</b> (or multiple usernames separated by spaces/lines) of who you are sending this promo to:\n"+
				"Example: <code>@buyer</code> or <code>@user1 @user2</code>\n\n"+
				"🔍 <i>The bot checks across all accounts whether each recipient was already contacted before.</i>",
			escAsset,
		)
	}
}

func buildPremiumStep2Markup(lang string) map[string]interface{} {
	var btnSkip, btnCancel string
	switch normalizeLang(lang) {
	case "fa":
		btnSkip = "⚡ تولید بنر بدون ثبت گیرنده"
		btnCancel = "❌ لغو"
	case "ru":
		btnSkip = "⚡ Создать без получателя"
		btnCancel = "❌ Отмена"
	case "zh":
		btnSkip = "⚡ 跳过并直接生成海报"
		btnCancel = "❌ 取消"
	default:
		btnSkip = "⚡ Generate Without Recipient"
		btnCancel = "❌ Cancel"
	}
	return map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": btnSkip, "callback_data": "prem_skip"},
				{"text": btnCancel, "callback_data": "prem_cancel"},
			},
		},
	}
}

// buildOutreachStatusReport constructs a clear per-person report showing exactly who was
// already contacted previously and who is fresh/newly logged.
func buildOutreachStatusReport(
	recipients []string,
	existing map[string]PremiumOutreachRecord,
	assetLabel string,
	recordedFresh bool,
	lang string,
) (reportHTML string, freshList []string, duplicateList []string) {
	for _, r := range recipients {
		if _, found := existing[r]; found {
			duplicateList = append(duplicateList, r)
		} else {
			freshList = append(freshList, r)
		}
	}

	isFa := normalizeLang(lang) == "fa"
	var b strings.Builder
	if isFa {
		b.WriteString(fmt.Sprintf("📋 <b>وضعیت ارسال تبلیغ</b> (%s)\n\n", telegram.EscapeHTML(assetLabel)))
	} else {
		b.WriteString(fmt.Sprintf("📋 <b>Outreach Duplicate Check</b> (%s)\n\n", telegram.EscapeHTML(assetLabel)))
	}

	for _, r := range recipients {
		escUser := "@" + telegram.EscapeHTML(r)
		if rec, found := existing[r]; found {
			dateStr := formatOutreachDateShort(rec.LastSentAt)
			senderStr := formatSenderLabel(rec)
			if isFa {
				b.WriteString(fmt.Sprintf("🔴 <b>%s</b> — <b>قبلاً ارسال شده!</b> (%d بار · آخرین بار توسط %s", escUser, rec.SentCount, senderStr))
				if dateStr != "" {
					b.WriteString(" · " + dateStr)
				}
				if rec.AssetEntity != "" {
					b.WriteString(" · " + telegram.EscapeHTML(rec.AssetEntity))
				}
				b.WriteString(")\n")
			} else {
				b.WriteString(fmt.Sprintf("🔴 <b>%s</b> — <b>Already contacted!</b> (%dx · last by %s", escUser, rec.SentCount, senderStr))
				if dateStr != "" {
					b.WriteString(" · " + dateStr)
				}
				b.WriteString(")\n")
			}
		} else {
			if isFa {
				if recordedFresh {
					b.WriteString(fmt.Sprintf("🟢 <b>%s</b> — <b>ارسال نشده بود (جدید ✅ اکنون ثبت شد)</b>\n", escUser))
				} else {
					b.WriteString(fmt.Sprintf("🟢 <b>%s</b> — <b>هنوز تبلیغی برای این شخص ارسال نشده ✅</b>\n", escUser))
				}
			} else {
				if recordedFresh {
					b.WriteString(fmt.Sprintf("🟢 <b>%s</b> — <b>Not contacted yet (Fresh ✅ logged now)</b>\n", escUser))
				} else {
					b.WriteString(fmt.Sprintf("🟢 <b>%s</b> — <b>Not contacted yet ✅</b>\n", escUser))
				}
			}
		}
	}

	b.WriteString("\n")
	if isFa {
		b.WriteString(fmt.Sprintf("📊 جمع‌بندی: <b>%d جدید</b> | <b>%d تکراری (قبلاً ارسال شده)</b>", len(freshList), len(duplicateList)))
	} else {
		b.WriteString(fmt.Sprintf("📊 Summary: <b>%d fresh</b> | <b>%d already sent</b>", len(freshList), len(duplicateList)))
	}

	return b.String(), freshList, duplicateList
}

// handlePremiumCheckCommand allows team members to check one or more usernames without generating a banner:
// e.g. `/premium check @user1 @user2`
func (h *WebhookHandler) handlePremiumCheckCommand(ctx context.Context, tg *telegram.BotAPIClient, m *Message, rawNames, lang string) {
	recipients := parseOutreachRecipients(rawNames)
	if len(recipients) == 0 {
		var msg string
		if normalizeLang(lang) == "fa" {
			msg = "🔎 برای استعلام وضعیت ارسال، یک یا چند نام کاربری وارد کنید:\n<code>/premium check @user1 @user2</code>"
		} else {
			msg = "🔎 Provide one or more usernames to check:\n<code>/premium check @user1 @user2</code>"
		}
		_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, msg, nil, m.MessageThreadID, "HTML")
		return
	}
	existing := h.lookupOutreachHistory(ctx, recipients)
	report, _, _ := buildOutreachStatusReport(recipients, existing, "استعلام وضعیت / Check", false, lang)
	_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, report, nil, m.MessageThreadID, "HTML")
}

// handlePremiumRecipientStep processes Step 2 when a user replies with recipient username(s).
func (h *WebhookHandler) handlePremiumRecipientStep(ctx context.Context, bot *repository.ManagedBot, m *Message, rawText string) bool {
	if m == nil || m.Chat == nil {
		return false
	}
	var senderID int64
	var senderUsername string
	if m.From != nil {
		senderID = m.From.ID
		senderUsername = m.From.Username
	} else if m.SenderChat != nil {
		senderID = m.SenderChat.ID
		senderUsername = m.SenderChat.Username
	}

	st, ok := h.getPremiumPendingState(ctx, m.Chat.ID, senderID)
	if !ok || st == nil {
		return false
	}

	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return false
	}

	tg := h.getBotClient(bot)
	if tg == nil {
		return true
	}
	lang := normalizeLang(h.resolveMessageLang(ctx, m))

	// Allow /cancel to exit Step 2 cleanly
	if strings.HasPrefix(strings.ToLower(trimmed), "/cancel") {
		h.clearPremiumPendingState(ctx, m.Chat.ID, senderID)
		var cancelText string
		if lang == "fa" {
			cancelText = "✅ عملیات ساخت تبلیغ لغو شد."
		} else {
			cancelText = "✅ Premium promo flow cancelled."
		}
		_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, cancelText, nil, m.MessageThreadID, "HTML")
		return true
	}

	// If user runs any other slash command (e.g. /start, /wallet, /help), clear pending state and pass through
	if strings.HasPrefix(trimmed, "/") {
		h.clearPremiumPendingState(ctx, m.Chat.ID, senderID)
		return false
	}

	recipients := parseOutreachRecipients(trimmed)
	if len(recipients) == 0 {
		var retryMsg string
		if lang == "fa" {
			retryMsg = "⚠️ نام کاربری معتبر تشخیص داده نشد.\nلطفاً نام کاربری گیرنده را به شکل <code>@username</code> (یا چند نام کاربری با فاصله) وارد کنید یا <code>/cancel</code> را بزنید."
		} else {
			retryMsg = "⚠️ No valid Telegram username detected.\nSend a recipient like <code>@username</code> (or multiple separated by spaces), or send <code>/cancel</code>."
		}
		_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, retryMsg, buildPremiumStep2Markup(lang), m.MessageThreadID, "HTML")
		return true
	}

	// Consume pending state now that we received valid recipient(s)
	h.clearPremiumPendingState(ctx, m.Chat.ID, senderID)

	existing := h.lookupOutreachHistory(ctx, recipients)
	report, freshList, duplicateList := buildOutreachStatusReport(recipients, existing, st.AssetLabel, true, lang)

	// Case A: Every recipient was ALREADY contacted before! Warn strongly & offer Force-Send button
	if len(freshList) == 0 && len(duplicateList) > 0 {
		token := h.savePremiumForcePayload(ctx, premiumForcePayload{
			ChatID:      m.Chat.ID,
			SenderID:    senderID,
			AssetType:   st.AssetType,
			AssetEntity: st.AssetEntity,
			Recipients:  recipients,
			CreatedAt:   time.Now().UTC(),
		})
		var warnFooter, btnForce, btnCancel string
		if lang == "fa" {
			warnFooter = "\n\n⚠️ <b>برای همه افراد بالا قبلاً تبلیغ ارسال شده است!</b>\nبرای جلوگیری از اسپم، بنر ساخته نشد. اگر همچنان می‌خواهید ارسال کنید، دکمه زیر را بزنید:"
			btnForce = "📤 به هر حال بنر را بساز"
			btnCancel = "❌ منصرف شدم"
		} else {
			warnFooter = "\n\n⚠️ <b>All recipients above were already contacted before!</b>\nBanner generation was paused to prevent duplicate outreach. Press below if you still want to generate it:"
			btnForce = "📤 Generate Banner Anyway"
			btnCancel = "❌ Cancel"
		}
		markup := map[string]interface{}{
			"inline_keyboard": [][]map[string]interface{}{
				{
					{"text": btnForce, "callback_data": "prem_force:" + token},
					{"text": btnCancel, "callback_data": "prem_cancel"},
				},
			},
		}
		_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, report+warnFooter, markup, m.MessageThreadID, "HTML")
		return true
	}

	// Case B: At least 1 fresh recipient -> log all fresh recipients globally, show status report, AND deliver the 2-photo promo banner + Inline Share Kit!
	h.recordOutreachSent(ctx, freshList, senderID, senderUsername, st.AssetType, st.AssetEntity)
	_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, report, nil, m.MessageThreadID, "HTML")

	h.executePremiumDelivery(ctx, bot, tg, m, senderID, st.AssetType, st.AssetEntity, lang, freshList)
	return true
}

// handlePremiumCallback handles prem_cancel, prem_skip, and prem_force:<token> inline buttons.
func (h *WebhookHandler) handlePremiumCallback(ctx context.Context, bot *repository.ManagedBot, cq *CallbackQuery) bool {
	if cq == nil {
		return false
	}
	data := cq.Data
	if data != "prem_cancel" && data != "prem_skip" && !strings.HasPrefix(data, "prem_force:") {
		return false
	}

	tg := h.getBotClient(bot)
	if tg == nil {
		return true
	}

	var chatID int64
	var threadID *int
	var msgID int
	if cq.Message != nil {
		chatID = cq.Message.Chat.ID
		threadID = cq.Message.MessageThreadID
		msgID = cq.Message.MessageID
	} else {
		chatID = cq.From.ID
	}

	userLang := ""
	if h.db != nil && cq.From.ID != 0 {
		userLang, _ = h.db.GetUserLanguage(ctx, cq.From.ID)
	}
	if userLang == "" {
		userLang = cq.From.LanguageCode
	}
	lang := normalizeLang(userLang)

	if data == "prem_cancel" {
		h.clearPremiumPendingState(ctx, chatID, cq.From.ID)
		cancelTxt := "✅ Cancelled."
		if lang == "fa" {
			cancelTxt = "✅ عملیات لغو شد."
		}
		if msgID > 0 {
			_ = tg.EditMessageText(ctx, chatID, msgID, cancelTxt)
		} else {
			_, _ = tg.SendMessageWithMarkup(ctx, chatID, cancelTxt, nil, threadID, "HTML")
		}
		return true
	}

	fromUser := cq.From
	syntheticMsg := &Message{
		MessageID:       msgID,
		From:            &fromUser,
		Chat:            &Chat{ID: chatID, Type: "private"},
		MessageThreadID: threadID,
	}

	if data == "prem_skip" {
		st, ok := h.getPremiumPendingState(ctx, chatID, cq.From.ID)
		if !ok || st == nil {
			expiredTxt := "⏱ Session expired. Send /premium again."
			if lang == "fa" {
				expiredTxt = "⏱ زمان این درخواست منقضی شده است. دوباره دستور /premium را ارسال کنید."
			}
			_, _ = tg.SendMessageWithMarkup(ctx, chatID, expiredTxt, nil, threadID, "HTML")
			return true
		}
		h.clearPremiumPendingState(ctx, chatID, cq.From.ID)
		h.executePremiumDelivery(ctx, bot, tg, syntheticMsg, cq.From.ID, st.AssetType, st.AssetEntity, lang, nil)
		return true
	}

	if strings.HasPrefix(data, "prem_force:") {
		token := strings.TrimPrefix(data, "prem_force:")
		payload, ok := h.consumePremiumForcePayload(ctx, token)
		if !ok || payload == nil {
			expiredTxt := "⏱ Request expired. Send /premium again."
			if lang == "fa" {
				expiredTxt = "⏱ زمان این درخواست منقضی شده است. لطفاً دوباره /premium را ارسال کنید."
			}
			_, _ = tg.SendMessageWithMarkup(ctx, chatID, expiredTxt, nil, threadID, "HTML")
			return true
		}
		h.recordOutreachSent(ctx, payload.Recipients, cq.From.ID, cq.From.Username, payload.AssetType, payload.AssetEntity)
		h.executePremiumDelivery(ctx, bot, tg, syntheticMsg, cq.From.ID, payload.AssetType, payload.AssetEntity, lang, payload.Recipients)
		return true
	}

	return true
}
