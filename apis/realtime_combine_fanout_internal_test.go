package apis

import (
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// ruxbase: the fan-out of a batch serves every client on its own: bounded, in
// order per client, and without leaving a goroutine or a slot behind.
func TestRealtimeFanOutOfBatchPerClient(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{})
	const clients, events = 3 * realtimeFanOutClients, 3
	for range clients {
		app.SubscriptionsBroker().Register(subscriptions.NewDefaultClient())
	}

	var mu sync.Mutex
	active := map[string]int{}
	order := map[string][]int{}
	most := 0
	enter := func(id string, delta int) {
		mu.Lock()
		defer mu.Unlock()
		active[id] += delta
		if active[id] == 0 {
			delete(active, id)
		}
		most = max(most, len(active))
	}
	deliveries := make([]realtimeClientDelivery, events)
	for i := range deliveries {
		deliveries[i] = realtimeClientDelivery{
			prepare: func(client subscriptions.Client) []realtimeFrame {
				enter(client.Id(), 1)
				defer enter(client.Id(), -1)
				time.Sleep(time.Millisecond)
				return nil
			},
			commit: func(client subscriptions.Client, _ []realtimeFrame) {
				enter(client.Id(), 1)
				defer enter(client.Id(), -1)
				mu.Lock()
				order[client.Id()] = append(order[client.Id()], i)
				mu.Unlock()
			},
		}
	}

	before := runtime.NumGoroutine()
	if err := realtimeFanOut(app, deliveries, true); err != nil {
		t.Fatal(err)
	}
	if most > realtimeFanOutClients || most < 2 {
		t.Fatalf("%d clients were served at once", most)
	}
	if len(order) != clients {
		t.Fatalf("%d of %d clients were served", len(order), clients)
	}
	for id, got := range order {
		if !slices.Equal(got, []int{0, 1, 2}) {
			t.Fatalf("client %s got %v", id, got)
		}
	}

	// a commit that panics gives its slot back and stops only its stream
	broken := deliveries[0]
	broken.commit = func(subscriptions.Client, []realtimeFrame) { panic("broken commit") }
	if err := realtimeFanOut(app, []realtimeClientDelivery{broken, deliveries[1]}, true); err == nil {
		t.Fatal("expected the failure to be reported")
	}
	for range 100 {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutines left: %d, before %d", runtime.NumGoroutine(), before)
}

func TestRealtimeCombinedAccessResetsTheRunner(t *testing.T) {
	combine := newRealtimeCombiner(core.NewBaseApp(core.BaseAppConfig{}), nil)
	combine.budget = make(chan struct{}, 1)
	info := &core.RequestInfo{}
	_, err := realtimeCombinedAccess(func(_ *core.Record, info *core.RequestInfo, _ *string) (bool, error) {
		if info.RuleQueryRunner == nil {
			t.Fatal("the rule query isn't combined")
		}
		return false, errRealtimeClosed
	}, nil, info, nil, combine)
	if err == nil || info.RuleQueryRunner != nil {
		t.Fatalf("after an error: %v", err)
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = realtimeCombinedAccess(func(*core.Record, *core.RequestInfo, *string) (bool, error) {
			panic("broken check")
		}, nil, info, nil, combine)
	}()
	if info.RuleQueryRunner != nil {
		t.Fatal("the runner stayed after a panic")
	}
}
