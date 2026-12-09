package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// UserNotificationPrefs stores per-user Telegram DM & in-app alert preferences.
type UserNotificationPrefs struct {
	UserID              int64     `json:"user_id"`
	CreditEarnedEnabled bool      `json:"credit_earned_enabled"`
	CreditExpiryEnabled bool      `json:"credit_expiry_enabled"`
	LeaderboardEnabled  bool      `json:"leaderboard_enabled"`
	RankOvertakeEnabled bool      `json:"rank_overtake_enabled"`
	MonthlyRecapEnabled bool      `json:"monthly_recap_enabled"`
	MilestoneEnabled    bool      `json:"milestone_enabled"`
	QuietHoursStart     *int      `json:"quiet_hours_start,omitempty"`
	QuietHoursEnd       *int      `json:"quiet_hours_end,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// UserNotificationItem represents a single entry in the user's notification center.
type UserNotificationItem struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Category  string    `json:"category"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	ActionURL string    `json:"action_url,omitempty"`
	IsRead    bool      `json:"is_read"`
	DMSent    bool      `json:"dm_sent"`
	CreatedAt time.Time `json:"created_at"`
}

// UserNotificationFeed is returned to the Mini App notification inbox.
type UserNotificationFeed struct {
	Items       []UserNotificationItem `json:"items"`
	UnreadCount int                    `json:"unread_count"`
}

type NotificationRepo struct {
	db *Database
}

func NewNotificationRepo(db *Database) *NotificationRepo {
	return &NotificationRepo{db: db}
}

func DefaultUserNotificationPrefs(userID int64) *UserNotificationPrefs {
	return &UserNotificationPrefs{
		UserID:              userID,
		CreditEarnedEnabled: true,
		CreditExpiryEnabled: true,
		LeaderboardEnabled:  true,
		RankOvertakeEnabled: true,
		MonthlyRecapEnabled: true,
		MilestoneEnabled:    true,
		UpdatedAt:           time.Now().UTC(),
	}
}

// GetPrefs loads a user's notification preferences, defaulting to all-enabled when no row exists.
func (r *NotificationRepo) GetPrefs(ctx context.Context, userID int64) (*UserNotificationPrefs, error) {
	if r == nil || r.db == nil || r.db.Pool == nil || userID <= 0 {
		return DefaultUserNotificationPrefs(userID), nil
	}

	var p UserNotificationPrefs
	err := r.db.Pool.QueryRow(ctx, `
		SELECT user_id, credit_earned_enabled, credit_expiry_enabled, leaderboard_enabled,
		       rank_overtake_enabled, monthly_recap_enabled, milestone_enabled,
		       quiet_hours_start, quiet_hours_end, updated_at
		FROM user_notification_prefs
		WHERE user_id = $1
	`, userID).Scan(
		&p.UserID, &p.CreditEarnedEnabled, &p.CreditExpiryEnabled, &p.LeaderboardEnabled,
		&p.RankOvertakeEnabled, &p.MonthlyRecapEnabled, &p.MilestoneEnabled,
		&p.QuietHoursStart, &p.QuietHoursEnd, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DefaultUserNotificationPrefs(userID), nil
		}
		return DefaultUserNotificationPrefs(userID), err
	}
	return &p, nil
}

// UpsertPrefs saves a user's notification preferences atomically.
func (r *NotificationRepo) UpsertPrefs(ctx context.Context, p *UserNotificationPrefs) (*UserNotificationPrefs, error) {
	if r == nil || r.db == nil || r.db.Pool == nil || p == nil || p.UserID <= 0 {
		return p, fmt.Errorf("database unavailable")
	}

	// Ensure base user row exists so FK never fails
	_, _ = r.db.Pool.Exec(ctx, `
		INSERT INTO users (telegram_id, first_name, language_code, created_at, updated_at)
		VALUES ($1, 'User', 'en', NOW(), NOW())
		ON CONFLICT (telegram_id) DO NOTHING
	`, p.UserID)

	var out UserNotificationPrefs
	err := r.db.Pool.QueryRow(ctx, `
		INSERT INTO user_notification_prefs (
			user_id, credit_earned_enabled, credit_expiry_enabled, leaderboard_enabled,
			rank_overtake_enabled, monthly_recap_enabled, milestone_enabled,
			quiet_hours_start, quiet_hours_end, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (user_id) DO UPDATE SET
			credit_earned_enabled = EXCLUDED.credit_earned_enabled,
			credit_expiry_enabled = EXCLUDED.credit_expiry_enabled,
			leaderboard_enabled   = EXCLUDED.leaderboard_enabled,
			rank_overtake_enabled = EXCLUDED.rank_overtake_enabled,
			monthly_recap_enabled = EXCLUDED.monthly_recap_enabled,
			milestone_enabled     = EXCLUDED.milestone_enabled,
			quiet_hours_start     = EXCLUDED.quiet_hours_start,
			quiet_hours_end       = EXCLUDED.quiet_hours_end,
			updated_at            = NOW()
		RETURNING user_id, credit_earned_enabled, credit_expiry_enabled, leaderboard_enabled,
		          rank_overtake_enabled, monthly_recap_enabled, milestone_enabled,
		          quiet_hours_start, quiet_hours_end, updated_at
	`, p.UserID, p.CreditEarnedEnabled, p.CreditExpiryEnabled, p.LeaderboardEnabled,
		p.RankOvertakeEnabled, p.MonthlyRecapEnabled, p.MilestoneEnabled,
		p.QuietHoursStart, p.QuietHoursEnd,
	).Scan(
		&out.UserID, &out.CreditEarnedEnabled, &out.CreditExpiryEnabled, &out.LeaderboardEnabled,
		&out.RankOvertakeEnabled, &out.MonthlyRecapEnabled, &out.MilestoneEnabled,
		&out.QuietHoursStart, &out.QuietHoursEnd, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TogglePref flips a single named preference boolean and returns the updated prefs.
func (r *NotificationRepo) TogglePref(ctx context.Context, userID int64, field string) (*UserNotificationPrefs, error) {
	cur, _ := r.GetPrefs(ctx, userID)
	if cur == nil {
		cur = DefaultUserNotificationPrefs(userID)
	}
	switch field {
	case "credit_earned":
		cur.CreditEarnedEnabled = !cur.CreditEarnedEnabled
	case "credit_expiry":
		cur.CreditExpiryEnabled = !cur.CreditExpiryEnabled
	case "leaderboard":
		cur.LeaderboardEnabled = !cur.LeaderboardEnabled
	case "rank_overtake":
		cur.RankOvertakeEnabled = !cur.RankOvertakeEnabled
	case "monthly_recap":
		cur.MonthlyRecapEnabled = !cur.MonthlyRecapEnabled
	case "milestone":
		cur.MilestoneEnabled = !cur.MilestoneEnabled
	case "mute_expiry":
		cur.CreditExpiryEnabled = false
	case "mute_rank":
		cur.RankOvertakeEnabled = false
	default:
		return cur, fmt.Errorf("unknown notification preference: %s", field)
	}
	return r.UpsertPrefs(ctx, cur)
}

// ShouldSendDM checks whether a notification category is enabled for the user and outside quiet hours.
func (r *NotificationRepo) ShouldSendDM(ctx context.Context, userID int64, category string) bool {
	if r == nil || userID <= 0 {
		return true
	}
	prefs, err := r.GetPrefs(ctx, userID)
	if err != nil || prefs == nil {
		return true
	}
	switch category {
	case "credit_earned":
		if !prefs.CreditEarnedEnabled {
			return false
		}
	case "credit_expiring", "credit_expired":
		if !prefs.CreditExpiryEnabled {
			return false
		}
	case "rank_overtake":
		if !prefs.RankOvertakeEnabled || !prefs.LeaderboardEnabled {
			return false
		}
	case "season_recap", "season_prize", "season_reset":
		if !prefs.MonthlyRecapEnabled || !prefs.LeaderboardEnabled {
			return false
		}
	case "milestone":
		if !prefs.MilestoneEnabled {
			return false
		}
	}

	// Respect optional UTC quiet hours (critical 6h expiry warning bypasses quiet hours only? No, honor user quiet hours!)
	if prefs.QuietHoursStart != nil && prefs.QuietHoursEnd != nil {
		h := time.Now().UTC().Hour()
		start := *prefs.QuietHoursStart
		end := *prefs.QuietHoursEnd
		if start < end {
			if h >= start && h < end {
				return false
			}
		} else if start > end {
			if h >= start || h < end {
				return false
			}
		}
	}
	return true
}

// RecordNotification inserts an in-app notification log entry (idempotent by dedupKey when non-empty).
// Returns (inserted, error).
func (r *NotificationRepo) RecordNotification(ctx context.Context, userID int64, category, title, body, actionURL, dedupKey string, dmSent bool) (bool, error) {
	if r == nil || r.db == nil || r.db.Pool == nil || userID <= 0 {
		return false, nil
	}

	var dedupVal *string
	if dedupKey != "" {
		dedupVal = &dedupKey
	}

	var id int64
	err := r.db.Pool.QueryRow(ctx, `
		INSERT INTO user_notifications_log (user_id, category, title, body, action_url, dedup_key, dm_sent, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		ON CONFLICT (dedup_key) DO NOTHING
		RETURNING id
	`, userID, category, title, body, actionURL, dedupVal, dmSent).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return id > 0, nil
}

// ListNotifications returns the latest in-app notifications and unread count for a user.
func (r *NotificationRepo) ListNotifications(ctx context.Context, userID int64, limit int) (*UserNotificationFeed, error) {
	feed := &UserNotificationFeed{
		Items: make([]UserNotificationItem, 0),
	}
	if r == nil || r.db == nil || r.db.Pool == nil || userID <= 0 {
		return feed, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	_ = r.db.Pool.QueryRow(ctx, `
		SELECT COUNT(*)::INT FROM user_notifications_log WHERE user_id = $1 AND is_read = FALSE
	`, userID).Scan(&feed.UnreadCount)

	rows, err := r.db.Pool.Query(ctx, `
		SELECT id, user_id, category, title, body, action_url, is_read, dm_sent, created_at
		FROM user_notifications_log
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, userID, limit)
	if err != nil {
		return feed, err
	}
	defer rows.Close()

	for rows.Next() {
		var item UserNotificationItem
		if err := rows.Scan(
			&item.ID, &item.UserID, &item.Category, &item.Title, &item.Body,
			&item.ActionURL, &item.IsRead, &item.DMSent, &item.CreatedAt,
		); err == nil {
			feed.Items = append(feed.Items, item)
		}
	}
	return feed, nil
}

// MarkRead marks either a single notification (id > 0) or all notifications (id == 0) as read.
func (r *NotificationRepo) MarkRead(ctx context.Context, userID int64, notificationID int64) error {
	if r == nil || r.db == nil || r.db.Pool == nil || userID <= 0 {
		return nil
	}
	if notificationID > 0 {
		_, err := r.db.Pool.Exec(ctx, `
			UPDATE user_notifications_log SET is_read = TRUE WHERE user_id = $1 AND id = $2
		`, userID, notificationID)
		return err
	}
	_, err := r.db.Pool.Exec(ctx, `
		UPDATE user_notifications_log SET is_read = TRUE WHERE user_id = $1 AND is_read = FALSE
	`, userID)
	return err
}
