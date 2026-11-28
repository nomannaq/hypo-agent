// Package memkernel is the in-memory kernel.Ctx implementation: journals live
// in a map, so they survive re-running a workflow inside one process (that is
// what replay and "crash" tests exercise) but not a process restart. It exists
// to develop and test internal/executor before a durable backend is wired, and
// as the reference behaviour kernel/conformance holds the others to.
package memkernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"nomanqureshi.dev/hpyo-agent/internal/kernel"
)

// Workflow is a registered workflow body.
type Workflow = func(c kernel.Ctx, input []byte) ([]byte, error)

type entry struct {
	kind   string
	output []byte
	ready  kernel.Ready
	err    error
}

type child struct {
	done chan struct{}
	out  []byte
	err  error
}

type Kernel struct {
	mu         sync.Mutex
	workflows  map[string]Workflow
	activities map[string]kernel.ActivityFunc
	journals   map[string][]entry
	signals    map[string]chan []byte // key: runID + "\x00" + signal name
	children   map[string]*child
	changed    chan struct{} // closed when a signal arrives or a child finishes

	// root is cancelled by Restart: every run in flight derives from it.
	root   context.Context
	cancel context.CancelFunc
}

func New() *Kernel {
	k := &Kernel{
		workflows:  map[string]Workflow{},
		activities: map[string]kernel.ActivityFunc{},
		journals:   map[string][]entry{},
		signals:    map[string]chan []byte{},
		children:   map[string]*child{},
		changed:    make(chan struct{}),
	}
	k.root, k.cancel = context.WithCancel(context.Background())
	return k
}

func (k *Kernel) Register(name string, wf Workflow) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.workflows[name] = wf
}

func (k *Kernel) RegisterActivity(name string, fn kernel.ActivityFunc) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.activities[name] = fn
}

// Restart simulates losing the worker: every run and activity in flight is
// cancelled, and nothing they were doing is journaled. Journals survive, so
// running the same runID again resumes it.
func (k *Kernel) Restart() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cancel()
	for id, ch := range k.children {
		select {
		case <-ch.done:
		default:
			delete(k.children, id)
		}
	}
	k.root, k.cancel = context.WithCancel(context.Background())
}

// Run executes workflow as runID. Running the same runID again replays its
// journal: recorded calls return their results without re-running.
func (k *Kernel) Run(ctx context.Context, runID, workflow string, input []byte) ([]byte, error) {
	k.mu.Lock()
	root := k.root
	k.mu.Unlock()
	return k.run(ctx, root, runID, workflow, input)
}

func (k *Kernel) run(ctx, root context.Context, runID, workflow string, input []byte) ([]byte, error) {
	k.mu.Lock()
	wf, ok := k.workflows[workflow]
	k.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("memkernel: workflow %q not registered", workflow)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(root, cancel)
	defer stop()
	return wf(&runCtx{ctx: ctx, root: root, k: k, runID: runID}, input)
}

// Signal delivers payload to runID's Await or Wait. Early signals are buffered.
func (k *Kernel) Signal(_ context.Context, runID, name string, payload []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	select {
	case k.signal(runID, name) <- payload:
		k.notify()
		return nil
	default:
		return fmt.Errorf("memkernel: signal buffer full for %s/%s", runID, name)
	}
}

// signal and notify are called with k.mu held.
func (k *Kernel) signal(runID, name string) chan []byte {
	key := runID + "\x00" + name
	ch, ok := k.signals[key]
	if !ok {
		ch = make(chan []byte, 16)
		k.signals[key] = ch
	}
	return ch
}

func (k *Kernel) notify() {
	close(k.changed)
	k.changed = make(chan struct{})
}

// startChild runs a spawned child once; later calls (replay) reuse it. A
// child killed by Restart is forgotten, so the next replay runs it again.
func (k *Kernel) startChild(root context.Context, id, workflow string, input []byte) *child {
	k.mu.Lock()
	defer k.mu.Unlock()
	if root.Err() != nil {
		return nil
	}
	ch, ok := k.children[id]
	if !ok {
		ch = &child{done: make(chan struct{})}
		k.children[id] = ch
		go func() {
			// The child outlives the parent's call stack; Restart still stops it.
			ch.out, ch.err = k.run(context.Background(), root, id, workflow, input)
			k.mu.Lock()
			defer k.mu.Unlock()
			if k.children[id] == ch && errors.Is(ch.err, kernel.ErrCanceled) {
				delete(k.children, id)
			}
			close(ch.done)
			k.notify()
		}()
	}
	return ch
}

type runCtx struct {
	ctx   context.Context
	root  context.Context
	k     *Kernel
	runID string
	seq   int
	rng   *rand.Rand
}

func (c *runCtx) RunID() string { return c.runID }

func (c *runCtx) canceled() error {
	if err := c.root.Err(); err != nil {
		return fmt.Errorf("%w: %w", kernel.ErrCanceled, err)
	}
	if err := c.ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", kernel.ErrCanceled, err)
	}
	return nil
}

// record is the whole durability model: the n-th journaled call of a run gets
// journal[n]. If it exists, its result is returned (replay), after checking it
// was recorded by the same kind of call. Otherwise fn runs and its result is
// appended. A run whose context ended mid-call is treated as a crash: nothing
// is recorded, so the next Run executes that call again.
func (c *runCtx) record(kind string, fn func() ([]byte, error)) ([]byte, error) {
	seq := c.seq
	c.seq++

	c.k.mu.Lock()
	e, found := c.replay(seq, kind)
	c.k.mu.Unlock()
	if found {
		return e.output, e.err
	}
	if err := c.canceled(); err != nil {
		return nil, err
	}

	out, err := fn()
	c.k.mu.Lock()
	defer c.k.mu.Unlock()
	if canceled := c.canceled(); canceled != nil {
		return nil, canceled
	}
	c.k.journals[c.runID] = append(c.k.journals[c.runID], entry{kind: kind, output: out, err: err})
	return out, err
}

// replay checks the next journal entry with k.mu held.
func (c *runCtx) replay(seq int, kind string) (entry, bool) {
	journal := c.k.journals[c.runID]
	if seq >= len(journal) {
		return entry{}, false
	}
	e := journal[seq]
	if e.kind != kind {
		return entry{err: fmt.Errorf("%w: run %s call %d was %q, now %q", kernel.ErrNondeterminism, c.runID, seq, e.kind, kind)}, true
	}
	return e, true
}

func (c *runCtx) Call(step, activity string, input []byte) ([]byte, error) {
	c.k.mu.Lock()
	fn, ok := c.k.activities[activity]
	c.k.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("memkernel: activity %q not registered", activity)
	}
	return c.record("call/"+step+"/"+activity, func() ([]byte, error) { return fn(c.ctx, input) })
}

func (c *runCtx) Sleep(d time.Duration) error {
	_, err := c.record("sleep", func() ([]byte, error) {
		select {
		case <-time.After(d):
			return nil, nil
		case <-c.ctx.Done():
			return nil, c.canceled()
		}
	})
	return err
}

func (c *runCtx) Await(signal string, timeout time.Duration) ([]byte, error) {
	return c.record("await/"+signal, func() ([]byte, error) {
		c.k.mu.Lock()
		ch := c.k.signal(c.runID, signal)
		c.k.mu.Unlock()
		select {
		case p := <-ch:
			return p, nil
		case <-time.After(timeout):
			return nil, kernel.ErrTimeout
		case <-c.ctx.Done():
			return nil, c.canceled()
		}
	})
}

func (c *runCtx) Wait(futures []kernel.Future, signals []string, timeout time.Duration) (kernel.Ready, error) {
	none := kernel.Ready{Future: -1}
	children := make([]*future, len(futures))
	ids := make([]string, len(futures))
	for i, f := range futures {
		child, ok := f.(*future)
		if !ok || child == nil {
			return none, fmt.Errorf("memkernel: Wait needs futures from Spawn, got %T", f)
		}
		children[i], ids[i] = child, child.id
	}
	kind := fmt.Sprintf("wait/%q/%q/%s", ids, signals, timeout)
	seq := c.seq
	c.seq++

	c.k.mu.Lock()
	if e, found := c.replay(seq, kind); found {
		c.k.mu.Unlock()
		if e.err != nil {
			return none, e.err
		}
		if e.ready.Future >= 0 {
			children[e.ready.Future].reported = true
		}
		e.ready.Payload = bytes.Clone(e.ready.Payload)
		return e.ready, nil
	}

	var deadline time.Time
	var timer <-chan time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	for {
		// Input selection and journaling share the lock, so a worker restart
		// cannot discard a wait after it has consumed a buffered signal.
		if err := c.canceled(); err != nil {
			c.k.mu.Unlock()
			return none, err
		}
		ready, ok := c.pollWait(children, signals)
		if ok || (!deadline.IsZero() && !time.Now().Before(deadline)) {
			e := entry{kind: kind, ready: ready}
			if !ok {
				e.err = kernel.ErrTimeout
			}
			e.ready.Payload = bytes.Clone(ready.Payload)
			c.k.journals[c.runID] = append(c.k.journals[c.runID], e)
			c.k.mu.Unlock()
			return ready, e.err
		}
		changed := c.k.changed
		c.k.mu.Unlock()
		select {
		case <-changed:
		case <-timer:
			timer = nil
		case <-c.ctx.Done():
		}
		c.k.mu.Lock()
	}
}

// pollWait reads the ready cases in priority order with k.mu held.
func (c *runCtx) pollWait(children []*future, signals []string) (kernel.Ready, bool) {
	for i, child := range children {
		if child.reported {
			continue
		}
		select {
		case <-child.ch.done:
			child.reported = true
			return kernel.Ready{Future: i}, true
		default:
		}
	}
	for _, signal := range signals {
		select {
		case payload := <-c.k.signal(c.runID, signal):
			return kernel.Ready{Future: -1, Signal: signal, Payload: payload}, true
		default:
		}
	}
	return kernel.Ready{Future: -1}, false
}

func (c *runCtx) Spawn(workflow string, input []byte) (kernel.Future, error) {
	id := fmt.Sprintf("%s/%d", c.runID, c.seq)
	if _, err := c.record("spawn/"+workflow, func() ([]byte, error) { return []byte(id), nil }); err != nil {
		return nil, err
	}
	ch := c.k.startChild(c.root, id, workflow, input)
	if ch == nil {
		return nil, c.canceled()
	}
	return &future{id: id, ch: ch}, nil
}

// Now and Rand can't return an error, so a nondeterministic replay panics:
// it is a bug in the workflow code, never a condition to recover from.
func (c *runCtx) Now() time.Time {
	out, err := c.record("now", func() ([]byte, error) { return time.Now().MarshalBinary() })
	if err != nil {
		panic(err)
	}
	var t time.Time
	if err := t.UnmarshalBinary(out); err != nil {
		panic(err)
	}
	return t
}

// Rand journals one seed per run, at the first call; later calls reuse the
// same source, so they consume no journal entries.
func (c *runCtx) Rand() *rand.Rand {
	if c.rng == nil {
		out, err := c.record("rand", func() ([]byte, error) {
			return fmt.Appendf(nil, "%d", time.Now().UnixNano()), nil
		})
		if err != nil {
			panic(err)
		}
		var seed int64
		if _, err := fmt.Sscan(string(out), &seed); err != nil {
			panic(err)
		}
		c.rng = rand.New(rand.NewSource(seed))
	}
	return c.rng
}

type future struct {
	id       string
	ch       *child
	reported bool
}

func (f *future) RunID() string { return f.id }

func (f *future) Get(ctx kernel.Ctx) ([]byte, error) {
	c, ok := ctx.(*runCtx)
	if !ok {
		return nil, fmt.Errorf("memkernel: Future.Get needs a memkernel Ctx, got %T", ctx)
	}
	return c.record("join/"+f.id, func() ([]byte, error) {
		select {
		case <-f.ch.done:
			return f.ch.out, f.ch.err
		case <-c.ctx.Done():
			return nil, c.canceled()
		}
	})
}
