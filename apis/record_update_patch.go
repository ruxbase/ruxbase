package apis

// ruxbase: modifiers of record updates (see core.BindRecordPatch)

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/search"
	"github.com/spf13/cast"
)

// recordPatchOps returns the relative modifiers in the order of
// core.Record.ReplaceModifiers. A field that also has a plain value isn't relative.
func recordPatchOps(collection *core.Collection, body map[string]any, uploads map[string][]*filesystem.File) []core.RecordPatchOp {
	var result []core.RecordPatchOp

	add := func(key string, value any) {
		name, ok := core.IsRelativeModifier(collection, key)
		if !ok {
			return
		}
		_, hasPlain := body[name]
		_, hasPlainUpload := uploads[name]
		if !hasPlain && !hasPlainUpload {
			result = append(result, core.RecordPatchOp{Key: key, Value: value})
		}
	}

	for _, key := range modifierKeys(body) {
		add(key, body[key])
	}
	for _, key := range modifierKeys(uploads) {
		files := make([]any, len(uploads[key]))
		for i, f := range uploads[key] {
			files[i] = f
		}
		add(key, files)
	}

	return result
}

func modifierKeys[T any](data map[string]T) []string {
	return slices.SortedFunc(maps.Keys(data), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
}

// removeFieldOps drops the modifiers of a field.
func removeFieldOps(ops []core.RecordPatchOp, field string) []core.RecordPatchOp {
	return slices.DeleteFunc(ops, func(op core.RecordPatchOp) bool {
		return strings.Trim(op.Key, "+-") == field
	})
}

func hasRelativeModifiers(e *core.RequestEvent, collection *core.Collection, body map[string]any) bool {
	for key := range body {
		if _, ok := core.IsRelativeModifier(collection, key); ok {
			return true
		}
	}

	if e.Request.MultipartForm != nil {
		for key := range e.Request.MultipartForm.File {
			if _, ok := core.IsRelativeModifier(collection, key); ok {
				return true
			}
		}
	}

	return false
}

const recordQueueStoreKey = "__pbRecordUpdateQueue__"

// recordQueueMaxWait is a variable only for the tests.
var recordQueueMaxWait = 2 * time.Second

type recordQueue struct {
	mu    sync.Mutex
	slots map[string]*recordSlot
}

type recordSlot struct {
	held chan struct{}
	refs int
}

// queueRecordUpdate lets the modifier updates of a record in this process run
// one after another, so that their rules and hooks see the current value.
//
// It isn't required for the correctness of the stored value, therefore the
// wait is bounded (eg. a hook may send another update of the same record).
// It must not be called inside a transaction.
func queueRecordUpdate(ctx context.Context, app core.App, key string) (release func()) {
	queue := app.Store().GetOrSet(recordQueueStoreKey, func() any {
		return &recordQueue{slots: map[string]*recordSlot{}}
	}).(*recordQueue)

	slot := queue.join(key)

	timer := time.NewTimer(recordQueueMaxWait)
	defer timer.Stop()

	select {
	case slot.held <- struct{}{}:
		return sync.OnceFunc(func() {
			<-slot.held
			queue.leave(key, slot)
		})
	case <-timer.C:
	case <-ctx.Done():
	}

	queue.leave(key, slot)

	return func() {}
}

func (q *recordQueue) join(key string) *recordSlot {
	q.mu.Lock()
	defer q.mu.Unlock()

	slot := q.slots[key]
	if slot == nil {
		slot = &recordSlot{held: make(chan struct{}, 1)}
		q.slots[key] = slot
	}
	slot.refs++

	return slot
}

func (q *recordQueue) leave(key string, slot *recordSlot) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if slot.refs--; slot.refs == 0 {
		delete(q.slots, key)
	}
}

// updateRuleFunc limits a record query to the records that the request can update.
func updateRuleFunc(app core.App, requestInfo *core.RequestInfo, collection *core.Collection) func(q *dbx.SelectQuery) error {
	return func(q *dbx.SelectQuery) error {
		whereTenant(app, requestInfo, collection, q) // tenant isolation

		if requestInfo.HasSuperuserAuth() || collection.UpdateRule == nil || *collection.UpdateRule == "" {
			return nil
		}

		resolver := core.NewRecordFieldResolver(app, collection, requestInfo, true)

		expr, err := search.FilterData(*collection.UpdateRule).BuildExpr(resolver)
		if err != nil {
			return err
		}
		q.AndWhere(expr)

		return resolver.UpdateQuery(q)
	}
}

// recordUpdateWriteCheck repeats the update rule, manage rule and tenant
// relation checks against the locked record with the values to be written.
//
// loaded is the record that the request authorized.
func recordUpdateWriteCheck(
	requestInfo *core.RequestInfo,
	ops []core.RecordPatchOp,
	loaded *core.Record,
	hasManageAccess bool,
) core.RecordWriteCheck {
	body := maps.Clone(requestInfo.Body)
	reliesOnManageAccess := hasManageAccess && needsManageAccess(body, loaded)

	return func(txApp core.App, row *core.Record, target *core.Record) error {
		collection := row.Collection()

		info := *requestInfo
		info.Body = writtenBody(body, ops, target)

		if _, err := txApp.FindRecordById(collection, row.Id, updateRuleFunc(txApp, &info, collection)); err != nil {
			return writeError(err, router.NewNotFoundError("", err))
		}

		if reliesOnManageAccess {
			query := txApp.ConcurrentDB().Select("(1)").From(collection.Name).
				AndWhere(dbx.HashExp{collection.Name + ".id": row.Id})
			if !hasAuthManageAccess(txApp, &info, collection, query) {
				return router.NewNotFoundError("", nil)
			}
		}

		if err := checkTenantRelations(txApp, &info, target); err != nil {
			return writeError(err, router.NewBadRequestError("Failed to update record.", err))
		}

		return nil
	}
}

// writtenBody returns the submitted data with the modified and the file values
// that are about to be written.
func writtenBody(body map[string]any, ops []core.RecordPatchOp, target *core.Record) map[string]any {
	result := maps.Clone(body)

	for _, op := range ops {
		name, _ := core.IsRelativeModifier(target.Collection(), op.Key)
		if _, ok := result[name]; ok {
			result[name] = target.Get(name)
		}
	}

	for _, field := range target.Collection().Fields {
		if _, ok := result[field.GetName()]; ok && field.Type() == core.FieldTypeFile {
			result[field.GetName()] = target.Get(field.GetName()) // without the removed files
		}
	}

	return result
}

func needsManageAccess(data map[string]any, loaded *core.Record) bool {
	if !loaded.Collection().IsAuth() {
		return false
	}
	if _, ok := data[core.FieldNamePassword]; ok {
		return true
	}
	if v, ok := data[core.FieldNameEmail]; ok && cast.ToString(v) != loaded.Email() {
		return true
	}
	v, ok := data[core.FieldNameVerified]

	return ok && cast.ToBool(v) != loaded.Verified()
}
