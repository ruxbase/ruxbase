package apis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func (env *armEnv) update(body string, batch bool) *httptest.ResponseRecorder {
	env.t.Helper()
	router, err := apis.NewRouter(env.app)
	if err != nil {
		env.t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		env.t.Fatal(err)
	}
	method, url := http.MethodPatch, "/api/collections/armed/records/"+env.id
	if batch {
		raw, err := json.Marshal(map[string]any{"requests": []any{map[string]any{"method": method, "url": url, "body": json.RawMessage(body)}}})
		if err != nil {
			env.t.Fatal(err)
		}
		method, url, body = http.MethodPost, "/api/batch", string(raw)
	}
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, req)
	return recorder
}

// a copy of the record doesn't change whether the rule is checked again
func TestRecordFileChangeIsCheckedOnTheStoredRow(t *testing.T) {
	hooks := map[string]func(e *core.RecordRequestEvent){
		"none":             func(*core.RecordRequestEvent) {},
		"clone":            func(e *core.RecordRequestEvent) { _ = e.Record.Clone() },
		"fresh":            func(e *core.RecordRequestEvent) { _ = e.Record.Fresh() },
		"replace modifier": func(e *core.RecordRequestEvent) { _ = e.Record.ReplaceModifiers(map[string]any{"n+": 1}) },
	}
	for name, hook := range hooks {
		for _, batch := range []bool{false, true} {
			for _, body := range []string{`{"doc":""}`, `{"n+":1}`} {
				label := name + "/" + body
				if batch {
					label += "/batch"
				}
				t.Run(label, func(t *testing.T) {
					env := newArmEnv(t)
					env.col.UpdateRule = types.Pointer("title != 'locked'")
					if err := env.app.Save(env.col); err != nil {
						t.Fatal(err)
					}
					env.onUpdate(func(e *core.RecordRequestEvent) error {
						hook(e)
						env.sql("UPDATE armed SET title='locked', doc='other.txt', n=50")
						return e.Next()
					})
					res := env.update(body, batch)
					stored := env.stored()
					if res.Code == http.StatusOK || stored.GetString("doc") != "other.txt" || stored.GetInt("n") != 50 {
						t.Errorf("code %d doc=%q n=%d: stored although the rule refuses the row",
							res.Code, stored.GetString("doc"), stored.GetInt("n"))
					}
				})
			}
		}
	}
}
