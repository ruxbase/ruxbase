package core_test

// ruxbase: verify dbx Query.All and Query.Column propagate mid-stream rows.Err()
// instead of returning truncated slices with a nil error (PR C).

import (
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestDBXAllAndColumnPropagateIterationError(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	// Force a runtime error after many rows have already been streamed.
	// Using a large generate_series ensures PostgreSQL flushes early DataRow
	// messages before encountering the division-by-zero on the final row.
	const errQuery = `SELECT g, (100 / CASE WHEN g = 5000 THEN 0 ELSE 1 END) AS v FROM generate_series(1, 5000) AS g`

	t.Run("All struct slice mid-stream error", func(t *testing.T) {
		var rows []struct {
			G int `db:"g"`
			V int `db:"v"`
		}
		err := app.DB().NewQuery(errQuery).All(&rows)
		if err == nil {
			t.Fatalf("expected error from All(struct), got nil with %d rows", len(rows))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "division by zero") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("All NullStringMap slice mid-stream error", func(t *testing.T) {
		var rows []dbx.NullStringMap
		err := app.DB().NewQuery(errQuery).All(&rows)
		if err == nil {
			t.Fatalf("expected error from All(NullStringMap), got nil with %d rows", len(rows))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "division by zero") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("Column mid-stream error", func(t *testing.T) {
		var cols []int
		err := app.DB().NewQuery(`SELECT (100 / CASE WHEN g = 5000 THEN 0 ELSE 1 END) AS v FROM generate_series(1, 5000) AS g`).Column(&cols)
		if err == nil {
			t.Fatalf("expected error from Column, got nil with %d values", len(cols))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "division by zero") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("clean empty results", func(t *testing.T) {
		var s []struct {
			G int `db:"g"`
		}
		if err := app.DB().NewQuery(`SELECT g FROM generate_series(1, 0) AS g`).All(&s); err != nil {
			t.Fatalf("unexpected error for empty All(struct): %v", err)
		}
		if len(s) != 0 {
			t.Fatalf("expected 0 rows, got %d", len(s))
		}

		var m []dbx.NullStringMap
		if err := app.DB().NewQuery(`SELECT g FROM generate_series(1, 0) AS g`).All(&m); err != nil {
			t.Fatalf("unexpected error for empty All(NullStringMap): %v", err)
		}
		if len(m) != 0 {
			t.Fatalf("expected 0 rows, got %d", len(m))
		}

		var c []int
		if err := app.DB().NewQuery(`SELECT g FROM generate_series(1, 0) AS g`).Column(&c); err != nil {
			t.Fatalf("unexpected error for empty Column: %v", err)
		}
		if len(c) != 0 {
			t.Fatalf("expected 0 values, got %d", len(c))
		}
	})

	t.Run("clean multi-row results", func(t *testing.T) {
		var s []struct {
			G int `db:"g"`
		}
		if err := app.DB().NewQuery(`SELECT g FROM generate_series(1, 5) AS g`).All(&s); err != nil {
			t.Fatalf("unexpected error for multi-row All(struct): %v", err)
		}
		if len(s) != 5 {
			t.Fatalf("expected 5 rows, got %d", len(s))
		}

		var c []int
		if err := app.DB().NewQuery(`SELECT g FROM generate_series(1, 5) AS g`).Column(&c); err != nil {
			t.Fatalf("unexpected error for multi-row Column: %v", err)
		}
		if len(c) != 5 {
			t.Fatalf("expected 5 values, got %d", len(c))
		}
	})
}
