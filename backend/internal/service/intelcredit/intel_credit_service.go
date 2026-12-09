package intelcredit

import (
	"context"
	"time"

	"ifragment-backend/internal/config"
	"ifragment-backend/internal/repository"

	"github.com/google/uuid"
)

type IntelCreditService struct {
	repo         *repository.IntelCreditRepo
	settingsRepo *repository.SettingsRepo
}

// DB exposes the underlying database handle for store operations.
func (s *IntelCreditService) DB() *repository.Database { return s.repo.DB() }

func NewIntelCreditService(db *repository.Database) *IntelCreditService {
	return &IntelCreditService{
		repo: repository.NewIntelCreditRepo(db),
	}
}

func (s *IntelCreditService) SetSettingsRepo(sr *repository.SettingsRepo) {
	s.settingsRepo = sr
}

// GetExpiryPolicyDays returns the active runtime expiry windows (rewardDays, purchasedDays),
// checking Owner Panel SystemSettings first and falling back to config.Economics defaults.
func (s *IntelCreditService) GetExpiryPolicyDays(ctx context.Context) (int, int) {
	rewardDays := config.Economics.RewardCreditExpiryDays
	purchasedDays := config.Economics.CreditBatchExpiryDays
	if s.settingsRepo != nil {
		if sys, err := s.settingsRepo.GetSystemSettings(ctx); err == nil && sys != nil {
			if sys.RewardCreditExpiryDays > 0 {
				rewardDays = sys.RewardCreditExpiryDays
			}
			if sys.PurchasedCreditExpiryDays > 0 {
				purchasedDays = sys.PurchasedCreditExpiryDays
			}
		}
	}
	return rewardDays, purchasedDays
}

// RewardExpiryTimestamp returns the computed expiresAt for a newly earned reward credit batch.
func (s *IntelCreditService) RewardExpiryTimestamp(ctx context.Context) *time.Time {
	rewardDays, _ := s.GetExpiryPolicyDays(ctx)
	return config.RewardCreditExpiry(rewardDays)
}

// PurchasedExpiryTimestamp returns the computed expiresAt for a newly purchased/admin credit batch.
func (s *IntelCreditService) PurchasedExpiryTimestamp(ctx context.Context) *time.Time {
	_, purchasedDays := s.GetExpiryPolicyDays(ctx)
	return config.PurchasedCreditExpiry(purchasedDays)
}

func (s *IntelCreditService) GetBalance(ctx context.Context, userID int64) (*repository.IntelCreditBalance, error) {
	bal, err := s.repo.GetUserBalance(ctx, userID)
	if err != nil || bal == nil {
		return bal, err
	}
	rewardDays, purchasedDays := s.GetExpiryPolicyDays(ctx)
	bal.RewardExpiryDays = rewardDays
	bal.PurchasedExpiryDays = purchasedDays
	return bal, nil
}

func (s *IntelCreditService) GetCreditHistory(ctx context.Context, userID int64, limit int) ([]repository.IntelCreditLedgerItem, error) {
	return s.repo.GetCreditHistory(ctx, userID, limit)
}

func (s *IntelCreditService) ConsumeCredit(ctx context.Context, userID int64, reason, entity, idemKey string) (int, bool, error) {
	return s.repo.ConsumeCreditFIFO(ctx, userID, reason, entity, idemKey)
}

func (s *IntelCreditService) ConsumeCreditsBatch(ctx context.Context, userID int64, amount int, reason, entity, idemKey string) (int, error) {
	return s.repo.ConsumeCreditsBatch(ctx, userID, amount, reason, entity, idemKey)
}

func (s *IntelCreditService) GrantCredits(ctx context.Context, userID int64, kind string, amount int, source, referenceID string, expiresAt *time.Time) (uuid.UUID, error) {
	if expiresAt == nil {
		if kind == "purchased" || kind == "admin_grant" || source == "stars_pack" || source == "coins_exchange" || source == "owner_panel" {
			expiresAt = s.PurchasedExpiryTimestamp(ctx)
		} else {
			expiresAt = s.RewardExpiryTimestamp(ctx)
		}
	}
	return s.repo.GrantCredits(ctx, userID, kind, amount, source, referenceID, expiresAt)
}

func (s *IntelCreditService) RefundCredit(ctx context.Context, userID int64, reason, entity string) error {
	return s.repo.RefundCredit(ctx, userID, reason, entity)
}

func (s *IntelCreditService) SweepExpiredBatches(ctx context.Context) ([]repository.ExpiredCreditUserSummary, error) {
	return s.repo.SweepExpiredCreditBatches(ctx)
}

func (s *IntelCreditService) FindAndMarkExpiringBatches(ctx context.Context, stage string) ([]repository.ExpiringCreditWarning, error) {
	return s.repo.FindAndMarkExpiringBatches(ctx, stage)
}
