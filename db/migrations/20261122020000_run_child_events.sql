-- +goose Up
CREATE TABLE run_child_events (
    root_run_id TEXT        NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    child_id    TEXT        NOT NULL,
    title       TEXT        NOT NULL DEFAULT '',
    seq         INT         NOT NULL,
    event       JSONB       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (child_id, seq)
);

CREATE INDEX run_child_events_by_root ON run_child_events (root_run_id, created_at);

-- +goose Down
DROP TABLE run_child_events;
