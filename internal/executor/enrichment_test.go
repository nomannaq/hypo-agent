package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/kernel/memkernel"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

func TestEnrichmentPreservesInputAndReplaysRowReceipts(t *testing.T) {
	var starts, polls atomic.Int32
	const source = "https://example.org/about"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test" {
			t.Errorf("provider authorization = %q", got)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /research":
			i := starts.Add(1)
			var request tool.ResearchRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if len(request.OutputSchema) != 2 || request.OutputSchema["properties"] == nil || request.OutputSchema["required"] == nil {
				t.Errorf("unexpected Tavily root schema: %+v", request.OutputSchema)
			}
			fields, _ := request.OutputSchema["properties"].(map[string]any)
			if request.Model != "mini" || fields["field_2"] == nil || (fields["field_1"] != nil) != (i == 2) {
				t.Errorf("wrong scope for row %d: %+v", i, request)
			}
			if i == 1 {
				w.WriteHeader(http.StatusOK) // The live API also acknowledges submissions with 200.
			} else {
				w.WriteHeader(http.StatusCreated)
			}
			fmt.Fprintf(w, `{"request_id":"task-%d","status":"pending"}`, i)
		case "GET /research/task-1":
			polls.Add(1)
			fmt.Fprintf(w, `{"status":"completed","content":{"field_2":{"value":"Bristol | UK","source":%q}},"sources":[{"url":%q}]}`, source, source)
		case "GET /research/task-2":
			polls.Add(1)
			fmt.Fprint(w, `{"status":"failed"}`)
		default:
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	searcher := tool.Searcher{TavilyURL: provider.URL, TavilyKey: "test"}
	k := memkernel.New()
	runner := &Runner{}
	k.Register(EnrichmentWorkflowName, runner.EnrichmentWorkflow)
	for name, fn := range EnrichmentActivities(func(ctx context.Context, in EnrichmentStart) (string, error) {
		return searcher.StartResearch(ctx, in.Request)
	}, searcher.ResearchStatus) {
		k.RegisterActivity(name, fn)
	}
	input, _ := json.Marshal(Input{Prompt: "Company,Founded,Headquarters\nOne,1995,\nTwo,,"})
	for range 2 {
		raw, err := k.Run(t.Context(), "enrichment", EnrichmentWorkflowName, input)
		if err != nil {
			t.Fatal(err)
		}
		var state agent.State
		if err := json.Unmarshal(raw, &state); err != nil || state.Status != agent.Done {
			t.Fatalf("invalid state: %s, %v", raw, err)
		}
		answer := state.Messages[len(state.Messages)-1].Text
		for _, want := range []string{"| One | 1995 |", `Bristol \| UK [Source](<` + source + ">)", "| Two | Research failed | Research failed |"} {
			if !strings.Contains(answer, want) {
				t.Fatalf("missing %q in %s", want, answer)
			}
		}
	}
	if starts.Load() != 2 || polls.Load() != 2 {
		t.Fatalf("completed requests were repeated: %d submissions, %d polls", starts.Load(), polls.Load())
	}
}

func TestEnrichmentValidatesCSVAndRejectsUnverifiedCitations(t *testing.T) {
	for _, csv := range []string{"Company", "Company,Founded\nOne", "Company,Founded\n,1900", "Company,Founded\nOne,1900", "Company,company\nOne,"} {
		if ValidateEnrichment(csv) == nil {
			t.Errorf("accepted %q", csv)
		}
	}
	table, err := readEnrichment("Company,Founded\nOne,")
	if err != nil {
		t.Fatal(err)
	}
	result := table.markdown([]tool.ResearchTask{{
		Status: "completed", Content: json.RawMessage(`{"field_1":{"value":"1900","source":"https://example.org"}}`),
	}})
	if strings.Contains(result, "1900") || !strings.Contains(result, "No evidence found") {
		t.Fatalf("rendered an unsupported citation: %s", result)
	}
}
