package core_test

import (
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: an update of a tenant scoped record in a scoped transaction fails
// like upstream (its statement writes the id) and never reports success
func TestRelationScopedTenantUpdate(t *testing.T) {
	f := newOrphanFixture(t)
	tenant, err := f.app.CreateTenant("T1", "tt1")
	f.must(err)
	other, err := f.app.CreateTenant("T2", "tt2")
	f.must(err)

	parents := f.collection("parents")
	parents.ListRule, parents.ViewRule = types.Pointer(""), types.Pointer("")
	f.must(f.app.Save(parents))
	docs := core.NewBaseCollection("docs")
	docs.TenantScoped = true
	public := types.Pointer("")
	docs.ListRule, docs.ViewRule, docs.CreateRule, docs.DeleteRule = public, public, public, public
	docs.UpdateRule = types.Pointer("title = 'open'")
	docs.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"}, &core.NumberField{Name: "n"},
		&core.RelationField{Name: "rel", CollectionId: parents.Id, MaxSelect: 1})
	f.must(f.app.Save(docs))
	parent := f.record(parents)

	users, err := f.app.FindCollectionByNameOrId("users")
	f.must(err)
	user := core.NewRecord(users)
	user.SetEmail("scoped@example.com")
	user.SetRandomPassword()
	f.must(f.app.Save(user))
	_, err = f.app.AddTenantMember(tenant.Id, user.Id, core.RoleMember)
	f.must(err)

	rows := []struct{ tenant, title, rel string }{
		{tenant.Id, "open", ""}, {tenant.Id, "open", parent.Id},
		{tenant.Id, "closed", ""}, {tenant.Id, "closed", parent.Id},
		{other.Id, "open", ""}, {other.Id, "open", parent.Id},
	}
	scopes := []core.TransactionScope{
		{Role: core.RLSAnonRole, TenantID: tenant.Id},
		{Principal: user, TenantID: tenant.Id},
	}

	succeeded := 0
	f.app.OnRecordAfterUpdateSuccess(docs.Name).BindFunc(func(e *core.RecordEvent) error {
		succeeded++
		return e.Next()
	})

	for _, scope := range scopes {
		for _, row := range rows {
			record := core.NewRecord(docs)
			record.Set(core.TenantIdField, row.tenant)
			record.Set("title", row.title)
			record.Set("rel", row.rel)
			f.must(f.app.Save(record))
			record = f.find(record)
			record.Set("n", 5)

			err := core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(record) })
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%+v: expected permission denied, got %v", row, err)
			}
			if n := f.find(record).GetInt("n"); n != 0 || succeeded != 0 {
				t.Errorf("%+v: stored n=%d, success hooks %d", row, n, succeeded)
			}
		}
	}
}
