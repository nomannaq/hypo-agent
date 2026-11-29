package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

func TestEnrichmentPreviewAndRetryRoutes(t *testing.T) {
	s := childEventsTestServer(t)
	s.scheduler = runtime.Scheduler{DB: s.db}
	ctx := t.Context()
	const prompt = "Company,Founded\nOne,\nTwo,"
	const result = `{"headers":["Company","Founded"],"rows":[[{"value":"One"},{"value":"2001","source":"https://example.org"}],[{"value":"Two"},{"status":"Research failed"}]]}`
	if _, err := s.db.Exec(ctx, `UPDATE agent_runs SET status='succeeded', prompt=$1 WHERE id='root'`, prompt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO run_artifacts (id,key,run_id,mime,data) VALUES ($1,$1,'root','application/json',$2)`,
		"root"+executor.EnrichmentResultKey, []byte(result)); err != nil {
		t.Fatal(err)
	}

	get := func(owner int64, handler http.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/runs/root/enrichment", nil)
		r.SetPathValue("id", "root")
		r = r.WithContext(context.WithValue(ctx, userKey{}, &user{ID: owner}))
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if w := get(2, s.enrichmentCSV); w.Code != http.StatusNotFound {
		t.Fatalf("another user can download the result: %d", w.Code)
	}
	if w := get(1, s.enrichmentCSV); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "One,2001,https://example.org") || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("CSV export failed: %d %s", w.Code, w.Body)
	}
	if w := get(1, s.enrichmentInfo); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"retryable":true`) ||
		!strings.Contains(w.Body.String(), `"value":"2001"`) {
		t.Fatalf("result should include cells and retry eligibility: %d %s", w.Code, w.Body)
	}

	retry := runRequest{ConversationID: "chat", RequestID: "original-client-id", Enrichment: true, EnrichmentRetry: "root"}
	if _, err := s.admitRun(ctx, 2, retry); !errors.Is(err, errEnrichmentRetry) {
		t.Fatalf("another user can retry the result: %v", err)
	}
	first, err := s.admitRun(ctx, 1, retry)
	if err != nil {
		t.Fatal(err)
	}
	retry.RequestID = "different-client-id"
	second, err := s.admitRun(ctx, 1, retry)
	if err != nil || first.ID != second.ID {
		t.Fatalf("retry was admitted twice: %q %q %v", first.ID, second.ID, err)
	}
	var raw []byte
	if err := s.db.QueryRow(ctx, "SELECT workflow_input FROM agent_runs WHERE id=$1", first.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var in executor.Input
	if err := json.Unmarshal(raw, &in); err != nil || in.Workflow != executor.EnrichmentWorkflowV2 || in.EnrichmentRetry == nil ||
		in.EnrichmentRetry.Result.Rows[0][1].Value != "2001" {
		t.Fatalf("retry lost saved results or workflow selection: %+v, %v", in, err)
	}
	if w := get(1, s.enrichmentInfo); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"retryable":false`) {
		t.Fatalf("accepted retry should not offer another submission: %d %s", w.Code, w.Body)
	}

	w := httptest.NewRecorder()
	s.enrichmentPreview(w, httptest.NewRequest("POST", "/api/enrichment/preview", strings.NewReader(`{"text":"Company\tFounded\nOne\t"}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `["One",""]`) {
		t.Fatalf("TSV preview failed: %d %s", w.Code, w.Body)
	}
}

func TestStandaloneEnrichmentAdmission(t *testing.T) {
	s := childEventsTestServer(t)
	s.scheduler = runtime.Scheduler{DB: s.db}
	ctx := t.Context()
	start := func() runtime.Receipt {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/enrichment", strings.NewReader(`{"request_id":"sheet-request","prompt":"Domain,Founded\nexample.org,","column_order":[1,0],"selection":{"mode":"fill"}}`))
		r = r.WithContext(context.WithValue(ctx, userKey{}, &user{ID: 1}))
		w := httptest.NewRecorder()
		s.startEnrichment(w, r)
		var receipt runtime.Receipt
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &receipt) != nil ||
			receipt.ID == "" || receipt.ConversationID != "" {
			t.Fatalf("standalone admission: %d %s", w.Code, w.Body)
		}
		return receipt
	}
	first := start()
	var detached bool
	if err := s.db.QueryRow(ctx, "SELECT conversation_id IS NULL FROM agent_runs WHERE id = $1", first.ID).Scan(&detached); err != nil || !detached {
		t.Fatalf("standalone run linked to a conversation: %v", err)
	}
	if second := start(); second.ID != first.ID {
		t.Fatalf("standalone retry created another run: %+v", second)
	}
	for _, owner := range []int64{1, 2} {
		r := httptest.NewRequest("GET", "/api/enrichment/jobs/"+first.ID, nil)
		r.SetPathValue("id", first.ID)
		r = r.WithContext(context.WithValue(ctx, userKey{}, &user{ID: owner}))
		w := httptest.NewRecorder()
		s.openEnrichmentJob(w, r)
		if owner == 1 && (w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"column_order":[1,0]`)) {
			t.Fatalf("owner could not restore the job and column order: %d %s", w.Code, w.Body)
		}
		if owner == 2 && w.Code != http.StatusNotFound {
			t.Fatalf("another user could open the job: %d", w.Code)
		}
	}
	in := runRequest{RequestID: "sheet-request", Enrichment: true, Prompt: "Domain,Founded\nexample.org,"}
	if _, err := s.admitRun(ctx, 1, in); !errors.Is(err, runtime.ErrRequestConflict) {
		t.Fatalf("standalone request reused as a chat run: %v", err)
	}
	in.standalone, in.ConversationID = true, "chat"
	if _, err := s.admitRun(ctx, 1, in); !errors.Is(err, errInvalidRun) {
		t.Fatalf("standalone request accepted a chat ID: %v", err)
	}
}

func TestEnrichmentSheetsAreOwnerScopedAndRevisionChecked(t *testing.T) {
	s := childEventsTestServer(t)
	const document = `"document":{"table":{"headers":["Name","Role"],"rows":[["Example",""]]},"identifier":0}`
	call := func(owner int64, handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("PUT", "/api/enrichment/sheets/sheet", strings.NewReader(body))
		r.SetPathValue("id", "sheet")
		r = r.WithContext(context.WithValue(t.Context(), userKey{}, &user{ID: owner}))
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if w := call(1, s.saveEnrichmentSheet, `{"title":"Test sheet","revision":0,`+document+`}`); w.Code != http.StatusOK {
		t.Fatalf("save failed: %d %s", w.Code, w.Body)
	}
	if w := call(2, s.openEnrichmentSheet, ""); w.Code != http.StatusNotFound {
		t.Fatalf("another user accessed sheet: %d", w.Code)
	}
	if w := call(1, s.openEnrichmentSheet, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"Example"`) {
		t.Fatalf("open failed: %d %s", w.Code, w.Body)
	}
	if w := call(1, s.saveEnrichmentSheet, `{"title":"Updated","revision":1,`+document+`}`); w.Code != http.StatusOK {
		t.Fatalf("update failed: %d %s", w.Code, w.Body)
	}
	if w := call(1, s.saveEnrichmentSheet, `{"title":"Stale","revision":1,`+document+`}`); w.Code != http.StatusConflict {
		t.Fatalf("a stale save overwrote the latest sheet: %d", w.Code)
	}
}
