package core

// ruxbase: the update of a validated record

import (
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tools/dbutils"
	"github.com/AbdullahZaher/ruxbase/tools/list"
)

// updateRecordRow writes all data columns of an existing record and returns the
// number of written rows.
//
// The first statement matches the row only if the values that this save doesn't
// change are still the stored ones. In that case the unchanged relations need no
// check, and the unchanged key columns of a tenant scoped table can be left out:
// its BEFORE UPDATE trigger makes PostgreSQL choose the row lock by the SET
// list, and with a key column the update would block the new references.
func (app *BaseApp) updateRecordRow(writeApp App, model Model, record *Record, data map[string]any) (int64, error) {
	table := model.TableName()
	pk := dbx.HashExp{idColumn: model.LastSavedPK()}

	// a scoped role keeps the statement of an update without the check: all
	// columns, so that its privileges and policies give the same result
	if holder, ok := writeApp.(interface{ hasScopedRole() bool }); ok && holder.hasScopedRole() {
		return app.writeWithReferences(writeApp, table, record.references(data, nil), func(db dbx.Builder) *dbx.Query {
			return db.Update(table, data, pk)
		})
	}

	guarded := newGuardedUpdate(record, data)

	if guarded.applies() {
		changed := record.references(data, func(f *RelationField) bool { return !guarded.has(f.Name) })
		affected, err := app.writeWithReferences(writeApp, table, changed, func(db dbx.Builder) *dbx.Query {
			return db.Update(table, guarded.set, dbx.And(pk, guarded.condition()))
		})
		if err != nil || affected > 0 {
			return affected, err
		}
	}

	// a key column in the list only if it changes, see above
	full := maps.Clone(data)
	if record.collection.IsTenantScoped() && len(full) > 1 {
		delete(full, idColumn)
	}
	return app.writeWithReferences(writeApp, table, record.references(data, nil), func(db dbx.Builder) *dbx.Query {
		return db.Update(table, full, pk)
	})
}

// guardedUpdate is an update that relies on unchanged stored values.
type guardedUpdate struct {
	set        map[string]any
	params     dbx.Params
	conditions []string
	omitted    bool
	relations  bool
}

func newGuardedUpdate(record *Record, data map[string]any) *guardedUpdate {
	g := &guardedUpdate{set: maps.Clone(data), params: dbx.Params{}}
	original := record.Original()

	unchanged := func(name string) bool {
		f := record.collection.Fields.GetByName(name)
		if f == nil {
			return false
		}
		oldValue, oldErr := exportFieldValue(original, f)
		newValue, newErr := exportFieldValue(record, f)
		return oldErr == nil && newErr == nil && oldValue == newValue
	}

	for _, field := range record.collection.Fields {
		f, ok := field.(*RelationField)
		if ok && data[f.Name] != nil && len(list.ToUniqueStringSlice(record.GetRaw(f.Name))) > 0 && unchanged(f.Name) {
			g.add(f.Name, data[f.Name])
			g.relations = true
		}
	}

	if record.collection.IsTenantScoped() && len(data) > 1 {
		delete(g.set, idColumn)
		g.omitKeys(record.collection, data, unchanged)
	}

	return g
}

func (g *guardedUpdate) omitKeys(collection *Collection, data map[string]any, unchanged func(string) bool) {
	for _, name := range uniqueColumns(collection, data) {
		if name == idColumn || !unchanged(name) {
			continue
		}
		if _, ok := collection.Fields.GetByName(name).(*JSONField); ok {
			continue // equal json values can differ in their notation
		}
		delete(g.set, name)
		if !g.has(name) {
			g.add(name, data[name])
		}
		g.omitted = true
	}
}

func (g *guardedUpdate) add(name string, value any) {
	param := "guard" + name
	g.params[param] = value
	g.conditions = append(g.conditions, "[["+name+"]]={:"+param+"}")
}

func (g *guardedUpdate) has(name string) bool {
	_, ok := g.params["guard"+name]
	return ok
}

func (g *guardedUpdate) applies() bool {
	return (g.relations || g.omitted) && len(g.set) > 0
}

func (g *guardedUpdate) condition() dbx.Expression {
	return dbx.NewExp(strings.Join(g.conditions, " AND "), g.params)
}

// exportFieldValue returns a comparable form of the database value of the field.
func exportFieldValue(record *Record, field Field) (string, error) {
	value := record.GetRaw(field.GetName())
	if f, ok := field.(DriverValuer); ok {
		v, err := f.DriverValue(record)
		if err != nil {
			return "", err
		}
		value = v
	}
	return strings.Join(list.ToUniqueStringSlice(value), "\x00"), nil
}

// uniqueColumns returns the columns of data that PostgreSQL treats as key columns:
// the ones of the unique indexes without WHERE clause and expressions.
func uniqueColumns(collection *Collection, data map[string]any) []string {
	var names []string
	for _, raw := range collection.Indexes {
		index := dbutils.ParseIndex(raw)
		if !index.Unique || index.Where != "" {
			continue
		}
		for _, column := range index.Columns {
			// without parentheses and operator class, eg. "(name) text_pattern_ops"
			if parts := strings.Fields(strings.Trim(column.Name, "() ")); len(parts) > 0 {
				names = append(names, strings.Trim(parts[0], "()\"`"))
			}
		}
	}
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(name string) bool {
		_, ok := data[name]
		return !ok
	})
}
