package apis_test

// Lost update regression tests (I-02). Copy to apis/.
//
// The requests are ordered with a gate in OnRecordUpdateRequest: a gated
// request has read and authorized the record, but hasn't written it. The
// gate opens when all expected requests arrived, or when no more arrive because
// the implementation serializes them. There is no random load.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

const (
	luGateHeader  = "X-Lu-Gate"
	luArriveLimit = 500 * time.Millisecond
	luHangLimit   = 25 * time.Second
)

type luEnv struct {
	t       *testing.T
	mode    string // "rest", "batch" or "tenant"
	app     *tests.TestApp
	mux     http.Handler
	col     *core.Collection
	targets []string
	headers map[string]string
	arrived chan struct{}
	release chan struct{}
}

func luModes(t *testing.T, fn func(t *testing.T, env *luEnv)) {
	for _, mode := range []string{"rest", "batch", "tenant"} {
		t.Run(mode, func(t *testing.T) { fn(t, newLuEnv(t, mode, 30)) })
	}
}

func newLuEnv(t *testing.T, mode string, maxConns int) *luEnv {
	t.Helper()
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{EncryptionEnv: "pb_test_env", DataMaxOpenConns: maxConns})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	app.Settings().Batch.Enabled = true
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 20
	app.Settings().RateLimits.Enabled = false

	env := &luEnv{t: t, mode: mode, app: app, headers: map[string]string{}, arrived: make(chan struct{}, 100), release: make(chan struct{})}

	target := core.NewBaseCollection("lu_targets")
	env.save(target)
	for i := range 6 {
		r := core.NewRecord(target)
		r.Id = fmt.Sprintf("lutarget0000%03d", i)
		env.save(r)
		env.targets = append(env.targets, r.Id)
	}

	col := core.NewBaseCollection("lu")
	col.Fields.Add(
		&core.TextField{Name: "title"},
		&core.TextField{Name: "body"},
		&core.NumberField{Name: "n", Min: types.Pointer(0.0)},
		&core.NumberField{Name: "total"},
		&core.SelectField{Name: "tags", MaxSelect: 6, Values: []string{"a", "b", "c", "d", "e", "f"}},
		&core.RelationField{Name: "rel", MaxSelect: 10, CollectionId: target.Id},
		&core.FileField{Name: "files", MaxSelect: 20, MaxSize: 1 << 20, Protected: mode == "tenant"},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20, Protected: mode == "tenant"},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	rule := ""
	if mode == "tenant" {
		rule = "@request.auth.id != ''"
		user, err := app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		tenant, err := app.CreateTenant("Lost updates", "lost-updates")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
			t.Fatal(err)
		}
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		env.headers["Authorization"] = token
		env.headers["X-Tenant-Id"] = tenant.Id
		col.TenantScoped = true
		col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	}
	col.ViewRule, col.ListRule, col.UpdateRule = types.Pointer(rule), types.Pointer(rule), types.Pointer(rule)
	env.save(col)
	env.col = col

	app.OnRecordUpdateRequest().BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Request.Header.Get(luGateHeader) != "" {
			env.arrived <- struct{}{}
			<-env.release
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	if env.mux, err = router.BuildMux(); err != nil {
		t.Fatal(err)
	}
	return env
}

func (env *luEnv) save(m core.Model) {
	env.t.Helper()
	if err := env.app.Save(m); err != nil {
		env.t.Fatal(err)
	}
}

func (env *luEnv) seed(data map[string]any) *core.Record {
	env.t.Helper()
	r := core.NewRecord(env.col)
	r.Load(data)
	if env.mode == "tenant" {
		r.Set(core.TenantIdField, env.headers["X-Tenant-Id"])
	}
	env.save(r)
	return r
}

func (env *luEnv) serve(method, url, contentType string, body []byte, gated bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	for k, v := range env.headers {
		req.Header.Set(k, v)
	}
	if gated {
		req.Header.Set(luGateHeader, "1")
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	return res
}

func luURL(r *core.Record) string {
	return "/api/collections/" + r.Collection().Name + "/records/" + r.Id
}

func (env *luEnv) patch(r *core.Record, body string, gated bool) *httptest.ResponseRecorder {
	if env.mode != "batch" {
		return env.serve("PATCH", luURL(r), "application/json", []byte(body), gated)
	}
	headers := "{}"
	if gated {
		headers = `{"` + luGateHeader + `":"1"}`
	}
	return env.serve("POST", "/api/batch", "application/json",
		[]byte(`{"requests":[{"method":"PATCH","url":"`+luURL(r)+`","headers":`+headers+`,"body":`+body+`}]}`), false)
}

func (env *luEnv) upload(r *core.Record, key, name string, gated bool) *httptest.ResponseRecorder {
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	part, err := w.CreateFormFile(key, name)
	if err == nil {
		_, err = part.Write([]byte(name))
	}
	if err != nil {
		env.t.Error(err)
	}
	_ = w.Close()
	return env.serve("PATCH", luURL(r), w.FormDataContentType(), body.Bytes(), gated)
}

// together runs the gated requests so that, unless the implementation
// serializes them, all of them read the record before any of them writes.
func (env *luEnv) together(requests ...func() *httptest.ResponseRecorder) {
	env.t.Helper()
	env.release = make(chan struct{})
	results := make([]*httptest.ResponseRecorder, len(requests))
	var wg sync.WaitGroup
	for i, request := range requests {
		wg.Go(func() { results[i] = request() })
	}
wait:
	for range requests {
		select {
		case <-env.arrived:
		case <-time.After(luArriveLimit):
			break wait
		}
	}
	close(env.release)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(luHangLimit):
		env.t.Fatal("the requests hang")
	}
	for len(env.arrived) > 0 {
		<-env.arrived
	}
	for i, res := range results {
		if res.Code != 200 {
			env.t.Fatalf("request %d: status %d: %s", i, res.Code, res.Body.String())
		}
	}
}

// interleave runs "during" after the gated request read the record and before it writes.
func (env *luEnv) interleave(gated func() *httptest.ResponseRecorder, during func()) *httptest.ResponseRecorder {
	env.t.Helper()
	env.release = make(chan struct{})
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- gated() }()
	select {
	case <-env.arrived:
	case res := <-result:
		env.t.Fatalf("the request ended before the gate: %d %s", res.Code, res.Body.String())
	}
	func() {
		defer close(env.release)
		during()
	}()
	select {
	case res := <-result:
		return res
	case <-time.After(luHangLimit):
		env.t.Fatal("the request hangs")
		return nil
	}
}

func (env *luEnv) ok(res *httptest.ResponseRecorder) {
	env.t.Helper()
	if res.Code != 200 && res.Code != 204 {
		env.t.Fatalf("status %d: %s", res.Code, res.Body.String())
	}
}

func (env *luEnv) find(r *core.Record) *core.Record {
	env.t.Helper()
	found, err := env.app.FindRecordById(r.Collection().Name, r.Id)
	if err != nil {
		env.t.Fatal(err)
	}
	return found
}

// sql is a write of someone else (another node or custom code).
func (env *luEnv) sql(r *core.Record, set string, params dbx.Params) {
	env.t.Helper()
	_, err := env.app.DB().NewQuery("UPDATE {{" + r.Collection().Name + "}} SET " + set + " WHERE id = {:rid}").
		Bind(dbx.Params{"rid": r.Id}).Bind(params).Execute()
	if err != nil {
		env.t.Error(err)
	}
}

func (env *luEnv) stored(r *core.Record) []string {
	entries, _ := os.ReadDir(filepath.Join(env.app.DataDir(), "storage", r.BaseFilesPath()))
	result := []string{}
	for _, e := range entries {
		if !e.IsDir() && !strings.HasSuffix(e.Name(), ".attrs") {
			result = append(result, e.Name())
		}
	}
	slices.Sort(result)
	return result
}

// sameFiles checks that the record names exactly the files in the storage.
func (env *luEnv) sameFiles(r *core.Record, count int) {
	env.t.Helper()
	found := env.find(r)
	names := slices.Concat(found.GetStringSlice("files"), found.GetStringSlice("doc"))
	slices.Sort(names)
	if stored := env.stored(r); len(names) != count || !slices.Equal(names, stored) {
		env.t.Fatalf("expected %d files; record %v, storage %v", count, names, stored)
	}
}

// ---------------------------------------------------------------- fields

func TestLostUpdateDifferentFields(t *testing.T) {
	luModes(t, func(t *testing.T, env *luEnv) {
		r := env.seed(map[string]any{"title": "t0", "body": "b0"})
		var last string
		var mu sync.Mutex
		env.app.OnRecordAfterUpdateSuccess("lu").BindFunc(func(e *core.RecordEvent) error {
			mu.Lock()
			last = e.Record.GetString("title") + " " + e.Record.GetString("body")
			mu.Unlock()
			return e.Next()
		})
		res := env.interleave(
			func() *httptest.ResponseRecorder { return env.patch(r, `{"title":"t1"}`, true) },
			func() { env.ok(env.patch(r, `{"body":"b1"}`, false)) },
		)
		env.ok(res)
		if got := env.find(r); got.GetString("title") != "t1" || got.GetString("body") != "b1" {
			t.Fatalf("lost update: title %q body %q", got.GetString("title"), got.GetString("body"))
		}
		// the last event must be the stored state (realtime clients keep it) and the
		// response too, except in a batch, whose responses are built before the commit
		if last != "t1 b1" || (env.mode != "batch" && !strings.Contains(res.Body.String(), `"b1"`)) {
			t.Fatalf("stale event %q or response %s", last, res.Body.String())
		}
	})
}

// Intentional last write wins. It must pass before and after a correction.
func TestSamePlainFieldLastWriteWins(t *testing.T) {
	luModes(t, func(t *testing.T, env *luEnv) {
		r := env.seed(map[string]any{"title": "t0"})
		env.ok(env.interleave(
			func() *httptest.ResponseRecorder { return env.patch(r, `{"title":"late"}`, true) },
			func() { env.ok(env.patch(r, `{"title":"early"}`, false)) },
		))
		if got := env.find(r).GetString("title"); got != "late" {
			t.Fatalf("got %q", got)
		}
	})
}

// ---------------------------------------------------------------- modifiers

func TestLostUpdateModifiersTogether(t *testing.T) {
	for _, s := range []struct {
		name string
		body func(env *luEnv, i int) string
		size func(r *core.Record) int
	}{
		{"number", func(*luEnv, int) string { return `{"n+":1}` }, func(r *core.Record) int { return r.GetInt("n") }},
		{"select", func(_ *luEnv, i int) string { return fmt.Sprintf(`{"tags+":%q}`, "abcdef"[i:i+1]) }, func(r *core.Record) int { return len(r.GetStringSlice("tags")) }},
		{"relation", func(env *luEnv, i int) string { return fmt.Sprintf(`{"rel+":%q}`, env.targets[i]) }, func(r *core.Record) int { return len(r.GetStringSlice("rel")) }},
	} {
		t.Run(s.name, func(t *testing.T) {
			luModes(t, func(t *testing.T, env *luEnv) {
				r := env.seed(nil)
				var requests []func() *httptest.ResponseRecorder
				for i := range 6 {
					requests = append(requests, func() *httptest.ResponseRecorder { return env.patch(r, s.body(env, i), true) })
				}
				env.together(requests...)
				if got := s.size(env.find(r)); got != 6 {
					t.Fatalf("lost updates: 6 acknowledged, %d stored", got)
				}
			})
		})
	}
}

// A writer that no in-process lock can see.
func TestLostUpdateModifierAfterForeignWrite(t *testing.T) {
	luModes(t, func(t *testing.T, env *luEnv) {
		r := env.seed(map[string]any{"n": 5, "tags": []string{"a"}})
		env.ok(env.interleave(
			func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1,"tags+":"b"}`, true) },
			func() { env.sql(r, `n = n + 10, tags = '["a","c"]'`, nil) },
		))
		got := env.find(r)
		tags := got.GetStringSlice("tags")
		slices.Sort(tags)
		if got.GetInt("n") != 16 || !slices.Equal(tags, []string{"a", "b", "c"}) {
			t.Fatalf("lost update: n %d tags %v", got.GetInt("n"), tags)
		}
	})
}

// The value that is really written must pass the rule and the validators.
func TestModifierIsAuthorizedOnWrittenValue(t *testing.T) {
	for _, s := range []struct {
		name, rule, body, set string
		status, n             int
	}{
		{"rule on result", "@request.body.n <= 6", `{"n+":1}`, "n = 6", 404, 6},
		{"rule on stored field", "title != 'closed'", `{"n+":1}`, "n = 6, title = 'closed'", 404, 6},
		{"min validator", "", `{"n-":5}`, "n = 3", 400, 3},
		{"allowed", "@request.body.n <= 9", `{"n+":1}`, "n = 6", 200, 7},
	} {
		t.Run(s.name, func(t *testing.T) {
			env := newLuEnv(t, "rest", 30)
			env.col.UpdateRule = types.Pointer(s.rule)
			env.save(env.col)
			r := env.seed(map[string]any{"n": 5})
			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(r, s.body, true) },
				func() { env.sql(r, s.set, nil) },
			)
			if got := env.find(r).GetInt("n"); res.Code != s.status || got != s.n {
				t.Fatalf("expected %d and n %d, got %d and n %d", s.status, s.n, res.Code, got)
			}
		})
	}
}

// ---------------------------------------------------------------- hooks

func TestModifierHooks(t *testing.T) {
	// The derived value is current only while the requests wait for each other in
	// the queue. A long limit makes that independent of the speed of the machine.
	limit := *apis.RecordQueueMaxWait
	*apis.RecordQueueMaxWait = time.Minute
	defer func() { *apis.RecordQueueMaxWait = limit }()

	derive := func(e *core.RecordRequestEvent) error {
		e.Record.Set("total", e.Record.GetInt("n")*10)
		return e.Next()
	}
	for _, s := range []struct {
		name string
		hook func(e *core.RecordRequestEvent) error
	}{
		{"derived value", derive},
		{"save clone before", func(e *core.RecordRequestEvent) error {
			if err := e.App.Save(e.Record.Clone()); err != nil {
				return err
			}
			return e.Next()
		}},
		{"save fresh before", func(e *core.RecordRequestEvent) error {
			if err := e.App.Save(e.Record.Fresh()); err != nil {
				return err
			}
			return e.Next()
		}},
		{"save again after", func(e *core.RecordRequestEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			e.Record.Set("title", "second")
			return e.App.Save(e.Record)
		}},
		{"global app read", func(e *core.RecordRequestEvent) error {
			if _, err := e.App.FindRecordById("lu", e.Record.Id); err != nil {
				return err
			}
			return e.Next()
		}},
	} {
		for _, conns := range []int{30, 2, 1} {
			t.Run(fmt.Sprintf("%s/%d connections", s.name, conns), func(t *testing.T) {
				env := newLuEnv(t, "rest", conns)
				r := env.seed(nil)
				env.app.OnRecordUpdateRequest("lu").BindFunc(s.hook)
				var requests []func() *httptest.ResponseRecorder
				for range 6 {
					requests = append(requests, func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1}`, true) })
				}
				env.together(requests...)
				got := env.find(r)
				if got.GetInt("n") != 6 || (s.name == "derived value" && got.GetInt("total") != 60) {
					t.Fatalf("6 acknowledged; n %d total %d", got.GetInt("n"), got.GetInt("total"))
				}
			})
		}
	}
}

// Hooks that use the global app instead of e.App must not wait for their own request.
func TestModifierHookUsesGlobalApp(t *testing.T) {
	for _, conns := range []int{30, 1} {
		t.Run(fmt.Sprintf("%d connections", conns), func(t *testing.T) {
			env := newLuEnv(t, "rest", conns)
			r := env.seed(nil)
			env.app.OnRecordUpdateRequest("lu").BindFunc(func(e *core.RecordRequestEvent) error {
				same, err := env.app.FindRecordById("lu", r.Id)
				if err != nil {
					return err
				}
				same.Set("title", "from hook")
				if err := env.app.Save(same); err != nil {
					return err
				}
				return e.Next()
			})
			env.together(
				func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1}`, true) },
				func() *httptest.ResponseRecorder { return env.patch(r, `{"n+":1}`, true) },
			)
			if got := env.find(r); got.GetInt("n") != 2 || got.GetString("title") != "from hook" {
				t.Fatalf("n %d title %q", got.GetInt("n"), got.GetString("title"))
			}
		})
	}
}

// A hook that updates the same record with a request of its own must not hang.
func TestModifierNestedRequest(t *testing.T) {
	env := newLuEnv(t, "rest", 30)
	r := env.seed(nil)
	env.app.OnRecordUpdateRequest("lu").BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Record.GetString("title") != "nested" {
			if res := env.patch(r, `{"n+":10,"title":"nested"}`, false); res.Code != 200 {
				return e.InternalServerError("nested request failed", nil)
			}
		}
		return e.Next()
	})
	start := time.Now()
	env.ok(env.patch(r, `{"n+":1}`, false))
	if got := env.find(r).GetInt("n"); got != 11 {
		t.Fatalf("lost update: n %d", got)
	}
	t.Logf("took %s", time.Since(start).Round(time.Millisecond))
}

// The state of a rolled back transaction must never be stored.
func TestRolledBackValueIsNotStored(t *testing.T) {
	luModes(t, func(t *testing.T, env *luEnv) {
		r := env.seed(map[string]any{"title": "t0"})
		env.app.OnRecordUpdateRequest("lu").BindFunc(func(e *core.RecordRequestEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			_ = e.App.RunInTransaction(func(txApp core.App) error {
				other, err := txApp.FindRecordById("lu", r.Id)
				if err != nil {
					return err
				}
				other.Set("title", "approved")
				if err := txApp.Save(other); err != nil {
					return err
				}
				e.Record.Set("n", 3)
				if err := txApp.Save(e.Record); err != nil {
					return err
				}
				return fmt.Errorf("rollback")
			})
			e.Record.Set("tags", []string{"a"})
			return e.App.Save(e.Record)
		})
		env.ok(env.patch(r, `{"title":"submitted"}`, false))
		if got := env.find(r); got.GetString("title") != "submitted" || got.GetInt("n") != 3 || len(got.GetStringSlice("tags")) != 1 {
			t.Fatalf("title %q n %d tags %v", got.GetString("title"), got.GetInt("n"), got.GetStringSlice("tags"))
		}
	})
}

// ---------------------------------------------------------------- files

func TestLostUpdateFileAppends(t *testing.T) {
	for _, mode := range []string{"rest", "tenant"} {
		t.Run(mode, func(t *testing.T) {
			env := newLuEnv(t, mode, 30)
			r := env.seed(nil)
			var requests []func() *httptest.ResponseRecorder
			for i := range 4 {
				requests = append(requests, func() *httptest.ResponseRecorder {
					return env.upload(r, "files+", fmt.Sprintf("f%d.txt", i), true)
				})
			}
			env.together(requests...)
			env.sameFiles(r, 4)
		})
	}
}

// Every kind of update that overlaps a file change leaves no dangling name and no leftover file.
func TestLostUpdateFileChangeDuringRequest(t *testing.T) {
	for _, s := range []struct {
		name  string
		gated func(env *luEnv, r *core.Record) *httptest.ResponseRecorder
		count int
	}{
		{"title", func(env *luEnv, r *core.Record) *httptest.ResponseRecorder {
			return env.patch(r, `{"title":"t1"}`, true)
		}, 1},
		{"modifier", func(env *luEnv, r *core.Record) *httptest.ResponseRecorder {
			return env.patch(r, `{"n+":1}`, true)
		}, 1},
		{"replacement", func(env *luEnv, r *core.Record) *httptest.ResponseRecorder {
			return env.upload(r, "doc", "c.txt", true)
		}, 1},
	} {
		t.Run(s.name, func(t *testing.T) {
			env := newLuEnv(t, "rest", 30)
			r := env.seed(nil)
			env.ok(env.upload(r, "doc", "a.txt", false))
			env.ok(env.interleave(
				func() *httptest.ResponseRecorder { return s.gated(env, r) },
				func() { env.ok(env.upload(r, "doc", "b.txt", false)) },
			))
			env.sameFiles(r, s.count)
		})
	}
}

// The same, but after the validation of the late request (the write itself races).
func TestLostUpdateFileChangeBeforeWrite(t *testing.T) {
	env := newLuEnv(t, "rest", 30)
	r := env.seed(nil)
	env.ok(env.upload(r, "doc", "a.txt", false))
	var once sync.Once
	env.app.OnRecordUpdateExecute("lu").BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("title") == "t1" {
			once.Do(func() { env.ok(env.upload(r, "doc", "b.txt", false)) })
		}
		return e.Next()
	})
	env.ok(env.patch(r, `{"title":"t1"}`, false))
	env.sameFiles(r, 1)
}

// ---------------------------------------------------------------- auth

func (env *luEnv) user() *core.Record {
	env.t.Helper()
	users, err := env.app.FindCollectionByNameOrId("users")
	if err != nil {
		env.t.Fatal(err)
	}
	users.UpdateRule = types.Pointer("")
	env.save(users)
	r := core.NewRecord(users)
	r.SetEmail("lu@example.com")
	r.SetPassword("oldpassword1")
	env.save(r)
	return env.find(r)
}

func TestLostUpdateAuthStateDuringProfileUpdate(t *testing.T) {
	for _, s := range []struct {
		name   string
		during func(env *luEnv, fresh *core.Record)
		check  func(r *core.Record) bool
	}{
		{"password change", func(env *luEnv, fresh *core.Record) { fresh.SetPassword("newpassword1"); env.save(fresh) },
			func(r *core.Record) bool { return r.ValidatePassword("newpassword1") }},
		{"email change", func(env *luEnv, fresh *core.Record) { fresh.SetEmail("lu2@example.com"); env.save(fresh) },
			func(r *core.Record) bool { return r.Email() == "lu2@example.com" }},
		{"token key change", func(env *luEnv, fresh *core.Record) {
			if err := env.app.RevokeUserSession(fresh); err != nil {
				env.t.Error(err)
			}
		}, func(*core.Record) bool { return true }},
	} {
		t.Run(s.name, func(t *testing.T) {
			env := newLuEnv(t, "rest", 30)
			r := env.user()
			oldKey := r.TokenKey()
			env.ok(env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(r, `{"name":"new name"}`, true) },
				func() { s.during(env, env.find(r)) },
			))
			got := env.find(r)
			if got.TokenKey() == oldKey {
				t.Error("the profile update restored the previous token key")
			}
			if !s.check(got) {
				t.Error("the profile update restored the old password")
			}
			if got.GetString("name") != "new name" {
				t.Error("the name is lost")
			}
		})
	}
}

// A password change refreshes the token key also after a concurrent change of it.
func TestPasswordSaveAfterConcurrentTokenKeyChange(t *testing.T) {
	env := newLuEnv(t, "rest", 30)
	r := env.user()
	stale := env.find(r).IgnoreUnchangedFields(true)
	if err := env.app.RevokeUserSession(env.find(r)); err != nil {
		t.Fatal(err)
	}
	otherKey := env.find(r).TokenKey()
	stale.SetPassword("newpassword1")
	env.save(stale)
	if got := env.find(r).TokenKey(); got == otherKey || got == r.TokenKey() {
		t.Fatal("the token key was not refreshed by the password change")
	}
}

func TestAuthConfirmationsKeepConcurrentChanges(t *testing.T) {
	for _, s := range []struct {
		name, action string
		token        func(r *core.Record) (string, error)
		body         string
		set          string
		check        func(r *core.Record) bool
	}{
		{"verification and name", "confirm-verification", (*core.Record).NewVerificationToken, `{"token":%q}`, `name = 'n1'`,
			func(r *core.Record) bool { return r.GetString("name") == "n1" && r.Verified() }},
		{"password reset and name", "confirm-password-reset", (*core.Record).NewPasswordResetToken, `{"token":%q,"password":"newpassword1","passwordConfirm":"newpassword1"}`, `name = 'n1'`,
			func(r *core.Record) bool { return r.GetString("name") == "n1" && r.ValidatePassword("newpassword1") }},
		{"verification and email", "confirm-verification", (*core.Record).NewVerificationToken, `{"token":%q}`, `email = 'lu2@example.com'`,
			func(r *core.Record) bool { return r.Email() == "lu2@example.com" && !r.Verified() }},
		{"password reset and email", "confirm-password-reset", (*core.Record).NewPasswordResetToken, `{"token":%q,"password":"newpassword1","passwordConfirm":"newpassword1"}`, `email = 'lu2@example.com'`,
			func(r *core.Record) bool {
				return r.Email() == "lu2@example.com" && !r.Verified() && r.ValidatePassword("newpassword1")
			}},
	} {
		t.Run(s.name, func(t *testing.T) {
			env := newLuEnv(t, "rest", 30)
			r := env.user()
			token, err := s.token(r)
			if err != nil {
				t.Fatal(err)
			}
			during := func() { env.sql(r, s.set, nil) }
			env.app.OnRecordConfirmVerificationRequest().BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error { during(); return e.Next() })
			env.app.OnRecordConfirmPasswordResetRequest().BindFunc(func(e *core.RecordConfirmPasswordResetRequestEvent) error { during(); return e.Next() })
			res := env.serve("POST", "/api/collections/users/"+s.action, "application/json", fmt.Appendf(nil, s.body, token), false)
			got := env.find(r)
			if !s.check(got) {
				t.Fatalf("status %d: name %q email %q verified %v new password %v", res.Code, got.GetString("name"), got.Email(), got.Verified(), got.ValidatePassword("newpassword1"))
			}
		})
	}
}

// ---------------------------------------------------------------- custom code

// App.Save writes the whole record, as in PocketBase. It must pass before and after a correction.
func TestAppSaveWritesWholeRecord(t *testing.T) {
	env := newLuEnv(t, "rest", 30)
	r := env.seed(map[string]any{"title": "t0", "body": "b0"})
	stale := env.find(r)
	env.sql(r, "body = 'b1'", nil)
	stale.Set("title", "t1")
	env.save(stale)
	if got := env.find(r); got.GetString("title") != "t1" || got.GetString("body") != "b0" {
		t.Fatalf("title %q body %q", got.GetString("title"), got.GetString("body"))
	}
}

// The relation cleanup of a delete saves the referencing record on its own initiative.
func TestLostUpdateDuringRelationCleanup(t *testing.T) {
	env := newLuEnv(t, "rest", 30)
	r := env.seed(map[string]any{"title": "t0", "rel": env.targets[:2]})
	// add a relation and change the title, before the cleanup writes or, if the
	// implementation already locked the row, after the delete
	foreign := func() error {
		return env.app.RunInTransaction(func(txApp core.App) error {
			if _, err := txApp.DB().NewQuery("SET LOCAL lock_timeout = '1s'").Execute(); err != nil {
				return err
			}
			_, err := txApp.DB().NewQuery("UPDATE {{lu}} SET title = 't1', rel = rel || {:rel}::jsonb WHERE id = {:id}").
				Bind(dbx.Params{"id": r.Id, "rel": luJSON(env.targets[2:3])}).WithContext(t.Context()).Execute()
			return err
		})
	}
	var written bool
	env.app.OnRecordUpdateExecute("lu").BindFunc(func(e *core.RecordEvent) error {
		written = foreign() == nil
		return e.Next()
	})
	target, err := env.app.FindRecordById("lu_targets", env.targets[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Delete(target); err != nil {
		t.Fatal(err)
	}
	if !written {
		if err := foreign(); err != nil {
			t.Fatal(err)
		}
	}
	got := env.find(r)
	if got.GetString("title") != "t1" || !slices.Equal(got.GetStringSlice("rel"), env.targets[1:3]) {
		t.Fatalf("lost update: title %q rel %v", got.GetString("title"), got.GetStringSlice("rel"))
	}
}

func luJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
