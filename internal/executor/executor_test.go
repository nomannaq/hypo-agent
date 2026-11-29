package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nomanqureshi.dev/hpyo-agent/internal/agent"
	"nomanqureshi.dev/hpyo-agent/internal/kernel"
	"nomanqureshi.dev/hpyo-agent/internal/kernel/memkernel"
	"nomanqureshi.dev/hpyo-agent/internal/model"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

// scripted returns its responses in order and counts calls.
type scripted struct {
	replies []model.Response
	calls   atomic.Int32
}

func (m *scripted) Complete(_ context.Context, req model.Request) (model.Response, error) {
	i := int(m.calls.Add(1)) - 1
	if i >= len(m.replies) {
		return m.replies[len(m.replies)-1], nil
	}
	return m.replies[i], nil
}

type fakeTools struct {
	calls atomic.Int32
	call  func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// The fake offers search (Read) and submit (Write: needs approval).
func (f *fakeTools) Specs() []model.Tool {
	return []model.Tool{
		{Type: "function", Function: model.ToolFunction{Name: "search"}},
		{Type: "function", Function: model.ToolFunction{Name: "submit"}},
	}
}

func (f *fakeTools) Effect(name string) tool.Effect {
	if name == "submit" {
		return tool.Write
	}
	return tool.Read
}

func (f *fakeTools) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	f.calls.Add(1)
	return f.call(ctx, name, args)
}

func toolCall(id, name, args string) model.ToolCall {
	return model.ToolCall{ID: id, Type: "function", Function: model.FunctionCall{Name: name, Arguments: args}}
}

// register wires a runner into a kernel the way a worker does.
func register(k *memkernel.Kernel, r *Runner) {
	k.Register("agent", r.Workflow)
	for name, fn := range r.Activities() {
		k.RegisterActivity(name, fn)
	}
}

func run(t *testing.T, k *memkernel.Kernel, r *Runner, runID, prompt string) (agent.State, error) {
	t.Helper()
	register(k, r)
	in, _ := json.Marshal(Input{Prompt: prompt})
	out, err := k.Run(t.Context(), runID, "agent", in)
	if err != nil {
		return agent.State{}, err
	}
	var s agent.State
	if err := json.Unmarshal(out, &s); err != nil {
		t.Fatal(err)
	}
	return s, nil
}

func TestRunToolRoundTrip(t *testing.T) {
	m := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "search", `{"q":"caffeine"}`)}, Usage: model.Usage{PromptTokens: 10}},
		{Content: "Caffeine helps a little.", Usage: model.Usage{PromptTokens: 30}},
	}}
	tools := &fakeTools{call: func(_ context.Context, name string, args json.RawMessage) (string, error) {
		return "found 2 studies for " + string(args), nil
	}}
	s, err := run(t, memkernel.New(), &Runner{Model: m, Tools: tools}, "r1", "Does caffeine help memory?")
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != agent.Done || s.Turns != 2 || s.Usage.PromptTokens != 40 {
		t.Fatalf("status %s, turns %d, usage %+v", s.Status, s.Turns, s.Usage)
	}
	roles := ""
	for _, msg := range s.Messages {
		roles += string(msg.Role) + " "
	}
	if roles != "user assistant tool assistant " {
		t.Fatalf("transcript roles: %s", roles)
	}
	if got := s.Messages[2].Text; got != `found 2 studies for {"q":"caffeine"}` {
		t.Errorf("tool result %q", got)
	}
}

// The worker dies during the tool call. Restarting the run must not call the
// model again for the turn that already completed.
func TestRunResumesAfterCrashWithoutRepeatingSteps(t *testing.T) {
	m := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "search", `{}`)}},
		{Content: "done"},
	}}
	crashed := false
	ctx, cancel := context.WithCancel(t.Context())
	tools := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) {
		if !crashed {
			crashed = true
			cancel()
			return "", context.Canceled
		}
		return "ok", nil
	}}
	k := memkernel.New()
	var appended []string // "seq:kind", as run_events would receive them
	r := &Runner{Model: m, Tools: tools, Events: func(_ context.Context, runID, _ string, seq int, e agent.Event) error {
		appended = append(appended, fmt.Sprintf("%d:%s", seq, e.Kind))
		return nil
	}}
	register(k, r)
	in, _ := json.Marshal(Input{Prompt: "go"})

	if _, err := k.Run(ctx, "r1", "agent", in); !errors.Is(err, context.Canceled) {
		t.Fatalf("crashed run: err = %v, want context.Canceled", err)
	}
	out, err := k.Run(t.Context(), "r1", "agent", in)
	if err != nil {
		t.Fatal(err)
	}
	var s agent.State
	_ = json.Unmarshal(out, &s)
	if s.Status != agent.Done {
		t.Fatalf("resumed run status %s (%s)", s.Status, s.Err)
	}
	if m.calls.Load() != 2 {
		t.Errorf("model called %d times across crash + resume, want 2 (no repeat of turn 0)", m.calls.Load())
	}
	if tools.calls.Load() != 2 {
		t.Errorf("tool called %d times, want 2 (crashed attempt + retry)", tools.calls.Load())
	}
	// Each event is appended once, in order: replay doesn't re-append the
	// events recorded before the crash.
	want := "0:user_message 1:model_reply 2:tool_result 3:model_reply"
	if got := strings.Join(appended, " "); got != want {
		t.Errorf("events appended %q, want %q", got, want)
	}
}

func TestRunGuards(t *testing.T) {
	loop := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "search", `{}`)}, Usage: model.Usage{PromptTokens: 100}},
	}}
	ok := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) { return "ok", nil }}

	t.Run("turn limit", func(t *testing.T) {
		s, err := run(t, memkernel.New(), &Runner{Model: loop, Tools: ok, Limits: Limits{MaxTurns: 3, MaxToolCalls: 8, MaxToolOutput: 100, StepTimeout: DefaultLimits.StepTimeout}}, "r1", "loop")
		if err != nil {
			t.Fatal(err)
		}
		if s.Status != agent.Stopped || s.Turns != 3 || !strings.Contains(s.Err, "turn limit") {
			t.Fatalf("status %s, turns %d, err %q", s.Status, s.Turns, s.Err)
		}
	})

	t.Run("token budget", func(t *testing.T) {
		lim := DefaultLimits
		lim.MaxTokens = 250
		s, _ := run(t, memkernel.New(), &Runner{Model: loop, Tools: ok, Limits: lim}, "r1", "loop")
		if s.Status != agent.Stopped || !strings.Contains(s.Err, "token budget") || s.Turns != 3 {
			t.Fatalf("status %s, turns %d, err %q", s.Status, s.Turns, s.Err)
		}
	})

	t.Run("too many tool calls", func(t *testing.T) {
		var calls []model.ToolCall
		for i := range 3 {
			calls = append(calls, toolCall(fmt.Sprint(i), "search", `{}`))
		}
		lim := DefaultLimits
		lim.MaxToolCalls = 2
		s, _ := run(t, memkernel.New(), &Runner{Model: &scripted{replies: []model.Response{{ToolCalls: calls}}}, Tools: ok, Limits: lim}, "r1", "fan out")
		if s.Status != agent.Stopped || !strings.Contains(s.Err, "limit is 2") {
			t.Fatalf("status %s, err %q", s.Status, s.Err)
		}
	})

	t.Run("unknown tool and oversized output go back to the model", func(t *testing.T) {
		m := &scripted{replies: []model.Response{
			{ToolCalls: []model.ToolCall{toolCall("a", "nope", `{}`), toolCall("b", "search", `not json`)}},
			{Content: "recovered"},
		}}
		big := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) {
			return strings.Repeat("x", 50), nil
		}}
		lim := DefaultLimits
		lim.MaxToolOutput = 10
		s, err := run(t, memkernel.New(), &Runner{Model: m, Tools: big, Limits: lim}, "r1", "x")
		if err != nil || s.Status != agent.Done {
			t.Fatalf("status %s, err %v / %q", s.Status, err, s.Err)
		}
		if !s.Messages[2].IsError || !strings.Contains(s.Messages[2].Text, "unknown tool") {
			t.Errorf("unknown tool result: %+v", s.Messages[2])
		}
		if got := s.Messages[3].Text; got != "xxxxxxxxxx\n…[truncated]" {
			t.Errorf("truncated output %q", got)
		}
	})
}

// approvalRun asks the model for one submit (a Write tool) and then answers.
// The approval is requested as event 2 (user_message, model_reply, then
// approval_requested), so the run awaits ApprovalSignal(2).
func approvalRun(t *testing.T, decide func(k *memkernel.Kernel)) (agent.State, []string, *fakeTools) {
	t.Helper()
	m := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "submit", `{"msg":"hi"}`)}},
		{Content: "finished"},
	}}
	tools := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) { return "sent", nil }}
	var kinds []string
	r := &Runner{Model: m, Tools: tools, Limits: Limits{
		MaxTurns: 8, MaxToolCalls: 8, MaxToolOutput: 1 << 10, StepTimeout: time.Minute,
		ApprovalTimeout: 50 * time.Millisecond,
	}, Events: func(_ context.Context, _, _ string, _ int, e agent.Event) error {
		kinds = append(kinds, e.Kind.String())
		return nil
	}}
	k := memkernel.New()
	decide(k)
	s, err := run(t, k, r, "r1", "say hi")
	if err != nil {
		t.Fatal(err)
	}
	return s, kinds, tools
}

func toolMessage(s agent.State) agent.Message {
	for _, m := range s.Messages {
		if m.Role == agent.RoleTool {
			return m
		}
	}
	return agent.Message{}
}

func TestWriteToolRunsOnlyWhenApproved(t *testing.T) {
	answer := func(approved bool) func(k *memkernel.Kernel) {
		return func(k *memkernel.Kernel) {
			payload, _ := json.Marshal(Approval{Approved: approved})
			if err := k.Signal(t.Context(), "r1", ApprovalSignal(2), payload); err != nil {
				t.Fatal(err)
			}
		}
	}

	s, kinds, tools := approvalRun(t, answer(true))
	if want := "user_message model_reply approval_requested approval_decided tool_result model_reply"; strings.Join(kinds, " ") != want {
		t.Errorf("approved: events %v, want %s", kinds, want)
	}
	if tools.calls.Load() != 1 || toolMessage(s).Text != "sent" || s.Status != agent.Done {
		t.Errorf("approved: tool calls %d, result %+v, status %s", tools.calls.Load(), toolMessage(s), s.Status)
	}

	for name, decide := range map[string]func(*memkernel.Kernel){
		"declined":  answer(false),
		"timed out": func(*memkernel.Kernel) {}, // nobody answers within ApprovalTimeout
	} {
		s, kinds, tools := approvalRun(t, decide)
		if tools.calls.Load() != 0 {
			t.Errorf("%s: the tool ran %d times", name, tools.calls.Load())
		}
		if msg := toolMessage(s); !msg.IsError || !strings.HasPrefix(msg.Text, "Not performed") {
			t.Errorf("%s: the model was told %+v", name, msg)
		}
		if !slices.Contains(kinds, "approval_decided") || s.Status != agent.Done {
			t.Errorf("%s: events %v, status %s", name, kinds, s.Status)
		}
	}
}

// Read tools never wait for approval.
func TestReadToolNeedsNoApproval(t *testing.T) {
	m := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "search", `{}`)}},
		{Content: "done"},
	}}
	tools := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) { return "ok", nil }}
	s, err := run(t, memkernel.New(), &Runner{Model: m, Tools: tools}, "r1", "go")
	if err != nil || s.Status != agent.Done || tools.calls.Load() != 1 {
		t.Fatalf("status %s, err %v, tool calls %d", s.Status, err, tools.calls.Load())
	}
}

// The side effect lands, then the worker dies before the result is journaled,
// so the resumed run calls the tool activity again. The ledger must answer it
// from the recorded output instead of repeating the effect.
func TestLedgerStopsARetriedWriteFromRepeating(t *testing.T) {
	m := &scripted{replies: []model.Response{
		{ToolCalls: []model.ToolCall{toolCall("c1", "submit", `{}`)}},
		{Content: "done"},
	}}
	ctx, crash := context.WithCancel(t.Context())
	var effects atomic.Int32
	tools := &fakeTools{call: func(context.Context, string, json.RawMessage) (string, error) {
		effects.Add(1)
		crash() // the form was submitted; now the worker goes away
		return "sent", nil
	}}
	var mu sync.Mutex
	ledger := map[string]string{}
	var keys []string
	r := &Runner{Model: m, Tools: tools, Ledger: func(_ context.Context, key string, run func() (string, error)) (string, error) {
		mu.Lock()
		out, ok := ledger[key]
		keys = append(keys, key)
		mu.Unlock()
		if ok {
			return out, nil
		}
		out, err := run()
		if err == nil {
			mu.Lock()
			ledger[key] = out
			mu.Unlock()
		}
		return out, err
	}}
	k := memkernel.New()
	register(k, r)
	payload, _ := json.Marshal(Approval{Approved: true})
	_ = k.Signal(t.Context(), "r1", ApprovalSignal(2), payload)
	in, _ := json.Marshal(Input{Prompt: "go"})

	if _, err := k.Run(ctx, "r1", "agent", in); !errors.Is(err, kernel.ErrCanceled) {
		t.Fatalf("crashed run: err = %v, want ErrCanceled", err)
	}
	out, err := k.Run(t.Context(), "r1", "agent", in)
	if err != nil {
		t.Fatal(err)
	}
	var s agent.State
	_ = json.Unmarshal(out, &s)
	if s.Status != agent.Done || toolMessage(s).Text != "sent" {
		t.Fatalf("resumed run: %s, tool result %+v", s.Status, toolMessage(s))
	}
	if effects.Load() != 1 {
		t.Errorf("the write ran %d times, want 1", effects.Load())
	}
	if len(keys) != 2 || keys[0] != keys[1] || keys[0] != "r1/tool/1/c1" {
		t.Errorf("ledger keys %v, want the same run/step key twice", keys)
	}
}

type modelFunc func(model.Request) model.Response

func (f modelFunc) Complete(_ context.Context, req model.Request) (model.Response, error) {
	return f(req), nil
}

// lastTool is the newest tool result the model has been shown.
func lastTool(req model.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "tool" {
			return req.Messages[i].Content
		}
	}
	return ""
}

func TestBudgetStopsRepeatedCalls(t *testing.T) {
	var searches atomic.Int32
	reg := tool.Registry{tool.Typed("search", "", `{}`, func(context.Context, struct{}) (string, error) {
		searches.Add(1)
		return "results", nil
	})}
	turn := 0
	m := modelFunc(func(req model.Request) model.Response {
		turn++
		if turn <= 2 {
			return model.Response{ToolCalls: []model.ToolCall{toolCall(fmt.Sprint("c", turn), "search", `{}`)}}
		}
		return model.Response{Content: lastTool(req)}
	})
	lim := DefaultLimits
	lim.Budgets = map[string]int{"search": 1}
	s, err := run(t, memkernel.New(), &Runner{Model: m, Tools: reg, Limits: lim}, "r1", "go")
	if err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 1 || !strings.Contains(s.Messages[len(s.Messages)-1].Text, "Budget used up") {
		t.Errorf("searches %d, final %q", searches.Load(), s.Messages[len(s.Messages)-1].Text)
	}
}

func TestAskUserWaitsForTheAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		answer Approval
		want   string
	}{
		"answered": {Approval{Approved: true, Answer: "blue"}, "The user answered: blue"},
		"skipped":  {Approval{Approved: false}, "No answer: the user declined it"},
	} {
		t.Run(name, func(t *testing.T) {
			m := modelFunc(func(req model.Request) model.Response {
				if out := lastTool(req); out != "" {
					return model.Response{Content: out}
				}
				return model.Response{ToolCalls: []model.ToolCall{toolCall("q1", tool.AskUserName, `{"question":"Which colour?"}`)}}
			})
			k := memkernel.New()
			payload, _ := json.Marshal(c.answer)
			_ = k.Signal(t.Context(), "r1", ApprovalSignal(2), payload) // event 2: approval_requested
			var kinds []string
			r := &Runner{Model: m, Tools: tool.Registry{tool.AskUser()}, Events: func(_ context.Context, _, _ string, _ int, e agent.Event) error {
				kinds = append(kinds, e.Kind.String())
				return nil
			}}
			s, err := run(t, k, r, "r1", "paint it")
			if err != nil {
				t.Fatal(err)
			}
			if got := s.Messages[len(s.Messages)-1].Text; !strings.Contains(got, c.want) {
				t.Errorf("model was told %q, want %q", got, c.want)
			}
			if !slices.Contains(kinds, "approval_requested") || !slices.Contains(kinds, "approval_decided") {
				t.Errorf("events %v", kinds)
			}
		})
	}
}

// Research children stream their own events and return titled findings.
func TestResearchRunsSubagents(t *testing.T) {
	var mu sync.Mutex
	childTools := map[string][]string{}
	m := modelFunc(func(req model.Request) model.Response {
		prompt := req.Messages[len(req.Messages)-1]
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "research subagent") {
				topic, _, _ := strings.Cut(msg.Content, "\n")
				var names []string
				for _, t := range req.Tools {
					names = append(names, t.Function.Name)
				}
				mu.Lock()
				childTools[topic] = names
				mu.Unlock()
				if prompt.Role != "tool" {
					return model.Response{ToolCalls: []model.ToolCall{toolCall("c1", "web_search", `{}`)}}
				}
				return model.Response{Content: "findings on " + topic}
			}
		}
		if prompt.Role == "tool" {
			return model.Response{Content: prompt.Content}
		}
		return model.Response{ToolCalls: []model.ToolCall{toolCall("r1", tool.ResearchName,
			`{"tasks":[{"title":"A","prompt":"topic A"},{"title":"B","prompt":"topic B"}]}`)}}
	})
	reg := tool.Registry{tool.AskUser(), tool.Research(), tool.Typed("web_search", "", `{}`, func(context.Context, struct{}) (string, error) {
		return "found a source", nil
	})}
	appended := map[string][]eventInput{}
	r := &Runner{Model: m, Tools: reg, Events: func(_ context.Context, runID, title string, seq int, e agent.Event) error {
		mu.Lock()
		appended[runID] = append(appended[runID], eventInput{RunID: runID, Title: title, Seq: seq, Event: e})
		mu.Unlock()
		return nil
	}}
	k := memkernel.New()
	s, err := run(t, k, r, "p1", "compare A and B")
	if err != nil {
		t.Fatal(err)
	}
	got := s.Messages[len(s.Messages)-1].Text
	if want := "## A\nfindings on topic A\n\n## B\nfindings on topic B"; got != want {
		t.Errorf("research result %q, want %q", got, want)
	}
	if len(childTools) != 2 {
		t.Fatalf("subagents run: %v", childTools)
	}
	for topic, names := range childTools {
		if !slices.Equal(names, []string{"web_search"}) {
			t.Errorf("subagent %q was offered %v, want only [web_search]", topic, names)
		}
	}
	if len(appended["p1"]) != 4 || len(appended) != 3 {
		t.Fatalf("expected parent and two child event streams, got %+v", appended)
	}
	children := map[string][]byte{}
	titles := map[string]bool{"A": true, "B": true}
	for id, events := range appended {
		if id == "p1" {
			continue
		}
		if !strings.HasPrefix(id, "p1/") || len(events) != 4 {
			t.Fatalf("child %q events: %+v", id, events)
		}
		title := events[0].Title
		if !titles[title] {
			t.Fatalf("unexpected child title %q", title)
		}
		delete(titles, title)
		for seq, kind := range []agent.EventKind{agent.UserMessage, agent.ModelReply, agent.ToolResult, agent.ModelReply} {
			if e := events[seq]; e.Seq != seq || e.Title != title || e.Event.Kind != kind {
				t.Fatalf("child %s event %d: %+v", id, seq, e)
			}
		}
		if events[2].Event.Text != "found a source" {
			t.Fatalf("child search result: %+v", events[2])
		}
		children[id], _ = json.Marshal(Input{Prompt: "topic " + title + subagentNote, Subagent: true, Title: title, StreamEvents: true})
	}

	const legacyID = "p1/legacy"
	children[legacyID], _ = json.Marshal(Input{Prompt: "topic A" + subagentNote, Subagent: true, Title: "A"})
	runChild := func(id string) {
		t.Helper()
		out, err := k.Run(t.Context(), id, WorkflowName, children[id])
		var state agent.State
		if err != nil || json.Unmarshal(out, &state) != nil || state.Status != agent.Done {
			t.Fatalf("child %s did not finish: %s, %v", id, out, err)
		}
	}
	runChild(legacyID)
	if len(appended[legacyID]) != 0 {
		t.Fatal("a child without StreamEvents recorded events")
	}

	k.Restart()
	if replayed, err := run(t, k, r, "p1", "compare A and B"); err != nil || replayed.Status != agent.Done {
		t.Fatalf("parent replay: %s, %v", replayed.Status, err)
	}
	for id := range children {
		runChild(id)
	}
	for id, events := range appended {
		if len(events) != 4 || id == legacyID {
			t.Fatalf("replay recorded extra events for %s: %+v", id, events)
		}
	}
}

func TestRecallSnapshotIsJournaled(t *testing.T) {
	var lookups atomic.Int32
	r := &Runner{
		System: "Use relevant context.",
		Model: modelFunc(func(req model.Request) model.Response {
			if !strings.Contains(req.Messages[0].Content, "prefers concise reports") {
				t.Errorf("missing recalled context: %q", req.Messages[0].Content)
			}
			return model.Response{Content: "A concise report"}
		}),
		Recall: func(_ context.Context, runID, query string) (string, error) {
			lookups.Add(1)
			if runID != "r1" || query != "Research fog" {
				t.Errorf("unexpected recall scope %q, %q", runID, query)
			}
			return "prefers concise reports", nil
		},
	}
	k := memkernel.New()
	for range 2 {
		if state, err := run(t, k, r, "r1", "Research fog"); err != nil || state.Status != agent.Done {
			t.Fatalf("run status %s: %v", state.Status, err)
		}
	}
	if lookups.Load() != 1 {
		t.Fatalf("lookup called %d times across replay", lookups.Load())
	}
}

// A model stuck on the same empty search is told so, without blocking it.
func TestRepeatedCallsAreNudged(t *testing.T) {
	search := tool.Typed("web_search", "search", `{"type":"object"}`, func(_ context.Context, in struct{ Query string }) (string, error) {
		if in.Query == "fresh" {
			return "1. A result", nil
		}
		return fmt.Sprintf("No results for %q.", in.Query), nil
	})
	same := func(id, args string) model.Response {
		return model.Response{ToolCalls: []model.ToolCall{toolCall(id, "web_search", args)}}
	}
	m := &scripted{replies: []model.Response{
		same("a", `{"query":"cdp roi"}`),
		same("b", `{"query":"cdp roi"}`),
		same("c", `{ "query": "cdp roi" }`), // spacing doesn't make it a new call
		same("d", `{"query":"other"}`),
		same("e", `{"query":"fresh"}`),
		{Content: "done"},
	}}
	s, err := run(t, memkernel.New(), &Runner{Model: m, Tools: tool.Registry{search}}, "r1", "find it")
	if err != nil || s.Status != agent.Done {
		t.Fatalf("run = %v, %v", s.Status, err)
	}
	notes := map[string][2]bool{}
	for _, msg := range s.Messages {
		if msg.Role == agent.RoleTool {
			notes[msg.CallID] = [2]bool{strings.Contains(msg.Text, "identical web_search call"), strings.Contains(msg.Text, "searches in a row found nothing")}
		}
	}
	want := map[string][2]bool{
		"a": {false, false}, "b": {false, false},
		"c": {true, true},  // third identical call, third empty search
		"d": {false, true}, // new query, still a fourth empty search
		"e": {false, false},
	}
	for id, w := range want {
		if notes[id] != w {
			t.Errorf("call %s notes (repeat, empty) = %v, want %v", id, notes[id], w)
		}
	}
}
