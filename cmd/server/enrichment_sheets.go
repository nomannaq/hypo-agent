package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
)

type enrichmentSheet struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	Document  json.RawMessage `json:"document,omitempty"`
	Revision  int             `json:"revision"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func sendEnrichmentJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func (s *server) listEnrichmentSheets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT id,title,revision,updated_at FROM enrichment_sheets
		WHERE user_id=$1 ORDER BY updated_at DESC LIMIT 50`, currentUser(r).ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	sheets := []enrichmentSheet{}
	for rows.Next() {
		var sheet enrichmentSheet
		if err := rows.Scan(&sheet.ID, &sheet.Title, &sheet.Revision, &sheet.UpdatedAt); err != nil {
			s.fail(w, err)
			return
		}
		sheets = append(sheets, sheet)
	}
	if err := rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	sendEnrichmentJSON(w, sheets)
}

func (s *server) openEnrichmentSheet(w http.ResponseWriter, r *http.Request) {
	var sheet enrichmentSheet
	err := s.db.QueryRow(r.Context(), `SELECT id,title,document,revision,updated_at FROM enrichment_sheets WHERE user_id=$1 AND id=$2`,
		currentUser(r).ID, r.PathValue("id")).Scan(&sheet.ID, &sheet.Title, &sheet.Document, &sheet.Revision, &sheet.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	sendEnrichmentJSON(w, sheet)
}

func (s *server) saveEnrichmentSheet(w http.ResponseWriter, r *http.Request) {
	var sheet enrichmentSheet
	if !s.decode(w, r, &sheet) {
		return
	}
	sheet.ID = r.PathValue("id")
	sheet.Title = strings.TrimSpace(sheet.Title)
	var document struct {
		Table          executor.EnrichmentPreview         `json:"table"`
		Identifier     int                                `json:"identifier"`
		Evidence       map[string]executor.EnrichmentCell `json:"evidence"`
		DiscoveredRows []int                              `json:"discoveredRows"`
	}
	if len(sheet.ID) > 64 || sheet.Title == "" || len(sheet.Title) > 160 || sheet.Revision < 0 || len(sheet.Document) > 512<<10 ||
		json.Unmarshal(sheet.Document, &document) != nil || !executor.ValidEnrichmentDimensions(document.Table) ||
		document.Identifier < 0 || document.Identifier >= len(document.Table.Headers) {
		http.Error(w, "Invalid sheet", http.StatusBadRequest)
		return
	}
	var err error
	if sheet.Revision == 0 {
		err = s.db.QueryRow(r.Context(), `INSERT INTO enrichment_sheets (user_id,id,title,document) VALUES ($1,$2,$3,$4)
			ON CONFLICT DO NOTHING RETURNING revision,updated_at`, currentUser(r).ID, sheet.ID, sheet.Title, sheet.Document).
			Scan(&sheet.Revision, &sheet.UpdatedAt)
	} else {
		err = s.db.QueryRow(r.Context(), `UPDATE enrichment_sheets SET title=$3, document=$4, revision=revision+1, updated_at=now()
			WHERE user_id=$1 AND id=$2 AND revision=$5 RETURNING revision,updated_at`, currentUser(r).ID, sheet.ID, sheet.Title, sheet.Document, sheet.Revision).
			Scan(&sheet.Revision, &sheet.UpdatedAt)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "The sheet changed. Reopen it or save a copy.", http.StatusConflict)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	sheet.Document = nil
	sendEnrichmentJSON(w, sheet)
}

type enrichmentJob struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *server) listEnrichmentJobs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT id, status, created_at FROM agent_runs
		WHERE user_id=$1 AND conversation_id IS NULL AND convert_from(workflow_input,'UTF8')::jsonb->>'workflow'
			IN ($2,$3,$4) ORDER BY created_at DESC LIMIT 30`, currentUser(r).ID, executor.EnrichmentWorkflowV3, executor.EnrichmentWorkflowV4, executor.EnrichmentWorkflowV5)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	jobs := []enrichmentJob{}
	for rows.Next() {
		var job enrichmentJob
		if err := rows.Scan(&job.ID, &job.Status, &job.CreatedAt); err != nil {
			s.fail(w, err)
			return
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	sendEnrichmentJSON(w, jobs)
}

func (s *server) openEnrichmentJob(w http.ResponseWriter, r *http.Request) {
	var job struct {
		enrichmentJob
		Table          executor.EnrichmentPreview    `json:"table"`
		Selection      *executor.EnrichmentSelection `json:"selection,omitempty"`
		DiscoveredRows []int                         `json:"discovered_rows,omitempty"`
		ColumnOrder    []int                         `json:"column_order,omitempty"`
	}
	var raw []byte
	var prompt string
	err := s.db.QueryRow(r.Context(), `SELECT id,status,created_at,prompt,workflow_input FROM agent_runs
		WHERE user_id=$1 AND id=$2 AND conversation_id IS NULL`, currentUser(r).ID, r.PathValue("id")).
		Scan(&job.ID, &job.Status, &job.CreatedAt, &prompt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	var input executor.Input
	if json.Unmarshal(raw, &input) != nil || !executor.IsEnrichmentWorkflow(input.Workflow) {
		http.NotFound(w, r)
		return
	}
	job.Table, err = executor.PreviewEnrichment(prompt)
	if err != nil {
		s.fail(w, err)
		return
	}
	job.Selection = input.EnrichmentSelection
	job.DiscoveredRows = input.EnrichmentDiscovered
	job.ColumnOrder = input.EnrichmentColumnOrder
	sendEnrichmentJSON(w, job)
}
