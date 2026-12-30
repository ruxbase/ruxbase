package apis_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRealtimeOptionFWakeCapturedIsReadOnly(t *testing.T) {
	f, _ := newObserverFixture(t, true)
	pool, err := pgxpool.New(context.Background(), f.app.(interface{ DatabaseURL() string }).DatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Reject every UPDATE on _realtime_events while keeping INSERT (atomic
	// trigger capture) and SELECT intact. Pre-Option-F wakeCaptured issues an
	// UPDATE per mutation and records a realtime failure on every write.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION public._optf_reject_update() RETURNS trigger
		LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'optf update blocked'; END; $$;
		CREATE TRIGGER optf_no_update BEFORE UPDATE ON public._realtime_events
		FOR EACH ROW EXECUTE FUNCTION public._optf_reject_update();
	`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `
			DROP TRIGGER IF EXISTS optf_no_update ON public._realtime_events;
			DROP FUNCTION IF EXISTS public._optf_reject_update();
		`)
	}()

	stream := openObserverSSE(t, f.server.URL, "", f.tokenA, f.tenantA, []string{f.collection.Name + "/*"})
	defer stream.close()
	stream.waitFor(func(fr []observerSSEFrame) bool { return len(fr) >= 1 })

	failuresBefore := f.app.Cluster().RealtimeFailures()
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
			t.Fatalf("unexpected resync frame under read-only wakeCaptured: %+v", frames)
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
	if got := f.app.Cluster().RealtimeFailures(); got != failuresBefore {
		t.Fatalf("wakeCaptured recorded realtime failures (%d -> %d); expected pure read-only SELECT", failuresBefore, got)
	}

	// All three capture rows remain unstamped until background observation runs.
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE collection_id=$1 AND record_id=$2 AND id LIKE 'rt.capture.%' AND capture_expires_at IS NULL`, f.collection.Id, id).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 3 {
		t.Fatalf("expected 3 unstamped captures while UPDATE trigger is active, got %d", pending)
	}

	// Once UPDATE is allowed again, the background observer stamps them.
	if _, err := pool.Exec(ctx, `
		DROP TRIGGER optf_no_update ON public._realtime_events;
		DROP FUNCTION public._optf_reject_update();
	`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE collection_id=$1 AND record_id=$2 AND id LIKE 'rt.capture.%' AND capture_expires_at IS NULL`, f.collection.Id, id).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background observer did not stamp captures after unblock: %d remain", pending)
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

func TestRealtimeOptionFRestartAndConcurrentPendingStamping(t *testing.T) {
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

	// Simulate 4 concurrent instances stamping via DeleteExpired/observer.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := app.Cluster().DeleteExpired(); err != nil {
				t.Errorf("concurrent DeleteExpired failed: %v", err)
			}
		})
	}
	wg.Wait()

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
	if total != 250 || unstamped != 0 || retained != 250 {
		t.Fatalf("unexpected capture retention state after concurrent stamp: total=%d unstamped=%d retained=%d", total, unstamped, retained)
	}
}

func TestRealtimeOptionFNullExpiryReplayAndRetentionContract(t *testing.T) {
	app, col, pool, ctx := atomicRealtimeFixture(t)
	rule := ""
	col.ListRule = &rule
	col.ViewRule = &rule
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	var since time.Time
	if err := pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&since); err != nil {
		t.Fatal(err)
	}

	// Block stamping completely (simulating delayed/unavailable background stamper).
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events ADD CONSTRAINT optf_hold_null CHECK(capture_expires_at IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `ALTER TABLE public._realtime_events DROP CONSTRAINT IF EXISTS optf_hold_null`)
	}()

	rec := core.NewRecord(col)
	rec.Id = "optfnullrec0001"
	rec.Set("label", "null expiry")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	// Backdate created beyond the 5-minute replay retention window while leaving
	// capture_expires_at NULL.
	var captureID string
	if err := pool.QueryRow(ctx, `
		UPDATE public._realtime_events
		SET created = now() - interval '10 minutes'
		WHERE collection_id = $1 AND record_id = $2
		RETURNING id
	`, col.Id, rec.Id).Scan(&captureID); err != nil {
		t.Fatal(err)
	}

	// Legacy timestamp delta sync MUST conservatively include unstamped captures
	// so long-running transaction start times cannot hide committed mutations.
	resp := httptest.NewRecorder()
	syncURL := "/api/realtime/sync?collection=" + col.Id + "&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339Nano))
	mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, syncURL, nil))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), rec.Id) {
		t.Fatalf("expected unstamped capture to stay visible to timestamp delta sync: status=%d body=%s", resp.Code, resp.Body.String())
	}

	// DeleteExpired must fail closed (cannot drop unstamped rows when stamping fails).
	if err := app.Cluster().DeleteExpired(); err == nil {
		t.Fatal("expected DeleteExpired error while stamping constraint blocks UPDATE")
	}
	var stillThere int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE id=$1`, captureID).Scan(&stillThere); err != nil || stillThere != 1 {
		t.Fatalf("unstamped capture was dropped despite failed stamp: count=%d err=%v", stillThere, err)
	}

	// Once stamping is allowed and expires, DeleteExpired prunes the row and
	// records a monotonic prune fence.
	if _, err := pool.Exec(ctx, `ALTER TABLE public._realtime_events DROP CONSTRAINT optf_hold_null`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`UPDATE public._realtime_events SET capture_expires_at = clock_timestamp() - interval '1 second' WHERE id = {:id}`).Bind(dbx.Params{"id": captureID}).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := app.Cluster().DeleteExpired(); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public._realtime_events WHERE id=$1`, captureID).Scan(&stillThere); err != nil || stillThere != 0 {
		t.Fatalf("expired capture was not pruned: count=%d err=%v", stillThere, err)
	}
	var fenced string
	if err := pool.QueryRow(ctx, `SELECT pruned_id FROM public._realtime_replay_gaps WHERE collection_id=$1`, col.Id).Scan(&fenced); err != nil || fenced != captureID {
		t.Fatalf("expected prune fence %q, got %q err=%v", captureID, fenced, err)
	}
}
