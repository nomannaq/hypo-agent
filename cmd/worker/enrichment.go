package main

import (
	"context"
	"errors"
	"log"

	"github.com/jackc/pgx/v5/pgxpool"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

func enrichmentSubmitter(db *pgxpool.Pool, tavily tool.Searcher) func(context.Context, executor.EnrichmentStart) (string, error) {
	return func(ctx context.Context, in executor.EnrichmentStart) (string, error) {
		if tavily.TavilyKey == "" {
			return "", errors.New("Tavily is not configured")
		}
		// Claim before POST: Tavily does not document an idempotency key. An
		// empty receipt means the first attempt may have been accepted.
		claim, err := db.Exec(ctx, `INSERT INTO tool_ledger (key, run_id, output)
			VALUES ($1, $2, '') ON CONFLICT DO NOTHING`, in.Key, in.RunID)
		if err != nil {
			return "", err
		}
		if claim.RowsAffected() == 0 {
			var id string
			err = db.QueryRow(ctx, "SELECT output FROM tool_ledger WHERE key = $1 AND run_id = $2", in.Key, in.RunID).Scan(&id)
			return id, err
		}
		id, err := tavily.StartResearch(ctx, in.Request)
		if err != nil {
			log.Printf("enrichment submission %s: %v", in.Key, err)
			return "", nil
		}
		_, err = db.Exec(context.WithoutCancel(ctx), "UPDATE tool_ledger SET output = $2 WHERE key = $1", in.Key, id)
		return id, err
	}
}
