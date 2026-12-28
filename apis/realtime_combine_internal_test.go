package apis

import (
	"errors"
	"strconv"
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
		}, false)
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

// fill takes every free slot of the budget and keeps it until done is closed. The
// slots that are freed later go to it too, before those that ask after it.
func (r *combinerRun) fill(taken chan<- struct{}, done <-chan struct{}) {
	for range cap(r.c.budget) {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			select {
			case r.c.budget <- struct{}{}:
			case <-done:
				return
			}
			taken <- struct{}{}
			<-done
			<-r.c.budget
		}()
	}
}

// combinerAnswered runs two waiting requests in one statement, during which others
// take the budget and keep it for hold at most. It returns what happened to the
// request that didn't run the statement.
func combinerAnswered(t *testing.T, queueing bool, hold time.Duration) (singles int, answeredWhileTaken bool) {
	t.Helper()
	r := newCombinerRun()
	releaseFirst, releaseSecond := r.block(t)

	done := make(chan struct{})
	release := sync.OnceFunc(func() { close(done) })
	taken := make(chan struct{}, 8)
	r.combined = func() error {
		r.fill(taken, done)
		time.Sleep(20 * time.Millisecond) // the others wait for the next free slot
		return nil
	}

	answered := make(chan struct{})
	for _, id := range []string{"a", "b"} {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.c.budget <- struct{}{}
			defer func() { <-r.c.budget }()
			req := &realtimeCombined{group: "g", id: id, run: r.statement}
			r.c.do(req, func() {
				r.mu.Lock()
				r.singles[id]++
				r.mu.Unlock()
			}, queueing)
			if id == "b" {
				close(answered) // the message would be queued here
			}
		}()
		r.waitPending(t, map[string]int{"a": 1, "b": 2}[id])
	}
	releaseFirst() // a leads the statement of a and b

	// the statement runs, its callers have their answers
	waitCombinerSignal(t, taken)
	select {
	case <-answered:
		answeredWhileTaken = true
	case <-time.After(hold):
	}
	release()
	releaseSecond()
	r.finish(t)

	return r.singles["b"], answeredWhileTaken
}

// The check before queueing keeps its budget slot, so it is answered without
// waiting behind other callers' slow hooks before or after its statement.
func TestRealtimeCombinerRecheckKeepsItsSlot(t *testing.T) {
	singles, answered := combinerAnswered(t, true, 5*time.Second)
	if !answered || singles != 0 {
		t.Fatalf("answered while the budget was taken %v, single reads %d", answered, singles)
	}
}

// A recheck waiting for a combined statement keeps its slot while a slotless
// prepare read ahead of it waits in the same queue: no deadlock when other
// callers hold the remaining slots across budgets 1, 2, 3 and 10 and multiple
// events sharing one budget.
func TestRealtimeCombinerRecheckNeverDeadlocks(t *testing.T) {
	for _, budgetSize := range []int{1, 2, 3, 10} {
		t.Run("budget_"+strconv.Itoa(budgetSize), func(t *testing.T) {
			budget := make(chan struct{}, budgetSize)
			events := []*realtimeCombiner{
				{app: core.NewBaseApp(core.BaseAppConfig{}), budget: budget},
				{app: core.NewBaseApp(core.BaseAppConfig{}), budget: budget},
			}
			var wg sync.WaitGroup
			for e, c := range events {
				for i := range 24 {
					wg.Add(1)
					queueing := i%2 == 0
					group := "auth"
					if i%3 == 0 {
						group = "rule"
					}
					id := string(rune('a'+e)) + string(rune('A'+i))
					go func() {
						defer wg.Done()
						budget <- struct{}{}
						defer func() { <-budget }()
						req := &realtimeCombined{
							group: group,
							id:    id,
							run: func(batch []*realtimeCombined) error {
								time.Sleep(time.Millisecond)
								for _, r := range batch {
									r.answered = true
								}
								return nil
							},
						}
						c.do(req, func() {
							time.Sleep(time.Millisecond)
						}, queueing)
					}()
				}
			}
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatalf("deadlock with budget %d", budgetSize)
			}
			for _, c := range events {
				if c.running != 0 || len(c.pending) != 0 {
					t.Fatalf("left running=%d pending=%d", c.running, len(c.pending))
				}
			}
			if len(budget) != 0 {
				t.Fatalf("leaked %d budget slots", len(budget))
			}
		})
	}
}

// A recheck queued behind a slotless prepare read is promoted first once the
// leader finishes, so a slow hook stealing the freed slot cannot stall the
// recheck waiting for the prepare read to lead.
func TestRealtimeCombinerRecheckNotStalledBySlowHook(t *testing.T) {
	r := newCombinerRun()
	r.c.budget = make(chan struct{}, 3)
	releaseFirst, releaseSecond := r.block(t)

	// One prepare waiter enters first (drops its slot), then one recheck waiter (keeps its slot).
	prepDone := make(chan struct{})
	recheckDone := make(chan struct{})
	hookHold := make(chan struct{})
	releaseHook := sync.OnceFunc(func() { close(hookHold) })
	defer releaseHook()

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.c.budget <- struct{}{}
		defer func() { <-r.c.budget }()
		r.c.do(&realtimeCombined{group: "prep", id: "p", run: r.statement}, func() {}, false)
		close(prepDone)
	}()
	r.waitPending(t, 1)

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.c.budget <- struct{}{}
		defer func() { <-r.c.budget }()
		r.c.do(&realtimeCombined{group: "recheck", id: "w", run: r.statement}, func() {}, true)
		close(recheckDone)
	}()
	r.waitPending(t, 2)

	// blocker1 finishes and releases its slot; a slow hook immediately grabs it.
	releaseFirst()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.c.budget <- struct{}{}
		<-hookHold
		<-r.c.budget
	}()

	// Recheck must still finish promptly without waiting for the slow hook.
	select {
	case <-recheckDone:
	case <-time.After(3 * time.Second):
		releaseHook()
		releaseSecond()
		r.finish(t)
		t.Fatal("recheck waited behind a slow hook")
	}
	releaseHook()
	releaseSecond()
	waitCombinerSignal(t, prepDone)
	r.finish(t)
}

// Another answer that waits too long for a slot is read again.
func TestRealtimeCombinerDropsAnOldAnswer(t *testing.T) {
	singles, answered := combinerAnswered(t, false, 4*realtimeCombineAge)
	if answered || singles != 1 {
		t.Fatalf("answered while the budget was taken %v, single reads %d", answered, singles)
	}
}

// A request that may run its statement at once keeps its slot.
func TestRealtimeCombinerLeaderKeepsItsSlot(t *testing.T) {
	r := newCombinerRun()
	held := 0
	r.request("a", "g", func() { held = len(r.c.budget) })
	r.finish(t)
	if held != 1 {
		t.Fatalf("%d slots held during the read", held)
	}
}

// Once a combined rule statement is slow, the waiting and the later rule checks
// of the event run on their own.
func TestRealtimeCombinerStopsCombiningSlowRules(t *testing.T) {
	r := newCombinerRun()
	r.combined = func() error { time.Sleep(4 * realtimeCombineNoise); return nil }
	releaseFirst, releaseSecond := r.block(t)
	const n = 10
	for i := range n {
		r.request(strings.Repeat("r", i+1), realtimeRuleGroup, nil)
	}
	r.waitPending(t, n)
	releaseFirst()
	releaseSecond()
	r.finish(t)
	r.request("later", realtimeRuleGroup, nil)
	r.finish(t)

	if len(r.batches) == 0 || len(r.batches) > 2 {
		t.Fatalf("statements %v", r.batches)
	}
	combined := 0
	for _, batch := range r.batches {
		if len(batch) > realtimeCombineProbe {
			t.Fatalf("a first statement of %d rule checks", len(batch))
		}
		combined += len(batch)
	}
	singles := 0
	for id, count := range r.singles {
		if strings.HasPrefix(id, "r") || id == "later" {
			singles += count
		}
	}
	if combined+singles != n+1 || r.singles["later"] != 1 {
		t.Fatalf("%d checks combined, %d alone", combined, singles)
	}
}
