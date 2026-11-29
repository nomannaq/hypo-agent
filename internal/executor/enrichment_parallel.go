package executor

import (
	"encoding/json"
	"fmt"
	"strconv"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/kernel"
)

const EnrichmentRowWorkflowName = "agent-enrichment-row-v1"
const enrichmentRowConcurrency = 3

type enrichmentRowInput struct {
	RootID, CallID string
	Headers        []string
	Values         []string
	Cells          []EnrichmentCell
	Columns        []int
}

type enrichmentRowOutput struct {
	Cells  []EnrichmentCell
	Note   string
	Failed bool
}

func EnrichmentRowWorkflow(c kernel.Ctx, input []byte) ([]byte, error) {
	var in enrichmentRowInput
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	result := EnrichmentResult{Headers: in.Headers, Rows: [][]EnrichmentCell{in.Cells}}
	step := "enrich/" + in.CallID
	columns, err := result.fillCompanyRegistry(c, step, 0, in.Columns)
	if err != nil {
		return nil, err
	}
	output := enrichmentRowOutput{Note: "Row checked."}
	if len(columns) != 0 {
		request := researchColumns(in.Headers, in.Values, columns)
		request.Input += " Confirm the identity against the known employer, role and other identifiers. A name match alone is insufficient."
		if source := in.Cells[0].Source; source != "" {
			request.Input += " Use this identity source as the anchor: " + source
		}
		claimResearch(&request, in.Headers, in.Values, columns)
		task, err := enrichRowFor(c, in.RootID, step, request)
		if fatal(err) {
			return nil, err
		}
		result.setRow(0, columns, task)
		if err := result.verifyClaims(c, step, 0, in.Values, columns, task); err != nil {
			return nil, err
		}
		if err != nil {
			output.Note = "Could not verify this row."
			output.Failed = true
		}
	}
	output.Cells = result.Rows[0]
	return json.Marshal(output)
}

func enrichGridRows(c kernel.Ctx, table enrichmentTable, result *EnrichmentResult, selection *EnrichmentSelection, rows []int, apply func(agent.Event) error) error {
	for start := 0; start < len(rows); start += enrichmentRowConcurrency {
		batch := rows[start:min(start+enrichmentRowConcurrency, len(rows))]
		futures := make([]kernel.Future, 0, len(batch))
		for _, row := range batch {
			input, err := json.Marshal(enrichmentRowInput{
				RootID: c.RunID(), CallID: strconv.Itoa(row + 1), Headers: table.headers, Values: table.rows[row], Cells: result.Rows[row],
				Columns: selection.fields(row, missingFields(table.rows[row])),
			})
			if err != nil {
				return err
			}
			future, err := c.Spawn(EnrichmentRowWorkflowName, input)
			if err != nil {
				return err
			}
			futures = append(futures, future)
		}
		for range futures {
			ready, err := c.Wait(futures, nil, 0)
			if err != nil {
				return err
			}
			row := batch[ready.Future]
			raw, err := futures[ready.Future].Get(c)
			if fatal(err) {
				return err
			}
			var output enrichmentRowOutput
			if err != nil || json.Unmarshal(raw, &output) != nil || len(output.Cells) != len(table.headers) {
				output.Note, output.Failed = "Could not verify this row.", true
				for _, column := range selection.fields(row, missingFields(table.rows[row])) {
					result.Rows[row][column].Status = cellFailed
				}
			} else {
				result.Rows[row] = output.Cells
			}
			payload, err := json.Marshal(struct {
				Note  string           `json:"note"`
				Cells []EnrichmentCell `json:"cells"`
			}{output.Note, result.Rows[row]})
			if err != nil {
				return err
			}
			if err := apply(agent.Event{Kind: agent.ToolResult, CallID: fmt.Sprint(row + 1), Text: string(payload), IsError: output.Failed}); err != nil {
				return err
			}
		}
	}
	return nil
}
