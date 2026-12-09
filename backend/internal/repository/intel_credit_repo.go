package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"ifragment-backend/internal/config"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrInsufficientIntelCredits = errors.New("insufficient intel credits")
	ErrDuplicateIdempotencyKey  = errors.New("duplicate idempotency key")
)

type IntelCreditRepo struct {
	db *Database
}

func NewIntelCreditRepo(db *Database) *IntelCreditRepo {
	return &IntelCreditRepo{db: db}
}

type IntelCreditBatchSummary struct {
	ID        uuid.UUID  `json:"id"`
	Kind      string     `json:"kind"`
	Source    string     `json:"source"`
	Amount    int        `json:"amount"`
	Remaining int        `json:"remaining"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	HoursLeft int        `json:"hours_left"`
}

type IntelCreditBalance struct {
	Balance               int                       `json:"balance"`
	NextExpiry            *time.Time                `json:"next_expiry"`
	NextExpiryAmount      int                       `json:"next_expiry_amount"`
	ExpiringSoonAmount    int                       `json:"expiring_soon_amount"`    // expiring within 72h
	Expiring24hAmount     int                       `json:"expiring_24h_amount"`     // expiring within 24h
	RecentlyExpiredAmount int                       `json:"recently_expired_amount"` // expired in last 30d
	LastExpiredAt         *time.Time                `json:"last_expired_at,omitempty"`
	RewardExpiryDays      int                       `json:"reward_expiry_days"`
	PurchasedExpiryDays   int                       `json:"purchased_expiry_days"`
	Batches               []IntelCreditBatchSummary `json:"batches"`
}

type IntelCreditLedgerItem struct {
	ID        int64     `json:"id"`
	Delta     int       `json:"delta"`
	Reason    string    `json:"reason"`
	Entity    string    `json:"entity"`
	CreatedAt time.Time `json:"created_at"`
}

type ExpiredCreditUserSummary struct {
	UserID           int64
	ExpiredTotal     int
	RemainingBalance int
	BatchCount       int
}

type ExpiringCreditWarning struct {
	UserID         int64
	Stage          string // "6h", "24h", "72h"
	ExpiringAmount int
	TotalBalance   int
	EarliestExpiry time.Time
	HoursLeft      int
}

type IntelCreditBatch struct {
	ID          uuid.UUID  `json:"id"`
	UserID      int64      `json:"user_id"`
	Kind        string     `json:"kind"`
	Amount      int        `json:"amount"`
	Remaining   int        `json:"remaining"`
	Source      string     `json:"source"`
	ReferenceID *string    `json:"reference_id"`
	ExpiresAt   *time.Time `json:"expires_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

// GetUserBalance calculates the active remaining credit balance, nearest expiration date,
// upcoming expiry buckets (24h / 72h), recently expired credits, and active FIFO batch list.
func (r *IntelCreditRepo) GetUserBalance(ctx context.Context, userID int64) (*IntelCreditBalance, error) {
	bal := &IntelCreditBalance{
		Balance:             0,
		NextExpiry:          nil,
		RewardExpiryDays:    config.Economics.RewardCreditExpiryDays,
		PurchasedExpiryDays: config.Economics.CreditBatchExpiryDays,
		Batches:             make([]IntelCreditBatchSummary, 0),
	}
	if r.db == nil || r.db.Pool == nil {
		return bal, nil
	}

	query := `
		SELECT
			COALESCE(SUM(remaining), 0)::INT AS total_balance,
			MIN(expires_at) FILTER (WHERE expires_at > now()) AS next_expiry,
			COALESCE(SUM(remaining) FILTER (WHERE expires_at > now() AND expires_at <= now() + INTERVAL '72 hours'), 0)::INT AS expiring_72h,
			COALESCE(SUM(remaining) FILTER (WHERE expires_at > now() AND expires_at <= now() + INTERVAL '24 hours'), 0)::INT AS expiring_24h
		FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())`

	err := r.db.Pool.QueryRow(ctx, query, userID).Scan(
		&bal.Balance, &bal.NextExpiry, &bal.ExpiringSoonAmount, &bal.Expiring24hAmount,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user credit balance: %w", err)
	}

	// Count credits expiring within 24h of the earliest expiring batch (the soonest wave)
	if bal.NextExpiry != nil {
		_ = r.db.Pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(remaining), 0)::INT
			FROM intel_credit_batches
			WHERE user_id = $1 AND remaining > 0
			  AND expires_at >= $2 AND expires_at <= ($2 + INTERVAL '24 hours')
		`, userID, *bal.NextExpiry).Scan(&bal.NextExpiryAmount)
	}

	// Recently expired credits in last 30 days (safe if migration 000110 columns exist)
	_ = r.db.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(expired_amount), 0)::INT, MAX(expired_at)
		FROM intel_credit_batches
		WHERE user_id = $1 AND expired_amount > 0 AND expired_at >= now() - INTERVAL '30 days'
	`, userID).Scan(&bal.RecentlyExpiredAmount, &bal.LastExpiredAt)

	// Load active batches ordered FIFO (soonest expiring first)
	rows, err := r.db.Pool.Query(ctx, `
		SELECT id, kind, source, amount, remaining, expires_at, created_at
		FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
		ORDER BY expires_at ASC NULLS LAST, created_at ASC
		LIMIT 20
	`, userID)
	if err == nil {
		defer rows.Close()
		now := time.Now().UTC()
		for rows.Next() {
			var b IntelCreditBatchSummary
			if scanErr := rows.Scan(&b.ID, &b.Kind, &b.Source, &b.Amount, &b.Remaining, &b.ExpiresAt, &b.CreatedAt); scanErr == nil {
				if b.ExpiresAt != nil {
					hrs := int(math.Ceil(b.ExpiresAt.Sub(now).Hours()))
					if hrs < 1 {
						hrs = 1
					}
					b.HoursLeft = hrs
				}
				bal.Batches = append(bal.Batches, b)
			}
		}
	}

	return bal, nil
}

// ConsumeCreditFIFO performs an atomic FIFO credit deduction with strict row locking and idempotency protection.
// It returns (remainingBalance, isDuplicate, error).
func (r *IntelCreditRepo) ConsumeCreditFIFO(ctx context.Context, userID int64, reason, entity, idemKey string) (int, bool, error) {
	if r.db == nil || r.db.Pool == nil {
		return 0, false, fmt.Errorf("database unavailable")
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	bal, isDuplicate, err := r.ConsumeCreditFIFOTx(ctx, tx, userID, reason, entity, idemKey)
	if err != nil {
		return 0, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, false, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return bal, isDuplicate, nil
}

// ConsumeCreditFIFOTx performs FIFO credit deduction within an existing transaction.
// It returns (remainingBalance, isDuplicate, error). If the idemKey was already recorded,
// it returns isDuplicate = true without deducting further credits.
func (r *IntelCreditRepo) ConsumeCreditFIFOTx(ctx context.Context, tx pgx.Tx, userID int64, reason, entity, idemKey string) (int, bool, error) {
	// 1. Check idempotency key if provided
	if idemKey != "" {
		var existingID int64
		err := tx.QueryRow(ctx, `SELECT id FROM intel_credit_ledger WHERE idem_key = $1`, idemKey).Scan(&existingID)
		if err == nil {
			// Idempotent duplicate: fetch current balance and return without duplicate deduction
			var bal int
			_ = tx.QueryRow(ctx, `
				SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
				WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
			`, userID).Scan(&bal)
			return bal, true, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, fmt.Errorf("idempotency check error: %w", err)
		}
	}

	// 2. Select earliest expiring batch with remaining > 0 FOR UPDATE
	querySelect := `
		WITH target AS (
			SELECT id FROM intel_credit_batches
			WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
			ORDER BY expires_at NULLS LAST, created_at ASC
			LIMIT 1 FOR UPDATE
		)
		UPDATE intel_credit_batches b
		SET remaining = b.remaining - 1
		FROM target
		WHERE b.id = target.id
		RETURNING b.id, b.remaining`

	var batchID uuid.UUID
	var batchRemaining int
	err := tx.QueryRow(ctx, querySelect, userID).Scan(&batchID, &batchRemaining)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, ErrInsufficientIntelCredits
		}
		return 0, false, fmt.Errorf("failed to deduct intel credit: %w", err)
	}

	// 3. Record entry into ledger
	queryLedger := `
		INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, idem_key, created_at)
		VALUES ($1, -1, $2, $3, $4, $5, now())`

	var idemVal *string
	if idemKey != "" {
		idemVal = &idemKey
	}

	_, err = tx.Exec(ctx, queryLedger, userID, reason, entity, batchID, idemVal)
	if err != nil {
		return 0, false, fmt.Errorf("failed to insert ledger entry: %w", err)
	}

	// 4. Calculate total remaining balance
	var totalRemaining int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
	`, userID).Scan(&totalRemaining)
	if err != nil {
		return 0, false, fmt.Errorf("failed to fetch updated balance: %w", err)
	}

	return totalRemaining, false, nil
}

// ConsumeCreditsBatchTx performs an atomic FIFO multi-credit deduction on an existing transaction.
func (r *IntelCreditRepo) ConsumeCreditsBatchTx(ctx context.Context, tx pgx.Tx, userID int64, amount int, reason, entity, idemKey string) (int, error) {
	if amount <= 0 {
		return 0, fmt.Errorf("credit amount must be positive")
	}

	// 1. Check idempotency key if provided
	if idemKey != "" {
		var existingID int64
		err := tx.QueryRow(ctx, `SELECT id FROM intel_credit_ledger WHERE idem_key = $1`, idemKey).Scan(&existingID)
		if err == nil {
			var bal int
			_ = tx.QueryRow(ctx, `
				SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
				WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
			`, userID).Scan(&bal)
			return bal, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("idempotency check error: %w", err)
		}
	}

	// 2. Check total available balance first
	var totalAvailable int
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
	`, userID).Scan(&totalAvailable)
	if err != nil || totalAvailable < amount {
		return 0, ErrInsufficientIntelCredits
	}

	// 3. Select and lock batches FIFO
	rows, err := tx.Query(ctx, `
		SELECT id, remaining FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
		ORDER BY expires_at NULLS LAST, created_at ASC
		FOR UPDATE
	`, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to query batches: %w", err)
	}

	type deduction struct {
		id  uuid.UUID
		amt int
	}
	var plan []deduction
	remNeeded := amount

	for rows.Next() {
		var bID uuid.UUID
		var rem int
		if err := rows.Scan(&bID, &rem); err != nil {
			rows.Close()
			return 0, err
		}
		if remNeeded <= 0 {
			continue
		}
		take := rem
		if take > remNeeded {
			take = remNeeded
		}
		plan = append(plan, deduction{id: bID, amt: take})
		remNeeded -= take
	}
	rows.Close()

	if remNeeded > 0 {
		return 0, ErrInsufficientIntelCredits
	}

	var idemVal *string
	if idemKey != "" {
		idemVal = &idemKey
	}

	for _, d := range plan {
		_, err = tx.Exec(ctx, `
			UPDATE intel_credit_batches
			SET remaining = remaining - $1
			WHERE id = $2
		`, d.amt, d.id)
		if err != nil {
			return 0, fmt.Errorf("failed to update credit batch: %w", err)
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, idem_key, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
		`, userID, -d.amt, reason, entity, d.id, idemVal)
		if err != nil {
			return 0, fmt.Errorf("failed to insert credit ledger entry: %w", err)
		}
	}

	var totalRemaining int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
	`, userID).Scan(&totalRemaining)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch updated credit balance: %w", err)
	}

	return totalRemaining, nil
}

// ConsumeCreditsBatch performs an atomic FIFO multi-credit deduction with row locking and idempotency protection.
func (r *IntelCreditRepo) ConsumeCreditsBatch(ctx context.Context, userID int64, amount int, reason, entity, idemKey string) (int, error) {
	if r.db == nil || r.db.Pool == nil {
		return 0, fmt.Errorf("database unavailable")
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	totalRemaining, err := r.ConsumeCreditsBatchTx(ctx, tx, userID, amount, reason, entity, idemKey)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit credit deduction: %w", err)
	}

	return totalRemaining, nil
}

// defaultExpiryForBatch enforces automatic expiry whenever a caller passes nil expiresAt.
func defaultExpiryForBatch(kind, source string) *time.Time {
	if kind == "purchased" || kind == "admin_grant" || source == "stars_pack" || source == "coins_exchange" || source == "owner_panel" {
		return config.PurchasedCreditExpiry()
	}
	return config.RewardCreditExpiry()
}

// GrantCredits adds a new batch of credits to the user's account and logs it to ledger
func (r *IntelCreditRepo) GrantCredits(ctx context.Context, userID int64, kind string, amount int, source, referenceID string, expiresAt *time.Time) (uuid.UUID, error) {
	if r.db == nil || r.db.Pool == nil {
		return uuid.Nil, fmt.Errorf("database unavailable")
	}

	if amount <= 0 {
		return uuid.Nil, fmt.Errorf("credit amount must be positive")
	}

	if expiresAt == nil {
		expiresAt = defaultExpiryForBatch(kind, source)
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer tx.Rollback(ctx)

	var refVal *string
	if referenceID != "" {
		refVal = &referenceID
	}

	var batchID uuid.UUID
	queryBatch := `
		INSERT INTO intel_credit_batches (user_id, kind, amount, remaining, source, reference_id, expires_at, created_at)
		VALUES ($1, $2, $3, $3, $4, $5, $6, now())
		RETURNING id`

	err = tx.QueryRow(ctx, queryBatch, userID, kind, amount, source, refVal, expiresAt).Scan(&batchID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to create credit batch: %w", err)
	}

	queryLedger := `
		INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, created_at)
		VALUES ($1, $2, $3, $4, $5, now())`

	reason := fmt.Sprintf("grant:%s", source)
	_, err = tx.Exec(ctx, queryLedger, userID, amount, reason, referenceID, batchID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to log grant ledger: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, err
	}

	return batchID, nil
}

// RefundCredit refunds 1 consumed credit back to the user's latest unexpired batch, or creates a refund batch.
// Note on batch selection: The query selects the latest non-expired batch (expires_at IS NULL OR expires_at > now())
// ordered by created_at DESC. This may select a batch where remaining == 0 (fully depleted), which is completely
// valid and intended: since the batch itself has not expired, restoring remaining += 1 safely reactivates that credit.
func (r *IntelCreditRepo) RefundCredit(ctx context.Context, userID int64, reason, entity string) error {
	if r.db == nil || r.db.Pool == nil {
		return fmt.Errorf("database unavailable")
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Add 1 back to the latest unexpired batch for this user, or insert a refund batch
	var batchID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id FROM intel_credit_batches
		WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now())
		ORDER BY created_at DESC LIMIT 1
	`, userID).Scan(&batchID)

	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE intel_credit_batches SET remaining = remaining + 1 WHERE id = $1`, batchID)
		if err != nil {
			return fmt.Errorf("failed to refund credit to existing batch: %w", err)
		}
	} else {
		exp := config.RewardCreditExpiry()
		err = tx.QueryRow(ctx, `
			INSERT INTO intel_credit_batches (user_id, kind, amount, remaining, source, expires_at, created_at)
			VALUES ($1, 'intel_report', 1, 1, 'refund', $2, now())
			RETURNING id
		`, userID, exp).Scan(&batchID)
		if err != nil {
			return fmt.Errorf("failed to insert refund credit batch: %w", err)
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, created_at)
		VALUES ($1, 1, $2, $3, $4, now())
	`, userID, "refund:"+reason, entity, batchID)
	if err != nil {
		return fmt.Errorf("failed to insert refund ledger entry: %w", err)
	}

	return tx.Commit(ctx)
}

// DB exposes the underlying database handle for cross-ledger operations.
func (r *IntelCreditRepo) DB() *Database { return r.db }

// ErrInsufficientCoins is returned when the Airdrop coin balance cannot cover an exchange.
var ErrInsufficientCoins = errors.New("insufficient airdrop coins")

// ExchangeCoinsForCredit atomically deducts Airdrop Coins and grants n
// purchased Intel Credits in a single batch inside a single transaction.
// Returns the created batch ID, new credit balance, and new coin balance.
func (r *IntelCreditRepo) ExchangeCoinsForCredit(ctx context.Context, userID int64, n int, coinsCost float64, expiresAt *time.Time, idemKey ...string) (uuid.UUID, int, float64, error) {
	if r.db == nil || r.db.Pool == nil {
		return uuid.Nil, 0, 0, fmt.Errorf("database unavailable")
	}
	if n <= 0 {
		n = 1
	}
	if coinsCost <= 0 {
		return uuid.Nil, 0, 0, fmt.Errorf("coin cost must be positive")
	}

	var ik string
	if len(idemKey) > 0 && idemKey[0] != "" {
		ik = idemKey[0]
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, 0, 0, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Check idempotency key if provided
	if ik != "" {
		var existingBatchID *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT batch_id FROM intel_credit_ledger WHERE idem_key = $1`, ik).Scan(&existingBatchID)
		if err == nil {
			// Idempotent duplicate: fetch current balances and return without re-charging
			var credBal int
			var coinBal float64
			_ = tx.QueryRow(ctx, `
				SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
				WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
			`, userID).Scan(&credBal)
			_ = tx.QueryRow(ctx, `SELECT COALESCE(airdrop_coins, 0) FROM user_stats WHERE user_id = $1`, userID).Scan(&coinBal)
			var bID uuid.UUID
			if existingBatchID != nil {
				bID = *existingBatchID
			}
			return bID, credBal, coinBal, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, 0, 0, fmt.Errorf("idempotency check error: %w", err)
		}
	}

	// 1. Deduct Airdrop Coins (FIFO across user_credit_batches)
	if err := r.db.DeductCreditsFIFO(ctx, tx, userID, coinsCost); err != nil {
		if strings.Contains(err.Error(), "insufficient active credits") {
			return uuid.Nil, 0, 0, ErrInsufficientCoins
		}
		return uuid.Nil, 0, 0, fmt.Errorf("failed to deduct coins: %w", err)
	}

	// 2. Grant purchased credit batch with amount = n
	var batchID uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO intel_credit_batches (user_id, kind, amount, remaining, source, expires_at, created_at)
		VALUES ($1, 'purchased', $2, $2, 'coins_exchange', $3, now())
		RETURNING id
	`, userID, n, expiresAt).Scan(&batchID)
	if err != nil {
		return uuid.Nil, 0, 0, fmt.Errorf("failed to create credit batch: %w", err)
	}

	// 3. Ledger entry with idem_key
	var idemVal *string
	if ik != "" {
		idemVal = &ik
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, idem_key, created_at)
		VALUES ($1, $2, 'grant:coins_exchange', 'coins_exchange', $3, $4, now())
	`, userID, n, batchID, idemVal)
	if err != nil {
		return uuid.Nil, 0, 0, fmt.Errorf("failed to log exchange ledger: %w", err)
	}

	// 4. New credit balance
	var bal int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(remaining), 0) FROM intel_credit_batches
		WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
	`, userID).Scan(&bal)
	if err != nil {
		return uuid.Nil, 0, 0, fmt.Errorf("failed to compute balance: %w", err)
	}

	// 5. Read new coin balance from user_stats
	var newCoinBal float64
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(airdrop_coins, 0) FROM user_stats WHERE user_id = $1
	`, userID).Scan(&newCoinBal)
	if err != nil {
		return uuid.Nil, 0, 0, fmt.Errorf("failed to read coin balance: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, 0, 0, err
	}
	return batchID, bal, newCoinBal, nil
}


// GrantPackOnce grants a pack of credits exactly once per reference ID (Telegram charge ID).
// Returns false when the reference was already fulfilled (idempotent duplicate delivery).
func (r *IntelCreditRepo) GrantPackOnce(ctx context.Context, userID int64, credits int, source, referenceID string, expiresAt *time.Time) (bool, error) {
	if r.db == nil || r.db.Pool == nil {
		return false, fmt.Errorf("database unavailable")
	}
	if credits <= 0 || referenceID == "" {
		return false, fmt.Errorf("credits and reference ID are required")
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// 1. Idempotency guard on the charge reference
	var exists int
	err = tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM intel_credit_ledger
		WHERE user_id = $1 AND reason = 'grant:stars_pack' AND entity = $2
	`, userID, referenceID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("idempotency check failed: %w", err)
	}
	if exists > 0 {
		return false, nil
	}

	// 2. Grant the batch using ON CONFLICT DO NOTHING to eliminate race conditions
	var refVal *string
	refVal = &referenceID
	var batchID uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO intel_credit_batches (user_id, kind, amount, remaining, source, reference_id, expires_at, created_at)
		VALUES ($1, 'purchased', $2, $2, $3, $4, $5, now())
		ON CONFLICT (source, reference_id) WHERE reference_id IS NOT NULL DO NOTHING
		RETURNING id
	`, userID, credits, source, refVal, expiresAt).Scan(&batchID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Already granted concurrently by another instance or delivery
			return false, nil
		}
		return false, fmt.Errorf("failed to create credit batch: %w", err)
	}

	// 3. Ledger entry
	_, err = tx.Exec(ctx, `
		INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, created_at)
		VALUES ($1, $2, 'grant:stars_pack', $3, $4, now())
	`, userID, credits, referenceID, batchID)
	if err != nil {
		return false, fmt.Errorf("failed to log grant ledger: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// GetCreditHistory returns the user's recent Intel Credit ledger events (grants, spends, refunds, expirations).
func (r *IntelCreditRepo) GetCreditHistory(ctx context.Context, userID int64, limit int) ([]IntelCreditLedgerItem, error) {
	items := make([]IntelCreditLedgerItem, 0)
	if r.db == nil || r.db.Pool == nil || userID <= 0 {
		return items, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	rows, err := r.db.Pool.Query(ctx, `
		SELECT id, delta, reason, COALESCE(entity, ''), created_at
		FROM intel_credit_ledger
		WHERE user_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2
	`, userID, limit)
	if err != nil {
		return items, err
	}
	defer rows.Close()

	for rows.Next() {
		var it IntelCreditLedgerItem
		if err := rows.Scan(&it.ID, &it.Delta, &it.Reason, &it.Entity, &it.CreatedAt); err == nil {
			items = append(items, it)
		}
	}
	return items, nil
}

// SweepExpiredCreditBatches atomically zeroes all overdue active Intel Credit batches,
// records audit entries in intel_credit_ledger, and returns per-user summaries for DM/in-app notification.
func (r *IntelCreditRepo) SweepExpiredCreditBatches(ctx context.Context) ([]ExpiredCreditUserSummary, error) {
	if r.db == nil || r.db.Pool == nil {
		return nil, nil
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin expiry sweep tx: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT id, user_id, remaining, source
		FROM intel_credit_batches
		WHERE remaining > 0
		  AND expires_at IS NOT NULL
		  AND expires_at <= now()
		ORDER BY user_id ASC, expires_at ASC
		FOR UPDATE SKIP LOCKED
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query overdue credit batches: %w", err)
	}

	type expiredRow struct {
		id        uuid.UUID
		userID    int64
		remaining int
		source    string
	}
	var overdue []expiredRow
	for rows.Next() {
		var er expiredRow
		if err := rows.Scan(&er.id, &er.userID, &er.remaining, &er.source); err == nil && er.remaining > 0 {
			overdue = append(overdue, er)
		}
	}
	rows.Close()

	if len(overdue) == 0 {
		return nil, nil
	}

	byUser := make(map[int64]*ExpiredCreditUserSummary)
	var userOrder []int64

	for _, er := range overdue {
		_, err := tx.Exec(ctx, `
			UPDATE intel_credit_batches
			SET expired_amount = expired_amount + remaining,
			    remaining = 0,
			    expired_at = now(),
			    notified_expired_at = now()
			WHERE id = $1
		`, er.id)
		if err != nil {
			return nil, fmt.Errorf("failed to expire batch %s: %w", er.id, err)
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO intel_credit_ledger (user_id, delta, reason, entity, batch_id, created_at)
			VALUES ($1, $2, 'expired:auto', $3, $4, now())
		`, er.userID, -er.remaining, er.source, er.id)
		if err != nil {
			return nil, fmt.Errorf("failed to log expired credit ledger: %w", err)
		}

		s, ok := byUser[er.userID]
		if !ok {
			s = &ExpiredCreditUserSummary{UserID: er.userID}
			byUser[er.userID] = s
			userOrder = append(userOrder, er.userID)
		}
		s.ExpiredTotal += er.remaining
		s.BatchCount++
	}

	// Fetch remaining active balance for each affected user
	summaries := make([]ExpiredCreditUserSummary, 0, len(userOrder))
	for _, uid := range userOrder {
		s := byUser[uid]
		var rem int
		_ = tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(remaining), 0)::INT
			FROM intel_credit_batches
			WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
		`, uid).Scan(&rem)
		s.RemainingBalance = rem
		summaries = append(summaries, *s)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit expiry sweep: %w", err)
	}

	return summaries, nil
}

// FindAndMarkExpiringBatches finds active batches entering the requested alert stage ("6h", "24h", "72h"),
// atomically marks them notified to prevent duplicate alerts, and aggregates one warning per user.
func (r *IntelCreditRepo) FindAndMarkExpiringBatches(ctx context.Context, stage string) ([]ExpiringCreditWarning, error) {
	if r.db == nil || r.db.Pool == nil {
		return nil, nil
	}

	var windowFilter, notifiedCol, updateCols string
	switch stage {
	case "6h":
		windowFilter = "expires_at > now() AND expires_at <= now() + INTERVAL '6 hours'"
		notifiedCol = "notified_6h_at"
		updateCols = "notified_6h_at = now(), notified_24h_at = COALESCE(notified_24h_at, now()), notified_72h_at = COALESCE(notified_72h_at, now())"
	case "24h":
		windowFilter = "expires_at > now() + INTERVAL '6 hours' AND expires_at <= now() + INTERVAL '24 hours'"
		notifiedCol = "notified_24h_at"
		updateCols = "notified_24h_at = now(), notified_72h_at = COALESCE(notified_72h_at, now())"
	case "72h":
		windowFilter = "expires_at > now() + INTERVAL '24 hours' AND expires_at <= now() + INTERVAL '72 hours'"
		notifiedCol = "notified_72h_at"
		updateCols = "notified_72h_at = now()"
	default:
		return nil, fmt.Errorf("unsupported expiry warning stage: %s", stage)
	}

	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	query := fmt.Sprintf(`
		SELECT id, user_id, remaining, expires_at
		FROM intel_credit_batches
		WHERE remaining > 0
		  AND expires_at IS NOT NULL
		  AND %s
		  AND %s IS NULL
		ORDER BY user_id ASC, expires_at ASC
		FOR UPDATE SKIP LOCKED
	`, windowFilter, notifiedCol)

	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}

	type batchHit struct {
		id        uuid.UUID
		userID    int64
		remaining int
		expiresAt time.Time
	}
	var hits []batchHit
	for rows.Next() {
		var h batchHit
		if err := rows.Scan(&h.id, &h.userID, &h.remaining, &h.expiresAt); err == nil {
			hits = append(hits, h)
		}
	}
	rows.Close()

	if len(hits) == 0 {
		return nil, nil
	}

	now := time.Now().UTC()
	byUser := make(map[int64]*ExpiringCreditWarning)
	var userOrder []int64

	updateSQL := fmt.Sprintf(`UPDATE intel_credit_batches SET %s WHERE id = $1`, updateCols)
	for _, h := range hits {
		if _, err := tx.Exec(ctx, updateSQL, h.id); err != nil {
			return nil, err
		}
		w, ok := byUser[h.userID]
		if !ok {
			hrs := int(math.Ceil(h.expiresAt.Sub(now).Hours()))
			if hrs < 1 {
				hrs = 1
			}
			w = &ExpiringCreditWarning{
				UserID:         h.userID,
				Stage:          stage,
				EarliestExpiry: h.expiresAt,
				HoursLeft:      hrs,
			}
			byUser[h.userID] = w
			userOrder = append(userOrder, h.userID)
		}
		w.ExpiringAmount += h.remaining
		if h.expiresAt.Before(w.EarliestExpiry) {
			w.EarliestExpiry = h.expiresAt
			hrs := int(math.Ceil(h.expiresAt.Sub(now).Hours()))
			if hrs < 1 {
				hrs = 1
			}
			w.HoursLeft = hrs
		}
	}

	warnings := make([]ExpiringCreditWarning, 0, len(userOrder))
	for _, uid := range userOrder {
		w := byUser[uid]
		var totalBal int
		_ = tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(remaining), 0)::INT
			FROM intel_credit_batches
			WHERE user_id = $1 AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
		`, uid).Scan(&totalBal)
		w.TotalBalance = totalBal
		warnings = append(warnings, *w)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return warnings, nil
}
