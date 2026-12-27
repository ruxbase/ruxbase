package core

// ruxbase: row locks in transactions that were switched to a scoped role

import (
	"database/sql"
	"errors"
)

func (app *BaseApp) markScopedRole() {
	if app.mainTx != nil {
		app.mainTx.scopedRole.Store(true)
	}
}

func (app *BaseApp) hasScopedRole() bool {
	return app.mainTx != nil && app.mainTx.scopedRole.Load()
}

// runWithSessionRole runs fn with the role of the database session and then
// restores the current one. Without a scoped transaction it only runs fn.
//
// The scoped roles may lack the privilege that a row lock requires, and their
// policies could silently hide the rows from a locking read.
func runWithSessionRole(app App, fn func() error) error {
	holder, ok := app.(interface{ hasScopedRole() bool })
	if !ok || !holder.hasScopedRole() {
		return fn()
	}

	db := app.NonconcurrentDB()

	var role string
	if err := db.NewQuery("SELECT current_setting('role')").Row(&role); err != nil {
		return err
	}
	if _, err := db.NewQuery("SET LOCAL ROLE NONE").Execute(); err != nil {
		return err
	}

	fnErr := fn()

	// deferred triggers run with the same role as before
	_, err := db.NewQuery("SELECT set_config('role', {:role}, true)").Bind(map[string]any{"role": role}).Execute()
	if fnErr != nil && !errors.Is(fnErr, sql.ErrNoRows) {
		return fnErr // the transaction is rolled back
	}

	return errors.Join(fnErr, err)
}
