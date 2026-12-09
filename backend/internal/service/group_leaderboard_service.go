package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ifragment-backend/internal/client/telegram"
	"ifragment-backend/internal/config"
	"ifragment-backend/internal/i18n"
	"ifragment-backend/internal/repository"
	"ifragment-backend/internal/service/intelcredit"
)

type GroupLeaderboardService struct {
	repo               *repository.GroupLeaderboardRepo
	intelCreditService *intelcredit.IntelCreditService
	notifRepo          *repository.NotificationRepo
	settingsRepo       *repository.SettingsRepo
	cache              *repository.Cache
	tgClient           *telegram.BotAPIClient
	memMu              sync.Mutex
	boostMultipliers   map[int64]int
}

func NewGroupLeaderboardService(
	repo *repository.GroupLeaderboardRepo,
	intelCreditService *intelcredit.IntelCreditService,
	cache *repository.Cache,
) *GroupLeaderboardService {
	return &GroupLeaderboardService{
		repo:               repo,
		intelCreditService: intelCreditService,
		cache:              cache,
		boostMultipliers:   make(map[int64]int),
	}
}

func (s *GroupLeaderboardService) SetTelegramClient(client *telegram.BotAPIClient) {
	s.tgClient = client
}

func (s *GroupLeaderboardService) SetNotificationRepo(nr *repository.NotificationRepo) {
	s.notifRepo = nr
}

func (s *GroupLeaderboardService) SetSettingsRepo(sr *repository.SettingsRepo) {
	s.settingsRepo = sr
}

// InvalidateLeaderboardCache purges cached leaderboard standings for current month and all-time
func (s *GroupLeaderboardService) InvalidateLeaderboardCache(ctx context.Context) {
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		curMonth := repository.CurrentMonthKeyUTC()
		_ = s.cache.Client.Del(ctx,
			fmt.Sprintf("leaderboard:group:messages:%s:100", curMonth),
			fmt.Sprintf("leaderboard:group:boosts:%s:100", curMonth),
			fmt.Sprintf("leaderboard:group:messages:%s:50", curMonth),
			fmt.Sprintf("leaderboard:group:boosts:%s:50", curMonth),
			fmt.Sprintf("leaderboard:group:messages:%s:10", curMonth),
			fmt.Sprintf("leaderboard:group:boosts:%s:10", curMonth),
			"leaderboard:group:messages:all:100",
			"leaderboard:group:boosts:all:100",
			"leaderboard:group:messages:all:10",
			"leaderboard:group:boosts:all:10",
			"leaderboard:seasons:list",
		).Err()
	}
}

// ComputeBoostMultiplier calculates the active credit multiplier for a @FragmentInvestors booster
func ComputeBoostMultiplier(boostCount int) int {
	switch {
	case boostCount >= 4:
		return 3 // 3x Whale Booster Perk
	case boostCount >= 2:
		return 2 // 2x Twin Booster Perk
	default:
		return 1
	}
}

// GetUserBoostMultiplier returns the user's active boost multiplier (1x, 2x, or 3x)
func (s *GroupLeaderboardService) GetUserBoostMultiplier(ctx context.Context, userID int64) int {
	if userID <= 0 {
		return 1
	}
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		if val, err := s.cache.Client.Get(ctx, fmt.Sprintf("fi:boost_mult:%d", userID)).Int(); err == nil && val >= 1 {
			return val
		}
	}
	s.memMu.Lock()
	mult, ok := s.boostMultipliers[userID]
	s.memMu.Unlock()
	if ok && mult >= 1 {
		return mult
	}
	if s.repo != nil {
		if stats, err := s.repo.GetUserStats(ctx, "boosts", userID); err == nil && stats != nil {
			m := ComputeBoostMultiplier(stats.Score)
			s.setUserBoostMultiplier(ctx, userID, m)
			return m
		}
	}
	return 1
}

func (s *GroupLeaderboardService) setUserBoostMultiplier(ctx context.Context, userID int64, mult int) {
	if userID <= 0 {
		return
	}
	if mult <= 1 {
		s.memMu.Lock()
		delete(s.boostMultipliers, userID)
		s.memMu.Unlock()
		if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
			_ = s.cache.Client.Del(ctx, fmt.Sprintf("fi:boost_mult:%d", userID)).Err()
		}
		return
	}
	s.memMu.Lock()
	s.boostMultipliers[userID] = mult
	s.memMu.Unlock()
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		_ = s.cache.Client.Set(ctx, fmt.Sprintf("fi:boost_mult:%d", userID), strconv.Itoa(mult), 48*time.Hour).Err()
	}
}

// GetAvailableSeasons returns all recorded monthly leaderboard seasons (current + archived).
func (s *GroupLeaderboardService) GetAvailableSeasons(ctx context.Context) ([]repository.SeasonSummary, error) {
	if s.repo == nil {
		return []repository.SeasonSummary{}, nil
	}
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		if raw, err := s.cache.Client.Get(ctx, "leaderboard:seasons:list").Result(); err == nil && raw != "" {
			var cached []repository.SeasonSummary
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return cached, nil
			}
		}
	}
	seasons, err := s.repo.GetAvailableSeasons(ctx)
	if err != nil {
		return nil, err
	}
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		if data, mErr := json.Marshal(seasons); mErr == nil {
			_ = s.cache.Client.Set(ctx, "leaderboard:seasons:list", string(data), 120*time.Second).Err()
		}
	}
	return seasons, nil
}

// GetLeaderboard fetches the leaderboard for the requested rankType ("messages"|"boosts") and month ("YYYY-MM"|"previous"|"all"|"").
func (s *GroupLeaderboardService) GetLeaderboard(ctx context.Context, rankType string, monthParam string, limit int, currentUserID int64) (*repository.GroupLeaderboardResult, error) {
	if rankType != "boosts" {
		rankType = "messages"
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	resolvedMonth := repository.NormalizeMonthParam(monthParam)

	cacheKey := fmt.Sprintf("leaderboard:group:%s:%s:%d", rankType, resolvedMonth, limit)
	var baseRes *repository.GroupLeaderboardResult

	// 1. Try to read from DragonflyDB cache (<1ms response)
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		if cachedJSON, err := s.cache.Client.Get(ctx, cacheKey).Result(); err == nil && cachedJSON != "" {
			var cached repository.GroupLeaderboardResult
			if err := json.Unmarshal([]byte(cachedJSON), &cached); err == nil {
				baseRes = &cached
			}
		}
	}

	// 2. Query Database if cache miss
	if baseRes == nil {
		var err error
		baseRes, err = s.repo.GetLeaderboard(ctx, rankType, resolvedMonth, limit, 0)
		if err != nil {
			return nil, err
		}

		ttl := 120 * time.Second
		if resolvedMonth != "all" && resolvedMonth < repository.CurrentMonthKeyUTC() {
			ttl = 10 * time.Minute // Archived finalized months don't change
		}
		if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
			if data, err := json.Marshal(baseRes); err == nil {
				_ = s.cache.Client.Set(ctx, cacheKey, string(data), ttl).Err()
			}
		}
	}

	// 3. Prepare result copy for caller
	result := &repository.GroupLeaderboardResult{
		Type:              baseRes.Type,
		Month:             baseRes.Month,
		IsCurrentMonth:    baseRes.IsCurrentMonth,
		SeasonStatus:      baseRes.SeasonStatus,
		ResetsAt:          baseRes.ResetsAt,
		TotalParticipants: baseRes.TotalParticipants,
		TotalScore:        baseRes.TotalScore,
		AvailableMonths:   baseRes.AvailableMonths,
		Top3:              baseRes.Top3,
		Featured:          baseRes.Featured,
		Items:             baseRes.Items,
		MyStats: repository.UserLeaderboardStats{
			UserID:  currentUserID,
			RankStr: "100k+",
		},
	}

	// 4. Attach personal user rank and credits if authenticated
	if currentUserID > 0 {
		userStats, err := s.repo.GetUserStatsForMonth(ctx, rankType, resolvedMonth, currentUserID)
		if err == nil && userStats != nil {
			result.MyStats = *userStats
		}

		if s.intelCreditService != nil {
			bal, err := s.intelCreditService.GetBalance(ctx, currentUserID)
			if err == nil && bal != nil {
				result.MyStats.Credits = bal.Balance
			}
		}

		if rankType == "boosts" && result.IsCurrentMonth && s.tgClient != nil {
			go func(uid int64) {
				bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, _ = s.SyncUserBoosts(bgCtx, s.tgClient, "@FragmentInvestors", uid, "", "", "")
			}(currentUserID)
		}
	}

	return result, nil
}

// ComputeMessageRewardCredits calculates the unconditional credit reward for a message in @FragmentInvestors.
func (s *GroupLeaderboardService) ComputeMessageRewardCredits(ctx context.Context, userID int64, paidStarCount int) int {
	if userID <= 0 {
		return 0
	}
	mult := s.GetUserBoostMultiplier(ctx, userID)
	if mult < 1 {
		mult = 1
	}
	baseCredits := 1
	if paidStarCount > 1 {
		baseCredits = paidStarCount
	}
	return baseCredits * mult
}

// RecordGroupMessage records EVERY message sent in @FragmentInvestors and atomically grants Intel Credits.
func (s *GroupLeaderboardService) RecordGroupMessage(ctx context.Context, userID int64, username, firstName, photoURL, languageCode string, messageID int, rawText ...string) error {
	return s.RecordGroupMessageWithStars(ctx, userID, username, firstName, photoURL, languageCode, messageID, 0, rawText...)
}

// RecordGroupMessageWithStars records a message in @FragmentInvestors, grants expiring Intel Credits,
// updates current monthly season standings, and dispatches reward, milestone & rank-overtake alerts.
func (s *GroupLeaderboardService) RecordGroupMessageWithStars(ctx context.Context, userID int64, username, firstName, photoURL, languageCode string, messageID int, paidStarCount int, rawText ...string) error {
	if userID <= 0 {
		return nil
	}

	rewardCredits := s.ComputeMessageRewardCredits(ctx, userID, paidStarCount)
	if rewardCredits <= 0 {
		rewardCredits = 1
	}

	var monthlyCount int
	if s.repo != nil {
		cnt, err := s.repo.RecordGroupMessageWithCredits(ctx, userID, username, firstName, photoURL, languageCode, messageID, rewardCredits)
		if err != nil {
			slog.Error("failed to record group message in leaderboard repo", "user_id", userID, "error", err)
		} else {
			monthlyCount = cnt
		}
	}

	// Invalidate leaderboard cache so next request is immediately updated
	s.InvalidateLeaderboardCache(ctx)

	// Unconditionally grant Intel Credits with configured reward expiry window
	if s.intelCreditService != nil && messageID > 0 {
		refID := strconv.Itoa(messageID)
		expiryTS := s.intelCreditService.RewardExpiryTimestamp(ctx)
		rewardDays, _ := s.intelCreditService.GetExpiryPolicyDays(ctx)
		_, err := s.intelCreditService.GrantCredits(ctx, userID, "reward", rewardCredits, "group_message", refID, expiryTS)
		if err == nil {
			go s.sendCreditEarnedNotification(userID, "group_message", rewardCredits, rewardDays)
		} else {
			slog.Debug("group message credit grant result", "user_id", userID, "message_id", messageID, "error", err)
		}
	}

	// Trigger milestone & Top-10 rank overtake alerts asynchronously
	if s.repo != nil && monthlyCount > 0 {
		monthKey := repository.CurrentMonthKeyUTC()
		if isMonthlyMilestone(monthlyCount) {
			go s.sendMilestoneNotification(userID, monthKey, monthlyCount)
		}
		go s.checkAndNotifyRankOvertake(monthKey, userID, firstName, username, monthlyCount)
	}

	return nil
}

func isMonthlyMilestone(count int) bool {
	switch count {
	case 10, 50, 100, 250, 500, 1000:
		return true
	default:
		return false
	}
}

// UpdateUserBoostCount updates the user's active boost count and adjusts their active boost multiplier perk
func (s *GroupLeaderboardService) UpdateUserBoostCount(ctx context.Context, userID int64, username, firstName, photoURL string, boostCount int) error {
	if s.repo == nil {
		return nil
	}
	if boostCount < 0 {
		boostCount = 0
	}
	err := s.repo.UpdateUserBoostCount(ctx, userID, username, firstName, photoURL, boostCount)
	if err == nil {
		s.InvalidateLeaderboardCache(ctx)
		s.setUserBoostMultiplier(ctx, userID, ComputeBoostMultiplier(boostCount))
	}
	return err
}

// HandleRealtimeChatBoost processes a live chat_boost event for @FragmentInvestors,
// activates the user's boost multiplier, and immediately grants daily bonus credits if eligible.
func (s *GroupLeaderboardService) HandleRealtimeChatBoost(ctx context.Context, tgClient *telegram.BotAPIClient, chatID interface{}, userID int64, username, firstName string) {
	if userID <= 0 {
		return
	}
	boosts := 1
	if tgClient != nil && chatID != nil {
		if synced, err := s.SyncUserBoosts(ctx, tgClient, chatID, userID, username, firstName, ""); err == nil && synced > 0 {
			boosts = synced
		} else {
			_ = s.UpdateUserBoostCount(ctx, userID, username, firstName, "", 1)
		}
	} else {
		_ = s.UpdateUserBoostCount(ctx, userID, username, firstName, "", 1)
	}

	if s.intelCreditService != nil {
		today := time.Now().UTC().Format("2006-01-02")
		rewardCredits := boosts / 2
		if rewardCredits < 1 {
			rewardCredits = 1
		}
		ref := fmt.Sprintf("boost:%d:%s", userID, today)
		expiryTS := s.intelCreditService.RewardExpiryTimestamp(ctx)
		rewardDays, _ := s.intelCreditService.GetExpiryPolicyDays(ctx)
		if _, err := s.intelCreditService.GrantCredits(ctx, userID, "reward", rewardCredits, "daily_boost_reward", ref, expiryTS); err == nil {
			go s.sendCreditEarnedNotification(userID, "daily_boost_reward", rewardCredits, rewardDays)
		}
	}
}

// HandleRealtimeRemovedChatBoost processes a live removed_chat_boost event for @FragmentInvestors.
func (s *GroupLeaderboardService) HandleRealtimeRemovedChatBoost(ctx context.Context, tgClient *telegram.BotAPIClient, chatID interface{}, userID int64, username, firstName string) {
	if userID <= 0 {
		return
	}
	if tgClient != nil && chatID != nil {
		if synced, err := s.SyncUserBoosts(ctx, tgClient, chatID, userID, username, firstName, ""); err == nil {
			s.setUserBoostMultiplier(ctx, userID, ComputeBoostMultiplier(synced))
			return
		}
	}
	_ = s.UpdateUserBoostCount(ctx, userID, username, firstName, "", 0)
	s.setUserBoostMultiplier(ctx, userID, 1)
}

// SyncUserBoosts fetches live boosts from Telegram Bot API and updates local record
func (s *GroupLeaderboardService) SyncUserBoosts(ctx context.Context, tgClient *telegram.BotAPIClient, chatID interface{}, userID int64, username, firstName, photoURL string) (int, error) {
	if tgClient == nil || chatID == nil || userID <= 0 {
		return 0, fmt.Errorf("invalid arguments for boost sync")
	}

	boosts, err := tgClient.GetUserChatBoosts(ctx, chatID, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch user chat boosts: %w", err)
	}

	if photoURL == "" {
		if photoPath, pErr := tgClient.GetUserProfilePhotoURL(ctx, userID); pErr == nil && photoPath != "" {
			if strings.HasPrefix(photoPath, "http://") || strings.HasPrefix(photoPath, "https://") {
				photoURL = photoPath
			}
		}
	}

	if err := s.UpdateUserBoostCount(ctx, userID, username, firstName, photoURL, boosts); err != nil {
		return boosts, err
	}

	return boosts, nil
}

// SyncUserBoostsThrottled checks user's active boosts if not checked recently (30m)
func (s *GroupLeaderboardService) SyncUserBoostsThrottled(ctx context.Context, tgClient *telegram.BotAPIClient, chatID interface{}, userID int64, username, firstName, photoURL string) {
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		throttleKey := fmt.Sprintf("boost_check_throttle:%d", userID)
		if exists, _ := s.cache.Client.Exists(ctx, throttleKey).Result(); exists > 0 {
			return
		}
		_ = s.cache.Client.Set(ctx, throttleKey, "1", 30*time.Minute).Err()
	}
	_, _ = s.SyncUserBoosts(ctx, tgClient, chatID, userID, username, firstName, photoURL)
}

// RunHourlyBoostSyncAndRewards checks monthly season rollover, syncs boost counts, and grants 24h boost rewards.
func (s *GroupLeaderboardService) RunHourlyBoostSyncAndRewards(ctx context.Context, tgClient *telegram.BotAPIClient, chatID interface{}) error {
	if s.repo == nil {
		return nil
	}

	// 0. Check for monthly leaderboard rollover (auto-resets on 1st of month UTC, archives previous month, awards prizes & sends recaps)
	s.RunMonthlyRolloverCheck(ctx, tgClient, chatID)

	// 1. Sync boosts for group administrators and known users from Telegram if client available
	if tgClient != nil && chatID != nil {
		if admins, err := tgClient.GetChatAdministrators(ctx, chatID); err == nil {
			for _, adm := range admins {
				if adm.User.ID > 0 {
					boosts, bErr := tgClient.GetUserChatBoosts(ctx, chatID, adm.User.ID)
					if bErr == nil {
						photoURL := ""
						if photoPath, pErr := tgClient.GetUserProfilePhotoURL(ctx, adm.User.ID); pErr == nil && photoPath != "" {
							if strings.HasPrefix(photoPath, "http://") || strings.HasPrefix(photoPath, "https://") {
								photoURL = photoPath
							}
						}
						_ = s.UpdateUserBoostCount(ctx, adm.User.ID, adm.User.Username, adm.User.FirstName, photoURL, boosts)
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
		}

		targets, err := s.repo.GetUsersForBoostCheck(ctx, 100)
		if err == nil {
			for _, target := range targets {
				boosts, err := tgClient.GetUserChatBoosts(ctx, chatID, target.UserID)
				if err == nil {
					photoURL := ""
					if photoPath, pErr := tgClient.GetUserProfilePhotoURL(ctx, target.UserID); pErr == nil && photoPath != "" {
						if strings.HasPrefix(photoPath, "http://") || strings.HasPrefix(photoPath, "https://") {
							photoURL = photoPath
						}
					}
					_ = s.UpdateUserBoostCount(ctx, target.UserID, target.Username, target.FirstName, photoURL, boosts)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}

	// 2. Process daily boost rewards: 1 credit per 2 boosts every 24h (with automatic reward expiry)
	today := time.Now().UTC().Format("2006-01-02")
	rewardDays := config.Economics.RewardCreditExpiryDays
	if s.intelCreditService != nil {
		rewardDays, _ = s.intelCreditService.GetExpiryPolicyDays(ctx)
	}
	rewarded, err := s.repo.ProcessDailyBoostRewards(ctx, func(grantCtx context.Context, uid int64, credits int) error {
		if s.intelCreditService == nil || credits <= 0 {
			return nil
		}
		ref := fmt.Sprintf("boost:%d:%s", uid, today)
		expiryTS := s.intelCreditService.RewardExpiryTimestamp(grantCtx)
		_, grantErr := s.intelCreditService.GrantCredits(grantCtx, uid, "reward", credits, "daily_boost_reward", ref, expiryTS)
		if grantErr == nil {
			go s.sendCreditEarnedNotification(uid, "daily_boost_reward", credits, rewardDays)
		}
		return grantErr
	})

	if err != nil {
		slog.Error("failed processing daily boost rewards", "error", err)
		return err
	}

	if rewarded > 0 {
		slog.Info("processed daily boost rewards successfully", "rewarded_users", rewarded)
	}

	return nil
}

func (s *GroupLeaderboardService) resolvePodiumPrizes(ctx context.Context) (bool, [3]int) {
	enabled := true
	prizes := [3]int{
		config.Economics.LeaderboardPrize1st,
		config.Economics.LeaderboardPrize2nd,
		config.Economics.LeaderboardPrize3rd,
	}
	if s.settingsRepo != nil {
		if sys, err := s.settingsRepo.GetSystemSettings(ctx); err == nil && sys != nil {
			if sys.MonthlyPrizesEnabled != nil {
				enabled = *sys.MonthlyPrizesEnabled
			}
			if sys.LeaderboardPrize1st > 0 {
				prizes[0] = sys.LeaderboardPrize1st
			}
			if sys.LeaderboardPrize2nd > 0 {
				prizes[1] = sys.LeaderboardPrize2nd
			}
			if sys.LeaderboardPrize3rd > 0 {
				prizes[2] = sys.LeaderboardPrize3rd
			}
		}
	}
	return enabled, prizes
}

// RunMonthlyRolloverCheck finalizes any completed past month, awards Top-3 podium credit prizes,
// sends localized monthly recap DMs to top participants, and announces the winners & fresh season reset.
func (s *GroupLeaderboardService) RunMonthlyRolloverCheck(ctx context.Context, tgClient *telegram.BotAPIClient, announceChatID interface{}) {
	if s.repo == nil {
		return
	}
	reports, err := s.repo.FinalizePastSeasons(ctx)
	if err != nil {
		slog.Error("RunMonthlyRolloverCheck: failed finalizing past seasons", "error", err)
		return
	}
	if len(reports) == 0 {
		return
	}

	s.InvalidateLeaderboardCache(ctx)
	client := tgClient
	if client == nil {
		client = s.resolveTelegramClient()
	}
	prizesEnabled, podiumPrizes := s.resolvePodiumPrizes(ctx)
	newMonth := repository.CurrentMonthKeyUTC()
	miniAppLeaderboardURL := s.resolveMiniAppLeaderboardURL()

	for _, rep := range reports {
		if !rep.NeedsAnnouncement {
			continue
		}
		slog.Info("Finalizing monthly leaderboard season", "month", rep.MonthKey, "participants", rep.TotalParticipants, "messages", rep.TotalMessages)

		// 1. Award Top-3 Podium Bonus Credits (idempotent via unique (source, reference_id))
		awardedPrizes := make(map[int64]int)
		if prizesEnabled && s.intelCreditService != nil {
			expiryTS := s.intelCreditService.RewardExpiryTimestamp(ctx)
			for i := 0; i < len(rep.TopMessages) && i < 3; i++ {
				winner := rep.TopMessages[i]
				prize := podiumPrizes[i]
				if winner.UserID <= 0 || prize <= 0 {
					continue
				}
				ref := fmt.Sprintf("season_prize:%s:messages:rank%d", rep.MonthKey, i+1)
				if _, gErr := s.intelCreditService.GrantCredits(ctx, winner.UserID, "reward", prize, "season_prize", ref, expiryTS); gErr == nil {
					awardedPrizes[winner.UserID] = prize
				}
			}
		}

		// 2. Send Personalized Monthly Recap DMs to Top 20 Participants
		rewardDays := config.Economics.RewardCreditExpiryDays
		if s.intelCreditService != nil {
			rewardDays, _ = s.intelCreditService.GetExpiryPolicyDays(ctx)
		}
		for _, entry := range rep.TopMessages {
			if entry.UserID <= 0 {
				continue
			}
			s.sendMonthlyRecapDM(ctx, client, entry, rep.MonthKey, newMonth, awardedPrizes[entry.UserID], rewardDays, miniAppLeaderboardURL)
			time.Sleep(45 * time.Millisecond)
		}

		// 3. Post Monthly Champions & Fresh Reset Announcement to Group (only if there were participants)
		if client != nil && announceChatID != nil && len(rep.TopMessages) > 0 {
			s.postMonthlyChampionsGroupAnnouncement(ctx, client, announceChatID, rep, newMonth, prizesEnabled, podiumPrizes, miniAppLeaderboardURL)
		}

		_ = s.repo.MarkSeasonAnnounced(ctx, rep.MonthKey)
	}
}

func (s *GroupLeaderboardService) sendMonthlyRecapDM(
	ctx context.Context,
	client *telegram.BotAPIClient,
	entry repository.LeaderboardEntry,
	closedMonth, newMonth string,
	prizeCredits, rewardDays int,
	leaderboardURL string,
) {
	lang := "en"
	if s.repo != nil {
		lang = i18n.DetectLanguage(s.repo.GetUserLanguage(ctx, entry.UserID))
	}

	var text, title, body string
	category := "season_recap"
	if prizeCredits > 0 {
		category = "season_prize"
		text = i18n.T(lang, "leaderboard_notif.season_winner_dm", map[string]interface{}{
			"month":     closedMonth,
			"new_month": newMonth,
			"rank":      entry.Rank,
			"score":     entry.Score,
			"prize":     prizeCredits,
			"days":      rewardDays,
		})
		title = i18n.T(lang, "leaderboard_notif.inapp_winner_title", map[string]interface{}{
			"month": closedMonth,
			"rank":  entry.Rank,
		})
		body = i18n.T(lang, "leaderboard_notif.inapp_winner_body", map[string]interface{}{
			"prize": prizeCredits,
			"score": entry.Score,
		})
	} else {
		text = i18n.T(lang, "leaderboard_notif.season_recap_dm", map[string]interface{}{
			"month":     closedMonth,
			"new_month": newMonth,
			"rank":      entry.Rank,
			"score":     entry.Score,
		})
		title = i18n.T(lang, "leaderboard_notif.inapp_recap_title", map[string]interface{}{
			"month": closedMonth,
		})
		body = i18n.T(lang, "leaderboard_notif.inapp_recap_body", map[string]interface{}{
			"rank":  entry.Rank,
			"score": entry.Score,
		})
	}

	shouldDM := s.notifRepo == nil || s.notifRepo.ShouldSendDM(ctx, entry.UserID, category)
	dmSent := false
	if shouldDM && client != nil {
		markup := map[string]interface{}{
			"inline_keyboard": [][]map[string]interface{}{
				{
					{"text": i18n.T(lang, "leaderboard_notif.btn_view_archive"), "callback_data": fmt.Sprintf("lb:messages:%s", closedMonth)},
					{"text": i18n.T(lang, "leaderboard_notif.btn_open_leaderboard"), "url": leaderboardURL},
				},
			},
		}
		dmCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if _, err := client.SendMessageWithMarkup(dmCtx, entry.UserID, text, markup, nil); err == nil {
			dmSent = true
		}
		cancel()
	}

	if s.notifRepo != nil {
		dedup := fmt.Sprintf("season_recap:%s:%d", closedMonth, entry.UserID)
		_, _ = s.notifRepo.RecordNotification(ctx, entry.UserID, category, title, body, "/leaderboard", dedup, dmSent)
	}
}

func (s *GroupLeaderboardService) postMonthlyChampionsGroupAnnouncement(
	ctx context.Context,
	client *telegram.BotAPIClient,
	chatID interface{},
	rep repository.FinalizedSeasonReport,
	newMonth string,
	prizesEnabled bool,
	podiumPrizes [3]int,
	leaderboardURL string,
) {
	medals := []string{"🥇", "🥈", "🥉"}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🏆 <b>@FragmentInvestors Monthly Champions — %s</b>\n\n", telegram.EscapeHTML(rep.MonthKey)))
	sb.WriteString("<blockquote>")
	for i := 0; i < len(rep.TopMessages) && i < 3; i++ {
		e := rep.TopMessages[i]
		name := telegram.EscapeHTML(e.FirstName)
		if e.Username != "" {
			name = "@" + telegram.EscapeHTML(strings.TrimPrefix(e.Username, "@"))
		} else if name == "" {
			name = fmt.Sprintf("Member #%d", e.UserID)
		}
		prizeStr := ""
		if prizesEnabled && podiumPrizes[i] > 0 {
			prizeStr = fmt.Sprintf(" · <b>+%d Credits</b>", podiumPrizes[i])
		}
		sb.WriteString(fmt.Sprintf("%s <b>%s</b> — <code>%d msgs</code>%s\n", medals[i], name, e.Score, prizeStr))
	}
	sb.WriteString("</blockquote>\n")
	sb.WriteString(fmt.Sprintf("📊 <b>Total Season Activity:</b> <code>%d</code> messages by <code>%d</code> active members.\n\n", rep.TotalMessages, rep.TotalParticipants))
	sb.WriteString(fmt.Sprintf("🚀 <b>%s Season is LIVE!</b> The monthly leaderboard has officially reset to <b>0</b>. Previous month results remain permanently archived in the Mini App &amp; <code>/leaderboard</code>.", telegram.EscapeHTML(newMonth)))

	markup := map[string]interface{}{
		"inline_keyboard": [][]map[string]interface{}{
			{
				{"text": "🏆 Open Monthly Leaderboard", "url": leaderboardURL},
			},
		},
	}
	var targetChatID int64 = -1001972125896
	switch v := chatID.(type) {
	case int64:
		if v != 0 {
			targetChatID = v
		}
	case int:
		if v != 0 {
			targetChatID = int64(v)
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && parsed != 0 {
			targetChatID = parsed
		}
	}
	if envChat := strings.TrimSpace(os.Getenv("FRAGMENT_INVESTORS_CHAT_ID")); envChat != "" {
		if parsed, err := strconv.ParseInt(envChat, 10, 64); err == nil && parsed != 0 {
			targetChatID = parsed
		}
	}

	annCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, _ = client.SendMessageWithMarkup(annCtx, targetChatID, sb.String(), markup, nil)
}

func (s *GroupLeaderboardService) checkAndNotifyRankOvertake(monthKey string, passerID int64, passerFirstName, passerUsername string, newScore int) {
	if s.repo == nil || passerID <= 0 || newScore <= 1 {
		return
	}
	bgCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	victim, passerRank, err := s.repo.FindOvertakenTop10User(bgCtx, monthKey, passerID, newScore)
	if err != nil || victim == nil || victim.UserID <= 0 || victim.UserID == passerID {
		return
	}

	// Throttle rank-overtake alerts per victim to at most once every 6 hours so it stays motivating, never spammy
	if s.cache != nil && s.cache.Client != nil && !s.cache.IsQuotaExceeded() {
		tKey := fmt.Sprintf("notif:overtake:%s:%d", monthKey, victim.UserID)
		ok, _ := s.cache.Client.SetNX(bgCtx, tKey, "1", 6*time.Hour).Result()
		if !ok {
			return
		}
	}

	lang := i18n.DetectLanguage(s.repo.GetUserLanguage(bgCtx, victim.UserID))
	passerDisplay := strings.TrimSpace(passerFirstName)
	if passerUsername != "" {
		passerDisplay = "@" + strings.TrimPrefix(passerUsername, "@")
	}
	if passerDisplay == "" {
		passerDisplay = "A member"
	}

	text := i18n.T(lang, "leaderboard_notif.rank_overtaken_dm", map[string]interface{}{
		"passer":   telegram.EscapeHTML(passerDisplay),
		"old_rank": passerRank,
		"new_rank": victim.NewRank,
		"month":    monthKey,
	})
	title := i18n.T(lang, "leaderboard_notif.inapp_overtake_title", map[string]interface{}{
		"rank": passerRank,
	})
	body := i18n.T(lang, "leaderboard_notif.inapp_overtake_body", map[string]interface{}{
		"passer":   passerDisplay,
		"new_rank": victim.NewRank,
	})

	shouldDM := s.notifRepo == nil || s.notifRepo.ShouldSendDM(bgCtx, victim.UserID, "rank_overtake")
	dmSent := false
	if shouldDM {
		if client := s.resolveTelegramClient(); client != nil {
			markup := map[string]interface{}{
				"inline_keyboard": [][]map[string]interface{}{
					{
						{"text": i18n.T(lang, "leaderboard_notif.btn_reclaim_spot"), "url": "https://t.me/FragmentInvestors"},
					},
					{
						{"text": i18n.T(lang, "leaderboard_notif.btn_open_leaderboard"), "url": s.resolveMiniAppLeaderboardURL()},
						{"text": i18n.T(lang, "leaderboard_notif.btn_mute_rank"), "callback_data": "notif:toggle:mute_rank"},
					},
				},
			}
			if _, sendErr := client.SendMessageWithMarkup(bgCtx, victim.UserID, text, markup, nil); sendErr == nil {
				dmSent = true
			}
		}
	}

	if s.notifRepo != nil {
		dedup := fmt.Sprintf("overtake:%s:%d:%s", monthKey, victim.UserID, time.Now().UTC().Format("2006-01-02-15"))
		_, _ = s.notifRepo.RecordNotification(bgCtx, victim.UserID, "rank_overtake", title, body, "/leaderboard", dedup, dmSent)
	}
}

func (s *GroupLeaderboardService) sendMilestoneNotification(userID int64, monthKey string, count int) {
	if userID <= 0 {
		return
	}
	bgCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	lang := "en"
	if s.repo != nil {
		lang = i18n.DetectLanguage(s.repo.GetUserLanguage(bgCtx, userID))
	}

	text := i18n.T(lang, "leaderboard_notif.milestone_dm", map[string]interface{}{
		"count": count,
		"month": monthKey,
	})
	title := i18n.T(lang, "leaderboard_notif.inapp_milestone_title", map[string]interface{}{
		"count": count,
	})
	body := i18n.T(lang, "leaderboard_notif.inapp_milestone_body", map[string]interface{}{
		"count": count,
		"month": monthKey,
	})

	shouldDM := s.notifRepo == nil || s.notifRepo.ShouldSendDM(bgCtx, userID, "milestone")
	dmSent := false
	if shouldDM {
		if client := s.resolveTelegramClient(); client != nil {
			markup := map[string]interface{}{
				"inline_keyboard": [][]map[string]interface{}{
					{
						{"text": i18n.T(lang, "leaderboard_notif.btn_open_leaderboard"), "url": s.resolveMiniAppLeaderboardURL()},
					},
				},
			}
			if _, err := client.SendMessageWithMarkup(bgCtx, userID, text, markup, nil); err == nil {
				dmSent = true
			}
		}
	}

	if s.notifRepo != nil {
		dedup := fmt.Sprintf("milestone:%s:%d:%d", monthKey, userID, count)
		_, _ = s.notifRepo.RecordNotification(bgCtx, userID, "milestone", title, body, "/leaderboard", dedup, dmSent)
	}
}

func (s *GroupLeaderboardService) resolveTelegramClient() *telegram.BotAPIClient {
	if s.tgClient != nil {
		return s.tgClient
	}
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	if botToken == "" {
		botToken = os.Getenv("BOT_TOKEN")
	}
	if botToken == "" {
		return nil
	}
	return telegram.NewBotAPIClient(botToken)
}

func (s *GroupLeaderboardService) resolveMiniAppURL() string {
	u := os.Getenv("MINI_APP_URL")
	if u == "" {
		u = "https://t.me/iFragmentBot/iFragment"
	}
	return u
}

func (s *GroupLeaderboardService) resolveMiniAppLeaderboardURL() string {
	base := s.resolveMiniAppURL()
	if strings.Contains(base, "?") {
		return base + "&startapp=leaderboard"
	}
	return base + "?startapp=leaderboard"
}

// sendCreditEarnedNotification dispatches a multilingual Telegram DM + logs in-app notification
// including credit expiration validity so users always know to spend their earned credits on time.
func (s *GroupLeaderboardService) sendCreditEarnedNotification(userID int64, rewardType string, rewardAmount int, expiryDays int) {
	if userID <= 0 || rewardAmount <= 0 {
		return
	}
	if expiryDays <= 0 {
		expiryDays = config.Economics.RewardCreditExpiryDays
	}

	bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lang := "en"
	if s.repo != nil {
		rawLang := s.repo.GetUserLanguage(bgCtx, userID)
		lang = i18n.DetectLanguage(rawLang)
	}

	currentBalance := rewardAmount
	if s.intelCreditService != nil {
		if bal, bErr := s.intelCreditService.GetBalance(bgCtx, userID); bErr == nil && bal != nil {
			currentBalance = bal.Balance
		}
	}

	textKey := "reward_notification.group_message_text"
	if rewardType == "daily_boost_reward" {
		textKey = "reward_notification.group_boost_text"
	}

	text := i18n.T(lang, textKey, map[string]interface{}{
		"group":   "FragmentInvestors",
		"reward":  rewardAmount,
		"credits": currentBalance,
	})
	if expiryDays > 0 {
		expiryNote := i18n.T(lang, "credit_expiry.earned_expiry_note", map[string]interface{}{
			"days": expiryDays,
		})
		if expiryNote != "" && expiryNote != "credit_expiry.earned_expiry_note" {
			text += "\n" + expiryNote
		}
	}

	shouldDM := s.notifRepo == nil || s.notifRepo.ShouldSendDM(bgCtx, userID, "credit_earned")
	dmSent := false

	if shouldDM {
		btnText := i18n.T(lang, "reward_notification.btn_open_app")
		markup := map[string]interface{}{
			"inline_keyboard": [][]map[string]interface{}{
				{
					{"text": btnText, "url": s.resolveMiniAppURL()},
				},
			},
		}
		if client := s.resolveTelegramClient(); client != nil {
			if _, err := client.SendMessageWithMarkup(bgCtx, userID, text, markup, nil); err != nil {
				slog.Debug("Failed to deliver credit reward DM to user", "user_id", userID, "reward_type", rewardType, "error", err)
			} else {
				dmSent = true
				slog.Info("Successfully delivered credit reward DM to user", "user_id", userID, "reward_type", rewardType, "lang", lang)
			}
		}
	}

	if s.notifRepo != nil {
		inAppTitle := i18n.T(lang, "credit_expiry.inapp_earned_title", map[string]interface{}{
			"reward": rewardAmount,
		})
		inAppBody := i18n.T(lang, "credit_expiry.inapp_earned_body", map[string]interface{}{
			"reward":  rewardAmount,
			"credits": currentBalance,
			"days":    expiryDays,
		})
		_, _ = s.notifRepo.RecordNotification(bgCtx, userID, "credit_earned", inAppTitle, inAppBody, "/profile", "", dmSent)
	}
}
