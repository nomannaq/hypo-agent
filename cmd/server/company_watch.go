package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

func (s *server) startCompanyWatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Company  string `json:"company"`
		Domain   string `json:"domain"`
		Time     string `json:"time"`
		Timezone string `json:"timezone"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	watch := executor.CompanyWatch{Company: strings.TrimSpace(input.Company), Domain: strings.TrimPrefix(strings.ToLower(strings.TrimSpace(input.Domain)), "www.")}
	schedule, err := s.scheduler.CreateCompanyWatch(r.Context(), currentUser(r).ID, r.PathValue("id"), input.Time, input.Timezone, watch)
	switch {
	case errors.Is(err, runtime.ErrInvalidCompanyWatch):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		s.fail(w, err)
	case schedule.Status != runtime.SchedulePending:
		http.Error(w, "This briefing already has a stopped watch. Run a new briefing to start another.", http.StatusConflict)
	default:
		sendEnrichmentJSON(w, schedule)
	}
}

func (s *server) companyWatchUpdates(w http.ResponseWriter, r *http.Request) {
	updates, err := s.scheduler.CompanyWatchUpdates(r.Context(), currentUser(r).ID, r.URL.Query().Get("chat"))
	if err != nil {
		s.fail(w, err)
		return
	}
	sendEnrichmentJSON(w, updates)
}
