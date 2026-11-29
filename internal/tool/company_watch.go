package tool

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
)

type CompanyWatchSource struct {
	URL  string `json:"url"`
	Date string `json:"date"`
}

// CompanyWatchSearch searches the confirmed public company domain for dated announcements.
func (s Searcher) CompanyWatchSearch(ctx context.Context, company, domain string, from, through time.Time) ([]CompanyWatchSource, error) {
	request := map[string]any{
		"query":                    company + " executive leadership team appointed joined hired promoted stepping down departure",
		"include_domains":          []string{domain},
		"search_depth":             "basic",
		"max_results":              15,
		"include_published_date":   true,
		"filter_by_published_date": true,
		"start_date":               from.UTC().AddDate(0, 0, -1).Format(time.DateOnly),
		"end_date":                 through.UTC().AddDate(0, 0, 1).Format(time.DateOnly),
	}
	var response struct {
		Results []struct {
			URL       string
			Published string `json:"published_date"`
		}
	}
	if err := s.tavily(ctx, "/search", request, &response); err != nil {
		return nil, err
	}
	var sources []CompanyWatchSource
	seen := map[string]bool{}
	for _, item := range response.Results {
		link, err := url.Parse(item.URL)
		if err != nil || link.User != nil || (link.Scheme != "https" && link.Scheme != "http") {
			continue
		}
		host := strings.ToLower(link.Hostname())
		if host != domain && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		if len(item.Published) < 10 {
			continue
		}
		date, err := time.Parse(time.DateOnly, item.Published[:10])
		if err != nil {
			date, err = time.Parse(time.RFC1123, item.Published)
			if err != nil {
				date, err = time.Parse(time.RFC1123Z, item.Published)
			}
		}
		if err != nil || date.Format(time.DateOnly) < from.UTC().Format(time.DateOnly) || date.Format(time.DateOnly) > through.UTC().Format(time.DateOnly) {
			continue
		}
		link.Fragment = ""
		query := link.Query()
		for name := range query {
			if strings.HasPrefix(name, "utm_") || name == "gclid" || name == "fbclid" {
				query.Del(name)
			}
		}
		link.RawQuery = query.Encode()
		raw := link.String()
		if !seen[raw] {
			seen[raw] = true
			sources = append(sources, CompanyWatchSource{URL: raw, Date: date.Format(time.DateOnly)})
		}
	}
	return sources, nil
}

func (s Searcher) CompanyWatchRead(ctx context.Context, source CompanyWatchSource) (string, error) {
	page, err := s.extract(ctx, source.URL)
	if err != nil {
		return "", err
	}
	header, body, _ := strings.Cut(page, "\n\n")
	_, final, _ := strings.Cut(header, "\n")
	requested, requestErr := url.Parse(source.URL)
	actual, responseErr := url.Parse(final)
	if requestErr != nil || responseErr != nil || strings.TrimPrefix(strings.ToLower(actual.Hostname()), "www.") !=
		strings.TrimPrefix(strings.ToLower(requested.Hostname()), "www.") {
		return "", errors.New("announcement redirected off its source domain")
	}
	return body, nil
}
