package repository

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var monthKeyRe = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// CurrentMonthKeyUTC returns the active UTC leaderboard month key in YYYY-MM format.
func CurrentMonthKeyUTC() string {
	return time.Now().UTC().Format("2006-01")
}

// PreviousMonthKeyUTC returns the previous UTC month key relative to a YYYY-MM key (or now).
func PreviousMonthKeyUTC(baseMonth string) string {
	t := time.Now().UTC()
	if monthKeyRe.MatchString(baseMonth) {
		if parsed, err := time.Parse("2006-01", baseMonth); err == nil {
			t = parsed
		}
	}
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, -1, 0).Format("2006-01")
}

// NextMonthStartUTC returns the exact UTC timestamp when the given month ends (1st of next month 00:00:00 UTC).
func NextMonthStartUTC(monthKey string) time.Time {
	t := time.Now().UTC()
	if monthKeyRe.MatchString(monthKey) {
		if parsed, err := time.Parse("2006-01", monthKey); err == nil {
			t = parsed
		}
	}
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
}

// NormalizeMonthParam resolves "", "current", "previous", "all", or "YYYY-MM".
func NormalizeMonthParam(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "current", "now":
		return CurrentMonthKeyUTC()
	case "previous", "prev", "last":
		return PreviousMonthKeyUTC(CurrentMonthKeyUTC())
	case "all", "all_time", "alltime":
		return "all"
	default:
		if monthKeyRe.MatchString(s) {
			return s
		}
		return CurrentMonthKeyUTC()
	}
}

type LeaderboardEntry struct {
	Rank          int    `json:"rank"`
	UserID        int64  `json:"user_id"`
	Username      string `json:"username"`
	FirstName     string `json:"first_name"`
	PhotoURL      string `json:"photo_url"`
	Score         int    `json:"score"`
	CreditsEarned int    `json:"credits_earned,omitempty"`
}

type UserLeaderboardStats struct {
	Rank          int    `json:"rank"`
	RankStr       string `json:"rank_str"`
	Score         int    `json:"score"`
	Credits       int    `json:"credits"`
	UserID        int64  `json:"user_id"`
	NextRankGap   int    `json:"next_rank_gap,omitempty"`
	PodiumMedals  int    `json:"podium_medals,omitempty"`
	CreditsEarned int    `json:"credits_earned,omitempty"`
}

type SeasonSummary struct {
	MonthKey          string            `json:"month_key"`
	Status            string            `json:"status"` // "active" | "finalized"
	StartsAt          time.Time         `json:"starts_at"`
	EndsAt            time.Time         `json:"ends_at"`
	TotalMessages     int               `json:"total_messages"`
	TotalParticipants int               `json:"total_participants"`
	FinalizedAt       *time.Time        `json:"finalized_at,omitempty"`
	TopMessageUser    *LeaderboardEntry `json:"top_message_user,omitempty"`
	TopBoostUser      *LeaderboardEntry `json:"top_boost_user,omitempty"`
}

type GroupLeaderboardResult struct {
	Type              string               `json:"type"`   // "messages" or "boosts"
	Month             string               `json:"month"`  // "YYYY-MM" or "all"
	IsCurrentMonth    bool                 `json:"is_current_month"`
	SeasonStatus      string               `json:"season_status"` // "active" | "finalized" | "all_time"
	ResetsAt          *time.Time           `json:"resets_at,omitempty"`
	TotalParticipants int                  `json:"total_participants"`
	TotalScore        int                  `json:"total_score"`
	AvailableMonths   []SeasonSummary      `json:"available_months"`
	Top3              []LeaderboardEntry   `json:"top3"`
	Featured          []LeaderboardEntry   `json:"featured"`
	Items             []LeaderboardEntry   `json:"items"`
	MyStats           UserLeaderboardStats `json:"my_stats"`
}

type FinalizedSeasonReport struct {
	MonthKey          string
	TotalMessages     int
	TotalParticipants int
	TopMessages       []LeaderboardEntry
	TopBoosts         []LeaderboardEntry
	NeedsAnnouncement bool
}

type OvertakenVictim struct {
	UserID    int64
	Username  string
	FirstName string
	NewRank   int
	Score     int
}

type GroupLeaderboardRepo struct {
	db *Database
}

func NewGroupLeaderboardRepo(db *Database) *GroupLeaderboardRepo {
	return &GroupLeaderboardRepo{db: db}
}

// GetUserLanguage retrieves the user's saved language or defaults to "en"
func (r *GroupLeaderboardRepo) GetUserLanguage(ctx context.Context, userID int64) string {
	if r.db == nil {
		return "en"
	}
	lang, err := r.db.GetUserLanguage(ctx, userID)
	if err != nil || lang == "" {
		return "en"
	}
	return lang
}

// ensureSeasonExists guarantees a row exists in fragment_investors_leaderboard_seasons for monthKey.
func (r *GroupLeaderboardRepo) ensureSeasonExists(ctx context.Context, monthKey string) {
	if r.db == nil || r.db.Pool == nil || !monthKeyRe.MatchString(monthKey) {
		return
	}
	startsAt, err := time.Parse("2006-01", monthKey)
	if err != nil {
		return
	}
	startsUTC := time.Date(startsAt.Year(), startsAt.Month(), 1, 0, 0, 0, 0, time.UTC)
	endsUTC := startsUTC.AddDate(0, 1, 0)
	status := "active"
	if monthKey < CurrentMonthKeyUTC() {
		status = "finalized"
	}
	_, _ = r.db.Pool.Exec(ctx, `
		INSERT INTO fragment_investors_leaderboard_seasons (month_key, starts_at, ends_at, status)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (month_key) DO NOTHING
	`, monthKey, startsUTC, endsUTC, status)
}

// RecordGroupMessage atomically increments both the user's current-month counter and all-time counter,
// logs the message event, ensures the user exists in users, and returns the user's updated monthly message count.
func (r *GroupLeaderboardRepo) RecordGroupMessage(ctx context.Context, userID int64, username, firstName, photoURL, languageCode string, messageID int) (int, error) {
	return r.RecordGroupMessageWithCredits(ctx, userID, username, firstName, photoURL, languageCode, messageID, 1)
}

// RecordGroupMessageWithCredits increments monthly & all-time counters along with monthly credits_earned.
func (r *GroupLeaderboardRepo) RecordGroupMessageWithCredits(ctx context.Context, userID int64, username, firstName, photoURL, languageCode string, messageID int, creditsEarned int) (int, error) {
	if r.db == nil || r.db.Pool == nil {
		return 0, fmt.Errorf("database unavailable")
	}
	if creditsEarned < 0 {
		creditsEarned = 0
	}

	cleanLang := "en"
	if languageCode != "" {
		cleanLang = languageCode
	}
	monthKey := CurrentMonthKeyUTC()

	// 1. Ensure user exists in users table so foreign keys (e.g. intel_credit_batches) succeed
	userQuery := `
		INSERT INTO users (telegram_id, username, first_name, language_code, created_at, updated_at)
		VALUES ($1, $2, COALESCE(NULLIF($3, ''), 'Investor'), $4, NOW(), NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET
			username = COALESCE(NULLIF(EXCLUDED.username, ''), users.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), users.first_name),
			language_code = CASE WHEN users.language_manual = true THEN users.language_code ELSE COALESCE(NULLIF(EXCLUDED.language_code, ''), users.language_code) END,
			updated_at = NOW()`
	_, _ = r.db.Pool.Exec(ctx, userQuery, userID, username, firstName, cleanLang)

	// 2. Log message into fragment_investors_messages
	if messageID > 0 {
		msgLogQuery := `
			INSERT INTO fragment_investors_messages (chat_id, user_id, message_id, created_at)
			VALUES (-1001972125896, $1, $2, NOW())`
		_, _ = r.db.Pool.Exec(ctx, msgLogQuery, userID, messageID)
	}

	// 3. Atomically update all-time cumulative stats
	allTimeQuery := `
		INSERT INTO fragment_investors_user_stats (user_id, username, first_name, photo_url, message_count, updated_at)
		VALUES ($1, $2, $3, $4, 1, NOW())
		ON CONFLICT (user_id) DO UPDATE SET
			message_count = fragment_investors_user_stats.message_count + 1,
			username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_user_stats.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_user_stats.first_name),
			photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_user_stats.photo_url),
			updated_at = NOW()`
	_, err := r.db.Pool.Exec(ctx, allTimeQuery, userID, username, firstName, photoURL)
	if err != nil {
		return 0, err
	}

	// 4. Ensure active month season row exists and increment monthly stats
	r.ensureSeasonExists(ctx, monthKey)

	var monthlyCount int
	monthlyQuery := `
		INSERT INTO fragment_investors_monthly_stats (
			month_key, user_id, username, first_name, photo_url, message_count, credits_earned, updated_at, created_at
		) VALUES ($1, $2, $3, $4, $5, 1, $6, NOW(), NOW())
		ON CONFLICT (month_key, user_id) DO UPDATE SET
			message_count = fragment_investors_monthly_stats.message_count + 1,
			credits_earned = fragment_investors_monthly_stats.credits_earned + $6,
			username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_monthly_stats.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_monthly_stats.first_name),
			photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_monthly_stats.photo_url),
			updated_at = NOW()
		RETURNING message_count`
	if mErr := r.db.Pool.QueryRow(ctx, monthlyQuery, monthKey, userID, username, firstName, photoURL, creditsEarned).Scan(&monthlyCount); mErr != nil {
		// Graceful fallback if table hasn't migrated yet
		return 1, nil
	}

	return monthlyCount, nil
}

// UpdateUserBoostCount updates the user's active boost count in both all-time stats and current monthly season.
func (r *GroupLeaderboardRepo) UpdateUserBoostCount(ctx context.Context, userID int64, username, firstName, photoURL string, boostCount int) error {
	if r.db == nil || r.db.Pool == nil {
		return fmt.Errorf("database unavailable")
	}

	// 1. Ensure user exists in users table so foreign keys and profile lookups succeed
	userQuery := `
		INSERT INTO users (telegram_id, username, first_name, language_code, created_at, updated_at)
		VALUES ($1, $2, COALESCE(NULLIF($3, ''), 'Booster'), 'en', NOW(), NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET
			username = COALESCE(NULLIF(EXCLUDED.username, ''), users.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), users.first_name),
			updated_at = NOW()`
	_, _ = r.db.Pool.Exec(ctx, userQuery, userID, username, firstName)

	query := `
		INSERT INTO fragment_investors_user_stats (user_id, username, first_name, photo_url, boost_count, last_boost_check_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
		ON CONFLICT (user_id) DO UPDATE SET
			boost_count = $5,
			username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_user_stats.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_user_stats.first_name),
			photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_user_stats.photo_url),
			last_boost_check_at = NOW(),
			updated_at = NOW()`

	if _, err := r.db.Pool.Exec(ctx, query, userID, username, firstName, photoURL, boostCount); err != nil {
		return err
	}

	// Sync current month boost standing (past finalized months stay untouched!)
	monthKey := CurrentMonthKeyUTC()
	r.ensureSeasonExists(ctx, monthKey)
	_, _ = r.db.Pool.Exec(ctx, `
		INSERT INTO fragment_investors_monthly_stats (
			month_key, user_id, username, first_name, photo_url, boost_count, updated_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW())
		ON CONFLICT (month_key, user_id) DO UPDATE SET
			boost_count = $6,
			username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_monthly_stats.username),
			first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_monthly_stats.first_name),
			photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_monthly_stats.photo_url),
			updated_at = NOW()
	`, monthKey, userID, username, firstName, photoURL, boostCount)

	return nil
}

// GetAvailableSeasons lists all leaderboard months newest-first, including top champions for each season.
func (r *GroupLeaderboardRepo) GetAvailableSeasons(ctx context.Context) ([]SeasonSummary, error) {
	seasons := make([]SeasonSummary, 0)
	if r.db == nil || r.db.Pool == nil {
		return seasons, nil
	}

	curMonth := CurrentMonthKeyUTC()
	r.ensureSeasonExists(ctx, curMonth)

	rows, err := r.db.Pool.Query(ctx, `
		SELECT
			s.month_key,
			s.status,
			s.starts_at,
			s.ends_at,
			CASE WHEN s.status = 'active' THEN COALESCE((SELECT SUM(ms.message_count)::INT FROM fragment_investors_monthly_stats ms WHERE ms.month_key = s.month_key), 0)
			     ELSE s.total_messages END AS total_messages,
			CASE WHEN s.status = 'active' THEN COALESCE((SELECT COUNT(*)::INT FROM fragment_investors_monthly_stats ms WHERE ms.month_key = s.month_key AND (ms.message_count > 0 OR ms.boost_count > 0)), 0)
			     ELSE s.total_participants END AS total_participants,
			s.finalized_at
		FROM fragment_investors_leaderboard_seasons s
		ORDER BY s.month_key DESC
		LIMIT 36
	`)
	if err != nil {
		return seasons, err
	}
	defer rows.Close()

	for rows.Next() {
		var ss SeasonSummary
		if scanErr := rows.Scan(
			&ss.MonthKey, &ss.Status, &ss.StartsAt, &ss.EndsAt,
			&ss.TotalMessages, &ss.TotalParticipants, &ss.FinalizedAt,
		); scanErr == nil {
			seasons = append(seasons, ss)
		}
	}

	// Attach champion summary (rank #1 messages & rank #1 boosts) for each season
	for i := range seasons {
		mk := seasons[i].MonthKey
		var topMsg LeaderboardEntry
		if err := r.db.Pool.QueryRow(ctx, `
			SELECT
				1,
				ms.user_id,
				COALESCE(NULLIF(ms.username, ''), NULLIF(u.username, ''), ''),
				COALESCE(NULLIF(ms.first_name, ''), NULLIF(u.first_name, ''), ''),
				COALESCE(
					CASE WHEN ms.photo_url LIKE 'http%' THEN ms.photo_url
					     WHEN u.photo_url LIKE 'http%' THEN u.photo_url
					     ELSE NULL END,
					'/api/v1/profile/avatar/' || ms.user_id::text
				),
				ms.message_count
			FROM fragment_investors_monthly_stats ms
			LEFT JOIN users u ON u.telegram_id = ms.user_id
			WHERE ms.month_key = $1 AND ms.message_count > 0
			  AND ms.user_id NOT BETWEEN 888000001 AND 888000009
			ORDER BY ms.message_count DESC, ms.user_id ASC
			LIMIT 1
		`, mk).Scan(&topMsg.Rank, &topMsg.UserID, &topMsg.Username, &topMsg.FirstName, &topMsg.PhotoURL, &topMsg.Score); err == nil {
			seasons[i].TopMessageUser = &topMsg
		}

		var topBoost LeaderboardEntry
		if err := r.db.Pool.QueryRow(ctx, `
			SELECT
				1,
				ms.user_id,
				COALESCE(NULLIF(ms.username, ''), NULLIF(u.username, ''), ''),
				COALESCE(NULLIF(ms.first_name, ''), NULLIF(u.first_name, ''), ''),
				COALESCE(
					CASE WHEN ms.photo_url LIKE 'http%' THEN ms.photo_url
					     WHEN u.photo_url LIKE 'http%' THEN u.photo_url
					     ELSE NULL END,
					'/api/v1/profile/avatar/' || ms.user_id::text
				),
				ms.boost_count
			FROM fragment_investors_monthly_stats ms
			LEFT JOIN users u ON u.telegram_id = ms.user_id
			WHERE ms.month_key = $1 AND ms.boost_count > 0
			  AND ms.user_id NOT BETWEEN 888000001 AND 888000009
			ORDER BY ms.boost_count DESC, ms.user_id ASC
			LIMIT 1
		`, mk).Scan(&topBoost.Rank, &topBoost.UserID, &topBoost.Username, &topBoost.FirstName, &topBoost.PhotoURL, &topBoost.Score); err == nil {
			seasons[i].TopBoostUser = &topBoost
		}
	}

	return seasons, nil
}

// GetLeaderboard fetches top entries for a specific month ("YYYY-MM"), previous month, or "all" (All-Time).
func (r *GroupLeaderboardRepo) GetLeaderboard(ctx context.Context, rankType string, monthParam string, limit int, currentUserID int64) (*GroupLeaderboardResult, error) {
	resolvedMonth := NormalizeMonthParam(monthParam)
	curMonth := CurrentMonthKeyUTC()
	isCurrent := resolvedMonth == curMonth

	resetsAt := NextMonthStartUTC(curMonth)
	seasonStatus := "active"
	if resolvedMonth == "all" {
		seasonStatus = "all_time"
	} else if !isCurrent {
		seasonStatus = "finalized"
	}

	result := &GroupLeaderboardResult{
		Type:            rankType,
		Month:           resolvedMonth,
		IsCurrentMonth:  isCurrent,
		SeasonStatus:    seasonStatus,
		ResetsAt:        &resetsAt,
		AvailableMonths: make([]SeasonSummary, 0),
		Top3:            make([]LeaderboardEntry, 0),
		Featured:        make([]LeaderboardEntry, 0),
		Items:           make([]LeaderboardEntry, 0),
		MyStats: UserLeaderboardStats{
			UserID:  currentUserID,
			RankStr: "100k+",
		},
	}

	if r.db == nil || r.db.Pool == nil {
		return result, nil
	}

	if limit <= 0 || limit > 100 {
		limit = 100
	}

	orderColumn := "message_count"
	if rankType == "boosts" {
		orderColumn = "boost_count"
	}

	// Load available historical seasons for month switcher
	if seasons, sErr := r.GetAvailableSeasons(ctx); sErr == nil {
		result.AvailableMonths = seasons
	}

	var allEntries []LeaderboardEntry
	if resolvedMonth == "all" {
		// All-Time cumulative leaderboard
		_ = r.db.Pool.QueryRow(ctx, fmt.Sprintf(`
			SELECT COUNT(*)::INT, COALESCE(SUM(%s), 0)::INT
			FROM fragment_investors_user_stats
			WHERE %s > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
		`, orderColumn, orderColumn)).Scan(&result.TotalParticipants, &result.TotalScore)

		query := fmt.Sprintf(`
			SELECT
				ROW_NUMBER() OVER (ORDER BY s.%s DESC, s.user_id ASC)::INT as rank,
				s.user_id,
				COALESCE(NULLIF(s.username, ''), NULLIF(u.username, ''), '') as username,
				COALESCE(NULLIF(s.first_name, ''), NULLIF(u.first_name, ''), '') as first_name,
				COALESCE(
					CASE
						WHEN s.photo_url LIKE 'http%%' THEN s.photo_url
						WHEN u.photo_url LIKE 'http%%' THEN u.photo_url
						ELSE NULL
					END,
					'/api/v1/profile/avatar/' || s.user_id::text
				) as photo_url,
				s.%s as score
			FROM fragment_investors_user_stats s
			LEFT JOIN users u ON s.user_id = u.telegram_id
			WHERE s.%s > 0 AND s.user_id NOT BETWEEN 888000001 AND 888000009
			ORDER BY s.%s DESC, s.user_id ASC
			LIMIT $1`, orderColumn, orderColumn, orderColumn, orderColumn)

		rows, err := r.db.Pool.Query(ctx, query, limit)
		if err != nil {
			return nil, fmt.Errorf("failed to query all-time leaderboard: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var e LeaderboardEntry
			if err := rows.Scan(&e.Rank, &e.UserID, &e.Username, &e.FirstName, &e.PhotoURL, &e.Score); err != nil {
				return nil, fmt.Errorf("failed to scan all-time leaderboard entry: %w", err)
			}
			allEntries = append(allEntries, e)
		}
	} else {
		// Monthly season leaderboard (current month OR any archived historical month)
		_ = r.db.Pool.QueryRow(ctx, fmt.Sprintf(`
			SELECT COUNT(*)::INT, COALESCE(SUM(%s), 0)::INT
			FROM fragment_investors_monthly_stats
			WHERE month_key = $1 AND %s > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
		`, orderColumn, orderColumn), resolvedMonth).Scan(&result.TotalParticipants, &result.TotalScore)

		query := fmt.Sprintf(`
			SELECT
				ROW_NUMBER() OVER (ORDER BY s.%s DESC, s.user_id ASC)::INT as rank,
				s.user_id,
				COALESCE(NULLIF(s.username, ''), NULLIF(u.username, ''), '') as username,
				COALESCE(NULLIF(s.first_name, ''), NULLIF(u.first_name, ''), '') as first_name,
				COALESCE(
					CASE
						WHEN s.photo_url LIKE 'http%%' THEN s.photo_url
						WHEN u.photo_url LIKE 'http%%' THEN u.photo_url
						ELSE NULL
					END,
					'/api/v1/profile/avatar/' || s.user_id::text
				) as photo_url,
				s.%s as score,
				s.credits_earned
			FROM fragment_investors_monthly_stats s
			LEFT JOIN users u ON s.user_id = u.telegram_id
			WHERE s.month_key = $1 AND s.%s > 0 AND s.user_id NOT BETWEEN 888000001 AND 888000009
			ORDER BY s.%s DESC, s.user_id ASC
			LIMIT $2`, orderColumn, orderColumn, orderColumn, orderColumn)

		rows, err := r.db.Pool.Query(ctx, query, resolvedMonth, limit)
		if err != nil {
			return nil, fmt.Errorf("failed to query monthly leaderboard: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var e LeaderboardEntry
			if err := rows.Scan(&e.Rank, &e.UserID, &e.Username, &e.FirstName, &e.PhotoURL, &e.Score, &e.CreditsEarned); err != nil {
				return nil, fmt.Errorf("failed to scan monthly leaderboard entry: %w", err)
			}
			allEntries = append(allEntries, e)
		}
	}

	// Partition into Top 3, Featured (4-7), and Items (8+)
	for i, entry := range allEntries {
		if i < 3 {
			result.Top3 = append(result.Top3, entry)
		} else if i < 7 {
			result.Featured = append(result.Featured, entry)
		} else {
			result.Items = append(result.Items, entry)
		}
	}

	if currentUserID > 0 {
		if stats, err := r.GetUserStatsForMonth(ctx, rankType, resolvedMonth, currentUserID); err == nil && stats != nil {
			result.MyStats = *stats
		}
	}

	return result, nil
}

// GetUserStats returns the rank and score of a single user for the current active month (or live boosts).
func (r *GroupLeaderboardRepo) GetUserStats(ctx context.Context, rankType string, userID int64) (*UserLeaderboardStats, error) {
	if rankType == "boosts" {
		// Live active boost count comes from fragment_investors_user_stats for multiplier calculation
		return r.GetUserStatsForMonth(ctx, "boosts", "all", userID)
	}
	return r.GetUserStatsForMonth(ctx, rankType, CurrentMonthKeyUTC(), userID)
}

// GetUserStatsForMonth returns a user's rank, score, gap to the next rank above them, and total historical podium medals.
func (r *GroupLeaderboardRepo) GetUserStatsForMonth(ctx context.Context, rankType string, monthParam string, userID int64) (*UserLeaderboardStats, error) {
	stats := &UserLeaderboardStats{
		UserID:  userID,
		RankStr: "100k+",
	}
	if r.db == nil || r.db.Pool == nil || userID <= 0 {
		return stats, nil
	}

	resolvedMonth := NormalizeMonthParam(monthParam)
	orderColumn := "message_count"
	if rankType == "boosts" {
		orderColumn = "boost_count"
	}

	// Count total historical Top-3 finishes across finalized months
	_ = r.db.Pool.QueryRow(ctx, `
		SELECT COUNT(*)::INT
		FROM fragment_investors_monthly_stats
		WHERE user_id = $1
		  AND ((final_msg_rank IS NOT NULL AND final_msg_rank <= 3)
		    OR (final_boost_rank IS NOT NULL AND final_boost_rank <= 3))
	`, userID).Scan(&stats.PodiumMedals)

	if resolvedMonth == "all" {
		q := fmt.Sprintf(`
			WITH ranked AS (
				SELECT
					user_id,
					%s AS score,
					ROW_NUMBER() OVER (ORDER BY %s DESC, user_id ASC)::INT AS rank,
					LAG(%s) OVER (ORDER BY %s DESC, user_id ASC) AS prev_score
				FROM fragment_investors_user_stats
				WHERE %s > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
			)
			SELECT rank, score, COALESCE(prev_score, score)
			FROM ranked
			WHERE user_id = $1`, orderColumn, orderColumn, orderColumn, orderColumn, orderColumn)
		var rank, score, prevScore int
		if err := r.db.Pool.QueryRow(ctx, q, userID).Scan(&rank, &score, &prevScore); err == nil {
			stats.Rank = rank
			stats.Score = score
			stats.RankStr = fmt.Sprintf("#%d", rank)
			if rank > 1 && prevScore >= score {
				stats.NextRankGap = (prevScore - score) + 1
			}
		} else {
			var userScore int
			_ = r.db.Pool.QueryRow(ctx, fmt.Sprintf("SELECT %s FROM fragment_investors_user_stats WHERE user_id = $1", orderColumn), userID).Scan(&userScore)
			stats.Score = userScore
		}
		return stats, nil
	}

	q := fmt.Sprintf(`
		WITH ranked AS (
			SELECT
				user_id,
				%s AS score,
				credits_earned,
				ROW_NUMBER() OVER (ORDER BY %s DESC, user_id ASC)::INT AS rank,
				LAG(%s) OVER (ORDER BY %s DESC, user_id ASC) AS prev_score
			FROM fragment_investors_monthly_stats
			WHERE month_key = $1 AND %s > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
		)
		SELECT rank, score, credits_earned, COALESCE(prev_score, score)
		FROM ranked
		WHERE user_id = $2`, orderColumn, orderColumn, orderColumn, orderColumn, orderColumn)
	var rank, score, creditsEarned, prevScore int
	if err := r.db.Pool.QueryRow(ctx, q, resolvedMonth, userID).Scan(&rank, &score, &creditsEarned, &prevScore); err == nil {
		stats.Rank = rank
		stats.Score = score
		stats.CreditsEarned = creditsEarned
		stats.RankStr = fmt.Sprintf("#%d", rank)
		if rank > 1 && prevScore >= score {
			stats.NextRankGap = (prevScore - score) + 1
		}
	} else {
		var userScore, credEarned int
		_ = r.db.Pool.QueryRow(ctx, fmt.Sprintf(
			"SELECT %s, credits_earned FROM fragment_investors_monthly_stats WHERE month_key = $1 AND user_id = $2",
			orderColumn,
		), resolvedMonth, userID).Scan(&userScore, &credEarned)
		stats.Score = userScore
		stats.CreditsEarned = credEarned
	}

	return stats, nil
}

// FindOvertakenTop10User detects if passerUserID reaching newScore just pushed another Top-10 member down by 1 rank.
func (r *GroupLeaderboardRepo) FindOvertakenTop10User(ctx context.Context, monthKey string, passerUserID int64, newScore int) (*OvertakenVictim, int, error) {
	if r.db == nil || r.db.Pool == nil || newScore <= 1 {
		return nil, 0, nil
	}

	var passerRank int
	err := r.db.Pool.QueryRow(ctx, `
		WITH ranked AS (
			SELECT user_id, message_count,
			       ROW_NUMBER() OVER (ORDER BY message_count DESC, user_id ASC)::INT AS rk
			FROM fragment_investors_monthly_stats
			WHERE month_key = $1 AND message_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
		)
		SELECT rk FROM ranked WHERE user_id = $2
	`, monthKey, passerUserID).Scan(&passerRank)
	if err != nil || passerRank <= 0 || passerRank > 10 {
		return nil, passerRank, nil
	}

	// Look at the user directly below passerRank who has score == newScore - 1 (just got overtaken by 1 message)
	var v OvertakenVictim
	err = r.db.Pool.QueryRow(ctx, `
		WITH ranked AS (
			SELECT user_id, username, first_name, message_count,
			       ROW_NUMBER() OVER (ORDER BY message_count DESC, user_id ASC)::INT AS rk
			FROM fragment_investors_monthly_stats
			WHERE month_key = $1 AND message_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
		)
		SELECT user_id, COALESCE(username, ''), COALESCE(first_name, ''), rk, message_count
		FROM ranked
		WHERE rk = $2 AND message_count = $3 AND user_id <> $4
		LIMIT 1
	`, monthKey, passerRank+1, newScore-1, passerUserID).Scan(&v.UserID, &v.Username, &v.FirstName, &v.NewRank, &v.Score)
	if err != nil {
		return nil, passerRank, nil
	}
	return &v, passerRank, nil
}

// FinalizePastSeasons checks for any month strictly earlier than CurrentMonthKeyUTC() that is still 'active',
// freezes its final ranks, seeds the new active month (resetting message counts cleanly to 0 while carrying active boosters),
// and returns reports for awarding prizes & sending end-of-month announcements.
func (r *GroupLeaderboardRepo) FinalizePastSeasons(ctx context.Context) ([]FinalizedSeasonReport, error) {
	if r.db == nil || r.db.Pool == nil {
		return nil, nil
	}

	curMonth := CurrentMonthKeyUTC()
	r.ensureSeasonExists(ctx, curMonth)

	// Find any season strictly before curMonth still marked active (or finalized without announcement)
	rows, err := r.db.Pool.Query(ctx, `
		SELECT month_key, status, (announced_at IS NULL) AS needs_announce
		FROM fragment_investors_leaderboard_seasons
		WHERE month_key < $1 AND (status = 'active' OR announced_at IS NULL)
		ORDER BY month_key ASC
	`, curMonth)
	if err != nil {
		return nil, err
	}

	type pendingSeason struct {
		monthKey      string
		status        string
		needsAnnounce bool
	}
	var pending []pendingSeason
	for rows.Next() {
		var ps pendingSeason
		if scanErr := rows.Scan(&ps.monthKey, &ps.status, &ps.needsAnnounce); scanErr == nil {
			pending = append(pending, ps)
		}
	}
	rows.Close()

	if len(pending) == 0 {
		// Ensure active boosters are seeded into the new current month if current month has 0 boost rows
		r.carryOverActiveBoostersToMonth(ctx, curMonth)
		return nil, nil
	}

	reports := make([]FinalizedSeasonReport, 0, len(pending))
	for _, ps := range pending {
		tx, err := r.db.Pool.Begin(ctx)
		if err != nil {
			return reports, err
		}

		if ps.status == "active" {
			// Freeze message ranks
			_, _ = tx.Exec(ctx, `
				WITH ranked AS (
					SELECT user_id, ROW_NUMBER() OVER (ORDER BY message_count DESC, user_id ASC)::INT AS r
					FROM fragment_investors_monthly_stats
					WHERE month_key = $1 AND message_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
				)
				UPDATE fragment_investors_monthly_stats ms
				SET final_msg_rank = ranked.r
				FROM ranked
				WHERE ms.month_key = $1 AND ms.user_id = ranked.user_id
			`, ps.monthKey)

			// Freeze boost ranks
			_, _ = tx.Exec(ctx, `
				WITH ranked AS (
					SELECT user_id, ROW_NUMBER() OVER (ORDER BY boost_count DESC, user_id ASC)::INT AS r
					FROM fragment_investors_monthly_stats
					WHERE month_key = $1 AND boost_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009
				)
				UPDATE fragment_investors_monthly_stats ms
				SET final_boost_rank = ranked.r
				FROM ranked
				WHERE ms.month_key = $1 AND ms.user_id = ranked.user_id
			`, ps.monthKey)

			// Update season aggregate stats & mark finalized
			_, err = tx.Exec(ctx, `
				UPDATE fragment_investors_leaderboard_seasons
				SET status = 'finalized',
				    finalized_at = NOW(),
				    total_messages = COALESCE((SELECT SUM(message_count)::INT FROM fragment_investors_monthly_stats WHERE month_key = $1), 0),
				    total_participants = COALESCE((SELECT COUNT(*)::INT FROM fragment_investors_monthly_stats WHERE month_key = $1 AND (message_count > 0 OR boost_count > 0)), 0),
				    top_message_user_id = (SELECT user_id FROM fragment_investors_monthly_stats WHERE month_key = $1 AND message_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009 ORDER BY message_count DESC, user_id ASC LIMIT 1),
				    top_boost_user_id = (SELECT user_id FROM fragment_investors_monthly_stats WHERE month_key = $1 AND boost_count > 0 AND user_id NOT BETWEEN 888000001 AND 888000009 ORDER BY boost_count DESC, user_id ASC LIMIT 1)
				WHERE month_key = $1
			`, ps.monthKey)
			if err != nil {
				_ = tx.Rollback(ctx)
				continue
			}
		}

		if err := tx.Commit(ctx); err != nil {
			continue
		}

		// Load report data for prizes & announcements
		rep := FinalizedSeasonReport{
			MonthKey:          ps.monthKey,
			NeedsAnnouncement: ps.needsAnnounce,
		}
		_ = r.db.Pool.QueryRow(ctx, `
			SELECT total_messages, total_participants FROM fragment_investors_leaderboard_seasons WHERE month_key = $1
		`, ps.monthKey).Scan(&rep.TotalMessages, &rep.TotalParticipants)

		if msgLb, lErr := r.GetLeaderboard(ctx, "messages", ps.monthKey, 20, 0); lErr == nil && msgLb != nil {
			rep.TopMessages = append(append(append(rep.TopMessages, msgLb.Top3...), msgLb.Featured...), msgLb.Items...)
		}
		if boostLb, bErr := r.GetLeaderboard(ctx, "boosts", ps.monthKey, 10, 0); bErr == nil && boostLb != nil {
			rep.TopBoosts = append(append(append(rep.TopBoosts, boostLb.Top3...), boostLb.Featured...), boostLb.Items...)
		}
		reports = append(reports, rep)
	}

	// Carry active boosters cleanly into the new current month (with 0 messages so messages start fresh!)
	r.carryOverActiveBoostersToMonth(ctx, curMonth)

	return reports, nil
}

// MarkSeasonAnnounced stamps announced_at on a finalized season so rollover announcements never fire twice.
func (r *GroupLeaderboardRepo) MarkSeasonAnnounced(ctx context.Context, monthKey string) error {
	if r.db == nil || r.db.Pool == nil {
		return nil
	}
	_, err := r.db.Pool.Exec(ctx, `
		UPDATE fragment_investors_leaderboard_seasons SET announced_at = NOW() WHERE month_key = $1
	`, monthKey)
	return err
}

func (r *GroupLeaderboardRepo) carryOverActiveBoostersToMonth(ctx context.Context, monthKey string) {
	if r.db == nil || r.db.Pool == nil {
		return
	}
	_, _ = r.db.Pool.Exec(ctx, `
		INSERT INTO fragment_investors_monthly_stats (
			month_key, user_id, username, first_name, photo_url, message_count, boost_count, updated_at, created_at
		)
		SELECT
			$1, s.user_id, COALESCE(s.username, ''), COALESCE(s.first_name, ''), COALESCE(s.photo_url, ''),
			0, s.boost_count, NOW(), NOW()
		FROM fragment_investors_user_stats s
		WHERE s.boost_count > 0 AND s.user_id > 0 AND s.user_id NOT BETWEEN 888000001 AND 888000009
		ON CONFLICT (month_key, user_id) DO UPDATE SET
			boost_count = GREATEST(fragment_investors_monthly_stats.boost_count, EXCLUDED.boost_count),
			updated_at = NOW()
	`, monthKey)
}

type UserBoostTarget struct {
	UserID     int64
	Username   string
	FirstName  string
	BoostCount int
}

// GetUsersForBoostCheck returns users in the stats table for hourly boost checking
func (r *GroupLeaderboardRepo) GetUsersForBoostCheck(ctx context.Context, limit int) ([]UserBoostTarget, error) {
	if r.db == nil || r.db.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	if limit <= 0 {
		limit = 100
	}

	query := `
		SELECT
			COALESCE(u.telegram_id, s.user_id) as user_id,
			COALESCE(NULLIF(s.username, ''), NULLIF(u.username, ''), '') as username,
			COALESCE(NULLIF(s.first_name, ''), NULLIF(u.first_name, ''), '') as first_name,
			COALESCE(s.boost_count, 0) as boost_count
		FROM users u
		FULL OUTER JOIN fragment_investors_user_stats s ON u.telegram_id = s.user_id
		WHERE COALESCE(u.telegram_id, s.user_id) > 0
		  AND COALESCE(u.telegram_id, s.user_id) NOT BETWEEN 888000001 AND 888000009
		ORDER BY
			(CASE WHEN COALESCE(s.boost_count, 0) > 0 THEN 0 ELSE 1 END),
			COALESCE(s.last_boost_check_at, '1970-01-01'::timestamptz) ASC
		LIMIT $1`

	rows, err := r.db.Pool.Query(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []UserBoostTarget
	for rows.Next() {
		var t UserBoostTarget
		if err := rows.Scan(&t.UserID, &t.Username, &t.FirstName, &t.BoostCount); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// ProcessDailyBoostRewards finds all users with boost_count >= 2 who haven't received rewards in 24 hours,
// grants them boost_count / 2 credits, and records the reward timestamp.
func (r *GroupLeaderboardRepo) ProcessDailyBoostRewards(ctx context.Context, grantFn func(ctx context.Context, userID int64, credits int) error) (int, error) {
	if r.db == nil || r.db.Pool == nil {
		return 0, fmt.Errorf("database unavailable")
	}

	query := `
		SELECT user_id, boost_count
		FROM fragment_investors_user_stats
		WHERE boost_count >= 2
		  AND (last_boost_reward_at IS NULL OR last_boost_reward_at < NOW() - INTERVAL '24 hours')
		FOR UPDATE SKIP LOCKED`

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type rewardItem struct {
		userID  int64
		credits int
	}
	var toReward []rewardItem

	for rows.Next() {
		var uid int64
		var boosts int
		if err := rows.Scan(&uid, &boosts); err != nil {
			continue
		}
		credits := boosts / 2
		if credits > 0 {
			toReward = append(toReward, rewardItem{userID: uid, credits: credits})
		}
	}
	rows.Close()

	rewardedCount := 0
	for _, item := range toReward {
		if err := grantFn(ctx, item.userID, item.credits); err != nil {
			continue
		}
		_, _ = tx.Exec(ctx, `UPDATE fragment_investors_user_stats SET last_boost_reward_at = NOW(), updated_at = NOW() WHERE user_id = $1`, item.userID)
		rewardedCount++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	return rewardedCount, nil
}
