CREATE TABLE IF NOT EXISTS premium_promo_outreach (
    id BIGSERIAL PRIMARY KEY,
    recipient_username TEXT NOT NULL,
    sender_telegram_id BIGINT NOT NULL DEFAULT 0,
    sender_username TEXT NOT NULL DEFAULT '',
    asset_type TEXT NOT NULL DEFAULT '',
    asset_entity TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_premium_promo_outreach_recipient
    ON premium_promo_outreach (LOWER(recipient_username), created_at DESC);
