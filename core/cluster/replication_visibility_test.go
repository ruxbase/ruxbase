package cluster_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// openWrite starts a transaction, runs the statement and returns it (still open)
// together with its 32 bit transaction id (as sent by pgoutput).
func openWrite(t *testing.T, db *dbx.DB, statement string) (*dbx.Tx, uint32) {
	t.Helper()

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })

	if _, err := tx.NewQuery(statement).Execute(); err != nil {
		t.Fatal(err)
	}

	var raw string
	if err := tx.NewQuery("SELECT pg_current_xact_id()::text").Row(&raw); err != nil {
		t.Fatal(err)
	}
	xid, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		t.Fatal(err)
	}

	return tx, uint32(xid)
}

func TestReplicationPublishWaitsForVisibleTransactions(t *testing.T) {
	t.Parallel()

	testDB, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tests.DropTestDatabase(testDB.Name) })

	db, err := dbx.Open("pgx", testDB.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	c := newTestClusterWithDB(t, testDB.URL, db)

	const create = "INSERT INTO {{demo2}} ([[title]]) VALUES (gen_random_uuid()::text)"
	const update = "UPDATE {{demo2}} SET [[title]] = gen_random_uuid()::text WHERE [[id]] = 'achvryl401bhse3'"
	const other = "INSERT INTO {{demo2}} ([[title]]) VALUES (gen_random_uuid()::text)"

	stored := func(id string) int {
		var total int
		err := db.NewQuery("SELECT count(*) FROM {{_realtime_events}} WHERE [[id]] = {:id}").
			Bind(dbx.Params{"id": id}).
			Row(&total)
		if err != nil {
			t.Fatal(err)
		}
		return total
	}

	publish := func(ctx context.Context, id string, timeout time.Duration, heartbeat func() error, xids ...uint32) <-chan error {
		done := make(chan error, 1)
		events := []*cluster.RealtimeEvent{{Id: id, Op: "create", CollectionId: "demo2", RecordId: id}}
		go func() {
			done <- cluster.PublishCommittedEvents(c, ctx, db, events, xids, timeout, heartbeat)
		}()
		return done
	}

	noHeartbeat := func() error { return nil }

	assertWaiting := func(done <-chan error, id string) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("Expected to wait for the transaction, got %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if total := stored(id); total != 0 {
			t.Fatalf("Expected nothing to be stored while waiting, got %d", total)
		}
	}

	assertPublished := func(done <-chan error, id string) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Expected the events to be published")
		}
		if total := stored(id); total != 1 {
			t.Fatalf("Expected the event to be stored, got %d", total)
		}
	}

	commit := func(tx *dbx.Tx) {
		t.Helper()
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	// (the titles are random because of the unique index)
	//
	// note: without a later finished transaction the open one is at or above
	// the snapshot xmax, otherwise it is in the snapshot in-progress list
	for name, statement := range map[string]string{"create": create, "update": update} {
		for _, later := range []bool{false, true} {
			id := name + "_" + strconv.FormatBool(later)

			tx, xid := openWrite(t, db, statement)
			if later {
				if _, err := db.NewQuery(other).Execute(); err != nil {
					t.Fatal(err)
				}
			}

			done := publish(context.Background(), id, time.Minute, noHeartbeat, xid)
			assertWaiting(done, id)
			commit(tx)
			assertPublished(done, id)
		}
	}

	t.Run("several transactions", func(t *testing.T) {
		tx1, xid1 := openWrite(t, db, create)
		tx2, xid2 := openWrite(t, db, create)

		done := publish(context.Background(), "batch", time.Minute, noHeartbeat, xid1, xid2)
		assertWaiting(done, "batch")
		commit(tx2)
		assertWaiting(done, "batch")
		commit(tx1)
		assertPublished(done, "batch")
	})

	t.Run("limit, cancellation and heartbeat", func(t *testing.T) {
		tx, xid := openWrite(t, db, create)
		defer func() { _ = tx.Rollback() }()

		beats := 0
		err := <-publish(context.Background(), "limit", 200*time.Millisecond, func() error { beats++; return nil }, xid)
		if err == nil {
			t.Fatal("Expected an error after the wait limit")
		}
		if beats == 0 {
			t.Fatal("Expected the heartbeat to run while waiting")
		}

		lost := errors.New("lost")
		if err := <-publish(context.Background(), "limit", time.Minute, func() error { return lost }, xid); !errors.Is(err, lost) {
			t.Fatalf("Expected the heartbeat error, got %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := <-publish(ctx, "limit", time.Minute, noHeartbeat, xid); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Expected the context error, got %v", err)
		}

		if total := stored("limit"); total != 0 {
			t.Fatalf("Expected nothing to be stored, got %d", total)
		}
	})
}
