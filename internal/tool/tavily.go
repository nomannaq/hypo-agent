package tool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const tavilyEndpoint = "https://api.tavily.com"

var tavilyClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (s Searcher) tavily(ctx context.Context, path string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(cmp.Or(s.TavilyURL, tavilyEndpoint), "/")+path, bytes.NewReader(body))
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
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(output); err != nil {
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
