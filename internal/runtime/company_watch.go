package runtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
)

var ErrInvalidCompanyWatch = errors.New("enter a company, its official domain, a valid time and timezone")

func (s Scheduler) CreateCompanyWatch(ctx context.Context, owner int64, sourceRun, localTime, timezone string, watch executor.CompanyWatch) (Schedule, error) {
	if timezone == "" || timezone == "Local" || len(timezone) > 100 {
		return Schedule{}, ErrInvalidCompanyWatch
	}
	zone, err := time.LoadLocation(timezone)
	clock, clockErr := time.Parse("15:04", localTime)
	if err != nil || clockErr != nil || !executor.ValidCompanyWatch(watch) {
		return Schedule{}, ErrInvalidCompanyWatch
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Schedule{}, err
	}
	defer tx.Rollback(ctx)
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp() FROM users WHERE id=$1 FOR UPDATE", owner).Scan(&now); err != nil {
		return Schedule{}, err
	}
	var chat string
	if err := tx.QueryRow(ctx, `SELECT conversation_id FROM agent_runs
		WHERE id=$1 AND user_id=$2 AND status='succeeded' AND conversation_id IS NOT NULL
		AND convert_from(workflow_input,'UTF8')::jsonb->>'workflow'=$3`, sourceRun, owner, executor.CompanyResearchWorkflowV1).Scan(&chat); err != nil {
		return Schedule{}, err
	}
	local := now.In(zone)
	wall := time.Date(local.Year(), local.Month(), local.Day(), clock.Hour(), clock.Minute(), 0, 0, time.UTC)
	first := resolveWallTime(wall, zone)
	for !first.After(now) {
		wall = wall.AddDate(0, 0, 1)
		first = resolveWallTime(wall, zone)
	}
	prompt := "Personnel watch · " + watch.Company
	data, err := json.Marshal(executor.Input{Workflow: executor.CompanyWatchWorkflowV1, Prompt: prompt, CompanyWatch: &watch})
	if err != nil {
		return Schedule{}, err
	}
	row := tx.QueryRow(ctx, `INSERT INTO schedules (id,user_id,conversation_id,source_key,prompt,fire_at,timezone,next_check,status,workflow_input,repeat,starts_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$6,'pending',$8,'daily',$6)
		ON CONFLICT (source_key) DO UPDATE SET source_key=schedules.source_key
		WHERE schedules.user_id=EXCLUDED.user_id AND schedules.conversation_id=EXCLUDED.conversation_id
		RETURNING id,conversation_id,prompt,fire_at,timezone,status,COALESCE(run_id,''),repeat,starts_at,NULL::jsonb,true`,
		"sched-"+rand.Text(), owner, chat, "company-watch/"+sourceRun, prompt, first, timezone, data)
	schedule, err := scanScheduleData(row)
	if err != nil {
		return Schedule{}, err
	}
	return schedule, tx.Commit(ctx)
}

func (s Scheduler) LoadCompanyWatchBaseline(ctx context.Context, scheduleID string) (executor.CompanyWatchResult, error) {
	var result executor.CompanyWatchResult
	var data []byte
	err := s.DB.QueryRow(ctx, `SELECT a.data FROM schedule_occurrences o
		JOIN agent_runs r ON r.id=o.run_id AND r.status='succeeded'
		JOIN run_artifacts a ON a.key=r.id||$2
		WHERE o.schedule_id=$1 ORDER BY o.scheduled_for DESC LIMIT 1`, scheduleID, executor.CompanyWatchResultKey).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	return result, json.Unmarshal(data, &result)
}

func (s Scheduler) SaveCompanyWatchResult(ctx context.Context, input executor.CompanyWatchSave) (struct{}, error) {
	data, err := json.Marshal(input.Result)
	if err != nil {
		return struct{}{}, err
	}
	key := input.RunID + executor.CompanyWatchResultKey
	_, err = s.DB.Exec(ctx, `INSERT INTO run_artifacts (id,key,run_id,mime,data)
		VALUES ($1,$1,$2,'application/json',$3) ON CONFLICT (key) DO NOTHING`, key, input.RunID, data)
	return struct{}{}, err
}

type CompanyWatchUpdate struct {
	ID        string    `json:"id"`
	Report    string    `json:"report"`
	CheckedAt time.Time `json:"checked_at"`
}

func (s Scheduler) CompanyWatchUpdates(ctx context.Context, owner int64, chat string) ([]CompanyWatchUpdate, error) {
	rows, err := s.DB.Query(ctx, `SELECT r.id,convert_from(a.data,'UTF8')::jsonb->>'report',o.scheduled_for
		FROM schedules s JOIN schedule_occurrences o ON o.schedule_id=s.id
		JOIN agent_runs r ON r.id=o.run_id AND r.user_id=s.user_id AND r.status='succeeded'
		JOIN run_artifacts a ON a.key=r.id||$3
		WHERE s.user_id=$1 AND s.conversation_id=$2 AND convert_from(a.data,'UTF8')::jsonb->>'outcome'='changed'
		ORDER BY o.scheduled_for DESC LIMIT 30`, owner, chat, executor.CompanyWatchResultKey)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CompanyWatchUpdate, error) {
		var result CompanyWatchUpdate
		err := row.Scan(&result.ID, &result.Report, &result.CheckedAt)
		return result, err
	})
}
