-- Fork-only (LichKing-2234/sub2api): per-request Codex turn metadata.
--
-- Codex declares on every request which turn it belongs to and how that turn
-- was started (x-codex-turn-metadata: turn_id, thread_source, turn_trigger,
-- request_kind). Keeping those next to each usage row lets an operator count
-- how many requests a person started and how many the agent sent on its own.
--
-- This is a standalone table on purpose: the billing tables are not altered,
-- so this migration takes no lock on a hot table and the billing write path is
-- unchanged. Rows hold only IDs and client-declared enum values, never prompt
-- content. Writes are best-effort and gated by gateway.usage_turn_meta_enabled
-- (on by default; GATEWAY_USAGE_TURN_META_ENABLED=false turns it off); the
-- writer deletes rows older than 90 days.
--
-- Removal is safe at any time: DROP TABLE IF EXISTS usage_turn_meta;
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_turn_meta (
    id               BIGSERIAL    PRIMARY KEY,
    request_id       TEXT         NOT NULL DEFAULT '',
    user_id          BIGINT       NOT NULL,
    api_key_id       BIGINT       NOT NULL,
    session_id       VARCHAR(255),
    turn_id          VARCHAR(64)  NOT NULL,
    thread_source    VARCHAR(64),
    turn_trigger     VARCHAR(64),
    request_kind     VARCHAR(64),
    -- Written by Codex itself: a sub-agent has its own thread_id but shares the
    -- parent's session_id, and carries parent_thread_id plus subagent_kind.
    thread_id        VARCHAR(64),
    parent_thread_id VARCHAR(64),
    subagent_kind    VARCHAR(64),
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_usage_turn_meta_created_at
    ON usage_turn_meta (created_at);

CREATE INDEX IF NOT EXISTS idx_usage_turn_meta_user_id_created_at
    ON usage_turn_meta (user_id, created_at);
