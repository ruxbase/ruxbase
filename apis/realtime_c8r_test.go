package apis_test

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// ruxbase: regression tests for C8-R targeted realtime delivery optimizations:
//   - findSnapshot combines concurrent raw snapshot checks for auth/enrich events
//   - filtered subscriptions combine client filter checks via RuleQueryRunner
//   - RealtimeFrontierStats exposes lag-bypass observability fields
func TestRealtimeC8RSnapshotAndFilterCombine(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DataMaxOpenConns: 20,
		DataMaxIdleConns: 20,
		EncryptionEnv:    "pb_test_env",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.BuildMux(); err != nil {
		t.Fatal(err)
	}

	app.OnRecordEnrich().UnbindAll()
	app.OnRecordEnrich("c8r_enrich").BindFunc(func(e *core.RecordEnrichEvent) error {
		e.Record.WithCustomData(true)
		e.Record.Set("enriched", "ok")
		return e.Next()
	})

	usersCol := core.NewAuthCollection("c8r_users")
	if err := app.Save(usersCol); err != nil {
		t.Fatal(err)
	}
	const nClients = 16
	users := make([]*core.Record, nClients)
	for i := range users {
		u := core.NewRecord(usersCol)
		u.SetEmail(strings.Repeat("u", 1) + string(rune('a'+i)) + "@c8r.invalid")
		u.SetPassword("test-pass-123456")
		if err := app.Save(u); err != nil {
			t.Fatal(err)
		}
		users[i] = u
	}

	rule := "@request.auth.id != ''"
	for _, spec := range []struct {
		name string
	}{
		{"c8r_enrich"},
		{"c8r_filtered"},
	} {
		col := core.NewBaseCollection(spec.name)
		col.Fields.Add(&core.TextField{Name: "kind"}, &core.TextField{Name: "msg"})
		col.ListRule = &rule
		col.ViewRule = &rule
		col.CreateRule = &rule
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}
	}

	var snapQueries, combinedRuleQueries, singleFilterQueries atomic.Int64
	db := app.ConcurrentDB().(*dbx.DB)
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, q string, _ *sql.Rows, _ error) {
		switch {
		case strings.Contains(q, "to_jsonb(") && strings.Contains(q, "c8r_enrich"):
			snapQueries.Add(1)
		case strings.Contains(q, "__rt_rules"):
			combinedRuleQueries.Add(1)
		case strings.Contains(q, `FROM "c8r_filtered"`) && strings.Contains(q, `"kind"`):
			singleFilterQueries.Add(1)
		}
	}

	t.Run("enrich combines raw snapshot reads", func(t *testing.T) {
		col, err := app.FindCollectionByNameOrId("c8r_enrich")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var got atomic.Int64
		clients := make([]subscriptions.Client, nClients)
		for i := range clients {
			c := subscriptions.NewDefaultClient()
			c.Set(apis.RealtimeClientAuthKey, users[i])
			c.Subscribe("c8r_enrich/*")
			app.SubscriptionsBroker().Register(c)
			clients[i] = c
			wg.Add(1)
			go func(cl subscriptions.Client) {
				defer wg.Done()
				select {
				case msg := <-cl.Channel():
					if strings.Contains(string(msg.Data), `"enriched":"ok"`) {
						got.Add(1)
					}
				case <-time.After(5 * time.Second):
				}
			}(c)
		}
		defer func() {
			for _, c := range clients {
				app.SubscriptionsBroker().Unregister(c.Id())
				c.Discard()
			}
		}()

		snapQueries.Store(0)
		rec := core.NewRecord(col)
		rec.Set("kind", "a")
		rec.Set("msg", "hello")
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if got.Load() != nClients {
			t.Fatalf("expected %d enriched deliveries, got %d", nClients, got.Load())
		}
		// Without combining, 16 deliveries fire 16 snapshot queries (+1 contentVersion).
		if snaps := snapQueries.Load(); snaps >= nClients {
			t.Fatalf("expected combined snapshot queries < %d, got %d", nClients, snaps)
		}
	})

	t.Run("filtered combines client filter checks and enforces exact predicates", func(t *testing.T) {
		col, err := app.FindCollectionByNameOrId("c8r_filtered")
		if err != nil {
			t.Fatal(err)
		}
		clients := make([]subscriptions.Client, nClients)
		gotA := make([]atomic.Bool, nClients)
		var wg sync.WaitGroup
		for i := range clients {
			c := subscriptions.NewDefaultClient()
			c.Set(apis.RealtimeClientAuthKey, users[i])
			wantKind := "a"
			if i%2 == 1 {
				wantKind = "b"
			}
			opts := `{"query":{"filter":"kind='` + wantKind + `'"}}`
			c.Subscribe("c8r_filtered/*?options=" + url.QueryEscape(opts))
			app.SubscriptionsBroker().Register(c)
			clients[i] = c
			wg.Add(1)
			go func(idx int, cl subscriptions.Client) {
				defer wg.Done()
				select {
				case msg := <-cl.Channel():
					if strings.Contains(string(msg.Data), `"kind":"a"`) {
						gotA[idx].Store(true)
					}
				case <-time.After(1500 * time.Millisecond):
				}
			}(i, c)
		}
		defer func() {
			for _, c := range clients {
				app.SubscriptionsBroker().Unregister(c.Id())
				c.Discard()
			}
		}()

		combinedRuleQueries.Store(0)
		singleFilterQueries.Store(0)
		rec := core.NewRecord(col)
		rec.Set("kind", "a")
		rec.Set("msg", "only-a")
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
		wg.Wait()

		for i := range clients {
			want := i%2 == 0
			if gotA[i].Load() != want {
				t.Fatalf("client %d (even=%v): got kind=a delivery=%v, want %v", i, want, gotA[i].Load(), want)
			}
		}
		if combinedRuleQueries.Load() == 0 {
			t.Fatalf("expected combined __rt_rules queries > 0 for filtered delivery")
		}
		if singleFilterQueries.Load() >= nClients {
			t.Fatalf("expected singleFilterQueries < %d, got %d", nClients, singleFilterQueries.Load())
		}
		stats := apis.RealtimeFrontierStats(app)
		if _, ok := stats["lastReleaseLagMs"]; !ok {
			t.Fatalf("expected lastReleaseLagMs in RealtimeFrontierStats, got %v", stats)
		}
		if _, ok := stats["writeWaitTimeouts"]; !ok {
			t.Fatalf("expected writeWaitTimeouts in RealtimeFrontierStats, got %v", stats)
		}
	})
}

// TestRealtimeC8RViaBackRelationClientFilter is the regression test for
// PRI-138-001 / SEC-138-001: a non-superuser client subscription with a _via_
// back-relation client filter on a collection with a non-empty access rule must
// still receive matching events when sent == judged.
func TestRealtimeC8RViaBackRelationClientFilter(t *testing.T) {
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		DataMaxOpenConns: 20,
		DataMaxIdleConns: 20,
		EncryptionEnv:    "pb_test_env",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.BuildMux(); err != nil {
		t.Fatal(err)
	}

	usersCol := core.NewAuthCollection("c8r_br_users")
	if err := app.Save(usersCol); err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(usersCol)
	user.SetEmail("via@c8r.invalid")
	user.SetPassword("test-pass-123456")
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}

	rule := "@request.auth.id != ''"
	parent := core.NewBaseCollection("c8r_br_parents")
	parent.Fields.Add(&core.TextField{Name: "title"})
	parent.ListRule, parent.ViewRule, parent.CreateRule, parent.UpdateRule = &rule, &rule, &rule, &rule
	if err := app.Save(parent); err != nil {
		t.Fatal(err)
	}

	child := core.NewBaseCollection("c8r_br_children")
	child.Fields.Add(
		&core.RelationField{Name: "parent", CollectionId: parent.Id, MaxSelect: 1},
		&core.TextField{Name: "tag"},
	)
	child.ListRule, child.ViewRule, child.CreateRule, child.UpdateRule = &rule, &rule, &rule, &rule
	if err := app.Save(child); err != nil {
		t.Fatal(err)
	}

	pRec := core.NewRecord(parent)
	pRec.Set("title", "initial")
	if err := app.Save(pRec); err != nil {
		t.Fatal(err)
	}
	cRec := core.NewRecord(child)
	cRec.Set("parent", pRec.Id)
	cRec.Set("tag", "match")
	if err := app.Save(cRec); err != nil {
		t.Fatal(err)
	}

	viaClient := subscriptions.NewDefaultClient()
	viaClient.Set(apis.RealtimeClientAuthKey, user)
	opts := `{"query":{"filter":"c8r_br_children_via_parent.tag='match'"}}`
	viaClient.Subscribe("c8r_br_parents/*?options=" + url.QueryEscape(opts))
	app.SubscriptionsBroker().Register(viaClient)
	defer func() {
		app.SubscriptionsBroker().Unregister(viaClient.Id())
		viaClient.Discard()
	}()

	ctrlClient := subscriptions.NewDefaultClient()
	ctrlClient.Set(apis.RealtimeClientAuthKey, user)
	ctrlClient.Subscribe("c8r_br_parents/*")
	app.SubscriptionsBroker().Register(ctrlClient)
	defer func() {
		app.SubscriptionsBroker().Unregister(ctrlClient.Id())
		ctrlClient.Discard()
	}()

	pRec.Set("title", "updated")
	if err := app.Save(pRec); err != nil {
		t.Fatal(err)
	}

	select {
	case msg := <-ctrlClient.Channel():
		if !strings.Contains(string(msg.Data), `"title":"updated"`) {
			t.Fatalf("unexpected control payload: %s", string(msg.Data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("control subscriber did not receive update")
	}

	select {
	case msg := <-viaClient.Channel():
		if !strings.Contains(string(msg.Data), `"title":"updated"`) {
			t.Fatalf("unexpected _via_ payload: %s", string(msg.Data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("_via_ back-relation client-filter subscriber did not receive matching update")
	}
}
