package executor

import (
	"context"
	"strings"
	"testing"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/kernel/memkernel"
	"nomanqureshi.dev/hpyo-agent/internal/model"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

func TestCompanyResearchRequiresAnOpenedSource(t *testing.T) {
	const report = "Example makes software. [Company profile](https://example.org/about)"
	for _, tc := range []struct {
		name    string
		replies []model.Response
		want    string
	}{
		{"opened source", []model.Response{
			{ToolCalls: []model.ToolCall{toolCall("source", "browse", `{"url":"https://example.org/about"}`)}},
			{Content: report},
		}, report},
		{"no opened source", []model.Response{{Content: report}}, companyEvidenceUnavailable},
		{"search alone", []model.Response{
			{ToolCalls: []model.ToolCall{toolCall("search", "web_search", `{}`)}},
			{Content: report},
		}, companyEvidenceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := tool.Registry{
				tool.Typed("web_search", "Search", `{"type":"object"}`, func(_ context.Context, _ struct{}) (string, error) {
					return "Example: https://example.org/about", nil
				}),
				tool.Typed("browse", "Read", `{"type":"object"}`, func(_ context.Context, _ struct{ URL string }) (string, error) {
					return "# Example\nhttps://example.org/about\n\nExample makes software.", nil
				}),
			}
			runner := (Runner{Model: &scripted{replies: tc.replies}}).ForCompanyResearch(tools)
			state, err := run(t, memkernel.New(), &runner, "company", "Example, example.org")
			if err != nil || state.Status != agent.Done || len(state.Messages) < 2 || state.Messages[len(state.Messages)-1].Text != tc.want {
				t.Fatalf("company research returned %+v, %v; want %q", state.Messages, err, tc.want)
			}
			if !strings.Contains(runner.System, "official website") || len(runner.Tools.Specs()) != 2 {
				t.Fatal("company workflow lost the identity rule or read-only tool scope")
			}
		})
	}
}
