package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/i18n"
	"ifragment-backend/internal/repository"
	"ifragment-backend/internal/service/intelcredit"
)

func formatCountdownHuman(d time.Duration, lang string) string {
	if d <= 0 {
		switch lang {
		case "fa":
			return "کمتر از 1 ساعت"
		case "ru":
			return "< 1 ч."
		case "zh":
			return "不足 1 小时"
		default:
			return "< 1h"
		}
	}
	totalHours := int(d.Hours())
	days := totalHours / 24
	hours := totalHours % 24
	if days > 0 {
		switch lang {
		case "fa":
			if hours > 0 {
				return fmt.Sprintf("%d روز و %d ساعت", days, hours)
			}
			return fmt.Sprintf("%d روز", days)
		case "ru":
			if hours > 0 {
				return fmt.Sprintf("%d д. %d ч.", days, hours)
			}
			return fmt.Sprintf("%d д.", days)
		case "zh":
			if hours > 0 {
				return fmt.Sprintf("%d 天 %d 小时", days, hours)
			}
			return fmt.Sprintf("%d 天", days)
		default:
			if hours > 0 {
				return fmt.Sprintf("%dd %dh", days, hours)
			}
			return fmt.Sprintf("%dd", days)
		}
	}
	if totalHours < 1 {
		mins := int(d.Minutes())
		if mins < 1 {
			mins = 1
		}
		switch lang {
		case "fa":
			return fmt.Sprintf("%d دقیقه", mins)
		case "ru":
			return fmt.Sprintf("%d мин.", mins)
		case "zh":
			return fmt.Sprintf("%d 分钟", mins)
		default:
			return fmt.Sprintf("%dm", mins)
		}
	}
	switch lang {
	case "fa":
		return fmt.Sprintf("%d ساعت", totalHours)
	case "ru":
		return fmt.Sprintf("%d ч.", totalHours)
	case "zh":
		return fmt.Sprintf("%d 小时", totalHours)
	default:
		return fmt.Sprintf("%dh", totalHours)
	}
}

func formatBatchSourceLabel(source, lang string) string {
	switch source {
	case "group_message":
		switch lang {
		case "fa":
			return "💬 پیام گروه"
		case "ru":
			return "💬 Сообщение в группе"
		case "zh":
			return "💬 群内发言"
		default:
			return "💬 Group Chat"
		}
	case "daily_boost_reward":
		switch lang {
		case "fa":
			return "🚀 پاداش بوست"
		case "ru":
			return "🚀 Награда за буст"
		case "zh":
			return "🚀 群组助力"
		default:
			return "🚀 Boost Reward"
		}
	case "stars_pack":
		switch lang {
		case "fa":
			return "⭐ بسته استارز"
		case "ru":
			return "⭐ Пакет Stars"
		case "zh":
			return "⭐ Stars 套餐"
		default:
			return "⭐ Stars Pack"
		}
	case "season_prize":
		switch lang {
		case "fa":
			return "🏆 جایزه ماهانه"
		case "ru":
			return "🏆 Приз сезона"
		case "zh":
			return "🏆 月度冠军奖励"
		default:
			return "🏆 Season Prize"
		}
	case "referral":
		switch lang {
		case "fa":
			return "👥 پاداش دعوت"
		case "ru":
			return "👥 Реферальный бонус"
		case "zh":
			return "👥 邀请奖励"
		default:
			return "👥 Referral Bonus"
		}
	case "owner_panel":
		switch lang {
		case "fa":
			return "👑 هدیه ادمین"
		case "ru":
			return "👑 Бонус админа"
		case "zh":
			return "👑 官方赠礼"
		default:
			return "👑 Admin Grant"
		}
	default:
		switch lang {
		case "fa":
			return "⚡ بسته کریدت"
		case "ru":
			return "⚡ Кредиты"
		case "zh":
			return "⚡ 积分批次"
		default:
			return "⚡ Credit Batch"
		}
	}
}

// sendCreditsVaultView renders /credits (/balance) with active balance, FIFO expiry breakdown, and policy rules.
func (h *WebhookHandler) sendCreditsVaultView(ctx context.Context, bot *repository.ManagedBot, chatID, userID int64, messageID *int, threadID *int) {
	tg := h.getBotClient(bot)
	if tg == nil {
		return
	}

	userLang, _ := h.db.GetUserLanguage(ctx, userID)
	lang := i18n.DetectLanguage(userLang)

	if h.intelCreditService == nil && h.db != nil {
		h.intelCreditService = intelcredit.NewIntelCreditService(h.db)
	}

	var bal *repository.IntelCreditBalance
	if h.intelCreditService != nil {
		bal, _ = h.intelCreditService.GetBalance(ctx, userID)
	}
	if bal == nil {
		bal = &repository.IntelCreditBalance{RewardExpiryDays: 14, PurchasedExpiryDays: 30}
	}

	var sb strings.Builder
	sb.WriteString(i18n.T(lang, "bot_credits.title"))
	sb.WriteString("\n\n<blockquote>")
	sb.WriteString(i18n.T(lang, "bot_credits.balance_line", map[string]interface{}{"balance": bal.Balance}))
	sb.WriteString("\n")
	if bal.NextExpiry != nil && bal.Balance > 0 {
		expAmt := bal.NextExpiryAmount
		if expAmt <= 0 {
			expAmt = bal.Balance
		}
		sb.WriteString(i18n.T(lang, "bot_credits.next_expiry_line", map[string]interface{}{
			"amount":    expAmt,
			"countdown": formatCountdownHuman(time.Until(*bal.NextExpiry), lang),
			"date":      bal.NextExpiry.UTC().Format("2006-01-02 15:04 UTC"),
		}))
	} else {
		sb.WriteString(i18n.T(lang, "bot_credits.no_expiry_line"))
	}
	if bal.RecentlyExpiredAmount > 0 {
		sb.WriteString("\n")
		sb.WriteString(i18n.T(lang, "bot_credits.recently_expired", map[string]interface{}{
			"expired": bal.RecentlyExpiredAmount,
		}))
	}
	sb.WriteString("</blockquote>\n\n")

	if len(bal.Batches) > 0 {
		sb.WriteString(i18n.T(lang, "bot_credits.batches_header"))
		sb.WriteString("\n")
		maxShow := 6
		if len(bal.Batches) < maxShow {
			maxShow = len(bal.Batches)
		}
		for i := 0; i < maxShow; i++ {
			b := bal.Batches[i]
			srcLbl := formatBatchSourceLabel(b.Source, lang)
			expStr := "∞"
			if b.ExpiresAt != nil {
				expStr = formatCountdownHuman(time.Until(*b.ExpiresAt), lang)
			}
			sb.WriteString(fmt.Sprintf("%d. %s · <b>%d/%d</b> · ⏳ <code>%s</code>\n", i+1, srcLbl, b.Remaining, b.Amount, expStr))
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString(i18n.T(lang, "bot_credits.no_batches"))
		sb.WriteString("\n\n")
	}

	sb.WriteString(i18n.T(lang, "bot_credits.policy_note", map[string]interface{}{
		"reward_days":    bal.RewardExpiryDays,
		"purchased_days": bal.PurchasedExpiryDays,
	}))

	btnStars := h.resolveButton(ctx, "btn_stars", lang, GetDefaultButton("btn_stars", lang))
	btnBack := h.resolveButton(ctx, "btn_back", lang, GetDefaultButton("btn_back_menu", lang))
	markup := map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": i18n.T(lang, "credit_expiry.btn_spend_now"), "url": h.getMiniAppURL(bot)},
			},
			{
				{"text": i18n.T(lang, "credit_expiry.btn_earn_free"), "url": "https://t.me/FragmentInvestors"},
				{"text": btnStars, "callback_data": "buy_credits:profile"},
			},
			{
				{"text": i18n.T(lang, "bot_credits.btn_alerts"), "callback_data": "nav:notifications"},
				{"text": btnBack, "callback_data": "nav:menu"},
			},
		},
	}

	h.sendOrEditMessage(ctx, tg, chatID, messageID, sb.String(), markup, threadID)
}

// sendMonthlyLeaderboardView renders /leaderboard with live monthly standings + interactive previous-month archive switcher.
func (h *WebhookHandler) sendMonthlyLeaderboardView(ctx context.Context, bot *repository.ManagedBot, chatID, userID int64, rankType, monthParam string, messageID *int, threadID *int) {
	tg := h.getBotClient(bot)
	if tg == nil {
		return
	}

	userLang, _ := h.db.GetUserLanguage(ctx, userID)
	lang := i18n.DetectLanguage(userLang)

	if rankType != "boosts" {
		rankType = "messages"
	}

	var res *repository.GroupLeaderboardResult
	if h.groupLeaderboardSvc != nil {
		res, _ = h.groupLeaderboardSvc.GetLeaderboard(ctx, rankType, monthParam, 10, userID)
	}
	if res == nil {
		res = &repository.GroupLeaderboardResult{
			Type:           rankType,
			Month:          repository.NormalizeMonthParam(monthParam),
			IsCurrentMonth: true,
			SeasonStatus:   "active",
		}
	}

	var sb strings.Builder
	switch res.SeasonStatus {
	case "all_time":
		sb.WriteString(i18n.T(lang, "bot_leaderboard.header_all"))
	case "finalized":
		sb.WriteString(i18n.T(lang, "bot_leaderboard.header_archived", map[string]interface{}{"month": res.Month}))
	default:
		sb.WriteString(i18n.T(lang, "bot_leaderboard.header_active", map[string]interface{}{"month": res.Month}))
	}
	sb.WriteString("\n")
	if res.IsCurrentMonth && res.ResetsAt != nil {
		sb.WriteString(i18n.T(lang, "bot_leaderboard.reset_countdown", map[string]interface{}{
			"countdown": formatCountdownHuman(time.Until(*res.ResetsAt), lang),
		}))
		sb.WriteString("\n")
	}
	sb.WriteString(i18n.T(lang, "bot_leaderboard.stats_line", map[string]interface{}{
		"participants": res.TotalParticipants,
		"total":        res.TotalScore,
	}))
	sb.WriteString("\n\n")

	allTop := make([]repository.LeaderboardEntry, 0, 10)
	allTop = append(allTop, res.Top3...)
	allTop = append(allTop, res.Featured...)
	allTop = append(allTop, res.Items...)

	if len(allTop) == 0 {
		sb.WriteString(i18n.T(lang, "bot_leaderboard.empty"))
		sb.WriteString("\n")
	} else {
		sb.WriteString("<blockquote>")
		medals := []string{"🥇", "🥈", "🥉"}
		for i, e := range allTop {
			if i >= 10 {
				break
			}
			prefix := fmt.Sprintf("<b>#%d</b>", e.Rank)
			if e.Rank >= 1 && e.Rank <= 3 {
				prefix = medals[e.Rank-1]
			}
			display := telegram.EscapeHTML(strings.TrimSpace(e.FirstName))
			if display == "" {
				display = "Member"
			}
			if e.Username != "" {
				display = fmt.Sprintf("%s (<code>@%s</code>)", display, telegram.EscapeHTML(strings.TrimPrefix(e.Username, "@")))
			}
			sb.WriteString(fmt.Sprintf("%s %s — <b>%d</b>\n", prefix, display, e.Score))
		}
		sb.WriteString("</blockquote>\n")
	}

	if userID > 0 {
		rankStr := res.MyStats.RankStr
		if rankStr == "" {
			rankStr = "—"
		}
		sb.WriteString("\n")
		sb.WriteString(i18n.T(lang, "bot_leaderboard.my_rank_line", map[string]interface{}{
			"rank":    rankStr,
			"score":   res.MyStats.Score,
			"credits": res.MyStats.Credits,
		}))
		if res.MyStats.Rank > 1 && res.MyStats.NextRankGap > 0 {
			sb.WriteString("\n")
			sb.WriteString(i18n.T(lang, "bot_leaderboard.next_gap_line", map[string]interface{}{
				"gap":         res.MyStats.NextRankGap,
				"target_rank": res.MyStats.Rank - 1,
			}))
		}
	}

	// Build interactive period-switcher buttons from AvailableMonths
	msgTabLbl := i18n.T(lang, "bot_leaderboard.tab_messages")
	boostTabLbl := i18n.T(lang, "bot_leaderboard.tab_boosts")
	if rankType == "messages" {
		msgTabLbl = "✅ " + msgTabLbl
	} else {
		boostTabLbl = "✅ " + boostTabLbl
	}

	var periodRow []map[string]interface{}
	curMonth := repository.CurrentMonthKeyUTC()
	if res.Month == "all" {
		periodRow = append(periodRow,
			map[string]interface{}{"text": i18n.T(lang, "bot_leaderboard.btn_current"), "callback_data": fmt.Sprintf("lb:%s:%s", rankType, curMonth)},
			map[string]interface{}{"text": i18n.T(lang, "bot_leaderboard.btn_prev_month", map[string]interface{}{"month": repository.PreviousMonthKeyUTC(curMonth)}), "callback_data": fmt.Sprintf("lb:%s:%s", rankType, repository.PreviousMonthKeyUTC(curMonth))},
		)
	} else {
		// Find current index inside AvailableMonths (sorted DESC: newest -> oldest)
		idx := -1
		for i, s := range res.AvailableMonths {
			if s.MonthKey == res.Month {
				idx = i
				break
			}
		}
		// Previous (older) month
		var prevMonth string
		if idx >= 0 && idx+1 < len(res.AvailableMonths) {
			prevMonth = res.AvailableMonths[idx+1].MonthKey
		} else if res.IsCurrentMonth {
			prevMonth = repository.PreviousMonthKeyUTC(res.Month)
		}
		if prevMonth != "" {
			periodRow = append(periodRow, map[string]interface{}{
				"text":          i18n.T(lang, "bot_leaderboard.btn_prev_month", map[string]interface{}{"month": prevMonth}),
				"callback_data": fmt.Sprintf("lb:%s:%s", rankType, prevMonth),
			})
		}
		// Next (newer) month if browsing archive
		if idx > 0 {
			nextMonth := res.AvailableMonths[idx-1].MonthKey
			periodRow = append(periodRow, map[string]interface{}{
				"text":          i18n.T(lang, "bot_leaderboard.btn_next_month", map[string]interface{}{"month": nextMonth}),
				"callback_data": fmt.Sprintf("lb:%s:%s", rankType, nextMonth),
			})
		} else if !res.IsCurrentMonth {
			periodRow = append(periodRow, map[string]interface{}{
				"text":          i18n.T(lang, "bot_leaderboard.btn_current"),
				"callback_data": fmt.Sprintf("lb:%s:%s", rankType, curMonth),
			})
		}
		periodRow = append(periodRow, map[string]interface{}{
			"text":          i18n.T(lang, "bot_leaderboard.btn_all_time"),
			"callback_data": fmt.Sprintf("lb:%s:all", rankType),
		})
	}

	miniAppLBURL := appendStartParam(h.getMiniAppURL(bot), "leaderboard")
	btnBack := h.resolveButton(ctx, "btn_back", lang, GetDefaultButton("btn_back_menu", lang))

	keyboard := [][]map[string]interface{}{
		{
			{"text": msgTabLbl, "callback_data": fmt.Sprintf("lb:messages:%s", res.Month)},
			{"text": boostTabLbl, "callback_data": fmt.Sprintf("lb:boosts:%s", res.Month)},
		},
	}
	if len(periodRow) > 0 {
		keyboard = append(keyboard, periodRow)
	}
	keyboard = append(keyboard,
		[]map[string]interface{}{
			{"text": i18n.T(lang, "bot_leaderboard.btn_miniapp"), "url": miniAppLBURL},
		},
		[]map[string]interface{}{
			{"text": btnBack, "callback_data": "nav:menu"},
		},
	)

	h.sendOrEditMessage(ctx, tg, chatID, messageID, sb.String(), map[string]interface{}{"inline_keyboard": keyboard}, threadID)
}

// sendNotificationSettingsView renders /notifications with live toggle switches persisted to PostgreSQL.
func (h *WebhookHandler) sendNotificationSettingsView(ctx context.Context, bot *repository.ManagedBot, chatID, userID int64, messageID *int, threadID *int) {
	tg := h.getBotClient(bot)
	if tg == nil {
		return
	}

	userLang, _ := h.db.GetUserLanguage(ctx, userID)
	lang := i18n.DetectLanguage(userLang)

	prefs := repository.DefaultUserNotificationPrefs(userID)
	if h.notificationRepo != nil {
		if loaded, err := h.notificationRepo.GetPrefs(ctx, userID); err == nil && loaded != nil {
			prefs = loaded
		}
	}

	badge := func(on bool) string {
		if on {
			return "✅ "
		}
		return "🔕 "
	}

	btnBack := h.resolveButton(ctx, "btn_back", lang, GetDefaultButton("btn_back_menu", lang))
	markup := map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": badge(prefs.CreditExpiryEnabled) + i18n.T(lang, "bot_notifications.opt_credit_expiry"), "callback_data": "notif:toggle:credit_expiry"},
			},
			{
				{"text": badge(prefs.CreditEarnedEnabled) + i18n.T(lang, "bot_notifications.opt_credit_earned"), "callback_data": "notif:toggle:credit_earned"},
			},
			{
				{"text": badge(prefs.MonthlyRecapEnabled) + i18n.T(lang, "bot_notifications.opt_monthly_recap"), "callback_data": "notif:toggle:monthly_recap"},
			},
			{
				{"text": badge(prefs.RankOvertakeEnabled) + i18n.T(lang, "bot_notifications.opt_rank_overtake"), "callback_data": "notif:toggle:rank_overtake"},
			},
			{
				{"text": badge(prefs.MilestoneEnabled) + i18n.T(lang, "bot_notifications.opt_milestone"), "callback_data": "notif:toggle:milestone"},
			},
			{
				{"text": badge(prefs.LeaderboardEnabled) + i18n.T(lang, "bot_notifications.opt_leaderboard"), "callback_data": "notif:toggle:leaderboard"},
			},
			{
				{"text": btnBack, "callback_data": "nav:menu"},
			},
		},
	}

	h.sendOrEditMessage(ctx, tg, chatID, messageID, i18n.T(lang, "bot_notifications.title"), markup, threadID)
}

// handleNotificationToggleCallback handles notif:toggle:<field> callbacks (both in settings panel and one-tap mute buttons on DM alerts).
func (h *WebhookHandler) handleNotificationToggleCallback(ctx context.Context, bot *repository.ManagedBot, cq *CallbackQuery, field string) {
	tg := h.getBotClient(bot)
	if tg == nil {
		return
	}

	userLang, _ := h.db.GetUserLanguage(ctx, cq.From.ID)
	lang := i18n.DetectLanguage(userLang)

	if h.notificationRepo == nil && h.db != nil {
		h.notificationRepo = repository.NewNotificationRepo(h.db)
	}
	if h.notificationRepo == nil {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, "Unavailable", false)
		return
	}

	updated, err := h.notificationRepo.TogglePref(ctx, cq.From.ID, field)
	if err != nil {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, "Error", false)
		return
	}

	if field == "mute_expiry" {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, i18n.T(lang, "bot_notifications.muted_expiry_toast"), true)
		return
	}
	if field == "mute_rank" {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, i18n.T(lang, "bot_notifications.muted_rank_toast"), true)
		return
	}

	var isOn bool
	switch field {
	case "credit_earned":
		isOn = updated.CreditEarnedEnabled
	case "credit_expiry":
		isOn = updated.CreditExpiryEnabled
	case "leaderboard":
		isOn = updated.LeaderboardEnabled
	case "rank_overtake":
		isOn = updated.RankOvertakeEnabled
	case "monthly_recap":
		isOn = updated.MonthlyRecapEnabled
	case "milestone":
		isOn = updated.MilestoneEnabled
	}
	if isOn {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, i18n.T(lang, "bot_notifications.toggled_on"), false)
	} else {
		_ = tg.AnswerCallbackQuery(ctx, cq.ID, i18n.T(lang, "bot_notifications.toggled_off"), false)
	}

	var msgID *int
	var chatID int64 = cq.From.ID
	var threadID *int
	if cq.Message != nil {
		msgID = &cq.Message.MessageID
		chatID = cq.Message.Chat.ID
		threadID = cq.Message.MessageThreadID
	}
	h.sendNotificationSettingsView(ctx, bot, chatID, cq.From.ID, msgID, threadID)
}
