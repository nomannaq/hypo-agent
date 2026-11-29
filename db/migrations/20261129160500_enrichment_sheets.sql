-- +goose Up
CREATE TABLE enrichment_sheets (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    title TEXT NOT NULL,
    document JSONB NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, id)
);
CREATE INDEX enrichment_sheets_recent ON enrichment_sheets (user_id, updated_at DESC);

-- +goose Down
DROP TABLE enrichment_sheets;
