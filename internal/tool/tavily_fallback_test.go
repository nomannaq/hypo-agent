package tool

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTavilyFallbackForSearchAndExtract(t *testing.T) {
	for _, tc := range []struct {
		name, primary, backup string
		rejection             int
		want                  []string
	}{
		{"rate limited", "primary", "backup", 429, []string{"Bearer primary", "Bearer backup"}},
		{"plan limit", "primary", "backup", 432, []string{"Bearer primary", "Bearer backup"}},
		{"pay-as-you-go limit", "primary", "backup", 433, []string{"Bearer primary", "Bearer backup"}},
		{"valid primary", "primary", "backup", 200, []string{"Bearer primary"}},
		{"bad request", "primary", "backup", 400, []string{"Bearer primary"}},
		{"server failure", "primary", "backup", 503, []string{"Bearer primary"}},
		{"same credential", "primary", "primary", 429, []string{"Bearer primary"}},
		{"backup only", "", "backup", 429, []string{"Bearer backup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/search", "/extract"} {
				var keys []string
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != path {
						t.Errorf("unexpected API path: %s", r.URL.Path)
					}
					key := r.Header.Get("Authorization")
					keys = append(keys, key)
					if key == "Bearer primary" && tc.rejection != 200 {
						w.WriteHeader(tc.rejection)
						return
					}
					fmt.Fprint(w, `{"results":[{"url":"https://example.org","title":"Example","content":"A result","raw_content":"An excerpt"}]}`)
				}))
				searcher := Searcher{TavilyURL: provider.URL, TavilyKey: tc.primary, TavilyKey2: tc.backup}
				var err error
				if path == "/search" {
					_, err = searcher.search(t.Context(), "example", 1)
				} else {
					_, err = searcher.extract(t.Context(), "https://example.org")
				}
				provider.Close()
				succeeded := tc.rejection == 200 || tc.want[len(tc.want)-1] == "Bearer backup"
				if !slices.Equal(keys, tc.want) || (err == nil) != succeeded {
					t.Errorf("%s: attempts %v, want %v; success %t, error %v", path, keys, tc.want, succeeded, err)
				}
			}
		})
	}
}

func TestTavilyResearchPollsWithSubmittingCredential(t *testing.T) {
	var attempts []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		attempts = append(attempts, r.Method+" "+r.URL.Path+" "+key)
		switch {
		case r.Method == "POST" && key == "Bearer primary":
			w.WriteHeader(http.StatusTooManyRequests)
		case r.Method == "POST" && key == "Bearer backup":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"request_id":"new-task"}`)
		case r.URL.Path == "/research/new-task" && key == "Bearer backup",
			r.URL.Path == "/research/older-task" && key == "Bearer primary":
			fmt.Fprint(w, `{"status":"completed"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	searcher := Searcher{TavilyURL: provider.URL, TavilyKey: "primary", TavilyKey2: "backup"}
	id, err := searcher.StartResearch(t.Context(), ResearchRequest{Input: "example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, receipt := range []string{id, "older-task"} {
		status, err := searcher.ResearchStatus(t.Context(), receipt)
		if status.Status != "completed" || err != nil {
			t.Fatalf("poll: %+v, %v", status, err)
		}
	}
	want := []string{"POST /research Bearer primary", "POST /research Bearer backup", "GET /research/new-task Bearer backup", "GET /research/older-task Bearer primary"}
	if !slices.Equal(attempts, want) {
		t.Fatalf("attempts: %v", attempts)
	}
}
