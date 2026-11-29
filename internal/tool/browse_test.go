package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBrowseExtractFallbackDecision(t *testing.T) {
	const readable = "This rendered page has enough text to be useful."
	navErr := errors.New("navigation failed")
	for _, test := range []struct {
		name, requestedURL string
		page               renderedPage
		readErr            error
		want, wantErr      bool
	}{
		{name: "PDF path", requestedURL: "https://example.com/report.PDF?download=1#page=2", page: renderedPage{Body: readable}, want: true},
		{name: "redirected PDF", page: renderedPage{URL: "https://example.com/report.pdf", Body: readable}, want: true},
		{name: "PDF only in query", requestedURL: "https://example.com/read?file=report.pdf", page: renderedPage{Body: readable}},
		{name: "navigation failure", readErr: navErr, want: true, wantErr: true},
		{name: "challenge title", page: renderedPage{Title: "Just a moment…", Body: readable}, want: true, wantErr: true},
		{name: "challenge body", page: renderedPage{Body: "# Verify you are human\nComplete the security check to continue."}, want: true, wantErr: true},
		{name: "short body", page: renderedPage{Body: " Loading… "}, want: true, wantErr: true},
		{name: "empty body", page: renderedPage{Body: " \n\t "}, want: true, wantErr: true},
		{name: "normal page", page: renderedPage{Title: "How CAPTCHA works", Body: "This article discusses captcha and access denied responses on websites."}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := extractFallback(test.requestedURL, test.page, test.readErr)
			if got != test.want || (err != nil) != test.wantErr || (test.readErr != nil && err != test.readErr) {
				t.Fatalf("got fallback=%t, error=%v; want fallback=%t, error present=%t", got, err, test.want, test.wantErr)
			}
		})
	}
}

func TestBrowseTavilyExtractFormatAndCache(t *testing.T) {
	const requested = "https://example.com/start"
	const finalURL = "https://example.org/report"
	const content = "Introduction\n\n## Extracted title\n\nEvidence from the report."
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ URLs []string }
		if r.Method != http.MethodPost || r.URL.Path != "/extract" ||
			r.Header.Get("Authorization") != "Bearer test-token" ||
			r.Header.Get("Content-Type") != "application/json" ||
			json.NewDecoder(r.Body).Decode(&input) != nil || len(input.URLs) != 1 || input.URLs[0] != requested {
			t.Error("incorrect Tavily extract request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if calls.Add(1) == 1 {
			// A failed extract with HTTP 200 must be retried on the next call.
			_, _ = w.Write([]byte(`{"results":[],"failed_results":[{"url":"https://example.com/start"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{
			{"url": finalURL, "raw_content": "  " + content + "\n"},
		}})
	}))
	defer srv.Close()
	cache := map[string]string{}
	s := Searcher{TavilyKey: "test-token", TavilyURL: srv.URL}
	s.Cache = func(_ context.Context, key string, fetch func() (string, error)) (string, error) {
		if key != "extract|"+requested {
			t.Errorf("unexpected extract cache key %q", key)
		}
		if out, ok := cache[key]; ok {
			return out, nil
		}
		out, err := fetch()
		if err == nil {
			cache[key] = out
		}
		return out, err
	}
	navErr := errors.New("original browser error")
	render := func(context.Context) (renderedPage, error) { return renderedPage{}, navErr }
	if out, err := browse(t.Context(), requested, s, render); out != "" || err != navErr || len(cache) != 0 {
		t.Fatalf("failed extract returned %q, %v with %d cached entries", out, err, len(cache))
	}

	out, err := browse(t.Context(), requested, s, render)
	if want := "# Extracted title\n" + finalURL + "\n\n" + content; err != nil || out != want {
		t.Fatalf("browse = %q, %v; want %q", out, err, want)
	}
	// Deep Research reads the final URL on line 2 and requires body text.
	_, rest, _ := strings.Cut(out, "\n")
	rawURL, body, _ := strings.Cut(rest, "\n")
	if rawURL != finalURL || checkURL(rawURL) != nil || strings.TrimSpace(body) == "" {
		t.Fatalf("source URL or body missing from %q", out)
	}

	// A failed or blocked page's title must not label the extracted source.
	for name, page := range map[string]renderedPage{
		"navigation error": {Title: "This site can’t be reached"},
		"challenge page":   {Title: "Just a moment...", URL: requested, Body: "Checking your browser"},
	} {
		var renderErr error
		if name == "navigation error" {
			renderErr = navErr
		}
		out, err = browse(t.Context(), requested, s, func(context.Context) (renderedPage, error) { return page, renderErr })
		if want := "# Extracted title\n" + finalURL + "\n\n" + content; err != nil || out != want {
			t.Fatalf("%s: browse = %q, %v; want %q", name, out, err, want)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("cached extract was requested again: %d calls", calls.Load())
	}
}

// A PDF the browser did load keeps the browser's title over a derived one.
func TestBrowsePDFFallbackKeepsBrowserTitle(t *testing.T) {
	const pdf = "https://example.com/paper.pdf"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.com/paper.pdf","raw_content":"Abstract text of the paper."}]}`))
	}))
	defer srv.Close()
	s := Searcher{TavilyKey: "test-token", TavilyURL: srv.URL}
	render := func(context.Context) (renderedPage, error) {
		return renderedPage{Title: "Credit Default\nSwaps", URL: pdf, Body: strings.Repeat("rendered pdf viewer text ", 4)}, nil
	}
	out, err := browse(t.Context(), pdf, s, render)
	if want := "# Credit Default Swaps\n" + pdf + "\n\nAbstract text of the paper."; err != nil || out != want {
		t.Fatalf("browse = %q, %v; want %q", out, err, want)
	}
}

func TestBrowseTavilyFallbackWhenObscuraUnavailable(t *testing.T) {
	const rawURL = "https://example.com/report"
	obscura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer obscura.Close()
	tavily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.com/report","raw_content":"A document without a heading."}]}`))
	}))
	defer tavily.Close()
	args := json.RawMessage(`{"url":"https://example.com/report"}`)
	s := Searcher{TavilyURL: tavily.URL}
	if _, err := Browse(obscura.URL, "", s).Run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "browser unavailable") {
		t.Fatalf("without Tavily, want the browser error, got %v", err)
	}
	s.TavilyKey = "test-token"
	out, err := Browse(obscura.URL, "", s).Run(t.Context(), args)
	if want := "# " + rawURL + "\n" + rawURL + "\n\nA document without a heading."; err != nil || out != want {
		t.Fatalf("browse = %q, %v; want %q", out, err, want)
	}
}
