package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	inertia "github.com/romsar/gonertia/v2"

	"nomanqureshi.dev/hpyo-agent/db"
	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

func childEventsTestServer(t *testing.T) *server {
	t.Helper()
	dsn := os.Getenv("HYPO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set HYPO_TEST_DATABASE_URL to run the Postgres child event tests")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	schema := pgx.Identifier{"test_" + strings.ToLower(rand.Text())}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ", public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, migration := range []string{
		"20261119191023_create_users.sql",
		"20261120223657_create_run_events.sql",
		"20261121174419_create_run_artifacts.sql",
		"20261122004308_durable_conversations.sql",
		"20261122005314_add_memory.sql",
		"20261122012539_one_shot_schedules.sql",
		"20261122013529_recurring_schedules.sql",
		"20261122014500_assistant_messages.sql",
		"20261122015500_research_lane.sql",
		"20261122015600_conversation_run_lanes.sql",
		"20261122015700_run_cancellation.sql",
		"20261122020000_run_child_events.sql",
		"20261129160500_enrichment_sheets.sql",
	} {
		sql, err := db.Migrations.ReadFile("migrations/" + migration)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(sql), "-- +goose Down")
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("%s: %v", migration, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, name, email, password_hash) VALUES (1, 'One', 'one@test', '-');
		INSERT INTO conversations (id, user_id, title) VALUES ('chat', 1, 'Test chat');
		INSERT INTO agent_runs (id, user_id, conversation_id, prompt, status)
		VALUES ('root', 1, 'chat', 'Investigate', 'running')`); err != nil {
		t.Fatal(err)
	}
	app, err := inertia.New("<html></html>")
	if err != nil {
		t.Fatal(err)
	}
	return &server{db: pool, hub: newHub(), app: &inertia.ViteInstance{Inertia: app}}
}

func displayToolCall(name string) agent.Event {
	return agent.Event{Kind: agent.ModelReply, ToolCalls: []agent.ToolCall{{ID: "call", Name: name, Args: json.RawMessage("{}")}}}
}

func TestAgentPageLoadsChildEvents(t *testing.T) {
	s := childEventsTestServer(t)
	ctx := t.Context()
	sink := runtime.Scheduler{DB: s.db}
	const searchHeader = "1. Results\n   https://example.test/source\n   "
	const browseHeader = "# Evidence\nhttps://example.test/evidence\n\n"
	const marker = "[artifact:a-ABCD2]"
	padding := strings.Repeat("é", 1600)
	for seq, event := range []agent.Event{
		{Kind: agent.UserMessage, Text: "Investigate"},
		displayToolCall("web_search"),
		{Kind: agent.ToolResult, CallID: "call", Text: searchHeader + padding},
		displayToolCall("browser_screenshot"),
		{Kind: agent.ToolResult, CallID: "call", Text: "Screenshot: " + marker},
		displayToolCall("research"),
		{Kind: agent.ToolResult, CallID: "call", Text: "Internal notes"},
		{Kind: agent.ModelReply, Text: "Report"},
	} {
		if err := sink.AppendStreamEvent(ctx, "root", "", seq, event); err != nil {
			t.Fatal(err)
		}
	}
	for seq, event := range []agent.Event{
		{Kind: agent.UserMessage, Text: "Read evidence"},
		displayToolCall("browse"),
		{Kind: agent.ToolResult, CallID: "call", Text: browseHeader + padding, IsError: true},
		displayToolCall("other"),
		{Kind: agent.ToolResult, CallID: "call", Text: padding},
	} {
		if err := sink.AppendStreamEvent(ctx, "root/1", "Evidence", seq, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := sink.AppendStreamEvent(ctx, "root/0", "Later lane", 0, agent.Event{Kind: agent.UserMessage, Text: "Follow up"}); err != nil {
		t.Fatal(err)
	}
	// Give the lanes distinct first-event times independent of clock resolution.
	if _, err := s.db.Exec(ctx, "UPDATE run_child_events SET created_at = now() - interval '1 second' WHERE child_id = 'root/1'"); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest("GET", "/agent?chat=chat", nil)
	r.Header.Set("X-Inertia", "true")
	w := httptest.NewRecorder()
	s.agentPage(w, r.WithContext(context.WithValue(r.Context(), userKey{}, &user{ID: 1})))
	var page struct {
		Props struct{ Runs []chatRun }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil || len(page.Props.Runs) != 1 {
		t.Fatalf("agent page response %d: %s (%v)", w.Code, w.Body, err)
	}
	run := page.Props.Runs[0]
	if len(run.Events) != 7 || run.Events[1].Text != searchHeader+strings.Repeat("é", 1500-len(searchHeader)) ||
		run.Events[3].Text != marker || run.Events[5].Text != "" || run.Events[6].AssistantMessage != "Report" {
		t.Fatal("page did not cap the root search, preserve its artifact marker and assistant message, and strip other tool text")
	}
	if len(run.Children) != 2 || run.Children[0].ID != "root/1" || run.Children[0].Title != "Evidence" || run.Children[1].ID != "root/0" {
		t.Fatal("page did not return the titled child runs in first-event order")
	}
	events := run.Children[0].Events
	if len(events) != 5 || events[2].Text != browseHeader+strings.Repeat("é", 1500-len(browseHeader)) ||
		events[2].CallID != "call" || !events[2].IsError || events[4].Text != padding {
		t.Fatal("page did not cap the child browse result and preserve other child results")
	}
	for seq, event := range events {
		if event.Seq != seq {
			t.Fatalf("child event sequence = %d, want %d", event.Seq, seq)
		}
	}
}

func TestFollowRunStreamsChildEventsInSequence(t *testing.T) {
	s := childEventsTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sink := runtime.Scheduler{DB: s.db}
	appendEvent := func(id, title string, seq int, event agent.Event) {
		t.Helper()
		if err := sink.AppendStreamEvent(ctx, id, title, seq, event); err != nil {
			t.Fatal(err)
		}
	}
	const header = "1. Result\n   https://example.test/source\n   "
	longText := header + strings.Repeat("x", 1600)
	appendEvent("root", "", 0, agent.Event{Kind: agent.UserMessage, Text: "Investigate"})
	appendEvent("root", "", 1, displayToolCall("web_search"))
	appendEvent("root", "", 2, agent.Event{Kind: agent.ToolResult, CallID: "call", Text: longText})
	appendEvent("root/0", "Evidence", 1, displayToolCall("web_search"))
	appendEvent("root/0", "Evidence", 0, agent.Event{Kind: agent.UserMessage, Text: "Search"})
	appendEvent("root/1", "", 0, agent.Event{Kind: agent.UserMessage, Text: "Read"})

	watch := func(after int) <-chan runFrame {
		out := make(chan runFrame)
		go func() {
			defer close(out)
			s.followRun(ctx, "root", after, func(frame runFrame) error {
				select {
				case out <- frame:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		return out
	}
	next := func(out <-chan runFrame, kind, child string, seq int) runFrame {
		t.Helper()
		select {
		case frame, ok := <-out:
			if !ok || frame.Type != kind || frame.RunID != "root" || frame.ChildID != child || frame.Seq != seq {
				t.Fatalf("frame = %+v, want %s %q seq %d", frame, kind, child, seq)
			}
			return frame
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return runFrame{}
		}
	}
	out := watch(1)
	next(out, "lifecycle", "", 0)
	if got := next(out, "event", "", 2).Event.Text; got != longText[:1500] {
		t.Fatal("live root search text was not capped")
	}
	if got := next(out, "child_event", "root/0", 0).Title; got == nil || *got != "Evidence" {
		t.Fatalf("missing title for root/0: %v", got)
	}
	next(out, "child_event", "root/0", 1)
	if got := next(out, "child_event", "root/1", 0).Title; got == nil || *got != "" {
		t.Fatalf("missing empty title for root/1: %v", got)
	}
	appendEvent("root/0", "Evidence", 2, agent.Event{Kind: agent.ToolResult, CallID: "call", Text: longText})
	s.hub.wake("root")
	if got := next(out, "child_event", "root/0", 2).Event.Text; got != longText[:1500] {
		t.Fatal("live child search text was not capped across wakes")
	}

	appendEvent("root", "", 3, agent.Event{Kind: agent.ModelReply, Text: "Report"})
	s.hub.wake("root")
	next(out, "lifecycle", "", 0)
	next(out, "event", "", 3)
	next(out, "end", "", 0)

	resumed := watch(3)
	next(resumed, "lifecycle", "", 0)
	for seq := range 3 {
		next(resumed, "child_event", "root/0", seq)
	}
	next(resumed, "child_event", "root/1", 0)
	next(resumed, "end", "", 0)
}
