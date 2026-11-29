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
			required, _ := request.OutputSchema["required"].([]any)
			if request.Model != "mini" || len(fields) != int(i)+3 || len(required) != len(fields) ||
				(fields["field_1"] != nil) != (i == 2) {
				t.Errorf("wrong scope for row %d: %+v", i, request)
			}
			for column := 2; column <= 5; column++ {
				if fields[fieldKey(column)] == nil {
					t.Errorf("row %d omitted column %d", i, column)
				}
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
	input, _ := json.Marshal(Input{Prompt: "Company,Founded,Headquarters,Country,Industry,Website\nOne,1995,,,,\nTwo,,,,,"})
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
		for _, want := range []string{"| One | 1995 |", `Bristol \| UK [Source](<` + source + ">)", "| Two |" + strings.Repeat(" Research failed |", 5)} {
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
	result := table.result()
	result.setRow(0, []int{1}, tool.ResearchTask{
		Status: "completed", Content: json.RawMessage(`{"field_1":{"value":"1900","source":"https://example.org"}}`),
	})
	answer := result.markdown()
	if strings.Contains(answer, "1900") || !strings.Contains(answer, "No evidence found") {
		t.Fatalf("rendered an unsupported citation: %s", answer)
	}
}

func TestEnrichmentRetryPreservesCompletedCellsAndExportsSources(t *testing.T) {
	const source = "https://example.org/about"
	const prompt = "Company,Founded,Headquarters,Industry\nOne,,,\nTwo,2001,,"
	seed := EnrichmentResult{
		Headers: []string{"Company", "Founded", "Headquarters", "Industry"},
		Rows: [][]EnrichmentCell{
			{{Value: "One"}, {Value: "1998", Source: source}, {Status: cellFailed}, {Status: cellMissing}},
			{{Value: "Two"}, {Value: "2001"}, {Status: cellUncertain}, {Status: cellMissing}},
		},
	}
	runner := &Runner{}
	k := memkernel.New()
	k.Register(EnrichmentWorkflowV2, runner.EnrichmentWorkflow)
	starts, saves := 0, 0
	for name, fn := range EnrichmentActivities(func(_ context.Context, in EnrichmentStart) (string, error) {
		starts++
		fields := in.Request.OutputSchema["properties"].(map[string]any)
		if len(fields) != 1 || fields["field_2"] == nil || !strings.Contains(in.Request.Input, "1998") {
			t.Errorf("retry should only research the failed field with existing values as context: %+v", in.Request)
		}
		return "task", nil
	}, func(_ context.Context, _ string) (tool.ResearchTask, error) {
		var task tool.ResearchTask
		err := json.Unmarshal([]byte(`{"status":"completed","content":{"field_2":{"value":"Bristol","source":"https://example.org/about"}},"sources":[{"url":"https://example.org/about"}]}`), &task)
		return task, err
	}) {
		k.RegisterActivity(name, fn)
	}
	k.RegisterActivity(EnrichmentResultActivityName, EnrichmentResultActivity(func(_ context.Context, in EnrichmentSave) (struct{}, error) {
		saves++
		if in.Result.Retryable() {
			t.Error("a successful retry still reports a failed row")
		}
		body, err := in.Result.CSV()
		want := "One,1998," + source + ",Bristol," + source
		if !strings.Contains(string(body), want) || in.Result.Rows[1][2].Status != cellUncertain {
			t.Errorf("retry overwrote prior data or uncertainty: %s, %+v", body, in.Result.Rows[1])
		}
		return struct{}{}, err
	}))
	input, _ := json.Marshal(Input{Workflow: EnrichmentWorkflowV2, Prompt: prompt, EnrichmentRetry: &EnrichmentRetry{RunID: "prior", Result: seed}})
	for range 2 {
		if _, err := k.Run(t.Context(), "retry", EnrichmentWorkflowV2, input); err != nil {
			t.Fatal(err)
		}
	}
	if starts != 1 || saves != 1 {
		t.Fatalf("replay repeated research or storage: %d starts, %d saves", starts, saves)
	}
}

func TestEnrichmentPreviewAndCSVKeepSpreadsheetDataSafe(t *testing.T) {
	preview, err := PreviewEnrichment("Company\tFounded\tMarket\nOne\t\t")
	if err != nil || len(preview.Rows) != 1 || len(preview.Rows[0]) != 3 {
		t.Fatalf("trailing TSV blanks lost: %+v, %v", preview, err)
	}
	result := EnrichmentResult{Headers: []string{"Company", "Headquarters"}, Rows: [][]EnrichmentCell{{
		{Value: " \t=1+1"}, {Value: "Bristol, UK", Source: "https://example.org/about"},
	}}}
	data, err := result.CSV()
	if err != nil || !strings.Contains(string(data), "' \t=1+1,\"Bristol, UK\",https://example.org/about") {
		t.Fatalf("unsafe or malformed export: %q, %v", data, err)
	}
}

func TestEnrichmentGridDiscoversEntitiesInEmptyRows(t *testing.T) {
	const prompt = "Domain,Company,Country\nseed.example,Seed,\n,,\nother.example,Other,Finland\n,,"
	if err := ValidateEnrichmentGrid(prompt); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"Domain,Company\n,\n,", "Domain,Company\nseed.example,Seed\n,Unknown"} {
		if ValidateEnrichmentGrid(invalid) == nil {
			t.Errorf("accepted invalid grid %q", invalid)
		}
	}
	k := memkernel.New()
	runner := &Runner{}
	k.Register(EnrichmentWorkflowV3, runner.EnrichmentWorkflow)
	var submitted []string
	resultBodies := []string{
		`{"entities":[{"value":"SEED.example","source":"https://example.org"},{"value":"unverified.example","source":"https://unverified.example"},{"value":"new.example","source":"https://example.org"},{"value":"NEW.example","source":"https://example.org"}]}`,
		`{"field_2":{"value":"Finland","source":"https://example.org"}}`,
		`{"field_1":{"value":"New","source":"https://example.org"},"field_2":{"value":"Sweden","source":"https://example.org"}}`,
	}
	for name, fn := range EnrichmentActivities(func(_ context.Context, in EnrichmentStart) (string, error) {
		index := len(submitted)
		submitted = append(submitted, in.Key)
		if index == 0 && !strings.Contains(in.Request.Input, "up to 2 distinct") {
			t.Errorf("wrong discovery count: %s", in.Request.Input)
		}
		if index == 0 {
			properties := in.Request.OutputSchema["properties"].(map[string]any)
			entities := properties["entities"].(map[string]any)
			if description, ok := entities["description"].(string); !ok || description == "" {
				t.Error("Tavily requires a description on the discovery array property")
			}
		}
		if index == 2 && !strings.Contains(in.Request.Input, "new.example") {
			t.Errorf("missing discovered identifier: %s", in.Request.Input)
		}
		return in.Key, nil
	}, func(_ context.Context, id string) (tool.ResearchTask, error) {
		for i, key := range submitted {
			if id == key {
				var task tool.ResearchTask
				err := json.Unmarshal([]byte(`{"status":"completed","content":`+resultBodies[i]+`,"sources":[{"url":"https://example.org"}]}`), &task)
				return task, err
			}
		}
		return tool.ResearchTask{}, fmt.Errorf("unexpected task %s", id)
	}) {
		k.RegisterActivity(name, fn)
	}
	var saved EnrichmentResult
	k.RegisterActivity(EnrichmentResultActivityName, EnrichmentResultActivity(func(_ context.Context, in EnrichmentSave) (struct{}, error) {
		saved = in.Result
		return struct{}{}, nil
	}))
	input, _ := json.Marshal(Input{Workflow: EnrichmentWorkflowV3, Prompt: prompt})
	for range 2 {
		if _, err := k.Run(t.Context(), "grid", EnrichmentWorkflowV3, input); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(submitted, ",") != "grid/enrich/discover,grid/enrich/1,grid/enrich/2" {
		t.Fatalf("unexpected research calls: %v", submitted)
	}
	if len(saved.Rows) != 4 || saved.Rows[0][1].Value != "Seed" || saved.Rows[0][2].Value != "Finland" ||
		saved.Rows[1][0].Value != "new.example" || saved.Rows[1][1].Value != "New" || saved.Rows[1][2].Value != "Sweden" ||
		saved.Rows[2][0].Value != "other.example" || saved.Rows[3][0].Status != "No matching entity found" {
		t.Fatalf("wrong grid: %+v", saved.Rows)
	}
}

func TestEnrichmentGridRejectsUnrelatedPayrollCandidates(t *testing.T) {
	const prompt = "Name,Company,Role\nSeed Person,Aktual Oy,Engineer\nPrior Candidate,USDA,Manager\n,,\n,,"
	const content = `{
		"entities":[
			{"value":"Payroll Person","source":"https://example.org/payroll","match":"Aktual Oy"},
			{"value":"Confirmed Person","source":"https://example.org/team","match":"Aktual"}
		]
	}`
	extract := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ URLs []string }
		if r.URL.Path != "/extract" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.URLs) != 1 {
			t.Errorf("unexpected evidence request: %v", r.URL)
			http.NotFound(w, r)
			return
		}
		body := "Payroll Person works for the USDA."
		if req.URLs[0] == "https://example.org/team" {
			body = "Confirmed Person — Design Lead at Aktual."
		}
		fmt.Fprintf(w, `{"results":[{"url":%q,"raw_content":%q}]}`, req.URLs[0], body)
	}))
	defer extract.Close()
	k := memkernel.New()
	runner := &Runner{}
	k.Register(EnrichmentWorkflowV4, runner.EnrichmentWorkflow)
	searcher := tool.Searcher{TavilyURL: extract.URL, TavilyKey: "test"}
	k.RegisterActivity(EnrichmentEvidenceActivityName, EnrichmentEvidenceActivity(searcher.EnrichmentEvidence))
	starts, saves := 0, 0
	for name, fn := range EnrichmentActivities(func(_ context.Context, in EnrichmentStart) (string, error) {
		starts++
		if strings.HasSuffix(in.Key, "/discover") {
			if strings.Contains(in.Request.Input, "USDA") || !strings.Contains(in.Request.Input, "same employer, Aktual Oy") {
				t.Errorf("discovery used a generated row or lost the seed employer: %s", in.Request.Input)
			}
			return "discover", nil
		}
		if !strings.Contains(in.Request.Input, "https://example.org/team") || strings.Contains(in.Request.Input, "Payroll Person") {
			t.Errorf("unexpected follow-up identity: %s", in.Request.Input)
		}
		return "confirmed", nil
	}, func(_ context.Context, id string) (tool.ResearchTask, error) {
		body := content
		if id == "confirmed" {
			body = `{"field_2":{"value":"Design Lead","source":"https://example.org/team"}}`
		}
		var task tool.ResearchTask
		err := json.Unmarshal([]byte(`{"status":"completed","content":`+body+`,"sources":[{"url":"https://example.org/team"},{"url":"https://example.org/payroll"}]}`), &task)
		return task, err
	}) {
		k.RegisterActivity(name, fn)
	}
	k.RegisterActivity(EnrichmentResultActivityName, EnrichmentResultActivity(func(_ context.Context, in EnrichmentSave) (struct{}, error) {
		saves++
		rows := in.Result.Rows
		if rows[2][0].Value != "Confirmed Person" || rows[2][1].Value != "Aktual Oy" ||
			rows[2][2].Value != "Design Lead" || rows[3][0].Value != "" || rows[3][0].Status != "No matching entity found" {
			t.Errorf("wrong discovery results: %+v", rows)
		}
		return struct{}{}, nil
	}))
	raw, _ := json.Marshal(Input{Workflow: EnrichmentWorkflowV4, Prompt: prompt, EnrichmentDiscovered: []int{1}})
	for range 2 {
		if _, err := k.Run(t.Context(), "strict", EnrichmentWorkflowV4, raw); err != nil {
			t.Fatal(err)
		}
	}
	if starts != 2 || saves != 1 {
		t.Fatalf("unexpected research or replay: %d starts, %d saves", starts, saves)
	}
}

func TestEnrichmentV5RejectsWrongEmployerAndUsesCompanyRegistry(t *testing.T) {
	const salaryURL = "https://payroll.example/employee"
	k := memkernel.New()
	runner := &Runner{}
	k.Register(EnrichmentWorkflowV5, runner.EnrichmentWorkflow)
	k.Register(EnrichmentRowWorkflowName, EnrichmentRowWorkflow)
	k.RegisterActivity(EnrichmentRegistryActivityName, EnrichmentRegistryActivity(func(_ context.Context, name, domain string) (tool.CompanyRegistryResult, error) {
		if name != "Example Corp" || domain != "company.example" {
			t.Fatalf("unexpected company %q %q", name, domain)
		}
		return tool.CompanyRegistryResult{Source: "https://www.wikidata.org/wiki/Q2", Website: "https://company.example", FoundedYear: "2005"}, nil
	}))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"results":[{"url":%q,"raw_content":"Omar Farooq. USDA salary in 2025: USD 99,028."}]}`, salaryURL)
	}))
	defer provider.Close()
	searcher := tool.Searcher{TavilyURL: provider.URL, TavilyKey: "test"}
	k.RegisterActivity(EnrichmentClaimActivityName, EnrichmentClaimActivity(func(ctx context.Context, claim EnrichmentClaim) (bool, error) {
		return searcher.VerifyEnrichmentClaim(ctx, claim.URL, claim.Entity, claim.Employer, claim.Value, claim.Excerpt)
	}))
	for name, fn := range EnrichmentActivities(func(_ context.Context, in EnrichmentStart) (string, error) {
		if in.RunID != "people" || !strings.Contains(in.Request.Input, "Aktual") {
			t.Errorf("wrong provider request or ledger owner: %+v", in)
		}
		return "person", nil
	}, func(_ context.Context, _ string) (tool.ResearchTask, error) {
		var task tool.ResearchTask
		err := json.Unmarshal([]byte(`{"status":"completed","content":{"field_2":{"value":"99,028","source":"https://payroll.example/employee","excerpt":"USDA salary in 2025: USD 99,028","status":"","currency":"USD","year":2025,"pay_type":"salary"}},"sources":[{"url":"https://payroll.example/employee"}]}`), &task)
		return task, err
	}) {
		k.RegisterActivity(name, fn)
	}
	k.RegisterActivity(EnrichmentResultActivityName, EnrichmentResultActivity(func(_ context.Context, in EnrichmentSave) (struct{}, error) {
		cell := in.Result.Rows[0][2]
		if in.RunID == "people" && (cell.Value != "" || cell.Status != cellMissing) {
			t.Errorf("wrong-person salary survived source verification: %+v", cell)
		}
		if in.RunID == "companies" && (cell.Value != "2005" || cell.Provider != "Wikidata" || cell.CheckedAt == "") {
			t.Errorf("structured provider result missing: %+v", cell)
		}
		return struct{}{}, nil
	}))
	for _, test := range []struct{ id, prompt string }{
		{"people", "Name,Company,Salary\nOmar Farooq,Aktual Oy,\n,,"},
		{"companies", "Company,Domain,Founded\nExample Corp,company.example,"},
	} {
		raw, _ := json.Marshal(Input{Workflow: EnrichmentWorkflowV5, Prompt: test.prompt, EnrichmentSelection: &EnrichmentSelection{Mode: "fill"}})
		for range 2 {
			if _, err := k.Run(t.Context(), test.id, EnrichmentWorkflowV5, raw); err != nil {
				t.Fatal(err)
			}
		}
	}
}
