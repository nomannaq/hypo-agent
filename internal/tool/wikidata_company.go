package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CompanyRegistryResult struct {
	Source, Website, FoundedYear, FoundedDate string
}

type wikidataStatement struct {
	Rank     string
	MainSnak struct {
		DataValue struct{ Value json.RawMessage }
	}
}

var wikidataID = regexp.MustCompile(`^Q[1-9][0-9]*$`)
var wikidataDate = regexp.MustCompile(`^\+([0-9]{4})-([0-9]{2})-([0-9]{2})T`)
var wikidataClient = &http.Client{Timeout: 8 * time.Second}

// CompanyRegistry returns structured company fields only when a unique record
// confirms the supplied domain through its official website claim.
func CompanyRegistry(ctx context.Context, company, domain string) (CompanyRegistryResult, error) {
	return companyRegistry(ctx, "https://www.wikidata.org/w/api.php", company, domain)
}

func companyRegistry(ctx context.Context, endpoint, company, domain string) (CompanyRegistryResult, error) {
	var empty CompanyRegistryResult
	host := companyHost(domain)
	if host == "" || strings.TrimSpace(company) == "" {
		return empty, nil
	}
	var search struct{ Search []struct{ ID string } }
	if err := wikidataQuery(ctx, endpoint, url.Values{"action": {"wbsearchentities"}, "search": {company}, "language": {"en"}, "limit": {"5"}}, &search); err != nil {
		return empty, err
	}
	var ids []string
	for _, result := range search.Search {
		if wikidataID.MatchString(result.ID) && !slices.Contains(ids, result.ID) {
			ids = append(ids, result.ID)
		}
	}
	if len(ids) == 0 {
		return empty, nil
	}
	var data struct {
		Entities map[string]struct {
			Claims map[string][]wikidataStatement
		}
	}
	if err := wikidataQuery(ctx, endpoint, url.Values{"action": {"wbgetentities"}, "ids": {strings.Join(ids, "|")}, "props": {"claims"}}, &data); err != nil {
		return empty, err
	}
	var matched CompanyRegistryResult
	for _, id := range ids {
		claims := data.Entities[id].Claims
		for _, claim := range claims["P856"] {
			var website string
			if claim.Rank == "deprecated" || json.Unmarshal(claim.MainSnak.DataValue.Value, &website) != nil || companyHost(website) != host {
				continue
			}
			if matched.Source != "" && matched.Source != "https://www.wikidata.org/wiki/"+id {
				return empty, nil
			}
			matched.Source = "https://www.wikidata.org/wiki/" + id
			matched.Website = website
		}
		if matched.Source != "https://www.wikidata.org/wiki/"+id {
			continue
		}
		matchYear, matchDate := "", ""
		for _, claim := range claims["P571"] {
			var value struct {
				Time      string
				Precision int
			}
			if claim.Rank == "deprecated" || json.Unmarshal(claim.MainSnak.DataValue.Value, &value) != nil || value.Precision < 9 {
				continue
			}
			parts := wikidataDate.FindStringSubmatch(value.Time)
			if parts == nil {
				continue
			}
			year := parts[1]
			if y, _ := strconv.Atoi(year); y < 1000 {
				continue
			}
			if matchYear != "" && matchYear != year {
				matchYear, matchDate = "", ""
				break
			}
			matchYear = year
			if value.Precision >= 11 {
				date := strings.Join(parts[1:], "-")
				if _, err := time.Parse("2006-01-02", date); err == nil {
					if matchDate != "" && matchDate != date {
						matchDate = ""
						break
					}
					matchDate = date
				}
			}
		}
		matched.FoundedYear, matched.FoundedDate = matchYear, matchDate
	}
	return matched, nil
}

func companyHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), "www.")
	if !strings.Contains(host, ".") {
		return ""
	}
	return host
}

func wikidataQuery(ctx context.Context, endpoint string, params url.Values, output any) error {
	params.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "HypoAgent/1.0 (company enrichment; nomanqureshi.dev)")
	res, err := wikidataClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Wikidata HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(output)
}
