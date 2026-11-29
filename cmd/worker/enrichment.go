package main

import (
	"context"
	"encoding/json"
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
			var status tool.TavilyHTTPError
			if !errors.As(err, &status) || status < 400 || status >= 500 || status == 408 {
				return "", nil
			}
			id = executor.EnrichmentRejectedReceipt
		}
		_, err = db.Exec(context.WithoutCancel(ctx), "UPDATE tool_ledger SET output = $2 WHERE key = $1", in.Key, id)
		return id, err
	}
}

func saveEnrichmentResult(db *pgxpool.Pool) func(context.Context, executor.EnrichmentSave) (struct{}, error) {
	return func(ctx context.Context, in executor.EnrichmentSave) (struct{}, error) {
		data, err := json.Marshal(in.Result)
		if err != nil {
			return struct{}{}, err
		}
		key := in.RunID + executor.EnrichmentResultKey
		_, err = db.Exec(ctx, `INSERT INTO run_artifacts (id, key, run_id, mime, data)
			VALUES ($1, $1, $2, 'application/json', $3) ON CONFLICT (key) DO NOTHING`, key, in.RunID, data)
		return struct{}{}, err
	}
}
