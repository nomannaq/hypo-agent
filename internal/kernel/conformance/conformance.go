// Package conformance is one test suite every kernel implementation must pass
// (memkernel now; pgkernel and temporalkernel later). If the same suite passes
// against all of them, they are interchangeable in fact, not just by the shape
// of kernel.Ctx. Each implementation calls Run from its own _test.go.
package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nomanqureshi.dev/hpyo-agent/internal/kernel"
)

// Workflow is a registered workflow body.
type Workflow = func(c kernel.Ctx, input []byte) ([]byte, error)

// Harness is what a kernel exposes to the suite. Workflows and activities are
// registered by name, not passed as closures, because engines like Temporal
// can only run registered functions.
type Harness interface {
	Register(name string, wf Workflow)
	RegisterActivity(name string, fn kernel.ActivityFunc)
	// Run executes workflow as runID. Calling it again with the same runID
	// must replay: recorded calls return their results without re-running.
	Run(ctx context.Context, runID, workflow string, input []byte) ([]byte, error)
	Signal(ctx context.Context, runID, name string, payload []byte) error
	// Restart simulates losing the worker: activities in flight are killed
	// and nothing they were doing is recorded. Recorded work must survive.
	Restart()
}

// Run executes the suite. newHarness must return a fresh, empty kernel.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	tests := map[string]func(*testing.T, Harness){
		"CallReplaysWithoutRerunning":   stepReplays,
		"WorkerLossMidCallResumes":      crashResumes,
		"ChangedStepIsNondeterministic": nondeterminism,
		"NowAndRandAreStableOnReplay":   nowAndRand,
		"AwaitReceivesSignal":           awaitSignal,
		"AwaitTimesOutAndReplays":       awaitTimeout,
		"SleepIsSkippedOnReplay":        sleepReplay,
		"SpawnedChildReturnsResult":     spawn,
		"WaitReportsChildAndReplays":    waitChild,
		"WaitReceivesBufferedSignal":    waitSignal,
		"WaitTimesOutAndReplays":        waitTimeout,
		"WorkerLossDuringWaitResumes":   waitRestart,
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) { test(t, newHarness(t)) })
	}
}

func mustRun(t *testing.T, h Harness, runID, wf string) []byte {
	t.Helper()
	out, err := h.Run(t.Context(), runID, wf, nil)
	if err != nil {
		t.Fatalf("run %s: %v", runID, err)
	}
	return out
}

func stepReplays(t *testing.T, h Harness) {
	var calls atomic.Int32
	h.RegisterActivity("a", func(context.Context, []byte) ([]byte, error) {
		calls.Add(1)
		return []byte("result"), nil
	})
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		return c.Call("a", "a", nil)
	})
	first := mustRun(t, h, "r1", "wf")
	second := mustRun(t, h, "r1", "wf")
	if !bytes.Equal(first, second) || string(first) != "result" {
		t.Fatalf("replay returned %q, first run %q", second, first)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("step body ran %d times, want 1", n)
	}
}

// The kill-worker scenario: the worker dies while activity b is in flight.
// Resuming the run must skip a (already recorded) and run b again.
func crashResumes(t *testing.T, h Harness) {
	var aCalls, bCalls atomic.Int32
	var interrupted atomic.Bool
	inFlight := make(chan struct{}, 1)
	h.RegisterActivity("a", func(context.Context, []byte) ([]byte, error) {
		aCalls.Add(1)
		return nil, nil
	})
	h.RegisterActivity("b", func(ctx context.Context, _ []byte) ([]byte, error) {
		bCalls.Add(1)
		if interrupted.CompareAndSwap(false, true) {
			inFlight <- struct{}{}
			<-ctx.Done() // the worker dies with this activity running
			return nil, ctx.Err()
		}
		return []byte("ok"), nil
	})
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		if _, err := c.Call("a", "a", nil); err != nil {
			return nil, err
		}
		return c.Call("b", "b", nil)
	})

	firstRun := make(chan error, 1)
	go func() {
		_, err := h.Run(t.Context(), "r1", "wf", nil)
		firstRun <- err
	}()
	select {
	case <-inFlight:
	case <-time.After(10 * time.Second):
		t.Fatal("activity b never started")
	}
	h.Restart()
	// The interrupted call may fail with ErrCanceled (in-process kernels) or
	// complete once the run moves to a new worker (Temporal). Both are fine;
	// any other error is not.
	select {
	case err := <-firstRun:
		if err != nil && !errors.Is(err, kernel.ErrCanceled) {
			t.Fatalf("interrupted run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("interrupted run never returned")
	}

	if out := mustRun(t, h, "r1", "wf"); string(out) != "ok" {
		t.Fatalf("resumed run returned %q", out)
	}
	if aCalls.Load() != 1 || bCalls.Load() != 2 {
		t.Fatalf("a ran %d times, b ran %d times; want 1 and 2 (interrupted + resumed)", aCalls.Load(), bCalls.Load())
	}
}

func nondeterminism(t *testing.T, h Harness) {
	h.RegisterActivity("noop", func(context.Context, []byte) ([]byte, error) { return nil, nil })
	step := func(name string) Workflow {
		return func(c kernel.Ctx, _ []byte) ([]byte, error) {
			return c.Call(name, "noop", nil)
		}
	}
	h.Register("v1", step("a"))
	h.Register("v2", step("renamed"))
	mustRun(t, h, "r1", "v1")
	if _, err := h.Run(t.Context(), "r1", "v2", nil); !errors.Is(err, kernel.ErrNondeterminism) {
		t.Fatalf("replay with a renamed step: err = %v, want ErrNondeterminism", err)
	}
}

func nowAndRand(t *testing.T, h Harness) {
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		now := c.Now().UnixNano()
		r := c.Rand().Int63()
		return []byte(strconv.FormatInt(now, 10) + "/" + strconv.FormatInt(r, 10)), nil
	})
	first := mustRun(t, h, "r1", "wf")
	time.Sleep(2 * time.Millisecond)
	if second := mustRun(t, h, "r1", "wf"); !bytes.Equal(first, second) {
		t.Fatalf("Now/Rand changed on replay: %s then %s", first, second)
	}
}

func awaitSignal(t *testing.T, h Harness) {
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		return c.Await("approval", 5*time.Second)
	})
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = h.Signal(context.Background(), "r1", "approval", []byte("approved"))
	}()
	if out := mustRun(t, h, "r1", "wf"); string(out) != "approved" {
		t.Fatalf("await returned %q", out)
	}
	// A signal sent before the Await must not be lost.
	if err := h.Signal(t.Context(), "r2", "approval", []byte("early")); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, h, "r2", "wf"); string(out) != "early" {
		t.Fatalf("early signal: await returned %q", out)
	}
}

func awaitTimeout(t *testing.T, h Harness) {
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		return c.Await("never", 20*time.Millisecond)
	})
	for range 2 { // second pass is the replay
		if _, err := h.Run(t.Context(), "r1", "wf", nil); !errors.Is(err, kernel.ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", err)
		}
	}
}

func sleepReplay(t *testing.T, h Harness) {
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		return nil, c.Sleep(100 * time.Millisecond)
	})
	mustRun(t, h, "r1", "wf")
	start := time.Now()
	mustRun(t, h, "r1", "wf")
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("replayed sleep took %s; it should return at once", d)
	}
}

func spawn(t *testing.T, h Harness) {
	h.RegisterActivity("double", func(_ context.Context, in []byte) ([]byte, error) {
		return append(in, in...), nil
	})
	h.Register("child", func(c kernel.Ctx, in []byte) ([]byte, error) {
		return c.Call("double", "double", in)
	})
	h.Register("parent", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		f, err := c.Spawn("child", []byte("ab"))
		if err != nil {
			return nil, err
		}
		return f.Get(c)
	})
	if out := mustRun(t, h, "r1", "parent"); string(out) != "abab" {
		t.Fatalf("child result %q, want abab", out)
	}
	if out := mustRun(t, h, "r1", "parent"); string(out) != "abab" {
		t.Fatalf("replayed child result %q, want abab", out)
	}
}

func waitChild(t *testing.T, h Harness) {
	h.Register("child", func(_ kernel.Ctx, in []byte) ([]byte, error) { return in, nil })
	h.Register("parent", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		first, err := c.Spawn("child", []byte("result"))
		if err != nil {
			return nil, err
		}
		ready, err := c.Wait([]kernel.Future{first}, []string{"absent"}, 5*time.Second)
		if err != nil {
			return nil, err
		}
		if ready.Future != 0 || ready.Signal != "" || len(ready.Payload) != 0 {
			return nil, fmt.Errorf("first wait selected %+v, want child 0", ready)
		}
		out, err := first.Get(c)
		if err != nil {
			return nil, err
		}
		second, err := c.Spawn("child", nil)
		if err != nil {
			return nil, err
		}
		third, err := c.Spawn("child", nil)
		if err != nil {
			return nil, err
		}
		// Both children are ready before the next Wait. Include the already
		// reported child to check that it is skipped.
		for _, f := range []kernel.Future{second, third} {
			if _, err := f.Get(c); err != nil {
				return nil, err
			}
		}
		for _, want := range []int{1, 2} {
			ready, err := c.Wait([]kernel.Future{first, third, second}, []string{"buffered"}, 5*time.Second)
			if err != nil {
				return nil, err
			}
			if ready.Future != want {
				return nil, fmt.Errorf("tie selected %+v, want child %d", ready, want)
			}
		}
		// The child-first tie-break must leave the signal for Await.
		payload, err := c.Await("buffered", 5*time.Second)
		if err != nil {
			return nil, err
		}
		return append(out, payload...), nil
	})
	if err := h.Signal(t.Context(), "r1", "buffered", []byte("/signal")); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, h, "r1", "parent"); string(out) != "result/signal" {
		t.Fatalf("first run returned %q, want result/signal", out)
	}
	h.Restart()
	if out := mustRun(t, h, "r1", "parent"); string(out) != "result/signal" {
		t.Fatalf("replay returned %q, want result/signal", out)
	}
}

// registerHeldChild gives the parent a child whose completion it controls
// through the release activity.
func registerHeldChild(h Harness) <-chan struct{} {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	var once sync.Once
	h.RegisterActivity("hold", func(ctx context.Context, _ []byte) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return []byte("child result"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	h.RegisterActivity("release", func(context.Context, []byte) ([]byte, error) {
		once.Do(func() { close(release) })
		return nil, nil
	})
	h.Register("child", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		return c.Call("hold", "hold", nil)
	})
	return started
}

func waitSignal(t *testing.T, h Harness) {
	registerHeldChild(h)
	h.Register("parent", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		f, err := c.Spawn("child", nil)
		if err != nil {
			return nil, err
		}
		// This signal arrives after the two candidates, so both are buffered
		// when Wait checks them.
		if _, err := c.Await("begin", 5*time.Second); err != nil {
			return nil, err
		}
		fs := []kernel.Future{f}
		ready, err := c.Wait(fs, []string{"priority", "earlier"}, time.Second)
		if err != nil {
			return nil, err
		}
		if ready.Future != -1 || ready.Signal != "priority" || !slices.Equal(ready.Payload, []byte{0, 255}) {
			return nil, fmt.Errorf("buffered wait selected %+v, want priority with payload [0 255]", ready)
		}
		if payload, err := c.Await("earlier", 5*time.Second); err != nil || string(payload) != "other" {
			return nil, fmt.Errorf("other signal: payload %q, err %v", payload, err)
		}
		if _, err := c.Call("release", "release", nil); err != nil {
			return nil, err
		}
		ready, err = c.Wait(fs, []string{"priority"}, 5*time.Second)
		if err != nil {
			return nil, err
		}
		if ready.Future != 0 || ready.Signal != "" {
			return nil, fmt.Errorf("second wait selected %+v, want child 0", ready)
		}
		return f.Get(c)
	})
	for _, sig := range []struct {
		name    string
		payload []byte
	}{
		{"earlier", []byte("other")},
		{"priority", []byte{0, 255}},
		{"begin", nil},
	} {
		if err := h.Signal(t.Context(), "r1", sig.name, sig.payload); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if out := mustRun(t, h, "r1", "parent"); string(out) != "child result" {
			t.Fatalf("child result %q", out)
		}
	}
}

func waitTimeout(t *testing.T, h Harness) {
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		ready, err := c.Wait(nil, []string{"never"}, 20*time.Millisecond)
		if ready.Future != -1 || ready.Signal != "" || len(ready.Payload) != 0 {
			return nil, fmt.Errorf("timed-out wait reported %+v", ready)
		}
		return nil, err
	})
	for range 2 {
		if _, err := h.Run(t.Context(), "r1", "wf", nil); !errors.Is(err, kernel.ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", err)
		}
	}
}

func waitRestart(t *testing.T, h Harness) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	childStarted := registerHeldChild(h)
	checkpoint := make(chan struct{}, 1)
	h.RegisterActivity("checkpoint", func(context.Context, []byte) ([]byte, error) {
		select {
		case checkpoint <- struct{}{}:
		default:
		}
		return nil, nil
	})
	h.Register("wf", func(c kernel.Ctx, _ []byte) ([]byte, error) {
		first, err := c.Wait(nil, []string{"first"}, 5*time.Second)
		if err != nil {
			return nil, err
		}
		f, err := c.Spawn("child", nil)
		if err != nil {
			return nil, err
		}
		if _, err := c.Call("checkpoint", "checkpoint", nil); err != nil {
			return nil, err
		}
		fs := []kernel.Future{f}
		second, err := c.Wait(fs, []string{"second"}, 0)
		if err != nil {
			return nil, err
		}
		if _, err := c.Call("release", "release", nil); err != nil {
			return nil, err
		}
		third, err := c.Wait(fs, nil, 5*time.Second)
		if err != nil {
			return nil, err
		}
		if out, err := f.Get(c); err != nil || string(out) != "child result" {
			return nil, fmt.Errorf("resumed child: result %q, err %v", out, err)
		}
		return json.Marshal([]kernel.Ready{first, second, third})
	})
	if err := h.Signal(ctx, "r1", "first", []byte("before")); err != nil {
		t.Fatal(err)
	}
	type result struct {
		out []byte
		err error
	}
	started := make(chan result, 1)
	go func() {
		out, err := h.Run(ctx, "r1", "wf", nil)
		started <- result{out, err}
	}()
	select {
	case <-checkpoint:
	case <-ctx.Done():
		t.Fatal("workflow never reached the checkpoint before its second wait")
	}
	select {
	case <-childStarted:
	case <-ctx.Done():
		t.Fatal("child never started")
	}
	// Let the checkpoint complete and the workflow park in its second Wait
	// before restarting the worker. Its only signal is sent after Restart.
	select {
	case r := <-started:
		t.Fatalf("workflow returned before the second signal: %s, %v", r.out, r.err)
	case <-time.After(200 * time.Millisecond):
	}
	h.Restart()
	if err := h.Signal(ctx, "r1", "second", []byte("after")); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal([]kernel.Ready{
		{Future: -1, Signal: "first", Payload: []byte("before")},
		{Future: -1, Signal: "second", Payload: []byte("after")},
		{Future: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-started:
		if !errors.Is(r.err, kernel.ErrCanceled) && (r.err != nil || !bytes.Equal(r.out, want)) {
			t.Fatalf("interrupted run returned %s, %v, want %s or ErrCanceled", r.out, r.err, want)
		}
	case <-ctx.Done():
		t.Fatal("interrupted workflow did not return")
	}
	for range 2 {
		out, err := h.Run(ctx, "r1", "wf", nil)
		if err != nil || !bytes.Equal(out, want) {
			t.Fatalf("resumed run returned %s, %v, want %s", out, err, want)
		}
	}
}
