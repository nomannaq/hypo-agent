// Package runtime admits and supervises top-level agent workflows.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

const (
	maxQueued         = 10
	MaxForegroundRuns = 4
	MaxBackgroundRuns = 3
)

var (
	ErrQueueFull           = errors.New("run queue is full")
	ErrMissingConversation = errors.New("conversation not found")
	ErrRequestConflict     = errors.New("request ID is already in use")
	ErrWorkflowMissing     = errors.New("workflow does not exist")
)

const dispatchLock = 60261122

type Scheduler struct {
	DB             *pgxpool.Pool
	Start          func(ctx context.Context, id string, input []byte) error
	Inspect        func(ctx context.Context, id string) (open bool, err error)
	ClosedReason   func(ctx context.Context, id string) string
	CancelWorkflow func(ctx context.Context, id string) error
}

type Request struct {
	ID                string
	Owner             int64
	ConversationID    string
	NewConversationID string
	RequestID         string
	Input             executor.Input
}

type Receipt struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	CreatedAt      time.Time `json:"-"`
}

// Admit records the request before any call to Temporal. The owner row
// serializes queue admission and makes retries safe across server replicas.
func (s Scheduler) Admit(ctx context.Context, req Request) (Receipt, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer tx.Rollback(ctx)

	receipt, err := admitRun(ctx, tx, req)
	if err != nil {
		return Receipt{}, err
	}
	return receipt, tx.Commit(ctx)
}

func admitRun(ctx context.Context, tx pgx.Tx, req Request) (Receipt, error) {
	var owner int64
	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id = $1 FOR UPDATE", req.Owner).Scan(&owner); err != nil {
		return Receipt{}, err
	}
	if req.RequestID != "" {
		var existing Receipt
		var prompt string
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT id, COALESCE(conversation_id, ''), prompt, workflow_input, created_at FROM agent_runs
			WHERE user_id = $1 AND request_id = $2`, owner, req.RequestID).Scan(&existing.ID, &existing.ConversationID, &prompt, &raw, &existing.CreatedAt)
		switch {
		case err == nil:
			var accepted executor.Input
			if raw != nil {
				if err := json.Unmarshal(raw, &accepted); err != nil {
					return Receipt{}, err
				}
			}
			modeChanged := executor.IsDeepResearchWorkflow(accepted.Workflow) != executor.IsDeepResearchWorkflow(req.Input.Workflow) ||
				executor.IsEnrichmentWorkflow(accepted.Workflow) != executor.IsEnrichmentWorkflow(req.Input.Workflow) ||
				(accepted.Workflow == executor.CompanyResearchWorkflowV1) != (req.Input.Workflow == executor.CompanyResearchWorkflowV1)
			linked := req.ConversationID != "" || req.NewConversationID != ""
			enrichmentScopeChanged := executor.IsEnrichmentWorkflow(req.Input.Workflow) && linked != (existing.ConversationID != "")
			if modeChanged || enrichmentScopeChanged || prompt != req.Input.Prompt ||
				!slices.Equal(accepted.EnrichmentDiscovered, req.Input.EnrichmentDiscovered) ||
				!slices.Equal(accepted.EnrichmentColumnOrder, req.Input.EnrichmentColumnOrder) ||
				!reflect.DeepEqual(accepted.EnrichmentSelection, req.Input.EnrichmentSelection) ||
				(req.ConversationID != "" && req.ConversationID != existing.ConversationID) {
				return Receipt{}, ErrRequestConflict
			}
			return existing, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return Receipt{}, err
		}
	}

	chat := req.ConversationID
	switch {
	case chat != "":
		var found bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id = $1 AND user_id = $2)`, chat, owner).Scan(&found); err != nil {
			return Receipt{}, err
		}
		if !found {
			return Receipt{}, ErrMissingConversation
		}
	case req.NewConversationID != "":
		chat = req.NewConversationID
		title := []rune(req.Input.Prompt)
		if _, err := tx.Exec(ctx, "INSERT INTO conversations (id, user_id, title) VALUES ($1, $2, $3)",
			chat, owner, string(title[:min(len(title), 80)])); err != nil {
			return Receipt{}, err
		}
	}
	var statusReply string
	if executor.IsOrchestratorWorkflow(req.Input.Workflow) && isResearchStatusQuestion(req.Input.Prompt) {
		var queuedResearch, activeResearch, queuedChat, activeChat int
		err := tx.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE background_research AND status = 'queued'),
			count(*) FILTER (WHERE background_research AND status IN ('starting', 'running')),
			count(*) FILTER (WHERE NOT background_research AND status = 'queued'),
			count(*) FILTER (WHERE NOT background_research AND status IN ('starting', 'running'))
			FROM agent_runs WHERE user_id = $1 AND conversation_id = $2`, owner, chat).
			Scan(&queuedResearch, &activeResearch, &queuedChat, &activeChat)
		if err != nil {
			return Receipt{}, err
		}
		if activeResearch+queuedResearch > 0 || strings.EqualFold(req.Input.Prompt, "/status") {
			statusReply = fmt.Sprintf("**This conversation**\n\n- Chat turns: %d active, %d queued.\n- Background research: %d active, %d queued.", activeChat, queuedChat, activeResearch, queuedResearch)
		}
	}
	status := Queued
	if statusReply != "" {
		status = Succeeded
	} else {

		var queued int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM agent_runs WHERE user_id = $1 AND status = $2",
			owner, Queued.String()).Scan(&queued); err != nil {
			return Receipt{}, err
		}
		if queued >= maxQueued {
			return Receipt{}, ErrQueueFull
		}

	}

	input, err := json.Marshal(req.Input)
	if err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{ID: req.ID, ConversationID: chat}
	err = tx.QueryRow(ctx, `INSERT INTO agent_runs (id, user_id, conversation_id, request_id, status, prompt, workflow_input, background_research)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7, $8) RETURNING created_at`,
		req.ID, owner, chat, req.RequestID, status.String(), req.Input.Prompt, input, executor.IsDeepResearchWorkflow(req.Input.Workflow) || executor.IsScheduledWorkflow(req.Input.Workflow) || executor.IsEnrichmentWorkflow(req.Input.Workflow) || req.Input.Workflow == executor.CompanyResearchWorkflowV1).Scan(&receipt.CreatedAt)
	if err != nil {
		return Receipt{}, err
	}
	if statusReply != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO run_events (run_id, seq, event) VALUES ($1, 0, $2), ($1, 1, $3)`,
			req.ID, agent.Event{Kind: agent.UserMessage, Text: req.Input.Prompt},
			agent.Event{Kind: agent.ModelReply, Text: statusReply}); err != nil {
			return Receipt{}, err
		}
	}

	return receipt, nil
}

func (s Scheduler) Dispatch(ctx context.Context) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := s.dispatchReady(ctx); err != nil && ctx.Err() == nil {
			log.Printf("run dispatch: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// dispatchReady claims every run that has capacity. Claims serialize on the
// dispatch lock; each start RPC runs in its own goroutine so a slow Temporal
// call never holds back the next prompt.
func (s Scheduler) dispatchReady(ctx context.Context) error {
	for {
		id, input, err := s.claim(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			if err := s.start(ctx, id, input); err != nil && ctx.Err() == nil {
				log.Printf("run %s start: %v", id, err)
			}
		}()
	}
}

func (s Scheduler) start(ctx context.Context, id string, input []byte) error {
	startCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.Start(startCtx, id, input); err != nil {
		// An RPC error can arrive after Temporal has accepted the workflow.
		// The supervisor reconciles by workflow ID before retrying.
		return err
	}
	return s.advance(ctx, id, Starting, WorkflowStarted, "")
}

func (s Scheduler) claim(ctx context.Context) (string, []byte, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback(ctx)

	// ponytail: serialize the short capacity reservation across dispatchers.
	// Per-user dispatch locks become worthwhile if reservation is a bottleneck.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", dispatchLock); err != nil {
		return "", nil, err
	}
	var id, prompt, chat string
	var ordinal int64
	var input []byte
	err = tx.QueryRow(ctx, `SELECT r.id, r.prompt, COALESCE(r.conversation_id, ''), r.ordinal, r.workflow_input
		FROM agent_runs r
		WHERE r.status = $1
		AND (SELECT count(*) FROM agent_runs active WHERE active.user_id = r.user_id
			AND active.status IN ($2, $3) AND active.background_research = r.background_research)
			< CASE WHEN r.background_research THEN $5::int ELSE $4::int END
		ORDER BY r.ordinal LIMIT 1 FOR UPDATE OF r`, Queued.String(), Starting.String(), Running.String(), MaxForegroundRuns, MaxBackgroundRuns,
	).Scan(&id, &prompt, &chat, &ordinal, &input)
	if err != nil {
		return "", nil, err
	}
	if chat != "" {
		request := executor.Input{Prompt: prompt}
		if input != nil {
			if err := json.Unmarshal(input, &request); err != nil {
				return "", nil, err
			}
		}
		if !executor.IsScheduledWorkflow(request.Workflow) && !executor.IsEnrichmentWorkflow(request.Workflow) && request.Workflow != executor.CompanyResearchWorkflowV1 {
			history, active, queued, err := chatHistory(ctx, tx, chat, ordinal, executor.IsOrchestratorWorkflow(request.Workflow))
			if err != nil {
				return "", nil, err
			}
			// A first saved turn can carry context from the legacy tab chat.
			if len(history) > 0 {
				request.History = history
			}
			request.ActiveResearch = active
			request.QueuedResearch = queued
			if executor.IsOrchestratorWorkflow(request.Workflow) {
				if request.Progress, err = chatProgress(ctx, tx, chat, ordinal); err != nil {
					return "", nil, err
				}
			}
			if executor.IsOrchestratorWorkflow(request.Workflow) && isResearchStatusQuestion(request.Prompt) {
				switch {
				case len(active) > 0:
					request.ResearchStatusReply = "Earlier work in this chat is still running. Its final answer hasn’t been published yet."
					if len(queued) > 0 {
						request.ResearchStatusReply += " More is queued behind it."
					}
				case len(queued) > 0:
					request.ResearchStatusReply = "Earlier work in this chat is queued. It hasn’t started yet."
				default:
					var failure string
					err := tx.QueryRow(ctx, `SELECT CASE WHEN status = $3 THEN COALESCE(failure, 'The research ended without a report.') ELSE '' END FROM agent_runs
						WHERE conversation_id = $1 AND ordinal < $2 AND background_research AND status IN ($3, $4)
						ORDER BY ordinal DESC LIMIT 1`, chat, ordinal, Failed.String(), Succeeded.String()).Scan(&failure)
					if err != nil && !errors.Is(err, pgx.ErrNoRows) {
						return "", nil, err
					}
					if failure != "" {
						request.ResearchStatusReply = failure
					} else if err == nil {
						request.ResearchStatusReply = "Your latest background research finished. Its report is in this conversation."
					}
				}
			}
		}

		input, err = json.Marshal(request)
		if err != nil {
			return "", nil, err
		}
	}
	next, err := transition(Queued, DispatchClaimed)
	if err != nil {
		return "", nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE agent_runs SET status = $2, workflow_input = $3,
		next_check = clock_timestamp() + interval '15 seconds',
		start_deadline = clock_timestamp() + interval '10 minutes' WHERE id = $1`, id, next.String(), input)
	if err != nil {
		return "", nil, err
	}
	return id, input, tx.Commit(ctx)
}

func isResearchStatusQuestion(prompt string) bool {
	prompt = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(prompt)), "’", "'")
	switch strings.TrimRight(prompt, "?.!") {
	case "/status", "did it stop", "did the research stop", "is it running", "is the research running",
		"what's going on", "whats going on", "what is happening now", "research status", "what is the research status":
		return true
	default:
		return false
	}
}

// YieldResearch moves an active turn into the background lane if its account
// has capacity. It reserves capacity under the
// same lock as claim. Retrying a successful yield returns true.
func (s Scheduler) YieldResearch(ctx context.Context, id string) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", dispatchLock); err != nil {
		return false, err
	}
	var yielded bool
	err = tx.QueryRow(ctx, `WITH moved AS (
		UPDATE agent_runs r SET background_research = TRUE
		WHERE r.id = $1 AND r.status IN ($2, $3) AND NOT r.cancel_requested
		AND (r.background_research OR
			(SELECT count(*) FROM agent_runs active WHERE active.user_id = r.user_id
				AND active.status IN ($2, $3) AND active.background_research) < $4
		) RETURNING r.id
	), notified AS (
		SELECT pg_notify('run_events', id) FROM moved
	)
	SELECT EXISTS(SELECT 1 FROM notified)`, id, Starting.String(), Running.String(), MaxBackgroundRuns).Scan(&yielded)
	if err != nil {
		return false, err
	}
	return yielded, tx.Commit(ctx)
}

func chatHistory(ctx context.Context, tx pgx.Tx, chat string, before int64, includeActive bool) ([]agent.Message, []string, []string, error) {
	// Read completed and in-flight turns in one snapshot so a turn finishing
	// during dispatch appears in exactly one category. Turns in a chat run
	// concurrently, so a new turn sees earlier unfinished prompts as pending.
	rows, err := tx.Query(ctx, `WITH completed AS (
		SELECT id, prompt, ordinal, created_at FROM agent_runs
		WHERE conversation_id = $1 AND ordinal < $2 AND status = $3
		ORDER BY ordinal DESC LIMIT 49
	), entries AS (
		SELECT prompt AS body, $3::text AS status, ordinal, created_at, -1 AS seq FROM completed
		UNION ALL
		SELECT m.body, $3, r.ordinal, e.created_at, m.seq
		FROM completed r CROSS JOIN LATERAL run_assistant_messages(r.id) m
		JOIN run_events e ON e.run_id = r.id AND e.seq = m.seq
		UNION ALL
		SELECT left(prompt, 1000), status, ordinal, NULL, -1 FROM agent_runs
		WHERE $4 AND conversation_id = $1 AND ordinal < $2 AND status IN ($5, $6, $7)
	)
	SELECT body, status, seq FROM entries
	ORDER BY created_at DESC NULLS LAST, ordinal DESC, seq DESC`, chat, before, Succeeded.String(), includeActive, Starting.String(), Running.String(), Queued.String())
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	var history []agent.Message
	var active, queued []string
	var size int
	for rows.Next() {
		var body, status string
		var seq int
		if err := rows.Scan(&body, &status, &seq); err != nil {
			return nil, nil, nil, err
		}
		if status == Queued.String() {
			queued = append(queued, body)
			continue
		}
		if status != Succeeded.String() {
			active = append(active, body)
			continue
		}
		size += len(body)
		if size > 128<<10 {
			continue
		}
		role := agent.RoleAssistant
		if seq == -1 {
			role = agent.RoleUser
		}
		history = append(history, agent.Message{Role: role, Text: body})
	}
	slices.Reverse(history)
	slices.Reverse(active)
	slices.Reverse(queued)
	return history, active, queued, rows.Err()
}

// chatProgress gives the orchestrator the unfinished earlier runs and recent
// background outcomes. Deep research children don't journal events, so their
// parent reports stages only.
func chatProgress(ctx context.Context, tx pgx.Tx, chat string, before int64) (string, error) {
	rows, err := tx.Query(ctx, `WITH finished AS (
		SELECT r.prompt, r.ordinal, last_event.created_at AS finished_at,
			CASE WHEN r.status = $6 THEN 'failed: ' || COALESCE(r.failure, 'The research ended without a report.')
				ELSE 'report posted in this conversation' END AS outcome
		FROM agent_runs r CROSS JOIN LATERAL (
			SELECT created_at FROM run_events WHERE run_id = r.id ORDER BY seq DESC LIMIT 1
		) last_event
		WHERE r.conversation_id = $1 AND r.ordinal < $2 AND r.background_research
		AND (r.status = $6 OR (r.status = $7 AND EXISTS (SELECT 1 FROM run_assistant_messages(r.id))))
		AND last_event.created_at > COALESCE((
			SELECT created_at FROM agent_runs
			WHERE conversation_id = $1 AND ordinal < $2 AND NOT background_research
			ORDER BY ordinal DESC LIMIT 1
		), '-infinity'::timestamptz)
		ORDER BY finished_at DESC, r.ordinal LIMIT 5
	)
	SELECT left(r.prompt, 300), r.status, r.background_research,
		extract(epoch FROM clock_timestamp() - r.created_at)::int,
		ARRAY(SELECT c->>'name' FROM run_events e, jsonb_array_elements(e.event->'tool_calls') c
			WHERE e.run_id = r.id AND e.event->>'kind' = 'model_reply' ORDER BY e.seq),
		ARRAY(SELECT DISTINCT ON (u) u FROM (SELECT c->'args'->>'url' AS u, e.seq FROM run_events e, jsonb_array_elements(e.event->'tool_calls') c
			WHERE e.run_id = r.id AND e.event->>'kind' = 'model_reply' AND c->>'name' IN ('browse', 'browser_open')
			AND jsonb_typeof(c->'args') = 'object') pages WHERE u IS NOT NULL ORDER BY u, seq DESC),
		COALESCE((SELECT left(body, 400) FROM run_assistant_messages(r.id) ORDER BY seq DESC LIMIT 1), ''),
		NULL AS finished_at, '' AS outcome, r.ordinal
		FROM agent_runs r WHERE r.conversation_id = $1 AND r.ordinal < $2 AND r.status IN ($3, $4, $5)
	UNION ALL
	SELECT left(prompt, 300), '', true, 0, ARRAY[]::text[], ARRAY[]::text[], '', finished_at, outcome, ordinal
	FROM finished
	ORDER BY finished_at DESC NULLS FIRST, ordinal`, chat, before, Queued.String(), Starting.String(), Running.String(), Failed.String(), Succeeded.String())
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	var wroteFinished bool
	for rows.Next() {
		var prompt, status, last string
		var background bool
		var seconds int
		var calls, pages []string
		var finishedAt *time.Time
		var outcome string
		if err := rows.Scan(&prompt, &status, &background, &seconds, &calls, &pages, &last, &finishedAt, &outcome, nil); err != nil {
			return "", err
		}
		if finishedAt != nil {
			if !wroteFinished {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString("Recently finished\n")
				wroteFinished = true
			}
			fmt.Fprintf(&b, "- %q at %s: %s\n", prompt, finishedAt.UTC().Format(time.RFC3339), outcome)
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Running or queued\n")
		}
		lane := "in the foreground"
		if background {
			lane = "in the background"
		}
		fmt.Fprintf(&b, "- %q: %s %s for %s.", prompt, status, lane, (time.Duration(seconds) * time.Second).String())
		counts := map[string]int{}
		var stage string
		for _, name := range calls {
			counts[name]++
			if s, ok := strings.CutPrefix(name, "deep_research_"); ok {
				stage = s
			}
		}
		if stage != "" {
			fmt.Fprintf(&b, " Deep research stage: %s.", stage)
		}
		if n := counts["web_search"]; n > 0 {
			fmt.Fprintf(&b, " Web searches: %d.", n)
		}
		if n := counts[tool.ResearchName]; n > 0 {
			b.WriteString(" Delegated investigations are running.")
		}
		if len(pages) > 0 {
			fmt.Fprintf(&b, " Pages read (%d): %s.", len(pages), strings.Join(pages[:min(len(pages), 6)], ", "))
		}
		if last != "" {
			fmt.Fprintf(&b, " Last message to the user: %q.", last)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String()), rows.Err()
}
