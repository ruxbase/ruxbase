package apis

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the rules of the realtime read combiner, with fake statements.

type combinerRun struct {
	c  *realtimeCombiner
	wg sync.WaitGroup

	mu       sync.Mutex
	clock    int
	asked    map[string]int // when each request was made
	batches  [][]string
	started  []int // when each batch statement started
	singles  map[string]int
	combined func() error // the outcome of a batch statement
}

func newCombinerRun() *combinerRun {
	r := &combinerRun{
		c:        newRealtimeCombiner(core.NewBaseApp(core.BaseAppConfig{}), nil),
		asked:    map[string]int{},
		singles:  map[string]int{},
		combined: func() error { return nil },
	}
	r.c.budget = make(chan struct{}, 4)
	return r
}

func (r *combinerRun) tick() int {
	r.clock++
	return r.clock
}

// request makes one request the way a client of the fan-out does.
func (r *combinerRun) request(id, group string, single func()) {
	r.wg.Add(1)
	r.mu.Lock()
	r.asked[id] = r.tick()
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		defer func() { _ = recover() }()
		r.c.budget <- struct{}{}
		defer func() { <-r.c.budget }()
		req := &realtimeCombined{group: group, id: id, run: r.statement}
		r.c.do(req, func() {
			r.mu.Lock()
			r.singles[id]++
			r.mu.Unlock()
			if single != nil {
				single()
			}
		})
	}()
}

func (r *combinerRun) statement(batch []*realtimeCombined) error {
	r.mu.Lock()
	ids := make([]string, len(batch))
	for i, req := range batch {
		ids[i] = req.id
	}
	r.batches = append(r.batches, ids)
	r.started = append(r.started, r.tick())
	outcome := r.combined
	r.mu.Unlock()

	if err := outcome(); err != nil {
		return err
	}
	for _, req := range batch {
		req.answered = true
	}
	return nil
}

// block occupies both statement slots until the returned functions are called.
func (r *combinerRun) block(t *testing.T) (func(), func()) {
	t.Helper()
	first, second := make(chan struct{}), make(chan struct{})
	entered := make(chan struct{}, 2)
	r.request("blocker1", "blockers", func() { entered <- struct{}{}; <-first })
	r.request("blocker2", "blockers", func() { entered <- struct{}{}; <-second })
	for range 2 {
		waitCombinerSignal(t, entered)
	}
	return sync.OnceFunc(func() { close(first) }), sync.OnceFunc(func() { close(second) })
}

func (r *combinerRun) waitPending(t *testing.T, n int) {
	t.Helper()
	for range 2000 {
		r.c.mu.Lock()
		pending := len(r.c.pending)
		r.c.mu.Unlock()
		if pending == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("expected %d waiting requests", n)
}

func (r *combinerRun) finish(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	waitCombinerSignal(t, done)
	if r.c.running != 0 || len(r.c.pending) != 0 || len(r.c.budget) != 0 {
		t.Fatalf("left running=%d pending=%d held slots=%d", r.c.running, len(r.c.pending), len(r.c.budget))
	}
}

func waitCombinerSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatal("a request stayed waiting")
	}
}

func TestRealtimeCombinerNeverAnswersFromARunningStatement(t *testing.T) {
	r := newCombinerRun()
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	r.combined = func() error { entered <- struct{}{}; <-release; return nil }

	releaseFirst, releaseSecond := r.block(t)
	r.request("a", "g", nil)
	r.waitPending(t, 1)
	r.request("b", "g", nil)
	r.waitPending(t, 2)
	releaseFirst()
	waitCombinerSignal(t, entered) // the statement of a and b runs
	r.request("late", "g", nil)    // must not join it
	r.waitPending(t, 1)
	close(release)
	releaseSecond()
	r.finish(t)

	if len(r.batches) != 1 || strings.Join(r.batches[0], ",") != "a,b" {
		t.Fatalf("expected one statement for a and b, got %v", r.batches)
	}
	if r.asked["late"] < r.started[0] {
		t.Fatal("the late request wasn't made while the statement ran")
	}
	if r.singles["late"] != 1 || r.singles["a"] != 0 || r.singles["b"] != 0 {
		t.Fatalf("unexpected single statements %v", r.singles)
	}
}

func TestRealtimeCombinerBoundsAndSeparatesBatches(t *testing.T) {
	r := newCombinerRun()
	releaseFirst, releaseSecond := r.block(t)
	total := realtimeCombineSize + 8
	for i := range total {
		r.request("x"+strings.Repeat(".", i), "x", nil)
	}
	for i := range 3 {
		r.request("y"+strings.Repeat(".", i), "y", nil)
	}
	r.waitPending(t, total+3)
	releaseFirst()
	releaseSecond()
	r.finish(t)

	answered := map[string]int{}
	for _, batch := range r.batches {
		if len(batch) > realtimeCombineSize {
			t.Fatalf("a statement of %d requests", len(batch))
		}
		for _, id := range batch {
			if id[0] != batch[0][0] {
				t.Fatalf("mixed groups in %v", batch)
			}
			answered[id]++
		}
	}
	for id := range r.asked {
		if !strings.HasPrefix(id, "blocker") && answered[id]+r.singles[id] != 1 {
			t.Fatalf("%s answered %d times combined and %d times alone", id, answered[id], r.singles[id])
		}
	}
}

func TestRealtimeCombinerFailedStatementIsReadOneByOne(t *testing.T) {
	for name, outcome := range map[string]func() error{
		"error": func() error { return errors.New("statement failed") },
		"panic": func() error { panic("statement panicked") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newCombinerRun()
			r.combined = outcome
			releaseFirst, releaseSecond := r.block(t)
			for _, id := range []string{"a", "b", "c"} {
				r.request(id, "g", nil)
			}
			r.waitPending(t, 3)
			releaseFirst()
			releaseSecond()
			r.finish(t)

			single := 0
			for _, id := range []string{"a", "b", "c"} {
				single += r.singles[id]
			}
			// the request that ran a panicking statement gets the panic itself
			expected := 3
			if name == "panic" {
				expected = 2
			}
			if len(r.batches) == 0 || single < expected {
				t.Fatalf("statements %v, single reads %v", r.batches, r.singles)
			}
		})
	}
}

func TestRealtimeRenameParams(t *testing.T) {
	target := dbx.Params{}
	query, err := realtimeRenameParams("a = {:p0} AND b = {:p1} AND c = {:p0}", dbx.Params{"p0": "x'; DROP", "p1": 2}, "c3_", target)
	if err != nil {
		t.Fatal(err)
	}
	if query != "a = {:c3_p0} AND b = {:c3_p1} AND c = {:c3_p0}" || target["c3_p0"] != "x'; DROP" || target["c3_p1"] != 2 {
		t.Fatalf("%s %v", query, target)
	}
	if _, err := realtimeRenameParams("a = {:other}", dbx.Params{}, "c0_", target); err == nil {
		t.Fatal("expected an error for a parameter without a value")
	}
}
