package jsvm_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/plugins/jsvm"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: hooks that remove the referencing record during the delete of the
// referenced one
const relationHooks = `
onRecordDelete((e) => {
	// removes the thread of the comment, which cascades to the comment
	const threads = e.app.findRecordsByFilter("threads", "id = {:id}", "", 1, 0, {id: e.record.get("thread")})
	if (threads.length) { e.app.delete(threads[0]) }
	e.next()
}, "comments")
onRecordUpdate((e) => {
	// a membership without a team is removed
	if (e.record.get("team") == "") {
		const found = e.app.findRecordsByFilter("memberships", "id = {:id}", "", 1, 0, {id: e.record.id})
		if (found.length) { e.app.delete(found[0]) }
	}
	e.next()
}, "memberships")
`

func TestRelationHooksRemoveReferencingRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "relations.pb.js"), []byte(relationHooks), 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(jsvm.Register(app, jsvm.Config{HooksDir: dir, TypesDir: t.TempDir(), HooksPoolSize: 2}))

	collection := func(name string, fields ...core.Field) *core.Collection {
		c := core.NewBaseCollection(name)
		c.DeleteRule = types.Pointer("")
		c.Fields.Add(fields...)
		must(app.Save(c))
		return c
	}
	relation := func(name string, to *core.Collection, cascade bool) core.Field {
		return &core.RelationField{Name: name, CollectionId: to.Id, CascadeDelete: cascade, MaxSelect: 1}
	}
	record := func(c *core.Collection, data map[string]any) *core.Record {
		r := core.NewRecord(c)
		r.Load(data)
		must(app.Save(r))
		return r
	}
	posts, threads, teams := collection("posts"), collection("threads"), collection("teams")
	comments := collection("comments", relation("post", posts, true), relation("thread", threads, true))
	memberships := collection("memberships", relation("team", teams, false))

	post, thread, team := record(posts, nil), record(threads, nil), record(teams, nil)
	record(comments, map[string]any{"post": post.Id, "thread": thread.Id})
	record(memberships, map[string]any{"team": team.Id})

	router, err := apis.NewRouter(app)
	must(err)
	mux, err := router.BuildMux()
	must(err)

	for _, s := range []struct {
		collection, id string
		referencing    *core.Collection
	}{
		{"posts", post.Id, comments},
		{"teams", team.Id, memberships},
	} {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodDelete, "/api/collections/"+s.collection+"/records/"+s.id, nil))
		if res.Code != http.StatusNoContent {
			t.Errorf("%s: expected 204, got %d %s", s.collection, res.Code, res.Body.String())
		}
		total, err := app.CountRecords(s.referencing)
		must(err)
		if total != 0 {
			t.Errorf("%s: expected no %s, got %d", s.collection, s.referencing.Name, total)
		}
	}
}
