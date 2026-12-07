package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"ifragment-backend/internal/service/wallet"
)

type WalletHandler struct {
	service *wallet.WalletIntelService
}

func NewWalletHandler(s *wallet.WalletIntelService) *WalletHandler {
	return &WalletHandler{service: s}
}

// GetWalletIntel handles GET /api/v1/wallet/intel?address=<ton_addr|.ton|@username|+888...>
func (h *WalletHandler) GetWalletIntel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if h.service == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "wallet intelligence service unavailable",
		})
		return
	}

	target := strings.TrimSpace(r.URL.Query().Get("address"))
	if target == "" {
		target = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if target == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "address query parameter is required (TON address, .ton domain, @username, or +888 number)",
		})
		return
	}

	report, err := h.service.GetWalletIntelligence(r.Context(), target)
	if err != nil {
		status := http.StatusBadRequest
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "tonapi") || strings.Contains(errLower, "failed to fetch") {
			status = http.StatusBadGateway
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": err.Error(),
		})
		return
	}

	w.Header().Set("Cache-Control", "public, max-age=60")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(report)
}
