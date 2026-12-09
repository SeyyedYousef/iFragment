package intelcredit

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/i18n"
	"ifragment-backend/internal/repository"
)

// CreditExpiryWorker periodically expires overdue Intel Credit batches and dispatches
// localized multi-stage warning alerts (72h, 24h, 6h) plus post-expiry summaries.
type CreditExpiryWorker struct {
	creditSvc *IntelCreditService
	notifRepo *repository.NotificationRepo
	cache     *repository.Cache
	tgClient  *telegram.BotAPIClient
	interval  time.Duration
}

func NewCreditExpiryWorker(
	creditSvc *IntelCreditService,
	notifRepo *repository.NotificationRepo,
	cache *repository.Cache,
	tgClient *telegram.BotAPIClient,
) *CreditExpiryWorker {
	return &CreditExpiryWorker{
		creditSvc: creditSvc,
		notifRepo: notifRepo,
		cache:     cache,
		tgClient:  tgClient,
		interval:  15 * time.Minute,
	}
}

// Start runs the background expiry sweeper loop until ctx is canceled.
func (w *CreditExpiryWorker) Start(ctx context.Context) {
	if w == nil || w.creditSvc == nil {
		return
	}
	slog.Info("Starting Intel Credit Expiry Sweeper & Alert Worker", "interval", w.interval.String())

	// Initial warm delay so startup completes before scanning
	select {
	case <-time.After(45 * time.Second):
		w.RunOnce(ctx)
	case <-ctx.Done():
		return
	}

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			w.RunOnce(ctx)
		case <-ctx.Done():
			slog.Info("Stopping Intel Credit Expiry Sweeper")
			return
		}
	}
}

// RunOnce executes one full sweep pass: expire overdue batches, then alert 6h -> 24h -> 72h buckets.
func (w *CreditExpiryWorker) RunOnce(ctx context.Context) {
	if w == nil || w.creditSvc == nil {
		return
	}

	// 1. Expire overdue batches atomically
	expiredUsers, err := w.creditSvc.SweepExpiredBatches(ctx)
	if err != nil {
		slog.Error("CreditExpiryWorker: failed to sweep expired batches", "error", err)
	} else if len(expiredUsers) > 0 {
		slog.Info("CreditExpiryWorker: expired overdue credit batches", "affected_users", len(expiredUsers))
		for _, u := range expiredUsers {
			w.invalidateUserCache(ctx, u.UserID)
			w.notifyExpired(ctx, u)
			time.Sleep(45 * time.Millisecond)
		}
	}

	// 2. Dispatch upcoming expiry warnings in priority order (6h first so urgent batches skip 72h/24h noise)
	for _, stage := range []string{"6h", "24h", "72h"} {
		warnings, err := w.creditSvc.FindAndMarkExpiringBatches(ctx, stage)
		if err != nil {
			slog.Error("CreditExpiryWorker: failed querying expiring batches", "stage", stage, "error", err)
			continue
		}
		if len(warnings) > 0 {
			slog.Info("CreditExpiryWorker: dispatching pre-expiry warnings", "stage", stage, "users", len(warnings))
		}
		for _, warn := range warnings {
			w.notifyExpiringSoon(ctx, warn)
			time.Sleep(45 * time.Millisecond)
		}
	}
}

func (w *CreditExpiryWorker) invalidateUserCache(ctx context.Context, userID int64) {
	if w.cache != nil && w.cache.Client != nil && !w.cache.IsQuotaExceeded() {
		_ = w.cache.Client.Del(ctx,
			fmt.Sprintf("profile:stats:%d", userID),
			fmt.Sprintf("intel:credits:bal:%d", userID),
		).Err()
	}
}

func (w *CreditExpiryWorker) resolveUserLang(ctx context.Context, userID int64) string {
	if w.creditSvc != nil && w.creditSvc.DB() != nil {
		if raw, err := w.creditSvc.DB().GetUserLanguage(ctx, userID); err == nil && raw != "" {
			return i18n.DetectLanguage(raw)
		}
	}
	return "en"
}

func (w *CreditExpiryWorker) resolveClient() *telegram.BotAPIClient {
	if w.tgClient != nil {
		return w.tgClient
	}
	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	if token == "" {
		token = os.Getenv("BOT_TOKEN")
	}
	if token == "" {
		return nil
	}
	return telegram.NewBotAPIClient(token)
}

func miniAppBaseURL() string {
	u := os.Getenv("MINI_APP_URL")
	if u == "" {
		u = "https://t.me/iFragmentBot/iFragment"
	}
	return u
}

func (w *CreditExpiryWorker) notifyExpiringSoon(ctx context.Context, warn repository.ExpiringCreditWarning) {
	if warn.UserID <= 0 || warn.ExpiringAmount <= 0 {
		return
	}
	lang := w.resolveUserLang(ctx, warn.UserID)

	daysLeft := (warn.HoursLeft + 23) / 24
	if daysLeft < 1 {
		daysLeft = 1
	}

	var key string
	switch warn.Stage {
	case "6h":
		key = "credit_expiry.warn_6h"
	case "24h":
		key = "credit_expiry.warn_24h"
	default:
		key = "credit_expiry.warn_72h"
	}

	expiryDateStr := warn.EarliestExpiry.UTC().Format("2006-01-02 15:04 UTC")
	text := i18n.T(lang, key, map[string]interface{}{
		"amount":  warn.ExpiringAmount,
		"balance": warn.TotalBalance,
		"hours":   warn.HoursLeft,
		"days":    daysLeft,
		"date":    expiryDateStr,
	})
	title := i18n.T(lang, "credit_expiry.inapp_warn_title", map[string]interface{}{
		"amount": warn.ExpiringAmount,
	})
	body := i18n.T(lang, "credit_expiry.inapp_warn_body", map[string]interface{}{
		"amount": warn.ExpiringAmount,
		"hours":  warn.HoursLeft,
		"days":   daysLeft,
	})

	shouldDM := w.notifRepo == nil || w.notifRepo.ShouldSendDM(ctx, warn.UserID, "credit_expiring")
	dmSent := false

	if shouldDM {
		if client := w.resolveClient(); client != nil {
			markup := map[string]interface{}{
				"inline_keyboard": [][]map[string]interface{}{
					{
						{"text": i18n.T(lang, "credit_expiry.btn_spend_now"), "url": miniAppBaseURL()},
					},
					{
						{"text": i18n.T(lang, "credit_expiry.btn_view_credits"), "callback_data": "nav:credits"},
						{"text": i18n.T(lang, "credit_expiry.btn_mute_expiry"), "callback_data": "notif:toggle:mute_expiry"},
					},
				},
			}
			sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			if _, err := client.SendMessageWithMarkup(sendCtx, warn.UserID, text, markup, nil); err == nil {
				dmSent = true
			}
			cancel()
		}
	}

	if w.notifRepo != nil {
		dedup := fmt.Sprintf("credit_expiring:%s:%d:%s", warn.Stage, warn.UserID, warn.EarliestExpiry.UTC().Format("2006-01-02-15"))
		_, _ = w.notifRepo.RecordNotification(ctx, warn.UserID, "credit_expiring", title, body, "/", dedup, dmSent)
	}
}

func (w *CreditExpiryWorker) notifyExpired(ctx context.Context, summary repository.ExpiredCreditUserSummary) {
	if summary.UserID <= 0 || summary.ExpiredTotal <= 0 {
		return
	}
	lang := w.resolveUserLang(ctx, summary.UserID)

	text := i18n.T(lang, "credit_expiry.expired_notice", map[string]interface{}{
		"expired": summary.ExpiredTotal,
		"balance": summary.RemainingBalance,
	})
	title := i18n.T(lang, "credit_expiry.inapp_expired_title", map[string]interface{}{
		"expired": summary.ExpiredTotal,
	})
	body := i18n.T(lang, "credit_expiry.inapp_expired_body", map[string]interface{}{
		"expired": summary.ExpiredTotal,
		"balance": summary.RemainingBalance,
	})

	shouldDM := w.notifRepo == nil || w.notifRepo.ShouldSendDM(ctx, summary.UserID, "credit_expired")
	dmSent := false

	if shouldDM {
		if client := w.resolveClient(); client != nil {
			markup := map[string]interface{}{
				"inline_keyboard": [][]map[string]interface{}{
					{
						{"text": i18n.T(lang, "credit_expiry.btn_earn_free"), "url": "https://t.me/FragmentInvestors"},
					},
					{
						{"text": i18n.T(lang, "credit_expiry.btn_spend_now"), "url": miniAppBaseURL()},
						{"text": i18n.T(lang, "credit_expiry.btn_mute_expiry"), "callback_data": "notif:toggle:mute_expiry"},
					},
				},
			}
			sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			if _, err := client.SendMessageWithMarkup(sendCtx, summary.UserID, text, markup, nil); err == nil {
				dmSent = true
			}
			cancel()
		}
	}

	if w.notifRepo != nil {
		dedup := fmt.Sprintf("credit_expired:%d:%s", summary.UserID, time.Now().UTC().Format("2006-01-02-15"))
		_, _ = w.notifRepo.RecordNotification(ctx, summary.UserID, "credit_expired", title, body, "/profile", dedup, dmSent)
	}
}
