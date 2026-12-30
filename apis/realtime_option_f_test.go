package apis_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRealtimeOptionFWakeCapturedLiveDelivery(t *testing.T) {
	f, _ := newObserverFixture(t, true)
	pool, err := pgxpool.New(context.Background(), f.app.(interface{ DatabaseURL() string }).DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	stream := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()
	stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 1 })

	id := f.create(t, f.tenantA, "optf created")
	stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 2 })
	rec, err := f.app.FindRecordById(f.collection, id)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("label", "optf updated")
	if err := f.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 3 })
	if err := f.app.Delete(rec); err != nil {
		t.Fatal(err)
	}

	frames := stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 4 })
	seen := map[string]bool{}
	for _, fr := range frames[1:] {
		if fr.event == "PB_RESYNC_REQUIRED" {
			t.Fatalf("unexpected resync frame: %+v", frames)
		}
		if !strings.Contains(fr.data, id) {
			t.Fatalf("unexpected record in frame: %+v", fr)
		}
		for _, op := range []string{`"create"`, `"update"`, `"delete"`} {
			if strings.Contains(fr.data, op) {
				seen[op] = true
			}
		}
	}
	if !seen[`"create"`] || !seen[`"update"`] || !seen[`"delete"`] {
		t.Fatalf("missing create/update/delete live events: %+v", seen)
	}

	// Background observer eventually stamps all 3 capture rows.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var pending int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE collection_id=$1 AND record_id=$2 AND id LIKE 'rt.capture.%' AND capture_expires_at IS NULL`, f.collection.Id, id).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background observer did not stamp captures: %d remain", pending)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRealtimeOptionFRollbackNeverPublishes(t *testing.T) {
	f, _ := newObserverFixture(t, true)
	stream := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()
	stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 1 })

	err := f.app.RunInTransaction(func(tx core.App) error {
		rec := core.NewRecord(f.collection)
		rec.Id = "optfrollback001"
		rec.Set(core.TenantIdField, f.tenantA)
		rec.Set("label", "must roll back")
		if err := tx.Save(rec); err != nil {
			return err
		}
		return fmt.Errorf("force rollback")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	time.Sleep(200 * time.Millisecond)
	for _, fr := range stream.snapshot()[1:] {
		if strings.Contains(fr.data, "optfrollback001") {
			t.Fatalf("rolled back mutation escaped to live stream: %+v", fr)
		}
	}
	var count int
	if err := f.app.DB().NewQuery("SELECT count(*) FROM public._realtime_events WHERE record_id='optfrollback001'").Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rolled back mutation left %d capture rows", count)
	}
}

func TestRealtimeOptionFRestartDrainsPendingBacklog(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)

	// Insert >100 unstamped captures with transaction start time far in the past,
	// simulating long-running commits followed by restart before stamping.
	if _, err := pool.Exec(ctx, `
		INSERT INTO public.atomic_realtime_records(id, label)
		SELECT 'optfp' || lpad(i::text, 10, '0'), 'pending' FROM generate_series(1, 250) AS i
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE public._realtime_events
		SET created = now() - interval '1 hour', capture_expires_at = NULL
		WHERE collection_id = $1 AND record_id LIKE 'optfp%'
	`, col.Id); err != nil {
		t.Fatal(err)
	}

	// Simulate restart: binding a fresh router runs frontier.ensure() (which calls
	// realtimeObserveCapturedCommits) and starts f.run() draining remaining batches
	// via captureMore until all 250 rows are stamped.
	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		var total, unstamped, retained int
		if err := pool.QueryRow(ctx, `
			SELECT count(*),
			       count(*) FILTER (WHERE capture_expires_at IS NULL),
			       count(*) FILTER (WHERE capture_expires_at > now())
			FROM public._realtime_events
			WHERE collection_id = $1 AND record_id LIKE 'optfp%'
		`, col.Id).Scan(&total, &unstamped, &retained); err != nil {
			t.Fatal(err)
		}
		if total == 250 && unstamped == 0 && retained == 250 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart did not drain pending backlog: total=%d unstamped=%d retained=%d", total, unstamped, retained)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRealtimeOptionFNullExpiryReplayAndRetentionContract(t *testing.T) {
	f, _ := newObserverFixture(t, false)
	// Add an updated AutodateField so realtimeDeltaSync actually executes the
	// capturedIDs SQL query against _realtime_events (including capture_expires_at IS NULL).
	f.collection.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	if err := f.app.Save(f.collection); err != nil {
		t.Fatal(err)
	}

	pool, err := pgxpool.New(context.Background(), f.app.(interface{ DatabaseURL() string }).DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Seed delRec BEFORE `since` so its `create` event precedes the replay window
	// (creating and deleting the same record inside one replay window intentionally
	// fails closed with replay_unavailable because the create's current row is absent).
	delRec := core.NewRecord(f.collection)
	delRec.Id = "optfnulldel0001"
	delRec.Set(core.TenantIdField, f.tenantA)
	delRec.Set("label", "null expiry deleted")
	if err := f.app.Save(delRec); err != nil {
		t.Fatal(err)
	}
	// Stamp delRec's pre-baseline create so only its delete is unstamped in the window.
	if _, err := apis.ObserveCapturedCommitsForTest(f.app); err != nil {
		t.Fatal(err)
	}

	// Ensure schema-change gap and delRec create are strictly before `since`.
	time.Sleep(25 * time.Millisecond)
	var since time.Time
	if err := pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}
	legacyCursor := fmt.Sprintf("%d_legacyoptf", since.UnixMilli())

	// Block stamping completely (simulating delayed/unavailable background stamper).
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events ADD CONSTRAINT optf_hold_null CHECK(capture_expires_at IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `ALTER TABLE public._realtime_events DROP CONSTRAINT IF EXISTS optf_hold_null`)
	}()

	// Create liveRec and delete delRec while stamping is blocked.
	liveRec := core.NewRecord(f.collection)
	liveRec.Id = "optfnullrec0001"
	liveRec.Set(core.TenantIdField, f.tenantA)
	liveRec.Set("label", "null expiry live")
	if err := f.app.Save(liveRec); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Delete(delRec); err != nil {
		t.Fatal(err)
	}

	// Backdate BOTH updated (so the normal updated >= since SQL branch excludes it)
	// and _realtime_events.created beyond the 5-minute retention window while
	// capture_expires_at remains NULL.
	if _, err := pool.Exec(ctx, `
		UPDATE public.`+f.collection.Name+` SET updated = now() - interval '10 minutes' WHERE id = $1
	`, liveRec.Id); err != nil {
		t.Fatal(err)
	}
	var liveCaptureID, delCaptureID string
	var delCreated time.Time
	if err := pool.QueryRow(ctx, `
		UPDATE public._realtime_events
		SET created = now() - interval '10 minutes'
		WHERE collection_id = $1 AND record_id = $2 AND op = 'create'
		RETURNING id
	`, f.collection.Id, liveRec.Id).Scan(&liveCaptureID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		UPDATE public._realtime_events
		SET created = now() - interval '10 minutes'
		WHERE collection_id = $1 AND record_id = $2 AND op = 'delete'
		RETURNING id, created
	`, f.collection.Id, delRec.Id).Scan(&delCaptureID, &delCreated); err != nil {
		t.Fatal(err)
	}

	// 1. Delta sync (/api/realtime/sync) MUST include both unstamped live record
	//    (via capturedIDs NULL-expiry branch) and unstamped deletion (syncDeletedIds).
	syncURL := "/api/realtime/sync?collection=" + f.collection.Id + "&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339Nano))
	req := httptest.NewRequest(http.MethodGet, syncURL, nil)
	req.Header.Set("Authorization", f.tokenA)
	req.Header.Set("X-Tenant-Id", f.tenantA)
	resp := httptest.NewRecorder()
	f.server.Config.Handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("delta sync failed: status=%d body=%s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), liveRec.Id) {
		t.Fatalf("unstamped backdated live record missing from delta sync: %s", resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), delRec.Id) {
		t.Fatalf("unstamped backdated deleted record missing from delta sync: %s", resp.Body.String())
	}

	// 2. Legacy timestamp SSE replay MUST conservatively include unstamped captures
	//    even when created is 10 minutes old.
	legacyStream := openObserverSSE(t, f.server.URL, legacyCursor, f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer legacyStream.close()
	legacyFrames := legacyStream.waitFor(func(fr []observerSSEFrame) bool {
		hasLive, hasDel := false, false
		for _, frame := range fr {
			if strings.Contains(frame.data, liveRec.Id) {
				hasLive = true
			}
			if strings.Contains(frame.data, delRec.Id) {
				hasDel = true
			}
		}
		return hasLive && hasDel
	})
	for _, fr := range legacyFrames {
		if fr.event == "PB_RESYNC_REQUIRED" {
			t.Fatalf("unexpected resync on legacy timestamp replay of unstamped rows: %+v", legacyFrames)
		}
	}

	// 3. Exact-cursor SSE replay MUST still reject an anchor whose created timestamp
	//    is older than the 5-minute retention window (even with capture_expires_at NULL).
	staleExactCursor := fmt.Sprintf("%d_j.%s", delCreated.UnixMilli(), delCaptureID)
	exactStream := openObserverSSE(t, f.server.URL, staleExactCursor, f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer exactStream.close()
	exactFrames := exactStream.waitFor(func(fr []observerSSEFrame) bool {
		for _, frame := range fr {
			if frame.event == "PB_RESYNC_REQUIRED" {
				return true
			}
		}
		return false
	})
	if len(exactFrames) < 2 || exactFrames[1].event != "PB_RESYNC_REQUIRED" {
		t.Fatalf("expected PB_RESYNC_REQUIRED for stale exact cursor with NULL expiry, got %+v", exactFrames)
	}

	// 4. DeleteExpired must fail closed (cannot drop unstamped rows when stamping fails).
	if err := f.app.Cluster().DeleteExpired(); err == nil {
		t.Fatal("expected DeleteExpired error while stamping constraint blocks UPDATE")
	}
	var stillThere int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE id=$1`, liveCaptureID).Scan(&stillThere); err != nil || stillThere != 1 {
		t.Fatalf("unstamped capture was dropped despite failed stamp: count=%d err=%v", stillThere, err)
	}

	// 5. Once stamping is allowed and expires, DeleteExpired prunes the row and
	//    records a monotonic prune fence.
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events DROP CONSTRAINT optf_hold_null`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB().NewQuery(`UPDATE public._realtime_events SET capture_expires_at = clock_timestamp() - interval '1 second' WHERE id = {:id}`).Bind(dbx.Params{"id": liveCaptureID}).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE id=$1`, liveCaptureID).Scan(&stillThere); err != nil || stillThere != 0 {
		t.Fatalf("expired capture was not pruned: count=%d err=%v", stillThere, err)
	}
	var fenced string
	if err := pool.QueryRow(ctx, `SELECT pruned_id FROM public._realtime_replay_gaps WHERE collection_id=$1`, f.collection.Id).Scan(&fenced); err != nil || fenced == "" {
		t.Fatalf("expected prune fence for collection %q, got %q err=%v", f.collection.Id, fenced, err)
	}
}

// Proves deterministically (with NO background frontier goroutine running) that
// wakeCaptured issues zero UPDATE statements on public._realtime_events.
func TestRealtimeOptionFWakeCapturedZeroUpdateStatements(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)

	// Bind ONLY wakeCaptured hooks and stop the frontier loop so no background
	// observer can race with the statement-level trigger.
	apis.BindRealtimeClusterEventsForTest(app)

	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION public._optf_reject_update_stmt() RETURNS trigger
		LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'optf update statement forbidden'; END; $$;
		CREATE TRIGGER optf_no_update_stmt BEFORE UPDATE ON public._realtime_events
		FOR EACH STATEMENT EXECUTE FUNCTION public._optf_reject_update_stmt();
	`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `
			DROP TRIGGER IF EXISTS optf_no_update_stmt ON public._realtime_events;
			DROP FUNCTION IF EXISTS public._optf_reject_update_stmt();
		`)
	}()

	failuresBefore := app.Cluster().RealtimeFailures()
	rec := core.NewRecord(col)
	rec.Id = "optfstmtrec0001"
	rec.Set("label", "created")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	rec.Set("label", "updated")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(rec); err != nil {
		t.Fatal(err)
	}

	if got := app.Cluster().RealtimeFailures(); got != failuresBefore {
		t.Fatalf("wakeCaptured recorded %d failures under FOR EACH STATEMENT UPDATE ban", got-failuresBefore)
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE collection_id=$1 AND record_id=$2 AND id LIKE 'rt.capture.%' AND capture_expires_at IS NULL`, col.Id, rec.Id).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 3 {
		t.Fatalf("expected 3 unstamped captures after read-only wakeCaptured, got %d", pending)
	}
}

// Verifies concurrent realtimeObserveCapturedCommits workers (LIMIT 100
// FOR UPDATE SKIP LOCKED + captureMore) and read-only role compatibility
// (has_table_privilege returning false).
func TestRealtimeOptionFConcurrentObserveAndReadOnlyRole(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)

	if _, err := pool.Exec(ctx, `
		INSERT INTO public.atomic_realtime_records(id, label)
		SELECT 'optfo' || lpad(i::text, 10, '0'), 'pending' FROM generate_series(1, 250) AS i
	`); err != nil {
		t.Fatal(err)
	}

	var sawMore atomic.Bool
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 10 {
				more, obsErr := apis.ObserveCapturedCommitsForTest(app)
				if obsErr != nil {
					t.Errorf("concurrent realtimeObserveCapturedCommits failed: %v", obsErr)
					return
				}
				if more {
					sawMore.Store(true)
				} else {
					return
				}
			}
		})
	}
	wg.Wait()

	if !sawMore.Load() {
		t.Fatal("expected at least one full 100-row batch returning captureMore=true for 250 pending rows")
	}
	var unstamped int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE collection_id=$1 AND record_id LIKE 'optfo%' AND capture_expires_at IS NULL`, col.Id).Scan(&unstamped); err != nil {
		t.Fatal(err)
	}
	if unstamped != 0 {
		t.Fatalf("expected 0 unstamped rows after concurrent bounded observers, got %d", unstamped)
	}

	// Verify has_table_privilege check returns false for a role lacking UPDATE.
	if _, err := pool.Exec(ctx, `SET ROLE ruxbase_api`); err != nil {
		t.Skipf("cannot assume ruxbase_api role in this test DB: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `RESET ROLE`)
	}()
	var canUpdate bool
	if err := pool.QueryRow(ctx, `SELECT has_table_privilege(current_user, 'public._realtime_events', 'UPDATE')`).Scan(&canUpdate); err != nil {
		t.Fatal(err)
	}
	if canUpdate {
		t.Fatal("expected ruxbase_api to lack UPDATE privilege on public._realtime_events")
	}
}
