package core_test

// ruxbase: files and concurrent saves of the later saves of a request record

import (
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

func (f *patchFixture) addForeignFile(name string) {
	f.t.Helper()
	other := f.find()
	other.Set("files+", patchFile(f.t, name))
	f.must(f.app.Save(other))
}

func TestRecordLaterSaveFiles(t *testing.T) {
	for name, s := range map[string]struct {
		change func(f *patchFixture, r *core.Record)
		files  int
	}{
		"left out":         {func(f *patchFixture, r *core.Record) {}, 2},
		"added by a hook":  {func(f *patchFixture, r *core.Record) { r.Set("files+", patchFile(f.t, "hook")) }, 3},
		"own removed":      {func(f *patchFixture, r *core.Record) { r.Set("files-", r.GetStringSlice("files")[0]) }, 1},
		"title only again": {func(f *patchFixture, r *core.Record) { r.Set("title", "again") }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.patched(core.RecordPatchOp{Key: "files+", Value: patchFile(t, "mine")})
			f.save(f.app, record)
			f.addForeignFile("theirs")

			s.change(f, record)
			f.save(f.app, record)

			f.sameFiles(s.files)
		})
	}
}

// the other writer removed the file that a later save doesn't change
func TestRecordLaterSaveAfterRemovedFile(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("doc", patchFile(t, "mine"))
	f.save(f.app, record)
	other := f.find()
	other.Set("doc", nil)
	f.must(f.app.Save(other))

	record.Set("title", "again")
	f.save(f.app, record)

	f.sameFiles(0)
}

// a copy doesn't store a shared upload again after it was replaced
func TestRecordLaterSaveSharedUpload(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("doc", patchFile(t, "mine"))
	copied := record.Clone()
	f.save(f.app, record)
	other := f.find()
	other.Set("doc", patchFile(t, "theirs"))
	f.must(f.app.Save(other))

	f.save(f.app, copied)

	f.sameFiles(1)
	if got := f.find().GetString("doc"); got != other.GetString("doc") {
		t.Fatalf("expected %q, got %q", other.GetString("doc"), got)
	}
}

// the record and its copy are saved at the same time, the one that waits for the
// row doesn't undo what was written before it
func TestRecordLaterSaveOfCopyAtTheSameTime(t *testing.T) {
	for name, copyFirst := range map[string]bool{"record first": false, "copy first": true} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.patched(increment(1))
			record.Set("title", "mine")
			first, second := record, record.Clone()
			if copyFirst {
				first, second = second, first
			}

			done := make(chan error, 1)
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				f.save(tx, first)
				go func() { done <- f.app.Save(second) }()
				select {
				case err := <-done:
					t.Errorf("expected the second save to wait for the row, got %v", err)
					done <- err
				case <-time.After(300 * time.Millisecond):
				}
				_, err := tx.DB().NewQuery("UPDATE patched SET title = 'other', n = n + 10").Execute()
				return err
			}))
			f.must(<-done)

			f.expect("other", 16)
		})
	}
}

// the files of a scoped save that leaves out their column stay
func TestRecordLaterSaveScopedRoleKeepsFiles(t *testing.T) {
	f := newIdentityFixture(t, "users")
	f.grantScoped()
	r := f.load()
	core.ArmRecordWrite(r)
	r.Set("name", "mine")
	scope := core.TransactionScope{Role: core.RLSAuthenticatedRole}
	save := func() {
		f.must(core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(r) }))
	}
	save()
	png, err := filesystem.NewFileFromBytes([]byte("\x89PNG\r\n\x1a\n"), "theirs.png")
	f.must(err)
	f.change(r.Id, func(o *core.Record) { o.Set("avatar", png) })

	r.Set("name", "again")
	save()

	stored := f.load()
	fsys, err := f.app.NewFilesystem()
	f.must(err)
	defer func() { _ = fsys.Close() }()
	ok, err := fsys.Exists(stored.BaseFilesPath() + "/" + stored.GetString("avatar"))
	if err != nil || !ok || stored.GetString("avatar") == "" {
		t.Fatalf("expected the file of the other writer to stay, got %q (%v)", stored.GetString("avatar"), err)
	}
}
