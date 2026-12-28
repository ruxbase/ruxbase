package migrations

import "github.com/AbdullahZaher/ruxbase/core"

// ruxbase: every public sign-up with a chosen id looks for data stored under it,
// which must not read the whole storage tables.
func init() {
	core.SystemMigrations.Register(func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			CREATE INDEX IF NOT EXISTS {{idx__storage_objects_owner}} ON {{_storage_objects}} ([[owner_id]]);
			CREATE INDEX IF NOT EXISTS {{idx__storage_uploads_owner}} ON {{_storage_uploads}} ([[owner_id]]);
		`).Execute()
		return err
	}, func(txApp core.App) error {
		_, err := txApp.DB().NewQuery(`
			DROP INDEX IF EXISTS {{idx__storage_objects_owner}};
			DROP INDEX IF EXISTS {{idx__storage_uploads_owner}};
		`).Execute()
		return err
	})
}
