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
const EnrichmentResultKey = "/enrichment/result"

func IsEnrichmentWorkflow(name string) bool {
	return name == EnrichmentWorkflowName || name == EnrichmentWorkflowV2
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
	Value  string `json:"value,omitempty"`
	Source string `json:"source,omitempty"`
	Status string `json:"status,omitempty"`
}

const (
	cellFailed     = "Research failed"
	cellUncertain  = "Submission uncertain"
	cellMissing    = "No evidence found"
	cellUnresolved = "Final status unavailable"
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
	sources := map[string]bool{}
	for _, source := range task.Sources {
		sources[source.URL] = true
	}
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
			link, err := url.Parse(field.Source)
			value := strings.TrimSpace(field.Value)
			if err == nil && sources[field.Source] && link.User == nil && link.Hostname() != "" &&
				(link.Scheme == "http" || link.Scheme == "https") && value != "" {
				runes := []rune(value)
				cell = EnrichmentCell{Value: string(runes[:min(len(runes), 500)]), Source: link.String()}
			}
		}
		result.Rows[i][j] = cell
	}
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
