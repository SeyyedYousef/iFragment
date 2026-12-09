-- Rollback Migration 000110

BEGIN;

DROP TABLE IF EXISTS user_notifications_log;
DROP TABLE IF EXISTS user_notification_prefs;
DROP TABLE IF EXISTS fragment_investors_leaderboard_seasons;
DROP TABLE IF EXISTS fragment_investors_monthly_stats;

DROP INDEX IF EXISTS idx_icb_expiry_sweep;
DROP INDEX IF EXISTS idx_icb_user_expired;

ALTER TABLE intel_credit_batches
    DROP COLUMN IF EXISTS notified_expired_at,
    DROP COLUMN IF EXISTS notified_6h_at,
    DROP COLUMN IF EXISTS notified_24h_at,
    DROP COLUMN IF EXISTS notified_72h_at,
    DROP COLUMN IF EXISTS expired_amount,
    DROP COLUMN IF EXISTS expired_at;

COMMIT;
