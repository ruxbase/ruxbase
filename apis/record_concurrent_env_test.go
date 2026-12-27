package apis_test

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the requests are ordered with a gate in OnRecordUpdateRequest

const concGateHeader = "X-Test-Gate"

type concVariant struct {
	name                  string
	batch, tenant, strict bool
}

var concVariants = []concVariant{
	{name: "rest"},
	{name: "batch", batch: true},
	{name: "tenant", tenant: true},
	{name: "strict", strict: true},
}

type concEnv struct {
	t       *testing.T
	variant concVariant
	app     *tests.TestApp
	mux     http.Handler
	col     *core.Collection
	targets []string
	headers map[string]string

	// gate holds the requests with the X-Test-Gate header until released
	arrived chan struct{}
	release chan struct{}
}

func newConcEnv(t *testing.T, variant concVariant) *concEnv {
	t.Helper()

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{
		EncryptionEnv:    "pb_test_env",
		DataMaxOpenConns: 30,
		RLSStrict:        variant.strict,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	app.Settings().Batch.Enabled = true
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 20
	app.Settings().RateLimits.Enabled = false

	env := &concEnv{
		t:       t,
		variant: variant,
		app:     app,
		headers: map[string]string{},
		arrived: make(chan struct{}, 100),
		release: make(chan struct{}),
	}

	target := core.NewBaseCollection("conc_targets")
	target.ViewRule = types.Pointer("")
	target.ListRule = types.Pointer("")
	env.save(target)
	for i := range 6 {
		r := core.NewRecord(target)
		r.Id = fmt.Sprintf("conctarget%05d", i)
		env.save(r)
		env.targets = append(env.targets, r.Id)
	}

	rule := ""
	col := core.NewBaseCollection("conc")
	col.Fields.Add(
		&core.TextField{Name: "title"},
		&core.NumberField{Name: "n", Min: types.Pointer(0.0)},
		&core.SelectField{Name: "tags", MaxSelect: 6, Values: []string{"a", "b", "c", "d", "e", "f"}},
		&core.RelationField{Name: "rel", MaxSelect: 10, CollectionId: target.Id},
		&core.FileField{Name: "files", MaxSelect: 20, MaxSize: 1 << 20, Protected: variant.tenant},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20, Protected: variant.tenant},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)

	var tenantId string
	if variant.tenant || variant.strict {
		rule = "@request.auth.id != ''"
		user, err := app.FindAuthRecordByEmail("users", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		env.headers["Authorization"] = token

		if variant.tenant {
			tenant, err := app.CreateTenant("Concurrency", "concurrency")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
				t.Fatal(err)
			}
			tenantId = tenant.Id
			env.headers["X-Tenant-Id"] = tenantId
			col.TenantScoped = true
			col.Fields.Add(&core.TextField{Name: core.TenantIdField})
		}
	}
	col.ViewRule = types.Pointer(rule)
	col.ListRule = types.Pointer(rule)
	col.UpdateRule = types.Pointer(rule)
	col.DeleteRule = types.Pointer(rule)
	env.save(col)
	env.col = col

	app.OnRecordUpdateRequest().BindFunc(func(e *core.RecordRequestEvent) error {
		if e.Request.Header.Get(concGateHeader) != "" {
			env.arrived <- struct{}{}
			<-env.release
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	env.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	return env
}

func (env *concEnv) save(model core.Model) {
	env.t.Helper()
	if err := env.app.Save(model); err != nil {
		env.t.Fatal(err)
	}
}

func (env *concEnv) seed(data map[string]any) *core.Record {
	env.t.Helper()
	r := core.NewRecord(env.col)
	r.Load(data)
	if env.variant.tenant {
		r.Set(core.TenantIdField, env.headers["X-Tenant-Id"])
	}
	env.save(r)
	return r
}

func (env *concEnv) url(r *core.Record) string {
	return "/api/collections/" + r.Collection().Name + "/records/" + r.Id
}

func (env *concEnv) serve(method, url, contentType string, body []byte, gated bool, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	for k, v := range env.headers {
		req.Header.Set(k, v)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if gated {
		req.Header.Set(concGateHeader, "1")
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	return res
}

// patch sends a JSON update, wrapped in a batch request for the batch variant.
func (env *concEnv) patch(r *core.Record, body string, gated bool) *httptest.ResponseRecorder {
	if !env.variant.batch {
		return env.serve("PATCH", env.url(r), "application/json", []byte(body), gated, nil)
	}
	batch := `{"requests":[{"method":"PATCH","url":"` + env.url(r) + `","body":` + body + `}]}`
	// the sub requests of a batch don't inherit the gate header
	batch = strings.Replace(batch, `"body":`, fmt.Sprintf(`"headers":{%q:%q},"body":`, concGateHeader, map[bool]string{true: "1"}[gated]), 1)
	return env.serve("POST", "/api/batch", "application/json", []byte(batch), false, nil)
}

func (env *concEnv) upload(r *core.Record, values map[string]string, files map[string]string, gated bool) *httptest.ResponseRecorder {
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	for k, v := range values {
		_ = w.WriteField(k, v)
	}
	for key, name := range files {
		part, err := w.CreateFormFile(key, name)
		if err != nil {
			env.t.Error(err)
			break
		}
		_, _ = part.Write([]byte(name))
	}
	_ = w.Close()
	return env.serve("PATCH", env.url(r), w.FormDataContentType(), body.Bytes(), gated, nil)
}

func (env *concEnv) waitArrived(n int) {
	env.t.Helper()
	for range n {
		select {
		case <-env.arrived:
		case <-time.After(20 * time.Second):
			close(env.release)
			env.t.Fatal("the gated requests didn't arrive")
		}
	}
}

// parallel runs all requests so that, unless they are queued, they read the
// record before any of them writes.
func (env *concEnv) parallel(requests ...func() *httptest.ResponseRecorder) []*httptest.ResponseRecorder {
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
		case <-time.After(500 * time.Millisecond):
			break wait // the requests of a record with modifiers are queued
		}
	}
	close(env.release)
	wg.Wait()
	for len(env.arrived) > 0 {
		<-env.arrived
	}
	return results
}

// interleave runs "during" after "gated" has read the record and before it writes.
func (env *concEnv) interleave(gated func() *httptest.ResponseRecorder, during func()) *httptest.ResponseRecorder {
	env.t.Helper()
	env.release = make(chan struct{})
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- gated() }()
	env.waitArrived(1)
	func() {
		defer close(env.release)
		during()
	}()
	return <-result
}

func (env *concEnv) find(r *core.Record) *core.Record {
	env.t.Helper()
	found, err := env.app.FindRecordById(r.Collection().Name, r.Id)
	if err != nil {
		env.t.Fatal(err)
	}
	return found
}

func (env *concEnv) fileExists(r *core.Record, name string) bool {
	_, err := os.Stat(filepath.Join(env.app.DataDir(), "storage", r.BaseFilesPath(), name))
	return err == nil
}

func (env *concEnv) expectStatus(res *httptest.ResponseRecorder, status int) {
	env.t.Helper()
	if res.Code != status {
		env.t.Fatalf("expected status %d, got %d: %s", status, res.Code, res.Body.String())
	}
}

// an update that overlaps a delete is ordered before it
func TestRecordUpdateDuringDelete(t *testing.T) {
	for _, body := range []string{`{"title":"x"}`, `{"n+":1}`} {
		t.Run(body, func(t *testing.T) {
			env := newConcEnv(t, concVariant{name: "rest"})
			record := env.seed(nil)

			res := env.interleave(
				func() *httptest.ResponseRecorder { return env.patch(record, body, true) },
				func() {
					if err := env.app.Delete(env.find(record)); err != nil {
						t.Error(err)
					}
				},
			)

			env.expectStatus(res, http.StatusOK)
			if _, err := env.app.FindRecordById(record.Collection().Name, record.Id); err == nil {
				t.Fatal("expected the record to stay deleted")
			}
		})
	}
}

// a later save of a hook doesn't repeat the checks of the request when nobody
// else changed the record
func TestRecordUpdateSecondSaveAfterFileChange(t *testing.T) {
	for _, key := range []string{"doc", "files+"} {
		t.Run(key, func(t *testing.T) {
			env := newConcEnv(t, concVariant{name: "rest"})
			env.col.UpdateRule = types.Pointer("title != 'done'")
			env.save(env.col)
			env.app.OnRecordUpdateRequest("conc").BindFunc(func(e *core.RecordRequestEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				e.Record.Set("n", 1)
				return e.App.Save(e.Record)
			})
			record := env.seed(nil)

			env.expectStatus(env.upload(record, map[string]string{"title": "done"}, map[string]string{key: "a.txt"}, false), http.StatusOK)

			if n := env.find(record).GetInt("n"); n != 1 {
				t.Fatalf("expected the hook save, got %d", n)
			}
		})
	}
}
