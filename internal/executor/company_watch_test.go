package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"nomanqureshi.dev/hpyo-agent/internal/kernel/memkernel"
	"nomanqureshi.dev/hpyo-agent/internal/model"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

func TestCompanyWatchComparesVerifiedEvents(t *testing.T) {
	const source = "https://example.org/news"
	const date = "2026-11-24"
	at, _ := time.Parse(time.DateOnly, date)
	w := CompanyWatch{Company: "Example", Domain: "example.org", Through: at.Add(12 * time.Hour)}
	hire := CompanyWatchEvent{Kind: "hire", Person: "Alex Park", Role: "Engineering Director", EventDate: date, Source: source, Quote: "Example hired Alex Park as Engineering Director."}
	promotion := CompanyWatchEvent{Kind: "role_change", Person: "Sam River", Role: "Head of Product", EventDate: date, Source: source, Quote: "Example promoted Sam River to Head of Product."}
	departure := CompanyWatchEvent{Kind: "departure", Person: "Jordan Riley", PreviousRole: "Chief Operating Officer", EventDate: date, Source: source, Quote: "Jordan Riley departed from Example as Chief Operating Officer."}
	namesake := CompanyWatchEvent{Kind: "hire", Person: "Taylor North", Role: "Chief Architect", EventDate: date, Source: source, Quote: "Other Company hired Taylor North as Chief Architect."}
	pages := []watchPage{{tool.CompanyWatchSource{URL: source, Date: date}, strings.Join([]string{hire.Quote, promotion.Quote, departure.Quote, namesake.Quote}, " ")}}
	from := at.AddDate(0, 0, -3)
	baseline := compareCompanyWatch(w, from, CompanyWatchResult{}, pages, []CompanyWatchEvent{hire})
	if baseline.Outcome != "baseline" || baseline.Report != "" || len(baseline.Known) != 1 {
		t.Fatalf("wrong baseline: %+v", baseline)
	}
	w.Through = w.Through.AddDate(0, 0, 1)
	repost := hire
	repost.Kind = "role_change"
	forged := hire
	forged.Person = "Fabricated Person"
	forged.Quote = "Example hired Fabricated Person as Engineering Director."
	changed := compareCompanyWatch(w, from, baseline, pages, []CompanyWatchEvent{repost, promotion, departure, namesake, forged})
	if changed.Outcome != "changed" || len(changed.Known) != 3 || !strings.Contains(changed.Report, "Sam River") ||
		!strings.Contains(changed.Report, "Jordan Riley") || strings.Contains(changed.Report, "Alex Park") ||
		strings.Contains(changed.Report, "Taylor North") || strings.Contains(changed.Report, "Fabricated Person") {
		t.Fatalf("wrong personnel delta: %+v", changed)
	}
	quiet := compareCompanyWatch(w, from, changed, pages, []CompanyWatchEvent{promotion, departure})
	if quiet.Outcome != "quiet" || quiet.Report != "" || len(quiet.Known) != 3 {
		t.Fatalf("repeated announcement was published: %+v", quiet)
	}
}

func TestCompanyWatchSearchFailureLeavesCheckpointUntouched(t *testing.T) {
	runner := Runner{Model: &scripted{replies: []model.Response{{Content: "[]"}}}}
	k := memkernel.New()
	k.Register(CompanyWatchWorkflowV1, runner.CompanyWatchWorkflow)
	k.RegisterActivity(watchLoad.Name, watchLoad.Func(func(context.Context, string) (CompanyWatchResult, error) { return CompanyWatchResult{}, nil }))
	providerError := errors.New("provider unavailable")
	k.RegisterActivity(watchSearch.Name, watchSearch.Func(func(context.Context, CompanyWatchWindow) ([]tool.CompanyWatchSource, error) {
		return nil, providerError
	}))
	k.RegisterActivity(watchSave.Name, watchSave.Func(func(context.Context, CompanyWatchSave) (struct{}, error) {
		t.Error("a failed search advanced the checkpoint")
		return struct{}{}, nil
	}))
	wire, _ := json.Marshal(Input{CompanyWatch: &CompanyWatch{Company: "Example", Domain: "example.org", ScheduleID: "schedule", Through: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)}})
	if _, err := k.Run(t.Context(), "watch", CompanyWatchWorkflowV1, wire); err == nil || !strings.Contains(err.Error(), providerError.Error()) {
		t.Fatalf("expected failed check, got %v", err)
	}
}
