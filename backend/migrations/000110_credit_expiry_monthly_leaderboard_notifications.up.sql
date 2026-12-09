-- Migration 000110: Credit Expiration Lifecycle, Monthly Leaderboard Seasons & Archive, and Smart User Notifications
-- Safe, idempotent, zero-data-loss.

BEGIN;

-- ============================================================================
-- 1. INTEL CREDIT BATCHES: EXPIRATION & MULTI-STAGE ALERT LIFECYCLE
-- ============================================================================

ALTER TABLE intel_credit_batches
    ADD COLUMN IF NOT EXISTS expired_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS expired_amount INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS notified_72h_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS notified_24h_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS notified_6h_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS notified_expired_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_icb_expiry_sweep
    ON intel_credit_batches (expires_at)
    WHERE remaining > 0 AND expires_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_icb_user_expired
    ON intel_credit_batches (user_id, expired_at DESC)
    WHERE expired_amount > 0;

-- Backfill existing active batches that had NULL expires_at with fair runway from deployment:
-- Purchased packs get 30 days; free/reward/signup batches get 14 days.
UPDATE intel_credit_batches
SET expires_at = CASE
    WHEN kind = 'purchased' OR source IN ('stars_pack', 'coins_exchange') THEN NOW() + INTERVAL '30 days'
    ELSE NOW() + INTERVAL '14 days'
END
WHERE remaining > 0 AND expires_at IS NULL;

-- ============================================================================
-- 2. MONTHLY LEADERBOARD SEASONS & HISTORICAL ARCHIVE
-- ============================================================================

CREATE TABLE IF NOT EXISTS fragment_investors_monthly_stats (
    month_key        VARCHAR(7) NOT NULL, -- 'YYYY-MM' in UTC
    user_id          BIGINT NOT NULL,
    username         VARCHAR(255) DEFAULT '',
    first_name       VARCHAR(255) DEFAULT '',
    photo_url        TEXT DEFAULT '',
    message_count    INT NOT NULL DEFAULT 0,
    boost_count      INT NOT NULL DEFAULT 0,
    credits_earned   INT NOT NULL DEFAULT 0,
    final_msg_rank   INT,
    final_boost_rank INT,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (month_key, user_id)
);

CREATE INDEX IF NOT EXISTS idx_fi_monthly_msg_rank
    ON fragment_investors_monthly_stats (month_key, message_count DESC, user_id ASC);

CREATE INDEX IF NOT EXISTS idx_fi_monthly_boost_rank
    ON fragment_investors_monthly_stats (month_key, boost_count DESC, user_id ASC);

CREATE INDEX IF NOT EXISTS idx_fi_monthly_user_history
    ON fragment_investors_monthly_stats (user_id, month_key DESC);

CREATE TABLE IF NOT EXISTS fragment_investors_leaderboard_seasons (
    month_key            VARCHAR(7) PRIMARY KEY, -- 'YYYY-MM' in UTC
    starts_at            TIMESTAMPTZ NOT NULL,
    ends_at              TIMESTAMPTZ NOT NULL,
    status               VARCHAR(16) NOT NULL DEFAULT 'active', -- 'active' | 'finalized'
    total_messages       INT NOT NULL DEFAULT 0,
    total_participants   INT NOT NULL DEFAULT 0,
    top_message_user_id  BIGINT,
    top_boost_user_id    BIGINT,
    finalized_at         TIMESTAMPTZ,
    announced_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Backfill historical monthly message counts from fragment_investors_messages
DO $$
DECLARE
    cur_month VARCHAR(7) := to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM');
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = 'public' AND table_name = 'fragment_investors_messages'
    ) THEN
        INSERT INTO fragment_investors_monthly_stats (
            month_key, user_id, username, first_name, photo_url, message_count, credits_earned, updated_at, created_at
        )
        SELECT
            to_char(m.created_at AT TIME ZONE 'UTC', 'YYYY-MM') AS month_key,
            m.user_id,
            COALESCE(NULLIF(s.username, ''), NULLIF(u.username, ''), '') AS username,
            COALESCE(NULLIF(s.first_name, ''), NULLIF(u.first_name, ''), '') AS first_name,
            COALESCE(NULLIF(s.photo_url, ''), NULLIF(u.photo_url, ''), '') AS photo_url,
            COUNT(*)::INT AS message_count,
            COUNT(*)::INT AS credits_earned,
            MAX(m.created_at) AS updated_at,
            MIN(m.created_at) AS created_at
        FROM fragment_investors_messages m
        LEFT JOIN fragment_investors_user_stats s ON s.user_id = m.user_id
        LEFT JOIN users u ON u.telegram_id = m.user_id
        WHERE m.user_id > 0
          AND m.user_id NOT BETWEEN 888000001 AND 888000009
        GROUP BY to_char(m.created_at AT TIME ZONE 'UTC', 'YYYY-MM'), m.user_id, s.username, u.username, s.first_name, u.first_name, s.photo_url, u.photo_url
        ON CONFLICT (month_key, user_id) DO UPDATE SET
            message_count = GREATEST(fragment_investors_monthly_stats.message_count, EXCLUDED.message_count),
            credits_earned = GREATEST(fragment_investors_monthly_stats.credits_earned, EXCLUDED.credits_earned),
            username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_monthly_stats.username),
            first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_monthly_stats.first_name),
            photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_monthly_stats.photo_url),
            updated_at = NOW();
    END IF;

    -- Carry active boosters (and any current-month fallback stats) into the active month
    IF EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = 'public' AND table_name = 'fragment_investors_user_stats'
    ) THEN
        INSERT INTO fragment_investors_monthly_stats (
            month_key, user_id, username, first_name, photo_url, message_count, boost_count, updated_at, created_at
        )
        SELECT
            cur_month,
            s.user_id,
            COALESCE(NULLIF(s.username, ''), NULLIF(u.username, ''), ''),
            COALESCE(NULLIF(s.first_name, ''), NULLIF(u.first_name, ''), ''),
            COALESCE(NULLIF(s.photo_url, ''), NULLIF(u.photo_url, ''), ''),
            0,
            COALESCE(s.boost_count, 0),
            NOW(),
            NOW()
        FROM fragment_investors_user_stats s
        LEFT JOIN users u ON u.telegram_id = s.user_id
        WHERE s.user_id > 0
          AND s.user_id NOT BETWEEN 888000001 AND 888000009
          AND s.boost_count > 0
        ON CONFLICT (month_key, user_id) DO UPDATE SET
            boost_count = GREATEST(fragment_investors_monthly_stats.boost_count, EXCLUDED.boost_count),
            username = COALESCE(NULLIF(EXCLUDED.username, ''), fragment_investors_monthly_stats.username),
            first_name = COALESCE(NULLIF(EXCLUDED.first_name, ''), fragment_investors_monthly_stats.first_name),
            photo_url = COALESCE(NULLIF(EXCLUDED.photo_url, ''), fragment_investors_monthly_stats.photo_url),
            updated_at = NOW();
    END IF;

    -- Freeze final ranks for any strictly past months backfilled above
    WITH ranked_msg AS (
        SELECT month_key, user_id,
               ROW_NUMBER() OVER (PARTITION BY month_key ORDER BY message_count DESC, user_id ASC)::INT AS r
        FROM fragment_investors_monthly_stats
        WHERE month_key < cur_month AND message_count > 0
    )
    UPDATE fragment_investors_monthly_stats ms
    SET final_msg_rank = rm.r
    FROM ranked_msg rm
    WHERE ms.month_key = rm.month_key AND ms.user_id = rm.user_id;

    WITH ranked_boost AS (
        SELECT month_key, user_id,
               ROW_NUMBER() OVER (PARTITION BY month_key ORDER BY boost_count DESC, user_id ASC)::INT AS r
        FROM fragment_investors_monthly_stats
        WHERE month_key < cur_month AND boost_count > 0
    )
    UPDATE fragment_investors_monthly_stats ms
    SET final_boost_rank = rb.r
    FROM ranked_boost rb
    WHERE ms.month_key = rb.month_key AND ms.user_id = rb.user_id;

    -- Populate seasons table for every month present in monthly_stats
    INSERT INTO fragment_investors_leaderboard_seasons (
        month_key, starts_at, ends_at, status, total_messages, total_participants,
        top_message_user_id, top_boost_user_id, finalized_at, announced_at
    )
    SELECT
        m.month_key,
        (to_date(m.month_key || '-01', 'YYYY-MM-DD')::timestamp AT TIME ZONE 'UTC') AS starts_at,
        ((to_date(m.month_key || '-01', 'YYYY-MM-DD') + INTERVAL '1 month')::timestamp AT TIME ZONE 'UTC') AS ends_at,
        CASE WHEN m.month_key < cur_month THEN 'finalized' ELSE 'active' END AS status,
        COALESCE(SUM(m.message_count), 0)::INT AS total_messages,
        COUNT(*) FILTER (WHERE m.message_count > 0 OR m.boost_count > 0)::INT AS total_participants,
        (SELECT ms2.user_id FROM fragment_investors_monthly_stats ms2 WHERE ms2.month_key = m.month_key AND ms2.message_count > 0 ORDER BY ms2.message_count DESC, ms2.user_id ASC LIMIT 1),
        (SELECT ms3.user_id FROM fragment_investors_monthly_stats ms3 WHERE ms3.month_key = m.month_key AND ms3.boost_count > 0 ORDER BY ms3.boost_count DESC, ms3.user_id ASC LIMIT 1),
        CASE WHEN m.month_key < cur_month THEN NOW() ELSE NULL END,
        CASE WHEN m.month_key < cur_month THEN NOW() ELSE NULL END
    FROM fragment_investors_monthly_stats m
    GROUP BY m.month_key
    ON CONFLICT (month_key) DO NOTHING;

    -- Guarantee current UTC month season row always exists
    INSERT INTO fragment_investors_leaderboard_seasons (
        month_key, starts_at, ends_at, status
    )
    VALUES (
        cur_month,
        (to_date(cur_month || '-01', 'YYYY-MM-DD')::timestamp AT TIME ZONE 'UTC'),
        ((to_date(cur_month || '-01', 'YYYY-MM-DD') + INTERVAL '1 month')::timestamp AT TIME ZONE 'UTC'),
        'active'
    )
    ON CONFLICT (month_key) DO NOTHING;
END $$;

-- ============================================================================
-- 3. SMART NOTIFICATION PREFERENCES & IN-APP NOTIFICATION CENTER
-- ============================================================================

CREATE TABLE IF NOT EXISTS user_notification_prefs (
    user_id                BIGINT PRIMARY KEY REFERENCES users(telegram_id) ON DELETE CASCADE,
    credit_earned_enabled  BOOLEAN NOT NULL DEFAULT TRUE,
    credit_expiry_enabled  BOOLEAN NOT NULL DEFAULT TRUE,
    leaderboard_enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    rank_overtake_enabled  BOOLEAN NOT NULL DEFAULT TRUE,
    monthly_recap_enabled  BOOLEAN NOT NULL DEFAULT TRUE,
    milestone_enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    quiet_hours_start      SMALLINT CHECK (quiet_hours_start IS NULL OR (quiet_hours_start >= 0 AND quiet_hours_start <= 23)),
    quiet_hours_end        SMALLINT CHECK (quiet_hours_end IS NULL OR (quiet_hours_end >= 0 AND quiet_hours_end <= 23)),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_notifications_log (
    id          BIGSERIAL PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users(telegram_id) ON DELETE CASCADE,
    category    VARCHAR(32) NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL,
    action_url  TEXT NOT NULL DEFAULT '',
    dedup_key   VARCHAR(160) UNIQUE,
    is_read     BOOLEAN NOT NULL DEFAULT FALSE,
    dm_sent     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_unl_user_created
    ON user_notifications_log (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_unl_user_unread
    ON user_notifications_log (user_id)
    WHERE is_read = FALSE;

COMMIT;
