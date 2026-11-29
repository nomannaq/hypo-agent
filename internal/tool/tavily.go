package tool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

const tavilyEndpoint = "https://api.tavily.com"
const (
	tavilyPlanLimit       = 432
	tavilyPayAsYouGoLimit = 433
)

type TavilyHTTPError int

func (status TavilyHTTPError) Error() string { return fmt.Sprintf("HTTP %d", status) }

var errTavilyUnconfigured = errors.New("Tavily is not configured")

var tavilyClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (s Searcher) tavily(ctx context.Context, path string, input, output any) error {
	_, err := s.tavilyWithFallback(ctx, path, input, output, http.StatusOK)
	return err
}

func (s Searcher) HasTavily() bool { return s.TavilyKey != "" || s.TavilyKey2 != "" }

// Retry only explicit capacity rejections. A timed-out submission could have
// created a research task and must not be repeated with another credential.
func (s Searcher) tavilyWithFallback(ctx context.Context, path string, input, output any, statuses ...int) (usedBackup bool, err error) {
	if s.TavilyKey != "" {
		err = s.tavilyRequest(ctx, s.TavilyKey, http.MethodPost, path, input, output, statuses...)
		var status TavilyHTTPError
		if !errors.As(err, &status) ||
			(status != http.StatusTooManyRequests && status != tavilyPlanLimit && status != tavilyPayAsYouGoLimit) ||
			s.TavilyKey2 == "" || s.TavilyKey2 == s.TavilyKey {
			return false, err
		}
	}
	if s.TavilyKey2 == "" {
		return false, errTavilyUnconfigured
	}
	return true, s.tavilyRequest(ctx, s.TavilyKey2, http.MethodPost, path, input, output, statuses...)
}

func (s Searcher) tavilyRequest(ctx context.Context, key, method, path string, input, output any, statuses ...int) error {
	if key == "" {
		return errTavilyUnconfigured
	}
	var reader io.Reader
	if input != nil {
		body, err := json.Marshal(input)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method,
		strings.TrimRight(cmp.Or(s.TavilyURL, tavilyEndpoint), "/")+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := tavilyClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("request failed")
	}
	defer resp.Body.Close()
	// Provider errors and malformed bodies can echo request data.
	if !slices.Contains(statuses, resp.StatusCode) {
		return TavilyHTTPError(resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(output); err != nil {
		return errors.New("invalid JSON response")
	}
	return nil
}

func (s Searcher) extract(ctx context.Context, rawURL string) (string, error) {
	fetch := func() (string, error) {
		input := struct {
			URLs []string `json:"urls"`
		}{[]string{rawURL}}
		var body struct {
			Results []struct {
				URL        string `json:"url"`
				RawContent string `json:"raw_content"`
			} `json:"results"`
		}
		if err := s.tavily(ctx, "/extract", input, &body); err != nil {
			return "", err
		}
		for _, r := range body.Results {
			content := strings.TrimSpace(r.RawContent)
			if content != "" && checkURL(r.URL) == nil {
				return formatBrowse(extractTitle(content, r.URL), r.URL, content), nil
			}
		}
		return "", errors.New("no extracted content")
	}
	if s.Cache != nil {
		return s.Cache(ctx, "extract|"+rawURL, fetch)
	}
	return fetch()
}

// EnrichmentEvidence checks the cited page for the entity and the claimed match.
func (s Searcher) EnrichmentEvidence(ctx context.Context, rawURL, entity, match string) (bool, error) {
	return s.VerifyEnrichmentClaim(ctx, rawURL, entity, match, "", "")
}

// VerifyEnrichmentClaim verifies a quoted value and any supplied identity terms
// against content extracted independently of the research response.
func (s Searcher) VerifyEnrichmentClaim(ctx context.Context, rawURL, entity, employer, value, excerpt string) (bool, error) {
	if err := checkURL(rawURL); err != nil {
		return false, nil
	}
	page, err := s.extract(ctx, rawURL)
	if err != nil {
		return false, ctx.Err()
	}
	_, body, _ := strings.Cut(page, "\n\n")
	pageWords := enrichmentWords(body)
	for _, term := range []string{entity, employer, excerpt} {
		if term != "" && !containsEnrichmentWords(pageWords, term) {
			return false, nil
		}
	}
	return value == "" || containsEnrichmentWords(enrichmentWords(excerpt), value), nil
}

func enrichmentWords(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func containsEnrichmentWords(text, term string) bool {
	term = enrichmentWords(term)
	return term != "" && strings.Contains(" "+text+" ", " "+term+" ")
}

func extractTitle(content, rawURL string) string {
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		marks := len(line) - len(strings.TrimLeft(line, "#"))
		if marks >= 1 && marks <= 6 && len(line) > marks && (line[marks] == ' ' || line[marks] == '\t') {
			if title := strings.Trim(strings.TrimSpace(line[marks:]), "# \t"); title != "" {
				return title
			}
		}
	}
	return rawURL
}
