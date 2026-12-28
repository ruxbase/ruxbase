package core

// ruxbase: an uploaded file is removed only when no save can have stored its
// name.
//
// A record and its copies share which of their saves stored each upload. A save
// that fails or is rolled back drops only its own store: the file is removed
// when none is left running, open, committed or of unknown result. A name whose
// saves all dropped it can be saved again, its file is then uploaded again.

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

const (
	storeRunning   int32 = iota // the save isn't done
	storeOpen                   // written in a transaction that isn't completed
	storeCommitted              // or of unknown result, which counts the same
	storeDropped
)

// uploadLedger is shared by a record and its copies.
type uploadLedger struct {
	mu      sync.Mutex
	uploads map[string]*uploadEntry // by file path
}

type uploadEntry struct {
	file    *filesystem.File
	stores  []*atomic.Int32
	removed bool // the file was deleted
}

// unstored reports whether no save that finished can have stored the name.
func (e *uploadEntry) unstored() bool {
	return !slices.ContainsFunc(e.stores, func(s *atomic.Int32) bool {
		state := s.Load()
		return state == storeOpen || state == storeCommitted
	})
}

func (e *uploadEntry) unused() bool {
	return !slices.ContainsFunc(e.stores, func(s *atomic.Int32) bool { return s.Load() != storeDropped })
}

func (m *Record) uploadLedger() *uploadLedger {
	if l := m.ledger(); l != nil {
		return l
	}
	m.uploads.CompareAndSwap(nil, &uploadLedger{uploads: map[string]*uploadEntry{}})

	return m.ledger()
}

func (m *Record) ledger() *uploadLedger {
	l, _ := m.uploads.Load().(*uploadLedger)
	return l
}

// shareUploads is called when the record is copied to clone.
func (m *Record) shareUploads(clone *Record) {
	for _, field := range m.collection.Fields {
		if _, ok := field.(*FileField); ok {
			clone.uploads.Store(m.uploadLedger())
			return
		}
	}
}

func uploadPath(record *Record, name string) string {
	return record.BaseFilesPath() + "/" + name
}

// restorable reports whether name is an own upload that no save has stored.
func (m *Record) restorable(name string) bool {
	l := m.ledger()
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.uploads[uploadPath(m, name)]

	return ok && entry.unstored()
}

// interceptExecute uploads the new files, runs the write and keeps the
// uploads or removes them according to what the write has stored.
func (f *FileField) interceptExecute(app App, record *Record, actionFunc func() error) error {
	oldValue := f.getLatestOldValue(app, record)
	uploads := f.extractUploadableFiles(f.toSliceValue(record.GetRaw(f.Name)))

	stores, err := f.upload(app, record)
	if err != nil {
		stores.set(storeDropped)
		return err
	}

	epoch := record.epoch
	if err := actionFunc(); err != nil {
		return f.executeFailed(app, record, stores, record.epoch != epoch, err)
	}

	var written []string // the names that the row has, nil if unknown
	switch write := record.lastWrite; {
	case write == nil:
	case write.missing:
		written = []string{} // nothing was written
	case write.row != nil:
		written = f.extractPlainStrings(f.toSliceValue(write.row.GetRaw(f.Name)))
	}
	stores.finish(app, written)

	if record.lastWrite != nil { // a request save reports what it wrote
		f.rememberRequestWrite(app, record, oldValue, uploads)
	} else {
		f.rememberFilesToDelete(app, record, oldValue, record.GetRaw(f.Name))
	}

	f.afterRecordExecuteSuccess(context.Background(), app, record)

	return nil
}

// upload uploads the files that the save of the record needs, unless it leaves
// the column out: a file that was replaced meanwhile doesn't come back then.
func (f *FileField) upload(app App, record *Record) (fileStores, error) {
	if record.leftOut(app, f.Name) {
		return fileStores{}, nil
	}

	stores, removed := f.beginStores(record)
	if err := f.restoreFiles(app.Context(), app, record, removed); err != nil {
		return stores, err
	}

	return stores, f.processFilesToUpload(app.Context(), app, record, stores)
}

// executeFailed handles the failure of the write, or of a step after
// it if wrote is true.
func (f *FileField) executeFailed(app App, record *Record, stores fileStores, wrote bool, err error) error {
	if wrote {
		stores.finish(app, nil)
		return err
	}

	// without a transaction of the main database the write commits by itself, so
	// after a lost connection the row may exist
	if mainTxInfo(app) == nil && (isOutcomeUnknownError(err) || isUnknownCommitError(err)) {
		stores.set(storeCommitted)
		f.warnKeptFiles(app, record, f.extractUploadableFiles(f.toSliceValue(record.GetRaw(f.Name))), err)
		return err
	}

	stores.set(storeDropped)

	return errors.Join(err, f.afterRecordExecuteFailure(context.Background(), app, record))
}

// fileStores are the stores of one save of a record.
type fileStores map[string]*atomic.Int32 // by name

// beginStores registers the uploads that the value of the field names as being
// stored and returns the ones whose file was removed.
func (f *FileField) beginStores(record *Record) (fileStores, []*filesystem.File) {
	l := record.uploadLedger()
	stores, removed := fileStores{}, []*filesystem.File{}

	l.mu.Lock()
	defer l.mu.Unlock()

	for _, value := range f.toSliceValue(record.GetRaw(f.Name)) {
		name := f.getFileName(value)
		path := uploadPath(record, name)
		entry := l.uploads[path]
		upload, isUpload := value.(*filesystem.File)
		if entry == nil {
			if !isUpload {
				continue
			}
			entry = &uploadEntry{file: upload}
			l.uploads[path] = entry
		}
		store := &atomic.Int32{}
		entry.stores = append(entry.stores, store)
		stores[name] = store
		if entry.removed && !isUpload { // the others are uploaded anyway
			removed = append(removed, entry.file)
		}
		entry.removed = false
	}

	return stores, removed
}

func (s fileStores) set(state int32) {
	for _, store := range s {
		store.Store(state)
	}
}

// finish records the outcome of a successful write of app: written has the names
// that the row has now (nil if unknown).
func (s fileStores) finish(app App, written []string) {
	for name, store := range s {
		if written != nil && !slices.Contains(written, name) {
			store.Store(storeDropped)
		}
	}

	info := mainTxInfo(app)
	open := []*atomic.Int32{}
	for _, store := range s {
		if store.Load() != storeDropped {
			open = append(open, store)
		}
	}
	set := func(state int32) {
		for _, store := range open {
			store.Store(state)
		}
	}
	if info == nil {
		set(storeCommitted)
		return
	}
	set(storeOpen)
	info.onSettle(func(txErr error) {
		if txErr == nil || isUnknownCommitError(txErr) {
			set(storeCommitted)
			return
		}
		set(storeDropped)
	})
}

// removeUnused deletes the files of names that no save can have stored.
func (f *FileField) removeUnused(ctx context.Context, app App, record *Record, names []string) ([]string, error) {
	l := record.uploadLedger()

	l.mu.Lock()
	defer l.mu.Unlock()

	var unused []string
	var entries []*uploadEntry
	for _, name := range names {
		entry := l.uploads[uploadPath(record, name)]
		if entry != nil && !entry.unused() {
			continue
		}
		unused = append(unused, name)
		if entry != nil {
			entries = append(entries, entry)
		}
	}

	failed, err := f.deleteFilesByNamesList(ctx, app, record, unused)
	for _, entry := range entries {
		entry.removed = true
	}

	return failed, err
}

// restoreFiles uploads again the removed files of names that are saved again.
func (f *FileField) restoreFiles(ctx context.Context, app App, record *Record, files []*filesystem.File) error {
	if len(files) == 0 {
		return nil
	}

	fsys, err := app.NewFilesystem()
	if err != nil {
		return err
	}
	defer fsys.Close()
	fsys.SetContext(ctx)

	var errs []error
	for _, file := range files {
		if err := fsys.UploadFile(file, uploadPath(record, file.Name)); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// replacedFiles drops from names the ones that the committed row has and the
// ones that an open save still stores. It returns nothing if the row can't be
// read.
func (f *FileField) replacedFiles(app App, record *Record, names []string) []string {
	if len(names) == 0 {
		return nil
	}

	stored, err := app.FindRecordById(record.Collection(), record.Id)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			app.Logger().Warn("Kept the replaced files because the record can't be read",
				"recordId", record.Id, "files", names, "error", err)
			return nil
		}
		return names
	}
	named := f.extractPlainStrings(f.toSliceValue(stored.GetRaw(f.Name)))

	l := record.uploadLedger()
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		if slices.Contains(named, name) {
			return true
		}
		entry := l.uploads[uploadPath(record, name)]
		if entry == nil {
			return false
		}
		open := slices.ContainsFunc(entry.stores, func(s *atomic.Int32) bool {
			state := s.Load()
			return state == storeRunning || state == storeOpen
		})
		if !open {
			entry.removed = true
		}
		return open
	})
}
