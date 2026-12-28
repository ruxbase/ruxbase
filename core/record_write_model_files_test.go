package core_test

// ruxbase: random saves of the files of a record and its copies, with
// transactions, savepoints, failed saves and other writers: every file that the
// row names exists.

import (
	"fmt"
	"math/rand"
	"strconv"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

type fileModel struct {
	f         *patchFixture
	rnd       *rand.Rand
	instances []*core.Record
	files     int
	broken    bool // a failed statement has aborted the transaction
	log       []string
}

func (m *fileModel) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *fileModel) file() *filesystem.File {
	m.files++
	return patchFile(m.f.t, "f"+strconv.Itoa(m.files))
}

// save saves an instance. A failure is allowed: a name of a rolled back upload
// is refused, and so is a large n.
func (m *fileModel) save(app core.App, i int) {
	in := m.instances[i]
	save := app.Save
	if m.rnd.Intn(5) == 0 {
		save = app.SaveNoValidate
	}
	err := save(in)
	m.logf("save %d: %v", i, err)
	if err != nil && app.IsTransactional() {
		var one int
		m.broken = app.DB().NewQuery("SELECT 1").Row(&one) != nil
	}
}

func (m *fileModel) step(app core.App, depth int) {
	if m.broken {
		return
	}
	i := m.rnd.Intn(len(m.instances))
	in := m.instances[i]
	switch m.rnd.Intn(12) {
	case 0:
		in.Set("files+", m.file())
		m.logf("files+ %d", i)
	case 1:
		if names := in.GetStringSlice("files"); len(names) > 0 {
			in.Set("files-", names[m.rnd.Intn(len(names))])
			m.logf("files- %d", i)
		}
	case 2:
		in.Set("doc", m.file())
		m.logf("doc %d", i)
	case 3:
		in.Set("doc", nil)
		m.logf("no doc %d", i)
	case 4, 5, 6:
		m.save(app, i)
	case 7:
		if len(m.instances) < 4 {
			m.instances = append(m.instances, in.Clone())
			m.logf("copy %d -> %d", i, len(m.instances)-1)
		}
	case 8:
		o, err := app.FindRecordById(m.f.collection, m.f.id)
		m.f.must(err)
		o.Set("files+", m.file())
		m.f.save(app, o)
		m.logf("other files+")
	case 9:
		in.Set("n", []int{1, 77}[m.rnd.Intn(2)])
		m.logf("n %d %d", i, in.GetInt("n"))
	default:
		// a failed statement ends the transaction, so only one level of them
		if depth == 2 {
			return
		}
		m.logf("begin")
		err := app.RunInTransaction(func(tx core.App) error {
			for range 1 + m.rnd.Intn(5) {
				m.step(tx, depth+1)
			}
			if m.rnd.Intn(2) == 0 || m.broken {
				m.broken = false
				return errAbort
			}
			return nil
		})
		m.logf("end %v", err)
	}
}

func TestRecordSaveModelFiles(t *testing.T) {
	f := newPatchFixture(t)
	f.rejectLargeN()
	for seed := range modelRuns(t, 60) {
		record := core.NewRecord(f.collection)
		f.save(f.app, record)
		f.id = record.Id

		m := &fileModel{f: f, rnd: rand.New(rand.NewSource(int64(seed)))}
		r := f.find()
		if seed%3 != 0 {
			core.ArmRecordWrite(r)
		}
		m.instances = []*core.Record{r}
		m.logf("seed %d armed %v", seed, seed%3 != 0)
		for range 12 {
			m.step(f.app, 0)
			f.filesExist()
			if t.Failed() {
				t.Fatalf("%q", m.log)
			}
		}
	}
}
