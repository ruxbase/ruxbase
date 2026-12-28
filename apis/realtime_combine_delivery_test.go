package apis_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// ruxbase: revocation, failures, batches and statement counts of events whose
// reads are combined.

// count is the number of messages of the record.
func (c *combineClient) count(id string) int {
	n := 0
	for _, message := range c.received() {
		if strings.Contains(message, `"id":"`+id+`"`) {
			n++
		}
	}
	return n
}

func waitCombine(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 3000 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// members adds n users with their own subscriber, all members of one tenant.
func (w *combineWorld) members(n int, subs ...string) ([]*core.Record, string) {
	w.t.Helper()
	tenant, err := w.app.CreateTenant("Members", "members")
	if err != nil {
		w.t.Fatal(err)
	}
	users := make([]*core.Record, n)
	for i := range users {
		users[i] = w.user(i, nil)
		if _, err := w.app.AddTenantMember(tenant.Id, users[i].Id, core.RoleMember); err != nil {
			w.t.Fatal(err)
		}
		w.add(fmt.Sprint("u", i), users[i], "", subs...)
	}
	return users, tenant.Id
}

func (w *combineWorld) createIn(col *core.Collection, id, tenant string) {
	w.t.Helper()
	record := core.NewRecord(col)
	record.Id = id
	if tenant != "" {
		record.Set(core.TenantIdField, tenant)
	}
	w.save(record)
}

// Every revocation is committed while the message of the subscriber is being
// prepared, after the checks of its identity and rule.
func TestRealtimeCombinedReadsRevokedBeforeQueueing(t *testing.T) {
	w := newCombineWorld(t)
	col := w.collection("cmb_rev", "@request.auth.id != ''")
	scoped := core.NewBaseCollection("cmb_rev_tenant")
	scoped.TenantScoped = true
	rule := "@request.auth.id != ''"
	scoped.ListRule, scoped.ViewRule = &rule, &rule
	scoped.Fields.Add(&core.TextField{Name: core.TenantIdField})
	w.save(scoped)

	users, tenant := w.members(12, "cmb_rev/*", "cmb_rev_tenant/*")

	var armed sync.Map // user id -> func()
	hook := func(e *core.RecordEnrichEvent) error {
		if e.RequestInfo.Auth != nil {
			if revoke, ok := armed.LoadAndDelete(e.RequestInfo.Auth.Id); ok {
				revoke.(func())()
			}
		}
		return e.Next()
	}
	w.app.OnRecordEnrich("cmb_rev", "cmb_rev_tenant").BindFunc(hook)

	client := func(i int) subscriptions.Client { return w.clients[fmt.Sprint("u", i)].client }
	byUser := func(query string, i int) func() {
		return func() { w.exec(query, dbx.Params{"id": users[i].Id}) }
	}
	steps := []struct {
		name   string
		tenant bool
		revoke func(i int) func()
		later  bool // whether the subscriber gets later events of the plain collection
	}{
		{"token key", false, func(i int) func() {
			return byUser(`UPDATE users SET "tokenKey" = 'replaced-' || id WHERE id = {:id}`, i)
		}, false},
		{"user delete", false, func(i int) func() { return byUser(`DELETE FROM users WHERE id = {:id}`, i) }, false},
		{"membership", true, func(i int) func() {
			return byUser(`DELETE FROM _tenant_memberships WHERE user_id = {:id}`, i)
		}, true},
		{"expiry", false, func(i int) func() {
			return func() { apis.RealtimeExpireSessionForTest(client(i), users[i]) }
		}, false},
		{"unsubscribe", false, func(i int) func() {
			return func() { client(i).Unsubscribe("cmb_rev/*") }
		}, false},
		{"discard", false, func(i int) func() { return func() { client(i).Discard() } }, false},
		{"collection secret", false, func(i int) func() {
			return func() {
				current, err := w.app.FindCollectionByNameOrId("users")
				if err != nil {
					t.Error(err)
					return
				}
				current.AuthToken.Secret = strings.Repeat("z", 50)
				if err := w.app.Save(current); err != nil {
					t.Error(err)
				}
			}
		}, false},
	}

	gone := map[int]bool{}
	for i, step := range steps {
		target, id := col, fmt.Sprintf("cmbrec%09d", i+1)
		recordTenant := ""
		if step.tenant {
			target, recordTenant = scoped, tenant
		}
		armed.Store(users[i].Id, step.revoke(i))
		before, _, _, _ := w.statements.counts()
		w.createIn(target, id, recordTenant)

		everyone := step.name == "collection secret"
		waitCombine(t, step.name, func() bool {
			if _, waiting := armed.Load(users[i].Id); waiting {
				return false
			}
			if everyone {
				return true
			}
			for j := range users {
				if j != i && !gone[j] && w.clients[fmt.Sprint("u", j)].count(id) == 0 {
					return false
				}
			}
			return true
		})
		w.settle()
		for j := range users {
			expected := 1
			if j == i || gone[j] {
				expected = 0
			}
			got := w.clients[fmt.Sprint("u", j)].count(id)
			if everyone && j != i && got == 1 {
				continue // queued before the change was committed
			}
			if got != expected {
				t.Fatalf("%s: subscriber %d got %d messages instead of %d", step.name, j, got, expected)
			}
		}
		if after, _, _, _ := w.statements.counts(); after == before {
			t.Fatalf("%s: the identity reads weren't combined", step.name)
		}
		if !step.later {
			gone[i] = true
		}
	}

	// the change of the secret ended every session
	last := "cmbrec000000099"
	w.createIn(col, last, "")
	w.settle()
	for j := range users {
		if got := w.clients[fmt.Sprint("u", j)].count(last); got != 0 {
			t.Fatalf("subscriber %d got an event after the secret changed", j)
		}
	}
}

// revokingClient runs a function before its first record message is queued.
type revokingClient struct {
	*subscriptions.DefaultClient
	once   sync.Once
	revoke func()
}

func (c *revokingClient) Send(msg subscriptions.Message) {
	if msg.Name != combineMarks {
		c.once.Do(c.revoke)
	}
	c.DefaultClient.Send(msg)
}

// insert adds the rows in one transaction, they are released as one batch.
func (w *combineWorld) insert(table string, first, n int) []string {
	w.t.Helper()
	ids := make([]string, n)
	values := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("cmbrec%09d", first+i)
		values[i] = "('" + ids[i] + "')"
	}
	w.exec("INSERT INTO "+table+"(id) VALUES "+strings.Join(values, ","), nil)
	return ids
}

func TestRealtimeCombinedReadsOfBatches(t *testing.T) {
	w := newCombineWorld(t, core.BaseAppConfig{DataMaxOpenConns: 20})
	w.collection("cmb_batch", "@request.auth.id != ''")
	users, _ := w.members(20, "cmb_batch/*")

	revoking := &revokingClient{DefaultClient: subscriptions.NewDefaultClient()}
	revoking.revoke = func() {
		w.exec(`UPDATE users SET "tokenKey" = 'replaced' WHERE id = {:id}`, dbx.Params{"id": users[0].Id})
	}
	target := w.register("revoked", revoking, users[0], "", "cmb_batch/*")
	go func() {
		defer close(target.marks)
		for msg := range revoking.Channel() {
			target.collect(w, msg)
		}
	}()
	// its other stream would lose the session at the same time
	w.clients["u0"].client.Unsubscribe("cmb_batch/*")

	ids := w.insert("cmb_batch", 1, 30)
	w.settle()
	for i := 1; i < len(users); i++ {
		got := w.clients[fmt.Sprint("u", i)].received()
		if len(got) != len(ids) {
			t.Fatalf("subscriber %d got %d of %d messages", i, len(got), len(ids))
		}
		for j, id := range ids {
			if !strings.Contains(got[j], `"id":"`+id+`"`) {
				t.Fatalf("subscriber %d: message %d is out of order: %s", i, j, got[j])
			}
		}
	}
	if got := target.received(); len(got) != 1 || target.count(ids[0]) != 1 {
		t.Fatalf("expected only the event queued before the revocation, got %v", got)
	}
	if batch, _ := apis.RealtimeFrontierStats(w.app)["maxBatch"].(int64); batch < 2 {
		t.Fatalf("the events weren't released as a batch (%v)", batch)
	}
	// Across 30 events sharing one budget, auth reads reliably overlap and
	// combine; rule reads may not overlap under slow scheduling (e.g. -race).
	if auth, rules, _, _ := w.statements.counts(); auth == 0 && rules == 0 {
		t.Fatalf("nothing was combined (%d, %d)", auth, rules)
	}
}

// Hooks that panic must not leave a connection slot or a waiting subscriber.
func TestRealtimeCombinedReadsSurvivePanics(t *testing.T) {
	w := newCombineWorld(t)
	col := w.collection("cmb_panic", "@request.auth.id != ''")
	users, _ := w.members(16, "cmb_panic/*")
	broken := map[string]bool{}
	for _, u := range users[:6] { // more than the connection budget
		broken[u.Id] = true
	}
	w.app.OnRecordEnrich(col.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		if e.RequestInfo.Auth != nil && broken[e.RequestInfo.Auth.Id] {
			panic("broken hook")
		}
		return e.Next()
	})

	check := func(ids []string) {
		for _, id := range ids {
			waitCombine(t, id, func() bool {
				for i := 6; i < len(users); i++ {
					if w.clients[fmt.Sprint("u", i)].count(id) == 0 {
						return false
					}
				}
				return true
			})
		}
		for i := range 6 {
			c := w.clients[fmt.Sprint("u", i)]
			if len(c.received()) != 0 || !c.client.IsDiscarded() {
				t.Fatalf("subscriber %d with a broken hook: %v", i, c.received())
			}
		}
	}
	w.createIn(col, "cmbrec000000001", "")
	check([]string{"cmbrec000000001"})
	for i := range 6 {
		broken[users[i].Id] = true
	}
	check(w.insert("cmb_panic", 2, 5))
}

// A subscriber whose own values make the rule query fail doesn't change what
// the others get, and costs at most one combined statement per event.
func TestRealtimeCombinedReadsFailedRuleOfOneSubscriber(t *testing.T) {
	w := newCombineWorld(t)
	col := w.collection("cmb_err", "@request.auth.id != '' && geoDistance(num, num, @request.query.n, num) < 1000", &core.NumberField{Name: "num"})
	const n = 12
	for i := range n {
		value := "1"
		if i == 5 {
			value = "abc"
		}
		w.add(fmt.Sprint("u", i), w.user(i, nil), "", combineSubscription("cmb_err/*", map[string]string{"n": value}, nil))
	}
	const events = 8
	fallbacks := 0
	for e := range events {
		record := core.NewRecord(col)
		record.Id = fmt.Sprintf("cmbrec%09d", e)
		record.Set("num", 1)
		w.statements.reset()
		w.save(record)
		w.settle()
		for i := range n {
			c := w.clients[fmt.Sprint("u", i)]
			expected := 1
			if i == 5 {
				expected = 0
			}
			if got := c.count(record.Id); got != expected || c.client.IsDiscarded() {
				t.Fatalf("event %d, subscriber %d: %d messages, discarded %v", e, i, got, c.client.IsDiscarded())
			}
		}
		_, combined, _, single := w.statements.counts()
		t.Logf("event %d: %d combined and %d single rule statements", e, combined, single)
		if combined+single > n+n/2 {
			t.Fatalf("event %d: %d combined and %d single rule statements for %d subscribers", e, combined, single, n)
		}
		if single > 2 { // more than the two requests that start the statements
			fallbacks++
		}
	}
	if fallbacks == 0 {
		t.Fatal("no combined statement failed")
	}
}

// cutNetwork closes every connection and refuses new ones while cut.
type cutNetwork struct {
	mu    sync.Mutex
	cut   atomic.Bool
	conns []net.Conn
}

func (n *cutNetwork) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cut.Load() {
		return nil, errors.New("the network is cut")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err == nil {
		n.conns = append(n.conns, conn)
	}
	return conn, err
}

func (n *cutNetwork) setCut(cut bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cut.Store(cut)
	if cut {
		for _, conn := range n.conns {
			_ = conn.Close()
		}
		n.conns = nil
	}
}

func TestRealtimeCombinedReadsConnectionLoss(t *testing.T) {
	network := &cutNetwork{}
	w := newCombineWorld(t, core.BaseAppConfig{DBConnect: func(dsn string) (*dbx.DB, error) {
		config, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, err
		}
		config.DialFunc = network.dial
		return dbx.NewFromDB(stdlib.OpenDB(*config), "pgx"), nil
	}})
	col := w.collection("cmb_loss", "@request.auth.id != ''")
	users, _ := w.members(16, "cmb_loss/*")
	var once sync.Once
	var armed atomic.Bool
	w.app.OnRecordEnrich(col.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		if armed.Load() {
			once.Do(func() { network.setCut(true) })
		}
		return e.Next()
	})

	armed.Store(true)
	lost := "cmbrec000000001"
	w.createIn(col, lost, "")
	// every stream gets the event or is closed, so that it resumes from before it
	waitCombine(t, "every stream to get the event or to be closed", func() bool {
		for i := range users {
			c := w.clients[fmt.Sprint("u", i)]
			if c.count(lost) == 0 && !c.client.IsDiscarded() {
				return false
			}
		}
		return true
	})
	closed := 0
	for i := range users {
		if w.clients[fmt.Sprint("u", i)].client.IsDiscarded() {
			closed++
		}
	}
	if closed == 0 {
		t.Fatal("the connection wasn't lost during the delivery")
	}

	armed.Store(false)
	network.setCut(false)
	fresh := w.add("fresh", users[0], "", "cmb_loss/*")
	next := "cmbrec000000002"
	waitCombine(t, "the database", func() bool { _, err := w.app.FindRecordById("users", users[0].Id); return err == nil })
	w.createIn(col, next, "")
	waitCombine(t, "the next event", func() bool { return fresh.count(next) == 1 })
}

func TestRealtimeCombinedReadsStatementCounts(t *testing.T) {
	for _, n := range []int{1, 24, 100} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			w := newCombineWorld(t, core.BaseAppConfig{DataMaxOpenConns: 20})
			col := w.collection("cmb_cnt", "@request.auth.id != ''")
			users := make([]*core.Record, min(n, 24))
			for i := range users {
				users[i] = w.user(i, nil)
			}
			clients := make([]*combineClient, n)
			for i := range clients {
				clients[i] = w.add(fmt.Sprint("s", i), users[i%len(users)], "", "cmb_cnt/*")
			}
			measure := func(disabled bool, id string) (int, int, int, int) {
				restore := apis.SetRealtimeCombineDisabled(disabled)
				defer restore()
				w.statements.reset()
				w.createIn(col, id, "")
				waitCombine(t, id, func() bool {
					for _, c := range clients {
						if c.count(id) != 1 {
							return false
						}
					}
					return true
				})
				combinedAuth, combinedRules, singleAuth, singleRules := w.statements.counts()
				return combinedAuth + singleAuth, combinedRules + singleRules, combinedAuth, combinedRules
			}
			presentAuth, presentRules, _, _ := measure(true, "cmbrec000000001")
			auth, rules, combinedAuth, combinedRules := measure(false, "cmbrec000000002")
			t.Logf("subscribers=%d identity statements %d -> %d (%d combined), rule statements %d -> %d (%d combined)", n, presentAuth, auth, combinedAuth, presentRules, rules, combinedRules)

			if presentAuth != 2*n || presentRules != n {
				t.Fatalf("expected %d identity and %d rule statements on the present path", 2*n, n)
			}
			if n == 1 && (auth != 2 || rules != 1) {
				t.Fatal("a single subscriber must run the present statements")
			}
			// Rechecks keep their connection slot while waiting (B-S-2), so recheck
			// combining is bounded by the database budget and runner scheduling. Under
			// parallel CI load, a single jittery 2-rule probe above 5 ms can also trip
			// the documented slow-rule cutoff (judge) for the rest of the event.
			// Assert active combining and strict reduction without a brittle ratio.
			if n > 1 && (combinedAuth == 0 || combinedRules == 0 || auth >= presentAuth || rules >= presentRules) {
				t.Fatal("too many statements")
			}
		})
	}
}
