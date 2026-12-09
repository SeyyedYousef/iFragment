package router

import (
	"encoding/json"
	"net/http"
	"time"

	"ifragment-backend/internal/handler"
	"ifragment-backend/internal/middleware"
	"ifragment-backend/internal/repository"

	"github.com/go-chi/chi/v5"
)

type Config struct {
	DB                      *repository.Database
	Cache                   *repository.Cache
	OwnerRepo               *repository.OwnerRepo
	SettingsRepo            *repository.SettingsRepo
	AuthHandler             *handler.AuthHandler
	UsernameHandler         *handler.UsernameHandler
	CollectionHandler       *handler.CollectionHandler
	ProfileHandler          *handler.ProfileHandler
	WebhookHandler          *handler.WebhookHandler
	OwnerHandler            *handler.OwnerHandler
	NumbersHandler          *handler.NumbersHandler
	GiftsHandler            *handler.GiftsHandler
	IntelCreditHandler      *handler.IntelCreditHandler
	InvestorsHandler        *handler.InvestorsPublicHandler
	GroupLeaderboardHandler *handler.GroupLeaderboardHandler
	WalletHandler           *handler.WalletHandler
	NotificationHandler     *handler.NotificationHandler
}

// RegisterAPIRoutes mounts API v1 sub-routes onto the router
func RegisterAPIRoutes(r chi.Router, cfg Config) {
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(middleware.MaintenanceMiddleware(cfg.SettingsRepo))

		// Health & Readiness Endpoints
		r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
		r.Get("/healthz/ready", func(w http.ResponseWriter, r *http.Request) {
			dbHealthy := false
			if cfg.DB != nil && cfg.DB.Pool != nil {
				if err := cfg.DB.Pool.Ping(r.Context()); err == nil {
					dbHealthy = true
				}
			}

			cacheHealthy := false
			if cfg.Cache != nil && cfg.Cache.Client != nil {
				if err := cfg.Cache.Client.Ping(r.Context()).Err(); err == nil {
					cacheHealthy = true
				}
			}

			status := http.StatusOK
			if !dbHealthy {
				status = http.StatusServiceUnavailable
			}

			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":    map[bool]string{true: "ready", false: "degraded"}[dbHealthy],
				"database":  dbHealthy,
				"cache":     cacheHealthy,
				"timestamp": time.Now().UTC().Format(time.RFC3339),
			})
		})

		r.Get("/config", cfg.ProfileHandler.GetPublicConfig)
		r.Get("/economy/config", cfg.ProfileHandler.GetEconomyConfig)

		r.Post("/webhook/telegram/{botID}", cfg.WebhookHandler.HandleTelegramWebhook)
		r.With(middleware.ValidateTelegramInitData(cfg.DB, cfg.Cache), middleware.UserBanCheckMiddleware(cfg.OwnerRepo)).Post("/auth/token", cfg.AuthHandler.IssueToken)
		r.Post("/auth/refresh", cfg.AuthHandler.RefreshToken)

		r.Route("/usernames", func(r chi.Router) {
			r.Get("/check", cfg.UsernameHandler.CheckAvailability)
			r.Get("/verify", cfg.UsernameHandler.Verify)
			r.With(middleware.OptionalAuthMiddleware).Get("/quick", cfg.UsernameHandler.QuickAnalysis)
			r.With(middleware.OptionalAuthMiddleware).Get("/quick/stream", cfg.UsernameHandler.StreamQuickAnalysis)
			r.Get("/rates", cfg.UsernameHandler.GetRates)
			r.Get("/similar", cfg.UsernameHandler.GetSimilar)
			r.Get("/history", cfg.UsernameHandler.GetHistory)
			r.Get("/contact", cfg.UsernameHandler.GetContact)
			r.With(middleware.NewStrictRateLimiter(cfg.Cache, 15, time.Minute)).Get("/portfolio", cfg.UsernameHandler.GetPortfolio)
			r.With(middleware.NewStrictRateLimiter(cfg.Cache, 20, time.Minute)).Get("/wallet-security", cfg.UsernameHandler.GetWalletSecurity)
			r.Get("/calibration", cfg.UsernameHandler.GetAVMCalibration)
			r.With(middleware.AuthMiddleware).Get("/valuate", cfg.UsernameHandler.Valuate)
			r.Get("/collection/stats", cfg.CollectionHandler.GetStats)
			r.Get("/collection/history", cfg.CollectionHandler.GetHistory)
			r.Post("/share", cfg.UsernameHandler.Share)
			r.With(middleware.AuthMiddleware).Post("/send-to-chat", cfg.UsernameHandler.SendToChat)

			r.With(middleware.AuthMiddleware).Get("/valuation-access", cfg.UsernameHandler.ValuationAccess)
			r.With(middleware.AuthMiddleware).Get("/valuation-order-status", cfg.UsernameHandler.ValuationOrderStatus)
			r.With(middleware.AuthMiddleware).Post("/valuation-pay-airdrop", cfg.UsernameHandler.ValuationPayAirdrop)
			r.With(middleware.AuthMiddleware).Post("/valuation-pay-stars", cfg.UsernameHandler.ValuationPayStars)
			r.With(middleware.AuthMiddleware).Post("/valuation-verify-free", cfg.UsernameHandler.ValuationVerifyFree)
			r.With(middleware.AuthMiddleware).Post("/valuation-monitor", cfg.UsernameHandler.ValuationMonitor)
		})

		r.Route("/orders", func(r chi.Router) {
			r.Use(middleware.OptionalAuthMiddleware)
			r.Get("/{id}/status", cfg.UsernameHandler.GetOrderStatus)
			r.Get("/by-payload/{payload}/status", cfg.UsernameHandler.GetOrderStatusByPayload)
		})

		r.Route("/numbers", func(r chi.Router) {
			r.Get("/list", cfg.NumbersHandler.GetNumbersList)
			r.Get("/verify", cfg.NumbersHandler.Verify)
			r.Get("/intel", cfg.NumbersHandler.GetIntel)
			r.Get("/collection-overview", cfg.NumbersHandler.GetCollectionOverview)
			r.Get("/collection-history", cfg.NumbersHandler.GetCollectionHistory)
			r.Get("/collection-listings", cfg.NumbersHandler.GetCollectionListings)
			r.Get("/patterns", cfg.NumbersHandler.GetPatternAnalytics)
			r.Get("/colors", cfg.NumbersHandler.GetColors)
			r.Get("/export", cfg.NumbersHandler.ExportCollectionSnapshot)
			r.Get("/chart-data", cfg.NumbersHandler.GetChartData)
			r.Get("/gate", cfg.NumbersHandler.GetCuriosityGate)
			r.Get("/mask", cfg.NumbersHandler.SearchMask)
			r.Get("/deals", cfg.NumbersHandler.GetDeals)
			r.Get("/clubs", cfg.NumbersHandler.GetClubs)
			r.With(middleware.NewStrictRateLimiter(cfg.Cache, 15, time.Minute)).Get("/portfolio", cfg.NumbersHandler.ScanPortfolio)
			r.Get("/activity", cfg.NumbersHandler.GetLiveActivity)
			r.With(middleware.OptionalAuthMiddleware).Get("/valuate", cfg.NumbersHandler.Valuate)
			r.With(middleware.AuthMiddleware).Post("/unlock-coins", cfg.NumbersHandler.UnlockWithCoins)
			r.With(middleware.AuthMiddleware).Post("/unlock-credit", cfg.NumbersHandler.UnlockWithCredit)
			r.With(middleware.AuthMiddleware).Post("/watchlist", cfg.NumbersHandler.ToggleWatchlist)
			r.With(middleware.AuthMiddleware).Get("/watchlist", cfg.NumbersHandler.GetWatchlist)
			r.With(middleware.AuthMiddleware).Get("/alerts/preferences", cfg.NumbersHandler.GetAlertPreferences)
			r.With(middleware.AuthMiddleware).Post("/alerts/preferences", cfg.NumbersHandler.SaveAlertPreferences)
		})

		r.Route("/gifts", func(r chi.Router) {
			r.Get("/intel", cfg.GiftsHandler.GetIntel)
			r.Get("/collections", cfg.GiftsHandler.ListCollections)
			r.Get("/collection-intel", cfg.GiftsHandler.GetCollectionIntel)
			r.Get("/gate", cfg.GiftsHandler.GetCuriosityGate)
			r.Get("/upgrade-advice", cfg.GiftsHandler.GetUpgradeAdvice)
			r.With(middleware.NewStrictRateLimiter(cfg.Cache, 15, time.Minute)).Get("/portfolio", cfg.GiftsHandler.ScanPortfolio)
			r.Post("/crafting-ev", cfg.GiftsHandler.CalculateCraftingEV)
			r.Get("/image/{slug}", cfg.GiftsHandler.GetGiftImage)
			r.With(middleware.OptionalAuthMiddleware).Get("/valuate", cfg.GiftsHandler.Valuate)
			r.With(middleware.OptionalAuthMiddleware).Get("/enriched-report", cfg.GiftsHandler.GetEnrichedReport)
			r.With(middleware.OptionalAuthMiddleware).Post("/enriched-report", cfg.GiftsHandler.GetEnrichedReport)
			r.With(middleware.AuthMiddleware).Post("/unlock-coins", cfg.GiftsHandler.UnlockWithCoins)
			r.With(middleware.AuthMiddleware).Post("/unlock-credit", cfg.GiftsHandler.UnlockWithCredit)
			r.Get("/arbitrage", cfg.GiftsHandler.GetArbitrageRadar)
			r.Get("/whales", cfg.GiftsHandler.GetWhales)
			r.Get("/serials/classify", cfg.GiftsHandler.ClassifySerial)
			r.With(middleware.AuthMiddleware).Post("/sync", cfg.GiftsHandler.TriggerSync)
			r.With(middleware.AuthMiddleware).Post("/watchlist", cfg.GiftsHandler.ToggleWatchlist)
			r.With(middleware.AuthMiddleware).Get("/watchlist", cfg.GiftsHandler.GetWatchlist)
		})

		// Deep TON Wallet X-Ray Intelligence
		if cfg.WalletHandler != nil {
			r.Route("/wallet", func(r chi.Router) {
				r.With(middleware.NewStrictRateLimiter(cfg.Cache, 15, time.Minute)).Get("/intel", cfg.WalletHandler.GetWalletIntel)
			})
		}

		r.Route("/collection", func(r chi.Router) {
			r.Get("/stats", cfg.CollectionHandler.GetStats)
		})

		r.Route("/profile", func(r chi.Router) {
			r.Get("/avatar/{userID}", cfg.ProfileHandler.GetAvatar)
			r.Head("/avatar/{userID}", cfg.ProfileHandler.GetAvatar)
			r.Get("/public-config", cfg.ProfileHandler.GetPublicConfig)

			r.Group(func(r chi.Router) {
				r.Use(middleware.AuthMiddleware)

				r.Post("/language", cfg.ProfileHandler.SetLanguage)
				r.Delete("/gdpr", cfg.ProfileHandler.DeleteUserDataGDPR)
				r.Get("/stats", cfg.ProfileHandler.GetStats)
				r.Get("/achievements", cfg.ProfileHandler.GetAchievements)
				r.Get("/achievements/defs", cfg.ProfileHandler.GetAchievementDefs)
				r.Get("/referral", cfg.ProfileHandler.GetReferralData)
				r.Post("/referral", cfg.ProfileHandler.SetReferrerCode)
				r.Get("/wallet-expiry", cfg.ProfileHandler.GetWalletExpirySummary)
				r.Get("/ledger", cfg.ProfileHandler.GetLedger)
				r.Get("/assets", cfg.ProfileHandler.GetMyAssets)
				r.Get("/sessions", cfg.AuthHandler.GetSessions)
				r.Post("/sessions/revoke-all", cfg.AuthHandler.RevokeAllSessions)

				r.Get("/cosmetics", cfg.ProfileHandler.GetCosmetics)
				r.Post("/cosmetics/purchase", cfg.ProfileHandler.PurchaseCosmetic)
				r.Post("/cosmetics/equip", cfg.ProfileHandler.EquipCosmetic)
				r.Post("/emoji-status", cfg.ProfileHandler.SetEmojiStatus)
				r.Post("/emoji-status/claim-reward", cfg.ProfileHandler.ClaimEmojiStatusReward)
				r.Post("/premium/checkout", cfg.ProfileHandler.CreatePremiumCheckout)

				r.Post("/promo/redeem", cfg.OwnerHandler.RedeemPromo)

				if cfg.NotificationHandler != nil {
					r.Get("/notifications", cfg.NotificationHandler.GetNotifications)
					r.Post("/notifications/read", cfg.NotificationHandler.MarkNotificationsRead)
					r.Get("/notifications/prefs", cfg.NotificationHandler.GetNotificationPrefs)
					r.Put("/notifications/prefs", cfg.NotificationHandler.UpdateNotificationPrefs)
				}
			})

			r.With(middleware.OptionalAuthMiddleware).Get("/leaderboard", cfg.GroupLeaderboardHandler.GetLeaderboard)
		})

		// Standalone Leaderboard endpoint (monthly seasons + historical archive)
		r.Route("/leaderboard", func(r chi.Router) {
			r.With(middleware.OptionalAuthMiddleware).Get("/group", cfg.GroupLeaderboardHandler.GetLeaderboard)
			r.Get("/seasons", cfg.GroupLeaderboardHandler.GetSeasons)
		})

		// Intel Credits System
		r.Route("/intel", func(r chi.Router) {
			r.Get("/credits/config", cfg.IntelCreditHandler.GetStoreConfig)
			r.Group(func(r chi.Router) {
				r.Use(middleware.AuthMiddleware)
				r.Get("/credits", cfg.IntelCreditHandler.GetBalance)
				r.Get("/credits/history", cfg.IntelCreditHandler.GetHistory)
				r.Post("/credits/consume", cfg.IntelCreditHandler.Consume)
				r.Post("/credits/purchase", cfg.IntelCreditHandler.Purchase)
			})
		})

		// Public Ads Endpoints
		r.Get("/ads/active", cfg.OwnerHandler.GetActiveAds)
		r.Post("/ads/{id}/impression", cfg.OwnerHandler.TrackAdImpression)
		r.Post("/ads/{id}/click", cfg.OwnerHandler.TrackAdClick)

		// Public Investors Page Endpoint
		if cfg.InvestorsHandler != nil {
			r.Get("/public/investors-page", cfg.InvestorsHandler.GetInvestorsPage)
		} else {
			investorsH := handler.NewInvestorsPublicHandler(cfg.SettingsRepo)
			r.Get("/public/investors-page", investorsH.GetInvestorsPage)
		}

		// Public uploads media serving fallback
		r.Handle("/uploads/*", http.StripPrefix("/api/v1/uploads/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.FileServer(http.Dir("./uploads")).ServeHTTP(w, r)
		})))

		// Owner Panel Routes
		r.Route("/owner", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(middleware.NewStrictRateLimiter(cfg.Cache, 5, time.Minute))
				r.Post("/auth/login", cfg.OwnerHandler.Login)
				r.Post("/auth/totp/verify", cfg.OwnerHandler.VerifyTOTP)
			})

			r.Group(func(r chi.Router) {
				r.Use(middleware.AuthMiddleware)
				r.Use(middleware.ValidateOwnerAdmin)

				// TOTP Management
				r.Post("/auth/totp/setup", cfg.OwnerHandler.SetupTOTP)
				r.Post("/auth/totp/verify-setup", cfg.OwnerHandler.VerifyTOTPSetup)
				r.Post("/auth/totp/disable", cfg.OwnerHandler.DisableTOTP)

				// Dashboard & Settings
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/dashboard/stats", cfg.OwnerHandler.GetDashboardStats)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/settings", cfg.OwnerHandler.GetSettings)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Put("/settings", cfg.OwnerHandler.UpdateSettings)

				// Users
				r.With(middleware.RequirePermission(middleware.PermSearchUsers)).Get("/users/search", cfg.OwnerHandler.SearchUsers)
				r.With(middleware.RequirePermission(middleware.PermImpersonate)).Post("/users/impersonate", cfg.OwnerHandler.Impersonate)
				r.With(middleware.RequirePermission(middleware.PermImpersonate)).Post("/users/impersonate/end", cfg.OwnerHandler.EndImpersonation)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/ban", cfg.OwnerHandler.BanUser)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/unban", cfg.OwnerHandler.UnbanUser)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/flag", cfg.OwnerHandler.FlagUser)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/toggle-vip", cfg.OwnerHandler.ToggleUserVIP)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/adjust-balance", cfg.OwnerHandler.AdjustBalance)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/adjust-frg", cfg.OwnerHandler.AdjustBalance)
				r.With(middleware.RequirePermission(middleware.PermBanUser)).Post("/users/adjust-credits", cfg.OwnerHandler.AdjustIntelCredits)
				r.With(middleware.RequirePermission(middleware.PermAuditView)).Get("/audit-logs", cfg.OwnerHandler.GetAuditLogs)

				// Promos
				r.With(middleware.RequirePermission(middleware.PermPromoManage)).Post("/promos", cfg.OwnerHandler.CreatePromo)
				r.With(middleware.RequirePermission(middleware.PermPromoManage)).Delete("/promos/{code}", cfg.OwnerHandler.DeletePromo)
				r.With(middleware.RequirePermission(middleware.PermPromoView)).Get("/promos", cfg.OwnerHandler.ListPromos)

				// Broadcasts
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/broadcasts", cfg.OwnerHandler.CreateBroadcast)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/broadcasts", cfg.OwnerHandler.ListBroadcasts)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/broadcasts/audience-count", cfg.OwnerHandler.GetAudienceCount)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/broadcasts/{id}/pause", cfg.OwnerHandler.PauseBroadcast)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/broadcasts/{id}/resume", cfg.OwnerHandler.ResumeBroadcast)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/broadcasts/{id}/cancel", cfg.OwnerHandler.CancelBroadcast)

				// Quests
				r.With(middleware.RequirePermission(middleware.PermQuestManage)).Get("/quests", cfg.OwnerHandler.ListQuests)
				r.With(middleware.RequirePermission(middleware.PermQuestManage)).Post("/quests", cfg.OwnerHandler.CreateQuest)
				r.With(middleware.RequirePermission(middleware.PermQuestManage)).Put("/quests/{key}", cfg.OwnerHandler.UpdateQuest)
				r.With(middleware.RequirePermission(middleware.PermQuestManage)).Delete("/quests/{key}", cfg.OwnerHandler.DeleteQuest)

				// Daily Combos
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/combos", cfg.OwnerHandler.ListCombos)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/combos", cfg.OwnerHandler.UpsertCombo)

				// Ads Management & Media Pipeline
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/ads/upload", cfg.OwnerHandler.UploadAdImage)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/ads", cfg.OwnerHandler.ListAdCampaigns)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/ads", cfg.OwnerHandler.CreateAdCampaign)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Put("/ads/{id}", cfg.OwnerHandler.UpdateAdCampaign)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Delete("/ads/{id}", cfg.OwnerHandler.DeleteAdCampaign)

				// Userbots
				r.With(middleware.RequirePermission(middleware.PermUserbotManage)).Get("/userbots", cfg.OwnerHandler.ListUserbots)
				r.With(middleware.RequirePermission(middleware.PermUserbotManage)).Post("/userbots/{id}/ping", cfg.OwnerHandler.PingUserbot)
				r.With(middleware.RequirePermission(middleware.PermUserbotManage)).Delete("/userbots/{id}", cfg.OwnerHandler.DeleteUserbot)
				r.With(middleware.RequirePermission(middleware.PermUserbotManage)).Post("/userbot/send-code", cfg.OwnerHandler.UserbotSendCode)
				r.With(middleware.RequirePermission(middleware.PermUserbotManage)).Post("/userbot/verify-code", cfg.OwnerHandler.UserbotVerifyCode)

				// Finance
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/finance/summary", cfg.OwnerHandler.GetFinanceSummary)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/finance/orders", cfg.OwnerHandler.GetOrdersList)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/finance/subscriptions", cfg.OwnerHandler.GetPremiumEntities)

				// Health & Cache Control
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/health/errors", cfg.OwnerHandler.GetSystemErrors)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/health/metrics", cfg.OwnerHandler.GetHealth)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Get("/health/external", cfg.OwnerHandler.GetExternalAPIHealth)
				r.With(middleware.RequirePermission(middleware.PermViewDashboard)).Post("/cache/clear", cfg.OwnerHandler.ClearCache)
			})
		})
	})
}
