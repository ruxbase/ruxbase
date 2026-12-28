package e2e_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// Runs scripts/check-orphaned-relations.sql, the read-only check of
// docs/OPERATIONS.md, against records that are created with direct SQL.
func TestOrphanedRelationsCheckScript(t *testing.T) {
	script, err := os.ReadFile("../../scripts/check-orphaned-relations.sql")
	if err != nil {
		t.Fatal(err)
	}

	database, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tests.DropTestDatabase(database.Name) }()

	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: database.URL, EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	// the names need quoting: a reserved word and upper case letters
	target := core.NewBaseCollection("Order")
	if err := app.Save(target); err != nil {
		t.Fatal(err)
	}
	source := core.NewBaseCollection("user")
	source.Fields.Add(
		&core.RelationField{Name: "Single", CollectionId: target.Id, MaxSelect: 1},
		&core.RelationField{Name: "multiple", CollectionId: target.Id, MaxSelect: 5},
		&core.RelationField{Name: "clean", CollectionId: target.Id, MaxSelect: 1},
	)
	if err := app.Save(source); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	connect := func() *pgx.Conn {
		conn, err := pgx.Connect(ctx, database.URL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return conn
	}
	db := connect()
	exec := func(query string, args ...any) {
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}

	exec(`INSERT INTO "Order" (id) VALUES ('target1'), ('target2')`)
	exec(`INSERT INTO "user" (id, "Single", multiple, clean) VALUES
		('source1', 'target1', '["target1","target2"]', 'target1'),
		('source2', 'gone1',   '["target1","gone2","gone3"]', ''),
		('source3', 'gone1',   '["gone2"]', 'target2'),
		('source4', '',        '[]', '')`)
	exec(`INSERT INTO "_mfas" (id, "collectionRef", "recordRef", method) VALUES
		('mfa1', $1, 'target1', 'password'),
		('mfa2', $1, 'gone4', 'password'),
		('mfa3', 'gonecollection', 'gone5', 'password')`, target.Id)

	// the id, xmin and values of every row show whether anything was written
	state := func() string {
		var result string
		err := db.QueryRow(ctx, `SELECT concat_ws('|',
			(SELECT string_agg(s.xmin::text || s::text, ',' ORDER BY s.id) FROM "user" s),
			(SELECT string_agg(t.xmin::text || t::text, ',' ORDER BY t.id) FROM "Order" t),
			(SELECT string_agg(m.xmin::text || m::text, ',' ORDER BY m.id) FROM "_mfas" m),
			(SELECT count(*) FROM pg_class))`).Scan(&result)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := state()

	// an open write must not block the check
	writer := connect()
	writerTx, err := writer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writerTx.Exec(ctx, `UPDATE "user" SET "Single" = 'target2' WHERE id = 'source1'`); err != nil {
		t.Fatal(err)
	}

	// run returns the report as "collection.field>target" rows
	run := func(sql string) (map[string]string, error) {
		conn := connect()
		if _, err := conn.Exec(ctx, "SET ruxbase.sample = '1'"); err != nil {
			t.Fatal(err)
		}
		results, err := conn.PgConn().Exec(ctx, sql).ReadAll()
		if err != nil {
			return nil, err
		}
		report := map[string]string{}
		for _, result := range results {
			if len(result.FieldDescriptions) != 7 {
				continue
			}
			for _, row := range result.Rows {
				values := make([]string, len(row))
				for i, value := range row {
					values[i] = string(value)
				}
				report[values[0]+"."+values[1]+">"+values[2]] = strings.Join(values[3:], ";")
			}
		}
		return report, nil
	}

	report, err := run(string(script))
	if err != nil {
		t.Fatal(err)
	}
	if err := writerTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// records; missing ids; sample record ids; note
	expected := map[string]string{
		"user.Single>Order":              "2;1;source2;",
		"user.multiple>Order":            "2;2;source2;",
		"user.clean>Order":               "0;0;;",
		"_mfas.recordRef>Order":          "1;1;mfa2;",
		"_mfas.recordRef>gonecollection": "1;1;mfa3;the target collection is missing",
	}
	for key, value := range expected {
		if report[key] != value {
			t.Errorf("%s: expected %q, got %q (report %v)", key, value, report[key], report)
		}
	}

	if after := state(); after != before {
		t.Errorf("the check changed the database:\n%s\n%s", before, after)
	}

	assertCode := func(err error, code string) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Errorf("expected error %s, got %v", code, err)
		}
	}

	// a write in the transaction of the script is refused
	writing := strings.Replace(string(script), "\nCOMMIT;", "\nDELETE FROM \"user\";\nCOMMIT;", 1)
	if writing == string(script) {
		t.Fatal("the script has no COMMIT")
	}
	_, err = run(writing)
	assertCode(err, "25006") // read_only_sql_transaction

	// a column that is missing is reported, not an error
	exec(`ALTER TABLE "user" DROP COLUMN clean`)
	report, err = run(string(script))
	if err != nil {
		t.Fatal(err)
	}
	if value := report["user.clean>Order"]; value != ";;;not checked: the column is missing" {
		t.Errorf("unexpected row of the missing column: %q", value)
	}

	// rows hidden by row level security stop the check instead of changing the counts
	exec(`ALTER TABLE "Order" ENABLE ROW LEVEL SECURITY`)
	exec(`ALTER TABLE "Order" FORCE ROW LEVEL SECURITY`)
	var exempt bool
	if err := db.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&exempt); err != nil {
		t.Fatal(err)
	}
	if !exempt {
		_, err = run(string(script))
		assertCode(err, "42501") // insufficient_privilege
	}
}
