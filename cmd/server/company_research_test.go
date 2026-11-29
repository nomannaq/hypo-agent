package main

import (
	"encoding/json"
	"errors"
	"testing"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

func TestCompanyResearchAdmission(t *testing.T) {
	s := childEventsTestServer(t)
	s.scheduler = runtime.Scheduler{DB: s.db}
	ctx := t.Context()
	request := runRequest{Prompt: "Example, example.org", RequestID: "company-research", CompanyResearch: true}
	receipt, err := s.admitRun(ctx, 1, request)
	if err != nil || receipt.ID == "" || receipt.ConversationID == "" {
		t.Fatalf("company research was not saved to chat: %+v %v", receipt, err)
	}
	var workflow []byte
	var background bool
	if err := s.db.QueryRow(ctx, "SELECT workflow_input,background_research FROM agent_runs WHERE id=$1", receipt.ID).Scan(&workflow, &background); err != nil {
		t.Fatal(err)
	}
	var input executor.Input
	if err := json.Unmarshal(workflow, &input); err != nil || input.Workflow != executor.CompanyResearchWorkflowV1 || !background || input.Prompt != request.Prompt {
		t.Fatalf("wrong company run profile: %+v, background %t, %v", input, background, err)
	}
	if duplicate, err := s.admitRun(ctx, 1, request); err != nil || duplicate.ID != receipt.ID {
		t.Fatalf("a retry created a different run: %+v, %v", duplicate, err)
	}
	request.CompanyResearch = false
	if _, err := s.admitRun(ctx, 1, request); !errors.Is(err, runtime.ErrRequestConflict) {
		t.Fatalf("the same request ID was accepted as chat: %v", err)
	}
	request.CompanyResearch, request.DeepResearch = true, true
	if _, err := s.admitRun(ctx, 1, request); !errors.Is(err, errInvalidRun) {
		t.Fatalf("mixed company and deep research modes were accepted: %v", err)
	}
}
