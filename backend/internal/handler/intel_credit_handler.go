package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/middleware"
	"ifragment-backend/internal/repository"
	"ifragment-backend/internal/service/cardgen"
	"ifragment-backend/internal/service/cryptoprice"
	"ifragment-backend/internal/service/intelcredit"
	"ifragment-backend/internal/service/username/avm"
)

type IntelCreditHandler struct {
	service     *intelcredit.IntelCreditService
	cache       *repository.Cache
	cardGen     *cardgen.CardGenerator
	tgClient    *telegram.BotAPIClient
	avmService  *avm.ValuationService
	cryptoPrice *cryptoprice.CryptoPriceService
}

func NewIntelCreditHandler(service *intelcredit.IntelCreditService, cache *repository.Cache) *IntelCreditHandler {
	return &IntelCreditHandler{service: service, cache: cache}
}

func (h *IntelCreditHandler) SetCardGenerator(cg *cardgen.CardGenerator) {
	h.cardGen = cg
}

func (h *IntelCreditHandler) SetTelegramClient(tg *telegram.BotAPIClient) {
	h.tgClient = tg
}

func (h *IntelCreditHandler) SetAVMService(avm *avm.ValuationService) {
	h.avmService = avm
}

func (h *IntelCreditHandler) SetCryptoPriceService(cps *cryptoprice.CryptoPriceService) {
	h.cryptoPrice = cps
}

type ConsumeCreditRequest struct {
	Reason  string `json:"reason"`   // e.g. "report:number", "report:gift", "report:username"
	Entity  string `json:"entity"`   // e.g. "+88888888888", "plush_pepe-42", "@durov"
	IdemKey string `json:"idem_key"` // Client-generated UUID for idempotency
}

// GetBalance returns user's active Intel Credit balance and nearest expiry
func (h *IntelCreditHandler) GetBalance(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, err := middleware.GetUserID(ctx)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}

	bal, err := h.service.GetBalance(ctx, userID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to get intel credits balance", err)
		return
	}

	w.Header().Set("Cache-Control", "private, no-cache, no-store, must-revalidate")
	RespondJSON(w, http.StatusOK, bal)
}

// Consume processes an atomic credit deduction or returns HTTP 402 if balance is insufficient
func (h *IntelCreditHandler) Consume(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, err := middleware.GetUserID(ctx)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}

	var req ConsumeCreditRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	if req.IdemKey == "" {
		req.IdemKey = r.Header.Get("Idempotency-Key")
		if req.IdemKey == "" {
			req.IdemKey = r.Header.Get("X-Idempotency-Key")
		}
	}

	if req.Reason == "" {
		req.Reason = "report:intel"
	}

	remaining, _, err := h.service.ConsumeCredit(ctx, userID, req.Reason, req.Entity, req.IdemKey)
	if err != nil {
		if errors.Is(err, repository.ErrInsufficientIntelCredits) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired) // HTTP 402
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":   "insufficient_credits",
				"message": "no intel credits remaining",
				"balance": 0,
			})
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "failed to consume credit", err)
		return
	}

	// Persist durable entitlement in PostgreSQL + Redis when credit is consumed for a username report
	if req.Entity != "" {
		cleanEntity := strings.ToLower(strings.TrimPrefix(req.Entity, "@"))
		if req.Reason == "username" || req.Reason == "report:username" || req.Reason == "val_username" {
			if db := h.service.DB(); db != nil {
				_ = db.GrantReportEntitlement(ctx, userID, cleanEntity, req.IdemKey, "username_report")
				_, _ = db.CreateOrder(ctx, repository.Order{
					UserID:  userID,
					Amount:  1,
					Status:  "paid",
					Payload: fmt.Sprintf("val_credit:%s:%d:%d", cleanEntity, userID, time.Now().Unix()),
				})
			}
			if h.cache != nil {
				_ = h.cache.Client.Set(ctx, fmt.Sprintf("val_access:%d:%s", userID, cleanEntity), "credit", 24*time.Hour).Err()
			}
			h.deliverUsernameReportToUser(r, userID, cleanEntity)
		}
	}

	if h.cache != nil && h.cache.Client != nil {
		h.cache.Client.Del(ctx, fmt.Sprintf("profile:stats:%d", userID))
	}

	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"balance": remaining,
	})
}

// GetStoreConfig returns the server-authoritative credit store pricing and expiry windows.
// The Mini App must render prices and expiry policy exclusively from this response.
func (h *IntelCreditHandler) GetStoreConfig(w http.ResponseWriter, r *http.Request) {
	store := intelcredit.NewStoreService(nil)
	cfg := store.GetConfig()
	if h.service != nil {
		rewardDays, purchasedDays := h.service.GetExpiryPolicyDays(r.Context())
		cfg.RewardExpiryDays = rewardDays
		cfg.PurchasedExpiryDays = purchasedDays
	}
	w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	RespondJSON(w, http.StatusOK, cfg)
}

// GetHistory returns the user's Intel Credit ledger (grants, spends, refunds, auto-expiries).
func (h *IntelCreditHandler) GetHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, err := middleware.GetUserID(ctx)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}
	limit := 30
	if ls := r.URL.Query().Get("limit"); ls != "" {
		if parsed, parseErr := strconv.Atoi(ls); parseErr == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}
	items, err := h.service.GetCreditHistory(ctx, userID, limit)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to get credit history", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache, no-store, must-revalidate")
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"items": items,
	})
}

type PurchaseCreditsRequest struct {
	Method string `json:"method"` // currently only "stars"
	Pack   string `json:"pack"`   // "c1", "c3p1", "c10p3"
}

// Purchase creates a pending order and returns a Telegram Stars invoice link.
// Credits are granted asynchronously by the bot webhook after successful payment.
func (h *IntelCreditHandler) Purchase(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, err := middleware.GetUserID(ctx)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}

	var req PurchaseCreditsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Pack == "" {
		RespondError(w, r, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	if req.Method != "" && req.Method != "stars" {
		RespondError(w, r, http.StatusBadRequest, "unsupported purchase method", nil)
		return
	}

	store := intelcredit.NewStoreService(h.service.DB())
	link, err := store.CreateStarsInvoice(ctx, userID, req.Pack)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to create invoice", err)
		return
	}

	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"success":      true,
		"invoice_link": link,
	})
}

func (h *IntelCreditHandler) deliverUsernameReportToUser(r *http.Request, userID int64, username string) {
	cleanUser := strings.ToLower(strings.TrimPrefix(username, "@"))
	if cleanUser == "" || userID <= 0 {
		return
	}
	tg := h.tgClient
	if tg == nil {
		token := os.Getenv("TELEGRAM_BOT_TOKEN")
		if token == "" {
			token = os.Getenv("BOT_TOKEN")
		}
		if token != "" {
			tg = telegram.NewBotAPIClient(token)
		}
	}
	if tg == nil {
		return
	}

	scheme := "https"
	host := ""
	if r != nil {
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		host = r.Host
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		lang := "fa"
		if h.service != nil && h.service.DB() != nil {
			lang = h.service.DB().GetUserLanguageCode(ctx, userID)
		}

		miniAppURL := os.Getenv("MINI_APP_URL")
		if miniAppURL == "" {
			miniAppURL = "https://t.me/iFragmentBot/iFragment"
		}
		appLink := fmt.Sprintf("%s?startapp=val_%s", miniAppURL, cleanUser)
		fragmentLink := fmt.Sprintf("https://fragment.com/username/%s", cleanUser)

		var reportText string
		tier := "STANDARD"
		expectedTONStr := "0.0"
		expectedUSDStr := "0"
		lowTONStr := ""
		highTONStr := ""
		brandability := 0
		charLen := len(cleanUser)
		confidence := 90

		if h.avmService != nil {
			var tonRate float64
			var rateSource string
			var rateFetchedAt time.Time
			var rateStale bool
			var rateOk bool
			if h.cryptoPrice != nil {
				tonRate, rateSource, rateFetchedAt, rateStale, rateOk = h.cryptoPrice.GetTONUSDT(ctx)
			}

			res, err := h.avmService.Valuate(ctx, cleanUser, tonRate)
			if err == nil && res != nil {
				tier = res.InvestmentGrade
				expectedTONStr = res.ExpectedTON.StringFixed(1)
				lowTONStr = res.LowTON.StringFixed(1)
				highTONStr = res.HighTON.StringFixed(1)
				brandability = res.Brandability
				if res.Length > 0 {
					charLen = res.Length
				}
				if res.ConfidenceScore > 0 {
					confidence = int(res.ConfidenceScore)
				}
				if tonRate <= 0 && res.TONUSDRate > 0 {
					tonRate = res.TONUSDRate
					rateOk = true
				}
				expectedUSDFloat, _ := res.ExpectedUSD.Float64()
				expectedUSDStr = formatUSDT(expectedUSDFloat, rateOk && tonRate > 0, lang)
				rateRefLine := buildRateReferenceLine(tonRate, rateSource, rateFetchedAt, rateStale, rateOk && tonRate > 0, lang)

				var gradeEmoji string
				switch res.InvestmentGrade {
				case "AAA", "AA":
					gradeEmoji = "💎"
				case "A", "BBB":
					gradeEmoji = "⭐"
				default:
					gradeEmoji = "📊"
				}

				escUser := telegram.EscapeHTML(cleanUser)
				escGrade := telegram.EscapeHTML(res.InvestmentGrade)
				escUSD := telegram.EscapeHTML(expectedUSDStr)
				escRate := telegram.EscapeHTML(rateRefLine)
				escLiq := telegram.EscapeHTML(translateAVM(res.LiquidityRating, lang))
				escSellTime := telegram.EscapeHTML(translateAVM(res.EstimatedSellTime, lang))
				escBuyer := telegram.EscapeHTML(translateAVM(res.TargetBuyerProfile, lang))

				switch lang {
				case "en":
					reportText = fmt.Sprintf(`🏷️ <b>Username Valuation Report  ·  @%s</b>

<blockquote>%s <b>Investment Grade:</b> <code>%s</code>  ·  <b>Brand:</b> <code>%d/100</code>
💰 <b>Fair Value:</b> <b>~%s TON</b> (<code>%s</code>)
📉 <b>Valuation Band:</b> <code>%s – %s TON</code></blockquote>

<blockquote>🧬 <b>Structural Metrics</b>
• Length: <b>%d chars</b>
• Liquidity: <b>%s</b>
• Est. Sell Time: <b>%s</b>
• Target Buyer: <b>%s</b></blockquote>
%s
⚡ <i>AVM v7 institutional valuation · Fragment on-chain comps</i>`,
						escUser,
						gradeEmoji, escGrade, res.Brandability,
						res.ExpectedTON.StringFixed(1), escUSD,
						res.LowTON.StringFixed(1), res.HighTON.StringFixed(1),
						res.Length, escLiq, escSellTime, escBuyer,
						escRate,
					)
				case "ru":
					reportText = fmt.Sprintf(`🏷️ <b>Аналитическая оценка юзернейма  ·  @%s</b>

<blockquote>%s <b>Грейд:</b> <code>%s</code>  ·  <b>Бренд:</b> <code>%d/100</code>
💰 <b>Справедливая цена:</b> <b>~%s TON</b> (<code>%s</code>)
📉 <b>Диапазон:</b> <code>%s – %s TON</code></blockquote>

<blockquote>🧬 <b>Структурные метрики</b>
• Длина: <b>%d симв.</b>
• Ликвидность: <b>%s</b>
• Срок продажи: <b>%s</b>
• Покупатель: <b>%s</b></blockquote>
%s
⚡ <i>Оценка AVM v7 на базе сделок Fragment</i>`,
						escUser,
						gradeEmoji, escGrade, res.Brandability,
						res.ExpectedTON.StringFixed(1), escUSD,
						res.LowTON.StringFixed(1), res.HighTON.StringFixed(1),
						res.Length, escLiq, escSellTime, escBuyer,
						escRate,
					)
				case "zh":
					reportText = fmt.Sprintf(`🏷️ <b>用户名深度估值报告  ·  @%s</b>

<blockquote>%s <b>投资评级:</b> <code>%s</code>  ·  <b>品牌分:</b> <code>%d/100</code>
💰 <b>公允价值:</b> <b>~%s TON</b> (<code>%s</code>)
📉 <b>估值区间:</b> <code>%s – %s TON</code></blockquote>

<blockquote>🧬 <b>结构化指标</b>
• 字符长度: <b>%d 字符</b>
• 流动性评级: <b>%s</b>
• 预计周期: <b>%s</b>
• 目标买家: <b>%s</b></blockquote>
%s
⚡ <i>由 AVM v7 基于 Fragment 链上成交数据驱动</i>`,
						escUser,
						gradeEmoji, escGrade, res.Brandability,
						res.ExpectedTON.StringFixed(1), escUSD,
						res.LowTON.StringFixed(1), res.HighTON.StringFixed(1),
						res.Length, escLiq, escSellTime, escBuyer,
						escRate,
					)
				default:
					reportText = fmt.Sprintf(`🏷️ <b>کارشناسی تحلیلی نام کاربری  ·  @%s</b>

<blockquote>%s <b>درجه سرمایه‌گذاری:</b> <code>%s</code>  ·  <b>برندپذیری:</b> <code>%d/100</code>
💰 <b>ارزش منصفانه:</b> <b>~%s TON</b> (<code>%s</code>)
📉 <b>بازه ارزش‌گذاری:</b> <code>%s – %s TON</code></blockquote>

<blockquote>🧬 <b>ویژگی‌های ساختاری</b>
• طول شناسه: <b>%d کاراکتر</b>
• رتبه نقدشوندگی: <b>%s</b>
• افق زمانی فروش: <b>%s</b>
• مخاطب هدف: <b>%s</b></blockquote>
%s
⚡ <i>موتور هوشمند AVM v7 · بر پایه معاملات واقعی فرگمنت</i>`,
						escUser,
						gradeEmoji, escGrade, res.Brandability,
						res.ExpectedTON.StringFixed(1), escUSD,
						res.LowTON.StringFixed(1), res.HighTON.StringFixed(1),
						res.Length, escLiq, escSellTime, escBuyer,
						escRate,
					)
				}
			}
		}

		btnMiniApp := "📊 مشاهده تحلیل کامل در مینی‌اپ"
		btnFragment := "🌐 مشاهده در فرگمنت"
		switch lang {
		case "en":
			btnMiniApp = "📊 Open Full Report in Mini App"
			btnFragment = "🌐 View on Fragment"
			if reportText == "" {
				reportText = fmt.Sprintf("🏷️ <b>Username Valuation: @%s</b>\n\nYour full analytical valuation report is now unlocked in the Mini App.", cleanUser)
			}
		case "ru":
			btnMiniApp = "📊 Открыть полный отчёт в Mini App"
			btnFragment = "🌐 Открыть на Fragment"
			if reportText == "" {
				reportText = fmt.Sprintf("🏷️ <b>Оценка юзернейма: @%s</b>\n\nПолный аналитический отчёт разблокирован и доступен в Mini App.", cleanUser)
			}
		case "zh":
			btnMiniApp = "📊 在小程序查看完整报告"
			btnFragment = "🌐 在 Fragment 查看"
			if reportText == "" {
				reportText = fmt.Sprintf("🏷️ <b>用户名估值: @%s</b>\n\n您的完整深度估值报告现已在小程序中解锁。", cleanUser)
			}
		default:
			if reportText == "" {
				reportText = fmt.Sprintf(`🏷️ <b>کارشناسی نام کاربری: @%s</b>

گزارش کامل شاخص‌های برندپذیری، تحلیل تقاضا و ارزش‌گذاری این نام کاربری هم‌اکنون در مینی‌اپ در دسترس شماست.`, cleanUser)
			}
		}

		markup := map[string]interface{}{
			"inline_keyboard": [][]map[string]interface{}{
				{
					{"text": btnMiniApp, "url": appLink},
				},
				{
					{"text": btnFragment, "url": fragmentLink},
				},
			},
		}

		if h.cardGen != nil {
			cardP := cardgen.UsernameCardParams{
				Username:     cleanUser,
				Grade:        tier,
				LowTON:       lowTONStr,
				FairTON:      expectedTONStr,
				HighTON:      highTONStr,
				USDT:         expectedUSDStr,
				Brandability: brandability,
				Length:       charLen,
				Confidence:   confidence,
				Lang:         lang,
			}
			if pngBytes, err := h.cardGen.GenerateRichUsernameCard(cardP); err == nil {
				_, _ = h.cardGen.SaveCard(pngBytes)
				if _, err := tg.SendPhotoBytesWithMarkup(ctx, userID, pngBytes, reportText, markup, nil); err == nil {
					return
				}
				if fileID, err := h.cardGen.SaveCard(pngBytes); err == nil {
					var publicURL string
					if host != "" {
						publicURL = fmt.Sprintf("%s://%s/static/shares/%s.png", scheme, host, fileID)
					} else {
						publicURL = h.cardGen.GetPublicCardURL(fileID, nil)
					}
					if _, err := tg.SendPhotoWithMarkup(ctx, userID, publicURL, reportText, markup, nil); err == nil {
						return
					}
				}
			}
		}

		_, _ = tg.SendMessageWithMarkup(ctx, userID, reportText, markup, nil)
	}()
}
