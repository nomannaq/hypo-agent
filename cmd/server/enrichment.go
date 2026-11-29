package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
)

var errEnrichmentRetry = errors.New("This enrichment result has no failed rows available to retry.")

type storedEnrichment struct {
	table        executor.EnrichmentResult
	prompt       string
	conversation string
	retried      bool
}

func retryEnrichmentRequestID(runID string) string { return "retry-enrichment/" + runID }

func (s *server) readEnrichmentResult(ctx context.Context, owner int64, runID string) (storedEnrichment, error) {
	var stored storedEnrichment
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT a.data, r.prompt, COALESCE(r.conversation_id, ''),
		EXISTS (SELECT 1 FROM agent_runs retry WHERE retry.user_id = r.user_id AND retry.request_id = $4)
		FROM run_artifacts a JOIN agent_runs r ON r.id = a.run_id
		WHERE a.key = $1 AND r.id = $2 AND r.user_id = $3 AND r.status = 'succeeded'`,
		runID+executor.EnrichmentResultKey, runID, owner, retryEnrichmentRequestID(runID)).
		Scan(&raw, &stored.prompt, &stored.conversation, &stored.retried)
	if err != nil {
		return stored, err
	}
	return stored, json.Unmarshal(raw, &stored.table)
}

func (s *server) enrichmentPreview(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Text string `json:"text"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	if len(input.Text) > 32<<10 {
		http.Error(w, "The table exceeds the 32 KB input limit.", http.StatusBadRequest)
		return
	}
	preview, err := executor.PreviewEnrichment(input.Text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(preview)
}

func (s *server) enrichmentInfo(w http.ResponseWriter, r *http.Request) {
	stored, err := s.readEnrichmentResult(r.Context(), currentUser(r).ID, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		executor.EnrichmentResult
		Retryable bool `json:"retryable"`
	}{stored.table, stored.table.Retryable() && !stored.retried})
}

func (s *server) enrichmentCSV(w http.ResponseWriter, r *http.Request) {
	stored, err := s.readEnrichmentResult(r.Context(), currentUser(r).ID, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	data, err := stored.table.CSV()
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="enrichment.csv"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}
