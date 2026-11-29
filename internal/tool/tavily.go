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
)

const tavilyEndpoint = "https://api.tavily.com"

type TavilyHTTPError int

func (status TavilyHTTPError) Error() string { return fmt.Sprintf("HTTP %d", status) }

var tavilyClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (s Searcher) tavily(ctx context.Context, path string, input, output any) error {
	return s.tavilyRequest(ctx, http.MethodPost, path, input, output, http.StatusOK)
}

func (s Searcher) tavilyRequest(ctx context.Context, method, path string, input, output any, statuses ...int) error {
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
	req.Header.Set("Authorization", "Bearer "+s.TavilyKey)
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
