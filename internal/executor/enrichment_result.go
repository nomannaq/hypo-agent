package executor

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

const EnrichmentWorkflowV2 = "agent-enrichment-v2"
const EnrichmentWorkflowV3 = "agent-enrichment-v3"
const EnrichmentWorkflowV4 = "agent-enrichment-v4"
const EnrichmentWorkflowV5 = "agent-enrichment-v5"
const EnrichmentResultKey = "/enrichment/result"

func IsEnrichmentWorkflow(name string) bool {
	return name == EnrichmentWorkflowName || name == EnrichmentWorkflowV2 || name == EnrichmentWorkflowV3 || name == EnrichmentWorkflowV4 || name == EnrichmentWorkflowV5
}

type EnrichmentPreview struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

type EnrichmentResult struct {
	Headers []string           `json:"headers"`
	Rows    [][]EnrichmentCell `json:"rows"`
}

type EnrichmentCell struct {
	Value     string `json:"value,omitempty"`
	Source    string `json:"source,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Status    string `json:"status,omitempty"`
	Excerpt   string `json:"excerpt,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
	Currency  string `json:"currency,omitempty"`
	PayType   string `json:"pay_type,omitempty"`
	Year      int    `json:"year,omitempty"`
}

const (
	cellConflicting = "Conflicting sources or identity"
	cellFailed      = "Research failed"
	cellUncertain   = "Submission uncertain"
	cellMissing     = "No evidence found"
	cellUnresolved  = "Final status unavailable"
)

type EnrichmentRetry struct {
	RunID  string           `json:"run_id"`
	Result EnrichmentResult `json:"result"`
}

func (result EnrichmentResult) Retryable() bool {
	for _, row := range result.Rows {
		if slices.ContainsFunc(row, func(cell EnrichmentCell) bool { return cell.Status == cellFailed }) {
			return true
		}
	}
	return false
}

func (result EnrichmentResult) retryTable() enrichmentTable {
	rows := make([][]string, len(result.Rows))
	for i, row := range result.Rows {
		rows[i] = make([]string, len(row))
		for j, cell := range row {
			if cell.Status == cellFailed {
				continue
			}
			rows[i][j] = cell.Value
		}
	}
	return enrichmentTable{headers: result.Headers, rows: rows}
}

func (table enrichmentTable) result() EnrichmentResult {
	result := EnrichmentResult{Headers: table.headers, Rows: make([][]EnrichmentCell, len(table.rows))}
	for i, row := range table.rows {
		result.Rows[i] = make([]EnrichmentCell, len(row))
		for j, value := range row {
			result.Rows[i][j].Value = value
		}
	}
	return result
}

func (result *EnrichmentResult) setRow(i int, columns []int, task tool.ResearchTask) {
	var fields map[string]struct{ Value, Source string }
	valid := task.Status == "completed" && json.Unmarshal(task.Content, &fields) == nil && fields != nil
	sources := enrichmentSources(task)
	for _, j := range columns {
		cell := EnrichmentCell{Status: cellFailed}
		switch {
		case task.Status == "uncertain":
			cell.Status = cellUncertain
		case task.Status == "unresolved":
			cell.Status = cellUnresolved
		case valid:
			cell.Status = cellMissing
			field := fields[fieldKey(j)]
			if verified, ok := verifiedEnrichmentCell(field.Value, field.Source, sources); ok {
				cell = verified
			}
		}
		result.Rows[i][j] = cell
	}
}

func enrichmentSources(task tool.ResearchTask) map[string]bool {
	sources := make(map[string]bool, len(task.Sources))
	for _, source := range task.Sources {
		sources[source.URL] = true
	}
	return sources
}

func verifiedEnrichmentCell(value, source string, sources map[string]bool) (EnrichmentCell, bool) {
	link, err := url.Parse(source)
	value = strings.TrimSpace(value)
	if err != nil || !sources[source] || link.User != nil || link.Hostname() == "" ||
		(link.Scheme != "http" && link.Scheme != "https") || value == "" {
		return EnrichmentCell{}, false
	}
	runes := []rune(value)
	return EnrichmentCell{Value: string(runes[:min(len(runes), 500)]), Source: link.String()}, true
}

func (result EnrichmentResult) markdown() string {
	var b strings.Builder
	b.WriteString("| " + strings.Join(escapeCells(result.Headers), " | ") + " |\n")
	b.WriteString("|" + strings.Repeat(" --- |", len(result.Headers)) + "\n")
	for _, row := range result.Rows {
		cells := make([]string, len(row))
		for j, cell := range row {
			cells[j] = markdownCell(cell.Value)
			if cell.Status != "" {
				cells[j] = cell.Status
			}
			if cell.Source != "" {
				destination := strings.NewReplacer("|", "%7C", "<", "%3C", ">", "%3E", " ", "%20").Replace(cell.Source)
				cells[j] += " [Source](<" + destination + ">)"
			}
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	return b.String()
}

// CSV exports each target field together with its evidence link.
func (result EnrichmentResult) CSV() ([]byte, error) {
	records := make([][]string, 1, len(result.Rows)+1)
	for i, title := range result.Headers {
		records[0] = append(records[0], spreadsheetText(title))
		if i > 0 {
			records[0] = append(records[0], spreadsheetText(title+" source"))
		}
	}
	for _, row := range result.Rows {
		record := make([]string, 0, len(records[0]))
		for i, cell := range row {
			record = append(record, spreadsheetText(cell.Value))
			if i > 0 {
				record = append(record, spreadsheetText(cell.Source))
			}
		}
		records = append(records, record)
	}
	var buffer bytes.Buffer
	if err := csv.NewWriter(&buffer).WriteAll(records); err != nil {
		return nil, fmt.Errorf("export enrichment: %w", err)
	}
	return buffer.Bytes(), nil
}

func spreadsheetText(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(trimmed)[0]) {
		return "'" + value
	}
	return value
}
