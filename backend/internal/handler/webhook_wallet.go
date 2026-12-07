package handler

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"os"
	"strings"

	"ifragment-backend/internal/i18n"
	"ifragment-backend/internal/repository"
	"ifragment-backend/internal/service/wallet"
)

// handleWalletCommand scans a TON wallet, .ton domain, @username, or +888 number via WalletIntelService
// and sends an instant localized Telegram Wallet X-Ray summary with a Mini App deep-link button.
func (h *WebhookHandler) handleWalletCommand(ctx context.Context, bot *repository.ManagedBot, m *Message, rawTarget string) {
	tg := h.getBotClient(bot)
	if tg == nil {
		return
	}

	userLang := ""
	if h.db != nil && m.From != nil {
		userLang, _ = h.db.GetUserLanguage(ctx, m.From.ID)
	}
	lang := i18n.DetectLanguage(userLang)

	target := strings.TrimSpace(rawTarget)
	if target == "" {
		var prompt string
		switch lang {
		case "fa":
			prompt = "💼 <b>اسکنر جامع کیف پول TON (Wallet X-Ray)</b>\n\nآدرس کیف پول TON (<code>UQ...</code> / <code>EQ...</code>)، دامنه <code>.ton</code> یا نام کاربری کلکسیونی را ارسال کنید:\n\nمثال:\n<code>/wallet UQ...</code>\n<code>/wallet zv_crypto</code>\n<code>/wallet durov.ton</code>"
		case "ru":
			prompt = "💼 <b>Глубокий сканер кошелька TON (Wallet X-Ray)</b>\n\nОтправьте TON-адрес (<code>UQ...</code> / <code>EQ...</code>), домен <code>.ton</code> или юзернейм:\n\nПример:\n<code>/wallet UQ...</code>\n<code>/wallet zv_crypto</code>"
		case "zh":
			prompt = "💼 <b>TON 钱包深度扫描 (Wallet X-Ray)</b>\n\n请发送 TON 钱包地址 (<code>UQ...</code> / <code>EQ...</code>)、<code>.ton</code> 域名或收藏用户名：\n\n示例：\n<code>/wallet UQ...</code>"
		default:
			prompt = "💼 <b>TON Wallet X-Ray Scanner</b>\n\nSend any TON wallet address (<code>UQ...</code> / <code>EQ...</code>), <code>.ton</code> domain, or collectible <code>@username</code>:\n\nExamples:\n<code>/wallet UQ...</code>\n<code>/wallet zv_crypto</code>"
		}
		_ = tg.SendMessage(ctx, m.Chat.ID, prompt, &m.MessageID, m.MessageThreadID)
		return
	}

	if h.walletIntelService == nil {
		_ = tg.SendMessage(ctx, m.Chat.ID, "⚠️ Wallet X-Ray service is temporarily unavailable.", &m.MessageID, m.MessageThreadID)
		return
	}

	// Send live scanning indicator
	var scanningMsg string
	switch lang {
	case "fa":
		scanningMsg = "🔎 در حال اسکن عمیق کیف پول، دارایی‌ها، استارز، پرمیوم، تبلیغات و حساب‌های فعال تلگرام..."
	case "ru":
		scanningMsg = "🔎 Выполняю глубокий X-Ray кошелька, активов, Stars, Premium, Ads и аккаунтов Telegram..."
	case "zh":
		scanningMsg = "🔎 正在深度扫描钱包资产、Stars、Premium、广告及活跃 Telegram 账号..."
	default:
		scanningMsg = "🔎 Running deep TON Wallet X-Ray (holdings, Stars, Premium, Ads & registered Telegram accounts)..."
	}
	statusMsg, _ := tg.SendMessageWithMarkup(ctx, m.Chat.ID, scanningMsg, nil, m.MessageThreadID)

	intel, err := h.walletIntelService.GetWalletIntelligence(ctx, target)
	if err != nil {
		errText := fmt.Sprintf("❌ %s", html.EscapeString(err.Error()))
		if statusMsg != nil && statusMsg.MessageID > 0 {
			_ = tg.EditMessageText(ctx, m.Chat.ID, statusMsg.MessageID, errText)
		} else {
			_ = tg.SendMessage(ctx, m.Chat.ID, errText, &m.MessageID, m.MessageThreadID)
		}
		return
	}

	msgText := formatWalletIntelTelegramMessage(intel, lang)
	miniAppBase := strings.TrimRight(os.Getenv("APP_URL"), "/")
	if miniAppBase == "" {
		miniAppBase = "https://ifragment.app"
	}
	walletURL := fmt.Sprintf("%s/wallet?address=%s", miniAppBase, url.QueryEscape(intel.Address))

	var btnOpen, btnTonviewer string
	switch lang {
	case "fa":
		btnOpen = "🔍 مشاهده گزارش کامل کیف پول (Wallet X-Ray)"
		btnTonviewer = "🌐 Tonviewer"
	case "ru":
		btnOpen = "🔍 Открыть полный X-Ray кошелька"
		btnTonviewer = "🌐 Tonviewer"
	case "zh":
		btnOpen = "🔍 打开完整钱包 X-Ray 报告"
		btnTonviewer = "🌐 Tonviewer"
	default:
		btnOpen = "🔍 Open Full Wallet X-Ray"
		btnTonviewer = "🌐 Tonviewer"
	}

	markup := map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": btnOpen, "web_app": map[string]string{"url": walletURL}},
			},
			{
				{"text": btnTonviewer, "url": "https://tonviewer.com/" + intel.Address},
			},
		},
	}

	if statusMsg != nil && statusMsg.MessageID > 0 {
		_ = tg.EditMessageTextWithMarkup(ctx, m.Chat.ID, statusMsg.MessageID, msgText, markup)
	} else {
		_, _ = tg.SendMessageWithMarkup(ctx, m.Chat.ID, msgText, markup, m.MessageThreadID)
	}
}

func formatWalletIntelTelegramMessage(w *wallet.WalletIntelResponse, lang string) string {
	shortAddr := w.Address
	if len(shortAddr) > 14 {
		shortAddr = shortAddr[:6] + "..." + shortAddr[len(shortAddr)-6:]
	}

	identityHeader := fmt.Sprintf("<code>%s</code>", html.EscapeString(shortAddr))
	if w.TelegramIdentity.PrimaryName != "" {
		identityHeader = fmt.Sprintf("<b>%s</b> (<code>%s</code>)", html.EscapeString(w.TelegramIdentity.PrimaryName), html.EscapeString(shortAddr))
	}

	// Build active registered Telegram usernames preview (up to 4)
	var regLines []string
	for i, acc := range w.TelegramIdentity.RegisteredAccounts {
		if i >= 4 {
			break
		}
		tag := "@" + acc.Username
		if acc.DisplayTitle != "" {
			tag += " · " + html.EscapeString(acc.DisplayTitle)
		}
		if acc.MembersCount > 0 {
			tag += fmt.Sprintf(" (%d)", acc.MembersCount)
		}
		regLines = append(regLines, tag)
	}

	secBadge := "🛡️ SAFE"
	if w.Security != nil {
		switch w.Security.SecurityLevel {
		case "critical":
			secBadge = "🚨 CRITICAL"
		case "caution":
			secBadge = "⚠️ CAUTION"
		case "uninit":
			secBadge = "⚪ UNINIT"
		}
	}

	econ := w.TelegramEconomy
	sum := w.Summary

	if lang == "fa" {
		var b strings.Builder
		b.WriteString(fmt.Sprintf("💼 <b>گزارش جامع کیف پول (Wallet X-Ray)</b>\n%s\n", identityHeader))
		b.WriteString(fmt.Sprintf("🏆 رده: <b>%s</b> | امنیت: <b>%s</b> (%s)\n\n", html.EscapeString(w.CollectorTier), secBadge, html.EscapeString(w.WalletVersion)))
		b.WriteString(fmt.Sprintf("💎 <b>ارزش کل تخمینی:</b> <b>%.2f TON</b> (~$%.0f)\n", sum.TotalNetWorthTON, sum.TotalNetWorthUSD))
		b.WriteString(fmt.Sprintf("• نقدی TON: <b>%.2f TON</b>", sum.LiquidTON))
		if sum.StakedTON > 0 {
			b.WriteString(fmt.Sprintf(" | استیک: <b>%.2f TON</b>", sum.StakedTON))
		}
		if sum.JettonsUSD > 0 {
			b.WriteString(fmt.Sprintf(" | توکن‌ها: <b>$%.0f</b>", sum.JettonsUSD))
		}
		b.WriteString("\n\n")
		b.WriteString("📦 <b>دارایی‌های کلکسیونی:</b>\n")
		b.WriteString(fmt.Sprintf("• 🏷️ نام کاربری: <b>%d</b> (~%.0f TON)\n", sum.UsernamesCount, sum.UsernamesTON))
		b.WriteString(fmt.Sprintf("• 📱 شماره +888: <b>%d</b> (~%.0f TON)\n", sum.NumbersCount, sum.NumbersTON))
		b.WriteString(fmt.Sprintf("• 🎁 گیفت آن‌چین: <b>%d</b> (~%.0f TON)\n", sum.GiftsCount, sum.GiftsTON))
		if sum.TonDomainsCount > 0 {
			b.WriteString(fmt.Sprintf("• 🌐 دامنه .ton: <b>%d</b>\n", sum.TonDomainsCount))
		}

		b.WriteString("\n⚡ <b>اقتصاد تلگرام و فرگمنت (آن‌چین):</b>\n")
		b.WriteString(fmt.Sprintf("• ⭐ استارز خریداری‌شده: <b>%d Stars</b> (%d خرید · %.2f TON)\n", econ.Stars.TotalStars, econ.Stars.PurchaseCount, econ.Stars.TotalTON))
		b.WriteString(fmt.Sprintf("• 👑 پرمیوم خریداری‌شده: <b>%d بار</b> (%d ماه · %.2f TON)\n", econ.Premium.PurchaseCount, econ.Premium.TotalMonths, econ.Premium.TotalTON))
		b.WriteString(fmt.Sprintf("• 📣 شارژ تبلیغات تلگرام: <b>%d بار</b> (%.2f TON)\n", econ.Ads.TopupCount, econ.Ads.TotalTON))
		if econ.CreatorRevenue.TotalCount > 0 {
			b.WriteString(fmt.Sprintf("• 💰 درآمد کانال/ربات تلگرام: <b>%.2f TON</b> (%d واریز)\n", econ.CreatorRevenue.TotalTON, econ.CreatorRevenue.TotalCount))
		}
		if econ.FragmentTrading.AuctionSalesCount > 0 {
			b.WriteString(fmt.Sprintf("• 🔨 فروش در مزایده فرگمنت: <b>%d مورد</b> (%.2f TON)\n", econ.FragmentTrading.AuctionSalesCount, econ.FragmentTrading.AuctionSalesTON))
		}

		if len(regLines) > 0 {
			b.WriteString(fmt.Sprintf("\n✅ <b>اکانت‌ها و کانال‌های ثبت‌شده در تلگرام (%d فعال):</b>\n", w.TelegramIdentity.RegisteredCount))
			for _, rl := range regLines {
				b.WriteString("• " + rl + "\n")
			}
		}
		b.WriteString("\n<i>برای مشاهده لیست کامل دارایی‌ها، فیلترها و تاریخچه تراکنش‌ها دکمه زیر را بزنید 👇</i>")
		return b.String()
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("💼 <b>TON Wallet X-Ray Report</b>\n%s\n", identityHeader))
	b.WriteString(fmt.Sprintf("🏆 Tier: <b>%s</b> | Security: <b>%s</b> (%s)\n\n", html.EscapeString(w.CollectorTier), secBadge, html.EscapeString(w.WalletVersion)))
	b.WriteString(fmt.Sprintf("💎 <b>Est. Net Worth:</b> <b>%.2f TON</b> (~$%.0f)\n", sum.TotalNetWorthTON, sum.TotalNetWorthUSD))
	b.WriteString(fmt.Sprintf("• Liquid: <b>%.2f TON</b>", sum.LiquidTON))
	if sum.StakedTON > 0 {
		b.WriteString(fmt.Sprintf(" | Staked: <b>%.2f TON</b>", sum.StakedTON))
	}
	if sum.JettonsUSD > 0 {
		b.WriteString(fmt.Sprintf(" | Jettons: <b>$%.0f</b>", sum.JettonsUSD))
	}
	b.WriteString("\n\n")
	b.WriteString("📦 <b>Collectible Holdings:</b>\n")
	b.WriteString(fmt.Sprintf("• 🏷️ Usernames: <b>%d</b> (~%.0f TON)\n", sum.UsernamesCount, sum.UsernamesTON))
	b.WriteString(fmt.Sprintf("• 📱 +888 Numbers: <b>%d</b> (~%.0f TON)\n", sum.NumbersCount, sum.NumbersTON))
	b.WriteString(fmt.Sprintf("• 🎁 On-Chain Gifts: <b>%d</b> (~%.0f TON)\n", sum.GiftsCount, sum.GiftsTON))
	if sum.TonDomainsCount > 0 {
		b.WriteString(fmt.Sprintf("• 🌐 .ton Domains: <b>%d</b>\n", sum.TonDomainsCount))
	}

	b.WriteString("\n⚡ <b>Telegram & Fragment Economy (On-Chain):</b>\n")
	b.WriteString(fmt.Sprintf("• ⭐ Telegram Stars: <b>%d Stars</b> (%d buys · %.2f TON)\n", econ.Stars.TotalStars, econ.Stars.PurchaseCount, econ.Stars.TotalTON))
	b.WriteString(fmt.Sprintf("• 👑 Telegram Premium: <b>%d buys</b> (%d mo · %.2f TON)\n", econ.Premium.PurchaseCount, econ.Premium.TotalMonths, econ.Premium.TotalTON))
	b.WriteString(fmt.Sprintf("• 📣 Telegram Ads: <b>%d top-ups</b> (%.2f TON)\n", econ.Ads.TopupCount, econ.Ads.TotalTON))
	if econ.CreatorRevenue.TotalCount > 0 {
		b.WriteString(fmt.Sprintf("• 💰 Creator Revenue: <b>%.2f TON</b> (%d payouts)\n", econ.CreatorRevenue.TotalTON, econ.CreatorRevenue.TotalCount))
	}
	if econ.FragmentTrading.AuctionSalesCount > 0 {
		b.WriteString(fmt.Sprintf("• 🔨 Fragment Sales: <b>%d sold</b> (%.2f TON)\n", econ.FragmentTrading.AuctionSalesCount, econ.FragmentTrading.AuctionSalesTON))
	}

	if len(regLines) > 0 {
		b.WriteString(fmt.Sprintf("\n✅ <b>Active on Telegram (%d registered):</b>\n", w.TelegramIdentity.RegisteredCount))
		for _, rl := range regLines {
			b.WriteString("• " + rl + "\n")
		}
	}
	b.WriteString("\n<i>Open Full Wallet X-Ray below for full searchable lists & decoded history 👇</i>")
	return b.String()
}
