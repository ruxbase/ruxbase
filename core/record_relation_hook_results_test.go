package core_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: what the hooks and triggers of a delete do to the referencing records
// (without concurrent changes) doesn't depend on how the cascade protects them

// hookResults has the results of the upstream cascade, one case per line.
const hookResults = "testdata/relation_hook_results.txt"

type hookShape struct {
	cascade, required, multiple bool
	kept                        bool // the children reference another record too
}

type hookCase struct {
	action  string
	sibling bool // the hook acts on the other referencing record
	after   bool // after e.Next()
	global  bool // with the global app instead of e.App
	trigger string
}

func hookCases() []hookCase {
	var result []hookCase
	for _, action := range []string{
		"save", "detach", "detach event record", "reparent", "sql delete", "app delete",
		"delete if detached", "delete other parent",
	} {
		for _, sibling := range []bool{false, true} {
			for _, after := range []bool{false, true} {
				result = append(result, hookCase{action: action, sibling: sibling, after: after})
			}
		}
	}
	// a save with the global app is a change of another transaction, and after
	// e.Next() it waits for the delete itself
	for _, action := range []string{"sql delete", "app delete"} {
		for _, sibling := range []bool{false, true} {
			result = append(result, hookCase{action: action, sibling: sibling, global: true})
		}
	}
	for _, trigger := range []string{
		"delete archive", "delete suppress", "delete re-parent",
		"update change", "update suppress", "update detach",
	} {
		result = append(result, hookCase{trigger: trigger})
	}
	return result
}

func TestRelationCascadeHookResults(t *testing.T) {
	data, err := os.ReadFile(hookResults)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		name, result, _ := strings.Cut(line, " => ")
		want[name] = result
	}

	f := newOrphanFixture(t)
	total := 0

	threads := f.collection("threads")

	for i := range 16 {
		shape := hookShape{cascade: i&1 != 0, required: i&2 != 0, multiple: i&4 != 0, kept: i&8 != 0}
		if shape.kept && !shape.multiple {
			continue
		}
		parents := f.collection(fmt.Sprintf("parents%d", i))
		children := f.collection(fmt.Sprintf("children%d", i),
			orphanRel{name: "rel", to: parents, cascade: shape.cascade, required: shape.required, multiple: shape.multiple},
			orphanRel{name: "thread", to: threads, cascade: true})
		// the cascade reads the records in their stored order, which a vacuum can change
		_, err := f.app.DB().NewQuery("ALTER TABLE " + children.Name + " SET (autovacuum_enabled = false)").Execute()
		f.must(err)

		for _, c := range hookCases() {
			name := fmt.Sprintf("%+v %+v", shape, c)
			total++
			if got := f.hookResult(parents, children, shape, c); got != want[name] {
				t.Errorf("%s\n got: %s\nwant: %s", name, got, want[name])
			}
		}
	}

	if total != len(want) {
		t.Errorf("expected %d cases, got %d", len(want), total)
	}
}

// hookResult deletes a referenced record and describes what happened.
func (f *orphanFixture) hookResult(parents, children *core.Collection, shape hookShape, c hookCase) string {
	f.t.Helper()

	parent, kept, other := f.record(parents), f.record(parents), f.record(parents)
	ids := []string{parent.Id}
	if shape.kept {
		ids = append(ids, kept.Id)
	}
	threads, err := f.app.FindCollectionByNameOrId("threads")
	f.must(err)
	thread := f.record(threads)
	var list []*core.Record
	for range 2 {
		child := f.unsaved(children)
		child.Set("rel", ids)
		child.Set("title", "t")
		child.Set("thread", thread.Id)
		f.must(f.app.Save(child))
		list = append(list, child)
	}

	names := strings.NewReplacer(parent.Id, "P", kept.Id, "K", other.Id, "O", list[0].Id, "c1", list[1].Id, "c2")
	var events []string
	log := func(kind string) func(e *core.RecordEvent) error {
		return func(e *core.RecordEvent) error {
			events = append(events, kind+":"+e.Record.Id)
			return e.Next()
		}
	}
	acted := false
	act := func(e *core.RecordEvent) error {
		if c.trigger != "" || acted || (e.Record.Id != list[0].Id && e.Record.Id != list[1].Id) {
			return e.Next()
		}
		acted = true
		actApp := e.App
		if c.global {
			actApp = f.app
		}
		if c.after {
			if err := e.Next(); err != nil {
				return err
			}
			return hookAction(actApp, e, list, other.Id, shape, c)
		}
		if err := hookAction(actApp, e, list, other.Id, shape, c); err != nil {
			return err
		}
		return e.Next()
	}

	app := f.app
	unbind := []func(){}
	bind := func(add func() string, remove func(...string)) {
		id := add()
		unbind = append(unbind, func() { remove(id) })
	}
	n := children.Name
	bind(func() string { return app.OnRecordDelete(n).BindFunc(log("delete")) }, app.OnRecordDelete(n).Unbind)
	bind(func() string { return app.OnRecordUpdate(n).BindFunc(log("update")) }, app.OnRecordUpdate(n).Unbind)
	bind(func() string { return app.OnRecordDelete(n).BindFunc(act) }, app.OnRecordDelete(n).Unbind)
	bind(func() string { return app.OnRecordUpdate(n).BindFunc(act) }, app.OnRecordUpdate(n).Unbind)
	bind(func() string { return app.OnRecordAfterDeleteSuccess(n).BindFunc(log("deleted")) }, app.OnRecordAfterDeleteSuccess(n).Unbind)
	bind(func() string { return app.OnRecordAfterUpdateSuccess(n).BindFunc(log("updated")) }, app.OnRecordAfterUpdateSuccess(n).Unbind)
	bind(func() string {
		return app.OnRecordAfterDeleteError(n).BindFunc(func(e *core.RecordErrorEvent) error {
			events = append(events, "delete error:"+e.Record.Id)
			return e.Next()
		})
	}, app.OnRecordAfterDeleteError(n).Unbind)

	dropTrigger := f.hookTrigger(children, shape, c.trigger, other.Id)
	err = app.Delete(f.find(parent))
	dropTrigger()
	for _, remove := range unbind {
		remove()
	}

	result := "ok"
	if err != nil {
		result = "error"
		if strings.Contains(err.Error(), "required reference") {
			result = "required"
		}
	}
	for i := range events {
		events[i] = names.Replace(events[i])
	}
	if c.action == "delete other parent" {
		// the record that the hook's event has just updated can be stored
		// before or after the other one
		slices.Sort(events)
	}
	result += " | " + strings.Join(events, ",")
	for _, child := range list {
		stored := f.find(child)
		if stored == nil {
			result += " | gone"
			continue
		}
		rel := slices.Clone(stored.GetStringSlice("rel"))
		result += fmt.Sprintf(" | %v %q", rel, stored.GetString("title"))
	}

	return names.Replace(result)
}

// hookAction is what the hook does to the referencing record of the event, or
// to the other one. Deleted records are left alone.
func hookAction(app core.App, e *core.RecordEvent, list []*core.Record, otherId string, shape hookShape, c hookCase) error {
	target := list[0]
	if (e.Record.Id == target.Id) == c.sibling {
		target = list[1]
	}

	if c.action == "sql delete" {
		_, err := app.DB().NewQuery("DELETE FROM " + e.Record.Collection().Name + " WHERE id='" + target.Id + "'").Execute()
		return err
	}

	record, err := app.FindRecordById(e.Record.Collection(), target.Id)
	if err != nil {
		return nil // already deleted
	}

	switch c.action {
	case "app delete":
		return app.Delete(record)
	case "delete if detached":
		if len(e.Record.GetStringSlice("rel")) > 0 {
			return nil
		}
		return app.Delete(record)
	case "delete other parent":
		thread, err := app.FindRecordById("threads", record.GetString("thread"))
		if err != nil {
			return nil // already deleted
		}
		return app.Delete(thread)
	case "detach event record":
		e.Record.Set("rel", nil)
		return app.SaveNoValidate(e.Record)
	case "save":
		record.Set("title", "hook")
		return app.SaveNoValidate(record)
	case "detach":
		ids := slices.Clone(record.GetStringSlice("rel"))
		record.Set("rel", slices.DeleteFunc(ids, func(id string) bool {
			return !shape.kept || id != list[0].GetStringSlice("rel")[1]
		}))
	case "reparent":
		record.Set("rel", []string{otherId})
	}
	record.Set("title", "hook")

	return app.SaveNoValidate(record)
}

// hookTrigger creates the trigger of the case and returns its removal.
func (f *orphanFixture) hookTrigger(children *core.Collection, shape hookShape, trigger, otherId string) func() {
	f.t.Helper()
	if trigger == "" {
		return func() {}
	}

	empty, parented := "''", "'"+otherId+"'"
	if shape.multiple {
		empty, parented = "'[]'", "'[\""+otherId+"\"]'"
	}
	table := children.Name
	change := func(set string) string {
		return "UPDATE " + table + " SET " + set + " WHERE id=OLD.id; RETURN NULL"
	}

	event, body := "DELETE", "RETURN NULL"
	switch trigger {
	case "delete archive":
		body = change("rel=" + empty + ", title='archived'")
	case "delete re-parent":
		body = change("rel=" + parented + ", title='moved'")
	case "update change":
		event, body = "UPDATE", "NEW.title := 'trigger'; RETURN NEW"
	case "update suppress":
		event = "UPDATE"
	case "update detach":
		event, body = "UPDATE", "NEW.rel := "+empty+"; RETURN NEW"
	}

	for _, q := range []string{
		"CREATE FUNCTION hook_trigger() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + body + "; END $$",
		"CREATE TRIGGER hook_trigger BEFORE " + event + " ON " + table + " FOR EACH ROW EXECUTE FUNCTION hook_trigger()",
	} {
		_, err := f.app.DB().NewQuery(q).Execute()
		f.must(err)
	}

	return func() {
		_, err := f.app.DB().NewQuery("DROP FUNCTION hook_trigger() CASCADE").Execute()
		f.must(err)
	}
}
