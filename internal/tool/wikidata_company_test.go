package tool

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompanyRegistryMatchesOfficialDomain(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("action") {
		case "wbsearchentities":
			_, _ = w.Write([]byte(`{"search":[{"id":"Q1"},{"id":"Q2"}]}`))
		case "wbgetentities":
			_, _ = w.Write([]byte(`{"entities":{
			  "Q1":{"claims":{"P856":[{"mainsnak":{"datavalue":{"value":"https://different.example"}}}]}},
			  "Q2":{"claims":{"P856":[{"mainsnak":{"datavalue":{"value":"https://www.correct.example"}}}],
			                 "P571":[{"mainsnak":{"datavalue":{"value":{"time":"+2005-03-02T00:00:00Z","precision":11}}}}]}}
			}}`))
		default:
			t.Errorf("unexpected request: %v", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	got, err := companyRegistry(t.Context(), provider.URL, "Same name", "correct.example")
	if err != nil || got.Source != "https://www.wikidata.org/wiki/Q2" || got.FoundedYear != "2005" || got.FoundedDate != "2005-03-02" {
		t.Fatalf("unexpected company record: %+v, %v", got, err)
	}
	got, err = companyRegistry(t.Context(), provider.URL, "Same name", "unknown.example")
	if err != nil || got.Source != "" {
		t.Fatalf("accepted a name without a matching domain: %+v, %v", got, err)
	}
}
