package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	inertia "github.com/romsar/gonertia/v2"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

type conversationLink struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type chatRun struct {
	ID                 string           `json:"id"`
	Prompt             string           `json:"prompt"`
	Events             []storedRunEvent `json:"events"`
	Children           []storedChildRun `json:"children,omitempty"`
	Failure            string           `json:"failure"`
	Status             runtime.Status   `json:"status"`
	Scheduled          bool             `json:"scheduled,omitempty"`
	DeepResearch       bool             `json:"deep_research,omitempty"`
	CompanyResearch    bool             `json:"company_research,omitempty"`
	Enrichment         bool             `json:"enrichment,omitempty"`
	BackgroundResearch bool             `json:"background_research,omitempty"`
	CreatedAt          string           `json:"created_at,omitempty"`
	FinishedAt         string           `json:"finished_at,omitempty"`
}

type storedRunEvent struct {
	publicRunEvent
	Seq int `json:"seq"`
}

type storedChildRun struct {
	ID     string           `json:"id"`
	Title  string           `json:"title"`
	Events []storedRunEvent `json:"events"`
}

var artifactMarker = regexp.MustCompile(`\[artifact:a-[A-Z2-7]+\]$`)

// eventDisplay matches results against the current reply, since a later reply
// can reuse a call ID. Keep the journal's full text for the workflow.
type eventDisplay struct {
	pending []agent.ToolCall
}

func (d *eventDisplay) event(e agent.Event, stripOtherResults bool) agent.Event {
	switch e.Kind {
	case agent.ModelReply:
		d.pending = slices.Clone(e.ToolCalls)
	case agent.ToolResult:
		i := slices.IndexFunc(d.pending, func(call agent.ToolCall) bool { return call.ID == e.CallID })
		var name string
		if i >= 0 {
			name = d.pending[i].Name
			d.pending = slices.Delete(d.pending, i, i+1)
		}
		switch name {
		case "web_search", "browse":
			const limit = 1500
			count := 0
			for offset := range e.Text {
				if count == limit {
					e.Text = e.Text[:offset]
					break
				}
				count++
			}
		default:
			if stripOtherResults {
				e.Text = artifactMarker.FindString(e.Text)
			}
		}
	}
	return e
}

func runTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	// Fixed-width UTC timestamps sort chronologically at Postgres precision.
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func (s *server) conversationLinks(ctx context.Context, owner int64) ([]conversationLink, error) {
	rows, err := s.db.Query(ctx, `SELECT id, title FROM conversations WHERE user_id = $1
		ORDER BY created_at DESC, id`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[conversationLink])
}

func (s *server) renameConversation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if !s.decode(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > 80 || strings.ContainsAny(title, "\x00\r\n") {
		http.Error(w, "Enter a single-line chat name between 1 and 80 characters.", http.StatusBadRequest)
		return
	}
	result, err := s.db.Exec(r.Context(), "UPDATE conversations SET title = $1 WHERE id = $2 AND user_id = $3", title, r.PathValue("id"), currentUser(r).ID)
	switch {
	case err != nil:
		s.fail(w, err)
	case result.RowsAffected() == 0:
		http.NotFound(w, r)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) deleteConversation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner, id := currentUser(r).ID, r.PathValue("id")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback(ctx)

	// Admission and recurring schedules use this same owner lock.
	if _, err := tx.Exec(ctx, "SELECT id FROM users WHERE id = $1 FOR UPDATE", owner); err != nil {
		s.fail(w, err)
		return
	}
	var busy bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM agent_runs r WHERE r.user_id = c.user_id AND r.status IN ('queued', 'starting', 'running')
		AND (r.conversation_id = c.id OR EXISTS (
			SELECT 1 FROM schedules s JOIN schedule_occurrences o ON o.schedule_id=s.id
			WHERE s.conversation_id=c.id AND s.user_id=c.user_id AND o.run_id=r.id
		))
	) FROM conversations c WHERE c.id = $1 AND c.user_id = $2`, id, owner).Scan(&busy)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
		return
	case err != nil:
		s.fail(w, err)
		return
	case busy:
		http.Error(w, "Stop any queued or running work in this chat, then try again.", http.StatusConflict)
		return
	}

	// Watch runs live outside the chat transcript but belong to its schedule.
	if _, err := tx.Exec(ctx, `DELETE FROM agent_runs r USING schedules s, schedule_occurrences o
		WHERE s.conversation_id=$1 AND s.user_id=$2 AND o.schedule_id=s.id
		AND r.id=o.run_id AND r.user_id=$2 AND r.conversation_id IS NULL`, id, owner); err != nil {
		s.fail(w, err)
		return
	}
	if _, err := tx.Exec(ctx, "DELETE FROM conversations WHERE id = $1 AND user_id = $2", id, owner); err != nil {
		s.fail(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) agentPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := currentUser(r).ID
	chats, err := s.conversationLinks(ctx, owner)
	if err != nil {
		s.fail(w, err)
		return
	}
	id := r.URL.Query().Get("chat")
	runs := []chatRun{}
	if id != "" {
		found := false
		for _, chat := range chats {
			if chat.ID == id {
				found = true
				break
			}
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		rows, err := s.db.Query(ctx, `SELECT r.id, r.prompt, r.status, CASE r.status
			WHEN 'failed' THEN COALESCE(r.failure, 'The run stopped without a reply.')
			ELSE '' END, CASE WHEN r.status IN ('succeeded', 'failed') THEN COALESCE((
				SELECT jsonb_agg(
					e.event ||
					jsonb_strip_nulls(jsonb_build_object('seq', e.seq, 'assistant_message', m.body))
					ORDER BY e.seq)
				FROM run_events e LEFT JOIN run_assistant_messages(r.id) m USING (seq)
				WHERE e.run_id = r.id AND e.event->>'kind' <> 'user_message'
			), '[]'::jsonb) ELSE '[]'::jsonb END, EXISTS (SELECT 1 FROM schedules WHERE run_id = r.id)
			OR EXISTS (SELECT 1 FROM schedule_occurrences WHERE run_id = r.id), r.background_research,
			COALESCE(convert_from(r.workflow_input, 'UTF8')::jsonb->>'workflow', ''), r.created_at,
			CASE WHEN r.status IN ('succeeded', 'failed') THEN (
				SELECT created_at FROM run_events WHERE run_id = r.id ORDER BY seq DESC LIMIT 1
			) END, COALESCE((
				SELECT jsonb_agg(jsonb_build_object('id', child_id, 'title', title, 'events', events)
					ORDER BY first_event, child_id)
				FROM (
					SELECT child_id, (array_agg(title ORDER BY seq))[1] AS title, min(created_at) AS first_event,
						jsonb_agg(event || jsonb_build_object('seq', seq) ORDER BY seq) AS events
					FROM run_child_events WHERE root_run_id = r.id GROUP BY child_id
				) children
			), '[]'::jsonb)
			FROM agent_runs r
			WHERE r.conversation_id = $1 AND r.user_id = $2 ORDER BY r.ordinal`, id, owner)
		if err != nil {
			s.fail(w, err)
			return
		}
		runs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (chatRun, error) {
			var run chatRun
			var raw, workflow string
			var created time.Time
			var finished *time.Time
			if err := row.Scan(&run.ID, &run.Prompt, &raw, &run.Failure, &run.Events, &run.Scheduled, &run.BackgroundResearch, &workflow, &created, &finished, &run.Children); err != nil {
				return run, err
			}
			var display eventDisplay
			for i := range run.Events {
				run.Events[i].Event = display.event(run.Events[i].Event, true)
			}
			for _, child := range run.Children {
				var display eventDisplay
				for i := range child.Events {
					child.Events[i].Event = display.event(child.Events[i].Event, false)
				}
			}
			run.CreatedAt = runTimestamp(created)
			if finished != nil {
				run.FinishedAt = runTimestamp(*finished)
			}
			run.DeepResearch = executor.IsDeepResearchWorkflow(workflow)
			run.CompanyResearch = workflow == executor.CompanyResearchWorkflowV1
			run.Enrichment = executor.IsEnrichmentWorkflow(workflow)
			return run, run.Status.UnmarshalText([]byte(raw))
		})
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	props := inertia.Props{"conversations": chats, "conversationID": id, "runs": runs, "newChat": r.URL.Query().Has("new")}
	s.render(w, r, "agent", props)
}
