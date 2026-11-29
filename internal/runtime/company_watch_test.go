package runtime

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
)

func TestCompanyWatchUsesRecurringScheduleAndPublishesOnlyChanges(t *testing.T) {
	pool := runtimeTestDB(t, "20261122005314_add_memory.sql", "20261122012539_one_shot_schedules.sql", "20261122013529_recurring_schedules.sql")
	s := Scheduler{DB: pool}
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,name,email,password_hash) VALUES (1,'One','one@watch.test','-'),(2,'Two','two@watch.test','-')")
	exec("INSERT INTO conversations(id,user_id,title) VALUES ('chat',1,'Example')")
	raw, _ := json.Marshal(executor.Input{Workflow: executor.CompanyResearchWorkflowV1, Prompt: "Example"})
	exec("INSERT INTO agent_runs(id,user_id,conversation_id,prompt,status,workflow_input) VALUES ('brief',1,'chat','Example','succeeded',$1)", raw)
	watch := executor.CompanyWatch{Company: "Example", Domain: "example.org"}
	if _, err := s.CreateCompanyWatch(ctx, 2, "brief", "09:00", "Europe/Helsinki", watch); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("another account could schedule the briefing: %v", err)
	}
	series, err := s.CreateCompanyWatch(ctx, 1, "brief", "09:00", "Europe/Helsinki", watch)
	if err != nil || series.Repeat != Daily || series.ConversationID != "chat" || !series.CompanyWatch {
		t.Fatalf("watch creation: %+v %v", series, err)
	}
	duplicate, err := s.CreateCompanyWatch(ctx, 1, "brief", "09:00", "Europe/Helsinki", watch)
	if err != nil || duplicate.ID != series.ID {
		t.Fatalf("duplicate watch: %+v %v", duplicate, err)
	}
	for i, outcome := range []string{"baseline", "failed", "changed", "quiet"} {
		at := time.Now().UTC().Truncate(time.Second).Add(time.Duration(-50+i*5) * time.Second)
		exec("UPDATE schedules SET fire_at=$2,next_check=$2 WHERE id=$1", series.ID, at)
		if err := s.fireOne(ctx); err != nil {
			t.Fatal(err)
		}
		var runID string
		var input []byte
		var attached bool
		var background bool
		if err := pool.QueryRow(ctx, `SELECT r.id,r.workflow_input,r.conversation_id IS NOT NULL,r.background_research
			FROM schedule_occurrences o JOIN agent_runs r ON r.id=o.run_id WHERE o.schedule_id=$1 AND o.scheduled_for=$2`, series.ID, at).
			Scan(&runID, &input, &attached, &background); err != nil {
			t.Fatal(err)
		}
		var payload executor.Input
		if err := json.Unmarshal(input, &payload); err != nil || payload.CompanyWatch == nil || payload.CompanyWatch.ScheduleID != series.ID ||
			!payload.CompanyWatch.Through.Equal(at) || attached || !background {
			t.Fatalf("wrong occurrence input: %+v, attached=%v, background=%v, %v", payload, attached, background, err)
		}
		if outcome == "failed" {
			exec("UPDATE agent_runs SET status='failed' WHERE id=$1", runID)
			previous, err := s.LoadCompanyWatchBaseline(ctx, series.ID)
			if err != nil || previous.Outcome != "baseline" {
				t.Fatalf("failed run advanced checkpoint: %+v %v", previous, err)
			}
			continue
		}
		result := executor.CompanyWatchResult{Through: at, Outcome: outcome}
		if outcome == "changed" {
			result.Report = "A sourced role change"
		}
		if _, err := s.SaveCompanyWatchResult(ctx, executor.CompanyWatchSave{RunID: runID, Result: result}); err != nil {
			t.Fatal(err)
		}
		exec("UPDATE agent_runs SET status='succeeded' WHERE id=$1", runID)
	}
	updates, err := s.CompanyWatchUpdates(ctx, 1, "chat")
	if err != nil || len(updates) != 1 || updates[0].Report != "A sourced role change" {
		t.Fatalf("updates: %+v %v", updates, err)
	}
	if foreign, err := s.CompanyWatchUpdates(ctx, 2, "chat"); err != nil || len(foreign) != 0 {
		t.Fatalf("cross-owner updates: %+v %v", foreign, err)
	}
	listed, err := s.ListSchedules(ctx, 1)
	if err != nil || len(listed) != 1 || !listed[0].CompanyWatch || listed[0].LastOccurrence == nil || listed[0].LastOccurrence.WatchOutcome != "quiet" {
		t.Fatalf("schedule status: %+v %v", listed, err)
	}
}
