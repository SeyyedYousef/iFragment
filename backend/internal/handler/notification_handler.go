package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"ifragment-backend/internal/middleware"
	"ifragment-backend/internal/repository"
)

type NotificationHandler struct {
	repo *repository.NotificationRepo
}

func NewNotificationHandler(repo *repository.NotificationRepo) *NotificationHandler {
	return &NotificationHandler{repo: repo}
}

// GetNotifications returns the authenticated user's in-app notification feed + unread count.
func (h *NotificationHandler) GetNotifications(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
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
	feed, err := h.repo.ListNotifications(r.Context(), userID, limit)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to load notifications", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache, no-store, must-revalidate")
	RespondJSON(w, http.StatusOK, feed)
}

type markNotificationsReadRequest struct {
	ID int64 `json:"id"` // 0 or omitted = mark all as read
}

// MarkNotificationsRead marks one or all user notifications as read.
func (h *NotificationHandler) MarkNotificationsRead(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}
	var req markNotificationsReadRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.repo.MarkRead(r.Context(), userID, req.ID); err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to mark notifications read", err)
		return
	}
	RespondJSON(w, http.StatusOK, map[string]interface{}{"success": true})
}

// GetNotificationPrefs returns the user's Telegram DM & alert preferences.
func (h *NotificationHandler) GetNotificationPrefs(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}
	prefs, err := h.repo.GetPrefs(r.Context(), userID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to load notification preferences", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache, no-store, must-revalidate")
	RespondJSON(w, http.StatusOK, prefs)
}

type updateNotificationPrefsRequest struct {
	CreditEarnedEnabled *bool `json:"credit_earned_enabled"`
	CreditExpiryEnabled *bool `json:"credit_expiry_enabled"`
	LeaderboardEnabled  *bool `json:"leaderboard_enabled"`
	RankOvertakeEnabled *bool `json:"rank_overtake_enabled"`
	MonthlyRecapEnabled *bool `json:"monthly_recap_enabled"`
	MilestoneEnabled    *bool `json:"milestone_enabled"`
	QuietHoursStart     *int  `json:"quiet_hours_start"`
	QuietHoursEnd       *int  `json:"quiet_hours_end"`
	ClearQuietHours     bool  `json:"clear_quiet_hours"`
}

// UpdateNotificationPrefs saves updates to the user's notification preferences.
func (h *NotificationHandler) UpdateNotificationPrefs(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "unauthorized", err)
		return
	}

	var req updateNotificationPrefsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, "invalid request body", err)
		return
	}

	cur, _ := h.repo.GetPrefs(r.Context(), userID)
	if cur == nil {
		cur = repository.DefaultUserNotificationPrefs(userID)
	}
	if req.CreditEarnedEnabled != nil {
		cur.CreditEarnedEnabled = *req.CreditEarnedEnabled
	}
	if req.CreditExpiryEnabled != nil {
		cur.CreditExpiryEnabled = *req.CreditExpiryEnabled
	}
	if req.LeaderboardEnabled != nil {
		cur.LeaderboardEnabled = *req.LeaderboardEnabled
	}
	if req.RankOvertakeEnabled != nil {
		cur.RankOvertakeEnabled = *req.RankOvertakeEnabled
	}
	if req.MonthlyRecapEnabled != nil {
		cur.MonthlyRecapEnabled = *req.MonthlyRecapEnabled
	}
	if req.MilestoneEnabled != nil {
		cur.MilestoneEnabled = *req.MilestoneEnabled
	}
	if req.ClearQuietHours {
		cur.QuietHoursStart = nil
		cur.QuietHoursEnd = nil
	} else {
		if req.QuietHoursStart != nil && *req.QuietHoursStart >= 0 && *req.QuietHoursStart <= 23 {
			cur.QuietHoursStart = req.QuietHoursStart
		}
		if req.QuietHoursEnd != nil && *req.QuietHoursEnd >= 0 && *req.QuietHoursEnd <= 23 {
			cur.QuietHoursEnd = req.QuietHoursEnd
		}
	}

	updated, err := h.repo.UpsertPrefs(r.Context(), cur)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "failed to save notification preferences", err)
		return
	}
	RespondJSON(w, http.StatusOK, updated)
}
