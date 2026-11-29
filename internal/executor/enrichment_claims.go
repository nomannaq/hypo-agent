package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"nomanqureshi.dev/hpyo-agent/internal/kernel"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

const EnrichmentClaimActivityName = "enrichment.claim"

var enrichmentClaim = kernel.Activity[EnrichmentClaim, bool]{Name: EnrichmentClaimActivityName}

type EnrichmentClaim struct {
	URL, Entity, Employer, Value, Excerpt string
}

func EnrichmentClaimActivity(check func(context.Context, EnrichmentClaim) (bool, error)) kernel.ActivityFunc {
	return enrichmentClaim.Func(check)
}

type enrichmentField struct {
	Value, Source, Excerpt, Status, Currency string
	PayType                                  string `json:"pay_type"`
	Year                                     int
}

func claimResearch(request *tool.ResearchRequest, headers, row []string, columns []int) {
	request.Input += " Resolve the entity first from its profile URL, employer domain, or the combination of name and employer. If the identity or the claimed field is ambiguous, return empty value and status conflicting. For each filled field provide a short verbatim excerpt containing the value from its cited page. Use documented values only. For compensation return an exact published amount or range with its currency, year, and pay type. Leave it empty when the person, currency, dates, or type of compensation cannot be verified."
	props := request.OutputSchema["properties"].(map[string]any)
	for _, column := range columns {
		field := props[fieldKey(column)].(map[string]any)
		required := []string{"value", "source", "excerpt", "status"}
		fields := field["properties"].(map[string]any)
		fields["excerpt"] = map[string]string{"type": "string", "description": "Short verbatim passage from the cited page containing the exact value"}
		fields["status"] = map[string]string{"type": "string", "description": "Use conflicting for conflicting sources or mismatched identities, otherwise use empty text"}
		if compensationField(headers[column]) {
			fields["currency"] = map[string]string{"type": "string", "description": "Three-letter ISO currency of the documented compensation"}
			fields["year"] = map[string]string{"type": "integer", "description": "Year of the pay record, or 0 if unknown"}
			fields["pay_type"] = map[string]string{"type": "string", "description": "Use salary, total compensation, or taxable income as explicitly documented"}
			required = append(required, "currency", "year", "pay_type")
		}
		field["required"] = required
	}
	for i, header := range headers {
		name := strings.ToLower(header)
		if slices.Contains([]string{"profile", "profile url", "linkedin", "linkedin url", "company domain", "domain", "website"}, name) {
			if link, err := url.Parse(row[i]); err == nil && (link.Scheme == "http" || link.Scheme == "https") && link.Hostname() != "" && link.User == nil {
				request.Input += " Start with this identity or employer page: " + row[i]
			}
		}
	}
}

func compensationField(header string) bool {
	header = strings.ToLower(header)
	return strings.Contains(header, "salary") || strings.Contains(header, "compensation") || header == "pay" || header == "income"
}

func (result *EnrichmentResult) verifyClaims(c kernel.Ctx, step string, row int, inputs []string, columns []int, task tool.ResearchTask, scopedEvidence bool) error {
	if task.Status != "completed" {
		return nil
	}
	var fields map[string]enrichmentField
	if json.Unmarshal(task.Content, &fields) != nil {
		return nil
	}
	entity := inputs[0]
	employer, profile, domain, personName := "", "", "", ""
	var clues []string
	var workEmail string
	person := slices.Contains([]string{"person", "full name", "employee", "profile", "profile url", "linkedin", "linkedin url"}, strings.ToLower(result.Headers[0]))
	for i, header := range result.Headers {
		value := inputs[i]
		switch strings.ToLower(header) {
		case "name", "person", "full name", "employee":
			personName = value
		case "company", "employer", "organization", "organisation":
			if i != 0 && value != "" {
				employer = enrichmentEmployerName(value)
			}
			person = person || (scopedEvidence && i != 0 && personIdentifier(result.Headers[0]))
		case "company name":
			if scopedEvidence && i != 0 && personIdentifier(result.Headers[0]) {
				employer = enrichmentEmployerName(value)
				person = true
			}
		case "work email", "business email":
			if scopedEvidence {
				workEmail = strings.ToLower(value)
				person = person || personIdentifier(result.Headers[0])
			}
		case "profile", "profile url", "linkedin", "linkedin url":
			profile = value
		case "public bio", "bio url":
			if scopedEvidence {
				profile = value
			}
		case "company domain", "employer domain":
			domain = value
		case "role", "job title", "title":
			person = person || strings.EqualFold(result.Headers[0], "name")
		}
		if scopedEvidence && value != "" {
			switch strings.ToLower(header) {
			case "role", "job title", "title", "position", "location", "city", "person location", "project", "school":
				if normalized := personWords(value); normalized != "" && !slices.Contains(clues, normalized) {
					clues = append(clues, normalized)
				}
				person = person || personIdentifier(result.Headers[0])
			}
		}
	}
	if scopedEvidence && employer != "" && personIdentifier(result.Headers[0]) {
		person = true
	}
	if employer == "" {
		employer = domain
	}
	if profile == entity {
		entity = personName
	}
	for _, column := range columns {
		field := fields[fieldKey(column)]
		cell := &result.Rows[row][column]
		if strings.EqualFold(field.Status, "conflicting") {
			*cell = EnrichmentCell{Status: cellConflicting}
			continue
		}
		if cell.Value == "" {
			if scopedEvidence && person && employer == "" && profile == "" && workEmail == "" && len(clues) < 2 && cell.Status == cellMissing {
				cell.Status = "Identity needs review. Add a company, public bio, or another known detail."
			}
			continue
		}
		excerpt := strings.TrimSpace(field.Excerpt)
		claim := EnrichmentClaim{URL: cell.Source, Value: cell.Value, Excerpt: excerpt}
		if person {
			switch {
			case scopedEvidence:
				quote := personWords(excerpt)
				matchingClues := 0
				for _, clue := range clues {
					if discoveryContains(quote, clue) {
						matchingClues++
					}
				}
				sameBio := samePublicPersonProfile(profile, cell.Source)
				sameEmail := workEmail != "" && discoveryContains(quote, personWords(workEmail))
				identityAnchor := sameBio || sameEmail || matchingClues >= 2
				if employer != "" {
					identityAnchor = discoveryContains(quote, personWords(employer)) || sameBio || sameEmail
				}
				if blockedPeopleSource(cell.Source) || !identityAnchor || !discoveryContains(quote, personWords(entity)) {
					*cell = EnrichmentCell{Status: "Identity needs review. Add a company, public bio, or another known detail."}
					continue
				}
				claim.Entity = entity
			case employer != "" && entity != "":
				claim.Entity, claim.Employer = entity, employer
			case sameEnrichmentProfile(profile, cell.Source):
				claim.Entity = entity
			default:
				*cell = EnrichmentCell{Status: cellConflicting}
				continue
			}
		}
		if compensationField(result.Headers[column]) {
			currency := strings.ToUpper(strings.TrimSpace(field.Currency))
			kind := strings.ToLower(strings.TrimSpace(field.PayType))
			if employer == "" || entity == "" || len(currency) != 3 || strings.IndexFunc(currency, func(r rune) bool { return r < 'A' || r > 'Z' }) != -1 ||
				field.Year < 1900 || field.Year > c.Now().Year() || !strings.Contains(excerpt, strconv.Itoa(field.Year)) ||
				!slices.Contains([]string{"salary", "total compensation", "taxable income"}, kind) {
				*cell = EnrichmentCell{Status: cellMissing}
				continue
			}
			claim.Entity, claim.Employer = entity, employer
			cell.Currency, cell.Year, cell.PayType = currency, field.Year, kind
		}
		if excerpt == "" || len(excerpt) > 1200 {
			*cell = EnrichmentCell{Status: cellMissing}
			continue
		}
		verified, err := kernel.Call(c, fmt.Sprintf("%s/claim/%d", step, column), enrichmentClaim, claim)
		if fatal(err) {
			return err
		}
		if err != nil || !verified {
			*cell = EnrichmentCell{Status: cellMissing}
			continue
		}
		cell.Excerpt = excerpt
		cell.CheckedAt = c.Now().UTC().Format("2006-01-02")
	}
	return nil
}

func sameEnrichmentProfile(profile, source string) bool {
	if profile == "" || source == "" {
		return false
	}
	expected, err := url.Parse(profile)
	if err != nil || expected.Hostname() == "" || expected.Path == "" {
		return false
	}
	actual, err := url.Parse(source)
	if err != nil {
		return false
	}
	host := func(u *url.URL) string {
		name := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if strings.HasSuffix(name, ".linkedin.com") {
			return "linkedin.com"
		}
		return name
	}
	return host(expected) == host(actual) && strings.TrimRight(expected.Path, "/") == strings.TrimRight(actual.Path, "/")
}

// EnrichmentSelection scopes a grid run using zero-based row and wire column indexes.
type EnrichmentSelection struct {
	Mode      string               `json:"mode"`
	Row       *int                 `json:"row,omitempty"`
	Column    *int                 `json:"column,omitempty"`
	Discovery *EnrichmentDiscovery `json:"discovery,omitempty"`
}

func ValidateEnrichmentSelection(prompt string, selection *EnrichmentSelection) error {
	if selection == nil {
		return ValidateEnrichmentGrid(prompt)
	}
	if selection.Discovery != nil && (!selection.hasDiscoveryScope() || !selection.Discovery.valid()) {
		return fmt.Errorf("%w; enter a company or at least one discovery criterion", ErrEnrichmentInput)
	}
	table, err := readEnrichmentMode(prompt, true, true, selection.hasDiscoveryScope())
	if err != nil {
		return err
	}
	if selection.Mode == "discover" && selection.Row == nil && selection.Column == nil {
		if selection.hasDiscoveryScope() && !personIdentifier(table.headers[0]) {
			return fmt.Errorf("%w; match by a Name or Person column to discover people", ErrEnrichmentInput)
		}
		for _, row := range table.rows {
			if emptyEnrichmentRow(row) {
				return nil
			}
		}
	}
	if selection.Mode == "fill" {
		if (selection.Row == nil || (*selection.Row >= 0 && *selection.Row < len(table.rows))) &&
			(selection.Column == nil || (*selection.Column > 0 && *selection.Column < len(table.headers))) {
			for index, row := range table.rows {
				if row[0] != "" && len(selection.fields(index, missingFields(row))) != 0 {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("%w; the selected area has no eligible blank cells", ErrEnrichmentInput)
}

func personIdentifier(header string) bool {
	return slices.Contains([]string{"name", "person", "full name", "employee", "contact"}, strings.ToLower(header))
}

func (selection *EnrichmentSelection) fields(row int, columns []int) []int {
	if selection == nil {
		return columns
	}
	if selection.Mode == "discover" || (selection.Row != nil && *selection.Row != row) {
		return nil
	}
	if selection.Column == nil {
		return columns
	}
	if slices.Contains(columns, *selection.Column) {
		return []int{*selection.Column}
	}
	return nil
}

const EnrichmentRegistryActivityName = "enrichment.company_registry"

type enrichmentCompany struct{ Name, Domain string }

var enrichmentRegistry = kernel.Activity[enrichmentCompany, tool.CompanyRegistryResult]{Name: EnrichmentRegistryActivityName}

func EnrichmentRegistryActivity(lookup func(context.Context, string, string) (tool.CompanyRegistryResult, error)) kernel.ActivityFunc {
	return enrichmentRegistry.Func(func(ctx context.Context, company enrichmentCompany) (tool.CompanyRegistryResult, error) {
		return lookup(ctx, company.Name, company.Domain)
	})
}

func (result *EnrichmentResult) fillCompanyRegistry(c kernel.Ctx, step string, row int, columns []int) ([]int, error) {
	// A person row's company is context for that person, not a company-table identity.
	if !slices.Contains([]string{"company", "organization", "organisation", "company name", "company domain", "domain", "website"}, strings.ToLower(result.Headers[0])) {
		return columns, nil
	}
	var record enrichmentCompany
	for i, header := range result.Headers {
		value := result.Rows[row][i].Value
		if value == "" {
			continue
		}
		switch strings.ToLower(header) {
		case "company", "company name", "organization", "organisation":
			record.Name = value
		case "company domain", "domain", "website", "company website":
			record.Domain = value
		}
	}
	if record.Name == "" || record.Domain == "" {
		return columns, nil
	}
	eligible := func(column int) bool {
		return slices.Contains([]string{"founded", "founding year", "date founded", "founding date", "website", "company website"}, strings.ToLower(result.Headers[column]))
	}
	if !slices.ContainsFunc(columns, eligible) {
		return columns, nil
	}
	found, err := kernel.Call(c, step+"/company_registry", enrichmentRegistry, record)
	if fatal(err) {
		return nil, err
	}
	if err != nil || found.Source == "" {
		return columns, nil
	}
	var remaining []int
	for _, column := range columns {
		value := ""
		switch strings.ToLower(result.Headers[column]) {
		case "founded", "founding year":
			value = found.FoundedYear
		case "date founded", "founding date":
			value = found.FoundedDate
		case "website", "company website":
			value = found.Website
		}
		if value == "" {
			remaining = append(remaining, column)
			continue
		}
		result.Rows[row][column] = EnrichmentCell{Value: value, Source: found.Source, Provider: "Wikidata", CheckedAt: c.Now().UTC().Format("2006-01-02")}
	}
	return remaining, nil
}

func hasEnrichmentIdentityAnchor(headers, row []string) bool {
	for column, header := range headers {
		if row[column] == "" {
			continue
		}
		switch strings.ToLower(header) {
		case "company", "company name", "employer", "organization", "organisation", "work email", "business email":
			return true
		}
		if isPersonProfileColumn(header) && samePublicPersonProfile(row[column], row[column]) {
			return true
		}
	}
	return false
}

const identityOptionsField = "identity_candidates"

func requestIdentityOptions(request *tool.ResearchRequest) {
	request.Input += " Also return identity_candidates: up to three plausible public biographies for this name that fit any supplied clues, each with its exact URL and a short copied excerpt naming the person and their professional context. Exclude results that contradict supplied details and omit directory pages. An empty array is valid. If multiple plausible people remain, leave every requested value blank so the user can choose."
	request.OutputSchema["properties"].(map[string]any)[identityOptionsField] = map[string]any{
		"type": "array", "description": "Plausible public biographies for review",
		"items": map[string]any{
			"type": "object", "required": []string{"source", "excerpt"},
			"properties": map[string]any{
				"source":  map[string]string{"type": "string", "description": "Exact professional biography URL"},
				"excerpt": map[string]string{"type": "string", "description": "A copied biographical excerpt that names this person"},
			},
		},
	}
	request.OutputSchema["required"] = append(request.OutputSchema["required"].([]string), identityOptionsField)
}

func reviewEnrichmentIdentity(c kernel.Ctx, step, name string, task tool.ResearchTask, researchErr error) (tool.ResearchTask, []EnrichmentIdentityOption, error) {
	var content map[string]json.RawMessage
	if researchErr != nil || task.Status != "completed" || json.Unmarshal(task.Content, &content) != nil {
		return task, nil, researchErr
	}
	var candidates []EnrichmentIdentityOption
	_ = json.Unmarshal(content[identityOptionsField], &candidates)
	delete(content, identityOptionsField)
	task.Content, _ = json.Marshal(content)
	var verified []EnrichmentIdentityOption
	sources := enrichmentSources(task)
	for index, candidate := range candidates[:min(3, len(candidates))] {
		if !sources[candidate.Source] || !samePublicPersonProfile(candidate.Source, candidate.Source) ||
			len(candidate.Excerpt) > 480 || !discoveryContains(personWords(candidate.Excerpt), personWords(name)) ||
			slices.ContainsFunc(verified, func(option EnrichmentIdentityOption) bool {
				return samePublicPersonProfile(option.Source, candidate.Source)
			}) {
			continue
		}
		page, err := kernel.Call(c, fmt.Sprintf("%s/identity/%d", step, index), enrichmentRead, candidate.Source)
		if fatal(err) {
			return task, nil, err
		}
		if err == nil && page.URL != "" && discoveryContains(personWords(page.Text), personWords(candidate.Excerpt)) {
			candidate.Source = page.URL
			verified = append(verified, candidate)
		}
	}
	return task, verified, nil
}
