-- Terminal evidence for authority-bound account pool operations. Kept
-- independently of the general idempotency expiration and audit cleanup.
CREATE TABLE IF NOT EXISTS account_pool_operation_outcomes (
    relay_key_id VARCHAR(24) NOT NULL,
    operation_key_hash VARCHAR(64) NOT NULL,
    authority_id UUID NOT NULL,
    request_sha256 VARCHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL CHECK (status IN ('committed', 'not_committed')),
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (relay_key_id, operation_key_hash)
);
