package apis_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// ruxbase: fixtures of the tests of the combined reads of a realtime event.

const combineMarks = "cmb_mark/*"

// combineStatements counts the statements of an app by what they read, from the
// logged text of the query.
type combineStatements struct {
	mu                                               sync.Mutex
	combinedAuth, combinedRules, singleAuth, singles int
}

func (s *combineStatements) add(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.Contains(query, "__rt_want"):
		s.combinedAuth++
	case strings.Contains(query, "__rt_rules"):
		s.combinedRules++
	case strings.Contains(query, `SELECT "users".* FROM "users" WHERE`):
		s.singleAuth++
	case strings.HasPrefix(query, `SELECT (1) FROM "cmb_`) || strings.Contains(query, `.xmin]]::text FROM "cmb_`):
		s.singles++
	}
}

func (s *combineStatements) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.combinedAuth, s.combinedRules, s.singleAuth, s.singles = 0, 0, 0, 0
}

func (s *combineStatements) counts() (combinedAuth, combinedRules, singleAuth, singleRules int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.combinedAuth, s.combinedRules, s.singleAuth, s.singles
}

// combineClient collects what one subscriber receives.
type combineClient struct {
	client subscriptions.Client
	marks  chan string

	mu  sync.Mutex
	got []string
}

func (c *combineClient) received() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.got...)
}

type combineWorld struct {
	t          testing.TB
	app        *tests.TestApp
	users      *core.Collection
	statements *combineStatements
	clients    map[string]*combineClient
	replace    *strings.Replacer // makes the random ids of the run comparable
	marks      int
}

func newCombineWorld(t testing.TB, config ...core.BaseAppConfig) *combineWorld {
	t.Helper()
	var app *tests.TestApp
	var err error
	if len(config) > 0 {
		app, err = tests.NewTestAppWithConfig(config[0])
	} else {
		app, err = tests.NewTestApp()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	w := &combineWorld{t: t, app: app, statements: &combineStatements{}, clients: map[string]*combineClient{}, replace: strings.NewReplacer()}

	db := app.ConcurrentDB().(*dbx.DB)
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		w.statements.add(query)
	}

	w.users, err = app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	w.users.Fields.Add(&core.TextField{Name: "team"}, &core.TextField{Name: "role"})
	access := "id = @request.auth.id || @request.auth.role = 'admin'"
	manage := "@request.auth.role = 'admin'"
	w.users.ListRule, w.users.ViewRule, w.users.ManageRule = &access, &access, &manage
	w.save(w.users)

	mark := core.NewBaseCollection("cmb_mark")
	public := ""
	mark.ListRule, mark.ViewRule = &public, &public
	w.save(mark)

	if _, err := apis.NewRouter(app); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *combineWorld) save(model core.Model) {
	w.t.Helper()
	if err := w.app.Save(model); err != nil {
		w.t.Fatal(err)
	}
}

func (w *combineWorld) exec(query string, params dbx.Params) {
	w.t.Helper()
	if _, err := w.app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *combineWorld) collection(name, rule string, fields ...core.Field) *core.Collection {
	w.t.Helper()
	col := core.NewBaseCollection(name)
	if rule != "-" {
		col.ListRule, col.ViewRule = &rule, &rule
	}
	col.Fields.Add(fields...)
	w.save(col)
	return col
}

func (w *combineWorld) user(i int, values map[string]any) *core.Record {
	w.t.Helper()
	u := core.NewRecord(w.users)
	u.Id = fmt.Sprintf("cmbuser%08d", i)
	u.SetEmail(fmt.Sprintf("cmb%d@example.test", i))
	if w.users.Fields.GetByName("username") != nil {
		u.Set("username", u.Id)
	}
	u.SetPassword("MatchedFixture!2026")
	u.SetVerified(true)
	u.Load(values)
	w.save(u)
	return u
}

// subscription is the name of a subscription with the options of its request.
func combineSubscription(topic string, query, headers map[string]string) string {
	if query == nil && headers == nil {
		return topic
	}
	options, _ := json.Marshal(map[string]any{"query": query, "headers": headers})
	return topic + "?options=" + url.QueryEscape(string(options))
}

// add registers a subscriber, auth and tenant may be empty.
func (w *combineWorld) add(name string, auth *core.Record, tenant string, subs ...string) *combineClient {
	client := subscriptions.NewDefaultClient()
	c := w.register(name, client, auth, tenant, subs...)
	go func() {
		defer close(c.marks)
		for msg := range client.Channel() {
			c.collect(w, msg)
		}
	}()
	return c
}

func (w *combineWorld) register(name string, client subscriptions.Client, auth *core.Record, tenant string, subs ...string) *combineClient {
	if auth != nil {
		client.Set(apis.RealtimeClientAuthKey, auth)
	}
	if tenant != "" {
		client.Set(apis.RealtimeClientTenantKey, tenant)
	}
	client.Subscribe(append(subs, combineMarks)...)
	c := &combineClient{client: client, marks: make(chan string, 1024)}
	w.clients[name] = c
	w.app.SubscriptionsBroker().Register(client)
	return c
}

func (c *combineClient) collect(w *combineWorld, msg subscriptions.Message) {
	var data map[string]any
	if err := json.Unmarshal(msg.Data, &data); err != nil {
		data = map[string]any{"raw": string(msg.Data)}
	}
	if msg.Name == combineMarks {
		record, _ := data["record"].(map[string]any)
		id, _ := record["id"].(string)
		c.marks <- id
		return
	}
	combineStripVolatile(data)
	var normalized bytes.Buffer
	_ = json.NewEncoder(&normalized).Encode(data)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, msg.Name+" "+w.replace.Replace(strings.TrimSpace(normalized.String())))
}

func combineStripVolatile(value any) {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "created")
		delete(v, "username") // generated at random
		delete(v, "updated")
		for _, item := range v {
			combineStripVolatile(item)
		}
	case []any:
		for _, item := range v {
			combineStripVolatile(item)
		}
	}
}

// settle waits until every connected subscriber got everything that was released
// before a new marker record.
func (w *combineWorld) settle() {
	w.t.Helper()
	w.marks++
	collection, err := w.app.FindCachedCollectionByNameOrId("cmb_mark")
	if err != nil {
		w.t.Fatal(err)
	}
	mark := core.NewRecord(collection)
	mark.Id = fmt.Sprintf("cmbmark%08d", w.marks)
	w.save(mark)
	deadline := time.After(30 * time.Second)
	for name, c := range w.clients {
		for done := false; !done; {
			select {
			case id, open := <-c.marks:
				done = !open || id == mark.Id
			case <-deadline:
				w.t.Fatalf("%s didn't get the marker %d", name, w.marks)
			case <-time.After(10 * time.Millisecond):
				// a connection that is closed gets no marker
				done = c.client.IsDiscarded()
			}
		}
	}
}
