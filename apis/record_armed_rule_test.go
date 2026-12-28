package apis_test

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// multipartUpdate sends an update of the record and returns the response code.
func (env *armEnv) multipartUpdate(fields map[string]string, file string) int {
	env.t.Helper()
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	for k, v := range fields {
		if err := form.WriteField(k, v); err != nil {
			env.t.Fatal(err)
		}
	}
	if file != "" {
		part, err := form.CreateFormFile("doc", file)
		if err != nil {
			env.t.Fatal(err)
		}
		_, _ = part.Write([]byte("content"))
	}
	if err := form.Close(); err != nil {
		env.t.Fatal(err)
	}

	router, _ := apis.NewRouter(env.app)
	mux, _ := router.BuildMux()
	req := httptest.NewRequest(http.MethodPatch, "/api/collections/armed/records/"+env.id, body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)

	return res.Code
}

func (env *armEnv) stored() *core.Record {
	env.t.Helper()
	r, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		env.t.Fatal(err)
	}
	return r
}

func (env *armEnv) waitForLockWaiters(n int) {
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		var waiting int
		err := env.app.DB().NewQuery("SELECT count(*) FROM pg_stat_activity " +
			"WHERE datname = current_database() AND wait_event_type = 'Lock'").Row(&waiting)
		if err != nil || waiting >= n {
			if err != nil {
				env.t.Error(err)
			}
			return
		}
		if time.Now().After(deadline) {
			env.t.Errorf("%d statements don't wait for a lock", n)
			return
		}
	}
}

// holdRow locks the record until the returned func is called.
func (env *armEnv) holdRow() (release func()) {
	locked, done, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		err := env.app.RunInTransaction(func(tx core.App) error {
			defer close(locked)
			_, err := tx.DB().NewQuery("SELECT id FROM armed FOR UPDATE").Execute()
			if err != nil {
				return err
			}
			locked <- struct{}{}
			<-done
			return nil
		})
		if err != nil {
			env.t.Error(err)
		}
	}()
	<-locked
	return func() {
		close(done)
		<-finished
	}
}

// saveRequestAndCopy saves the record of the request and copy in the given order
// and returns the error of the copy. wait must be called after the transaction
// of the request.
func (env *armEnv) saveRequestAndCopy(
	order string, app core.App, copied *core.Record, next func() error,
) (wait func() error, err error) {
	switch order {
	case "copy before":
		copyErr := app.Save(copied)
		return func() error { return copyErr }, next()
	case "copy after":
		err := next()
		copyErr := app.Save(copied)
		return func() error { return copyErr }, err
	}

	release := env.holdRow()
	copyDone := make(chan error, 1)
	saveCopy := func() { copyDone <- env.app.Save(copied) }
	released := make(chan struct{})

	if order == "overlap, copy first" {
		go saveCopy()
		env.waitForLockWaiters(1)
		go func() {
			defer close(released)
			env.waitForLockWaiters(2)
			release()
		}()
	} else {
		go func() {
			defer close(released)
			env.waitForLockWaiters(1)
			go saveCopy()
			env.waitForLockWaiters(2)
			release()
		}()
	}

	err = next()
	<-released

	return func() error { return <-copyDone }, err
}

// The save of a copy and of the request record don't reject each other by the
// update rule, and a row that another writer changed still rejects both.
func TestRecordCopyWithStateRule(t *testing.T) {
	rules := map[string]string{"n < 6": "n=6", "title = 'old'": "title='x'"}
	orders := []string{"copy before", "copy after", "overlap, copy first", "overlap, request first"}

	for rule, forbid := range rules {
		for _, order := range orders {
			for i := range 8 {
				file, inTx, foreign := i&1 > 0, i&2 > 0, i&4 > 0
				overlap := order != "copy before" && order != "copy after"
				if foreign && overlap {
					continue // the changes of others are made before the saves
				}
				t.Run(fmt.Sprintf("%s %s file=%v tx=%v foreign=%v", rule, order, file, inTx, foreign), func(t *testing.T) {
					testStateRule(t, rule, forbid, order, file, inTx, foreign)
				})
			}
		}
	}
}

func testStateRule(t *testing.T, rule, forbid, order string, file, inTx, foreign bool) {
	env := newArmEnv(t)
	env.col.UpdateRule = types.Pointer(rule)
	mustSave(t, env.app, env.col)

	var copyErr error
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		copied := e.Record.Clone()
		copied.Set("tags", []string{"b"})
		if foreign {
			env.sql("UPDATE armed SET " + forbid)
		}

		outer := e.App
		defer func() { e.App = outer }()

		var wait func() error
		var err error
		run := func(app core.App) error {
			e.App = app
			wait, err = env.saveRequestAndCopy(order, app, copied, e.Next)
			return err
		}
		if inTx {
			err = outer.RunInTransaction(run)
		} else {
			err = run(outer)
		}
		copyErr = wait()
		return err
	})

	fields := map[string]string{"n+": "1", "title": "closed"}
	upload := ""
	if file {
		upload = "new.txt"
	}
	code := env.multipartUpdate(fields, upload)
	stored := env.stored()

	if foreign {
		if code != http.StatusNotFound || copyErr == nil {
			t.Errorf("expected both saves to be refused, got %d and %v", code, copyErr)
		}
		wantN, wantTitle := 5, "old"
		if forbid == "n=6" {
			wantN = 6
		} else {
			wantTitle = "x"
		}
		if stored.GetInt("n") != wantN || stored.GetString("title") != wantTitle ||
			fmt.Sprint(stored.GetStringSlice("tags")) != "[a]" || stored.GetString("doc") != env.doc {
			t.Errorf("a refused save wrote %v", stored.FieldsData())
		}
	} else {
		if code != http.StatusOK || copyErr != nil {
			t.Errorf("expected both saves to succeed, got %d and %v", code, copyErr)
		}
		env.expect(6)
		if v := stored.GetString("title"); v != "closed" {
			t.Errorf("stored title=%q", v)
		}
		if file && stored.GetString("doc") == env.doc {
			t.Errorf("the upload isn't stored")
		}
	}
	if !env.fileExists(stored.GetString("doc")) {
		t.Errorf("the stored file %q doesn't exist", stored.GetString("doc"))
	}
}

// A deadlock isn't retried within the transaction of the caller, which keeps the
// locks of the earlier attempts.
func TestRecordCopySaveDeadlockNotRetriedInTransaction(t *testing.T) {
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprintf("later=%v", later), func(t *testing.T) {
			env := newArmEnv(t)
			first, second := env.pair(false)
			if later {
				env.save(first, false)
				first = second
			}
			env.sql("CREATE SEQUENCE attempts")
			env.sql("CREATE FUNCTION deadlock() RETURNS trigger LANGUAGE plpgsql AS " +
				"$$ BEGIN PERFORM nextval('attempts'); RAISE EXCEPTION 'test' USING ERRCODE = '40P01'; END $$")
			env.sql("CREATE TRIGGER deadlock BEFORE UPDATE ON armed FOR EACH ROW EXECUTE FUNCTION deadlock()")

			err := env.app.RunInTransaction(func(tx core.App) error { return tx.Save(first) })
			if err == nil {
				t.Fatal("expected the save to fail")
			}

			var attempts int
			if err := env.app.DB().NewQuery("SELECT last_value FROM attempts").Row(&attempts); err != nil {
				t.Fatal(err)
			}
			if attempts != 1 {
				t.Errorf("%d attempts, want 1", attempts)
			}
		})
	}
}

// The transaction id of a write is right also if the transaction used age()
// before its first write.
func TestRecordCopySavedAfterAge(t *testing.T) {
	env := newArmEnv(t)
	first, second := env.pair(false)
	env.sql("CREATE TABLE burn (i int)")
	err := env.app.RunInTransaction(func(tx core.App) error {
		var age int
		if err := tx.DB().NewQuery("SELECT age('3'::xid)").Row(&age); err != nil {
			return err
		}
		for range 3 {
			env.sql("INSERT INTO burn VALUES (1)")
		}
		return errors.Join(tx.Save(first), tx.Save(second))
	})
	if err != nil {
		t.Fatal(err)
	}
	env.expect(6)
}

// A write that a trigger suppresses doesn't store the modifiers.
func TestRecordCopySaveSuppressedByTrigger(t *testing.T) {
	env := newArmEnv(t)
	env.sql("CREATE FUNCTION skip_title() RETURNS trigger LANGUAGE plpgsql AS " +
		"$$ BEGIN IF NEW.title = 'skip' THEN RETURN NULL; END IF; RETURN NEW; END $$")
	env.sql("CREATE TRIGGER skip_title BEFORE UPDATE ON armed FOR EACH ROW EXECUTE FUNCTION skip_title()")
	first, second := env.pair(false)
	third := second.Clone()
	first.Set("title", "skip")
	second.Set("title", "skip")
	err := env.app.RunInTransaction(func(tx core.App) error {
		if _, err := tx.DB().NewQuery("UPDATE armed SET title='x'").Execute(); err != nil {
			return err
		}
		return errors.Join(tx.Save(first), tx.Save(second), tx.Save(third))
	})
	if err != nil {
		t.Fatal(err)
	}
	env.expect(6)
}

// A modifier that a hook adds to a copy doesn't check the rules again, one of the
// request that isn't stored yet does.
func TestRecordCopyRuleCheckOfModifiers(t *testing.T) {
	for _, dropped := range []bool{false, true} {
		t.Run(fmt.Sprintf("dropped=%v", dropped), func(t *testing.T) {
			env := newArmEnv(t)
			env.col.UpdateRule = types.Pointer("n < 6")
			mustSave(t, env.app, env.col)
			env.onUpdate(func(e *core.RecordRequestEvent) error {
				copied := e.Record.Clone()
				if dropped {
					// drops the request modifier of tags, the one of n is stored
					copied.Set("tags", []string{"c"})
				} else {
					copied.Set("n+", 10)
				}
				if err := e.Next(); err != nil {
					return err
				}
				return e.App.Save(copied)
			})
			want, body := 16, `{"n+":1}`
			if dropped {
				want, body = 6, `{"n+":1,"tags+":"b"}`
			}
			env.patch("armed", env.id, body, "")
			env.expect(want)
		})
	}
}
