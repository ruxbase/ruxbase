package apis_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// ruxbase: a combined read gives no subscriber a less complete answer than its
// own single read.

// The rule of one subscriber fails after the statement returned the rows of
// others: nobody else may lose the event.
func TestRealtimeCombinedReadsRuleFailureAfterRows(t *testing.T) {
	w := newCombineWorld(t)
	col := w.collection("cmb_mid",
		"@request.auth.id != '' && geoDistance(num, num, @request.query.n, num) < 1000",
		&core.NumberField{Name: "num"})
	const n, failing = 24, 5
	for i := range n {
		value := "1"
		if i == failing {
			value = "Infinity"
		}
		w.add(fmt.Sprint("u", i), w.user(i, nil), "", combineSubscription("cmb_mid/*", map[string]string{"n": value}, nil))
	}

	for e := range 10 {
		record := core.NewRecord(col)
		record.Id = fmt.Sprintf("cmbrec%09d", e)
		record.Set("num", 1)
		w.save(record)
		w.settle()
		for i := range n {
			want := 1
			if i == failing {
				want = 0
			}
			c := w.clients[fmt.Sprint("u", i)]
			if got := c.count(record.Id); got != want {
				t.Fatalf("event %d subscriber %d: %d messages instead of %d, closed %v", e, i, got, want, c.client.IsDiscarded())
			}
		}
	}
}

// cutRowsConn breaks the connection, once, after the second row of a response
// that has more rows.
type cutRowsConn struct {
	net.Conn
	armed *atomic.Bool
	dead  bool
}

func (c *cutRowsConn) Read(p []byte) (int, error) {
	if c.dead {
		return 0, io.ErrUnexpectedEOF
	}
	n, err := c.Conn.Read(p)
	if err != nil || !c.armed.Load() {
		return n, err
	}
	rows, cut := 0, 0
	for at := 0; at+5 <= n; {
		size := 1 + int(binary.BigEndian.Uint32(p[at+1:at+5]))
		if p[at] == 'D' { // DataRow
			rows++
			if rows == 2 {
				cut = at + size
			}
		}
		at += size
	}
	if rows > 2 && cut <= n && c.armed.CompareAndSwap(true, false) {
		c.dead = true
		_ = c.Conn.Close()
		return cut, nil
	}
	return n, err
}

// A response that breaks off after some rows must not count as an answer for the
// subscribers of the missing rows: they are read one by one, so every subscriber
// gets the event and keeps its stream.
func TestRealtimeCombinedReadsResultCutShort(t *testing.T) {
	armed := &atomic.Bool{}
	w := newCombineWorld(t, core.BaseAppConfig{DBConnect: func(dsn string) (*dbx.DB, error) {
		config, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, err
		}
		config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &cutRowsConn{Conn: conn, armed: armed}, nil
		}
		return dbx.NewFromDB(stdlib.OpenDB(*config), "pgx"), nil
	}})
	w.collection("cmb_cut", "@request.auth.id != ''")
	users, _ := w.members(24, "cmb_cut/*")

	cuts := 0
	for e := range 8 {
		armed.Store(e > 0)
		id := w.insert("cmb_cut", e, 1)[0]
		w.settle()
		if e > 0 && !armed.Load() {
			cuts++
		}
		armed.Store(false)
		for i := range users {
			c := w.clients[fmt.Sprint("u", i)]
			if c.count(id) != 1 || c.client.IsDiscarded() {
				t.Fatalf("event %d: subscriber %d got %d messages, closed %v", e, i, c.count(id), c.client.IsDiscarded())
			}
		}
	}
	if cuts == 0 {
		t.Fatal("no response was cut")
	}
}

// Every stream has an auth record of its own, also the streams of one user whose
// identity reads share a statement.
func TestRealtimeCombinedReadsRecordPerStream(t *testing.T) {
	w := newCombineWorld(t)
	w.collection("cmb_own", "@request.auth.id != ''")
	user := w.user(0, nil)
	const n = 12
	for i := range n {
		w.add(fmt.Sprint("s", i), user, "", "cmb_own/*")
	}
	var mu sync.Mutex
	seen := map[*core.Record]int{}
	w.app.OnRecordEnrich("cmb_own").BindFunc(func(e *core.RecordEnrichEvent) error {
		mu.Lock()
		seen[e.RequestInfo.Auth]++
		mu.Unlock()
		return e.Next()
	})
	w.insert("cmb_own", 1, 1)
	w.settle()

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != n {
		t.Fatalf("%d auth records for %d streams", len(seen), n)
	}
}

// Rules that are slow to evaluate are not evaluated one after another in large
// statements.
func TestRealtimeCombinedReadsSlowRule(t *testing.T) {
	w := newCombineWorld(t, core.BaseAppConfig{DataMaxOpenConns: 20, DataMaxIdleConns: 20})
	aux := w.collection("cmb_aux", "-", &core.TextField{Name: "flag"})
	flag := core.NewRecord(aux)
	flag.Set("flag", "x")
	w.save(flag)
	col := w.collection("cmb_slow", "@request.auth.id != '' && @collection.cmb_aux.flag ?= 'x'")
	w.exec("ALTER TABLE cmb_aux RENAME TO cmb_aux_t", nil)
	w.exec("CREATE VIEW cmb_aux AS SELECT id, CASE WHEN pg_sleep(0.02) IS NOT NULL THEN flag END AS flag FROM cmb_aux_t", nil)
	const n = 60
	var clients []*combineClient
	for i := range n {
		clients = append(clients, w.add(fmt.Sprint("u", i), w.user(i, nil), "", "cmb_slow/*"))
	}

	w.statements.reset()
	w.createIn(col, "cmbrec000000001", "")
	w.settle()

	for i, c := range clients {
		if got := c.count("cmbrec000000001"); got != 1 {
			t.Fatalf("subscriber %d: %d messages", i, got)
		}
	}
	_, combined, _, single := w.statements.counts()
	t.Logf("rule statements: %d combined, %d single", combined, single)
	if combined > 4 || single < n/2 {
		t.Fatalf("%d combined and %d single rule statements for %d subscribers", combined, single, n)
	}
}
