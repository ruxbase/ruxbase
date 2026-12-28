package core_test

// ruxbase: random sequences of saves of a request record and its copies, with
// transactions, savepoints, rollbacks and other writers, against a model. The
// seeds are fixed; RUXBASE_MODEL_RUNS runs more of them.

import (
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// modelRuns returns the number of sequences to run.
func modelRuns(t *testing.T, def int) int {
	runs, err := strconv.Atoi(os.Getenv("RUXBASE_MODEL_RUNS"))
	if err != nil {
		return def
	}
	return runs
}

// randomTx runs steps in a transaction (nested ones are savepoints) and
// reports whether it was rolled back.
func randomTx(t *testing.T, rnd *rand.Rand, app core.App, steps func(tx core.App)) bool {
	t.Helper()
	abort := rnd.Intn(2) == 0
	err := app.RunInTransaction(func(tx core.App) error {
		steps(tx)
		if abort {
			return errAbort
		}
		return nil
	})
	if (err != nil) != abort || (err != nil && !errors.Is(err, errAbort)) {
		t.Fatal(err)
	}
	return abort
}

type modelOp struct {
	id, delta int
	tag       string
}

// modelInstance are the changes that an instance holds.
type modelInstance struct {
	record            *core.Record
	titleID           int
	title             string
	numberID, number  int // the last plain value of n
	numberOps, tagOps []modelOp
}

type modelState struct {
	title  string
	number int
	tags   map[string]bool
	stored map[int]bool // the changes that the row has
}

func (s modelState) clone() modelState {
	return modelState{s.title, s.number, maps.Clone(s.tags), maps.Clone(s.stored)}
}

type valueModel struct {
	f         *patchFixture
	rnd       *rand.Rand
	state     modelState
	instances []*modelInstance
	known     []map[int]bool // the plain values of n that an instance has saved itself
	parents   []int          // the instance that each one is a copy of
	ids       int
	log       []string
}

func (m *valueModel) id() int { m.ids++; return m.ids }

func (m *valueModel) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *valueModel) save(app core.App, i int) {
	in := m.instances[i]
	m.logf("save %d", i)
	if err := app.Save(in.record); err != nil {
		m.f.t.Fatalf("%v\n%q", err, m.log)
	}
	s := &m.state
	if in.titleID != 0 && !s.stored[in.titleID] {
		s.title, s.stored[in.titleID] = in.title, true
	}
	if in.numberID != 0 && !s.stored[in.numberID] {
		m.known[i][in.numberID] = true
		s.number = in.number
		for _, op := range in.numberOps {
			s.number, s.stored[op.id] = s.number+op.delta, true
		}
		s.stored[in.numberID] = true
	}
	for _, op := range in.numberOps {
		if !s.stored[op.id] {
			s.number, s.stored[op.id] = s.number+op.delta, true
		}
	}
	for _, op := range in.tagOps {
		if s.stored[op.id] {
			continue
		}
		if op.delta > 0 {
			s.tags[op.tag] = true
		} else {
			delete(s.tags, op.tag)
		}
		s.stored[op.id] = true
	}
}

func (m *valueModel) addNumber(i int) {
	in, id := m.instances[i], m.id()
	stored, own := m.state.stored[in.numberID], m.known[i][in.numberID]
	if in.numberID != 0 && stored && !own {
		return // a value that only a copy has saved: either result is right
	}
	if in.numberID != 0 && !stored {
		// on top of an unsaved value the result is a plain one
		value := in.number + 1
		for _, op := range in.numberOps {
			value += op.delta
		}
		in.numberID, in.number, in.numberOps = id, value, nil
	} else {
		in.numberOps = append(slices.Clone(in.numberOps), modelOp{id: id, delta: 1})
	}
	in.record.Set("n+", 1)
	m.logf("n+ %d", i)
}

func (m *valueModel) step(app core.App, depth int) {
	i := m.rnd.Intn(len(m.instances))
	in := m.instances[i]
	switch m.rnd.Intn(13) {
	case 0:
		in.titleID = m.id()
		in.title = "t" + strconv.Itoa(in.titleID)
		in.record.Set("title", in.title)
		m.logf("title %d %s", i, in.title)
	case 1, 2:
		in.numberID = m.id()
		in.number, in.numberOps = in.numberID*1000, nil
		in.record.Set("n", in.number)
		m.logf("n= %d %d", i, in.number)
	case 3, 4:
		m.addNumber(i)
	case 5:
		op := modelOp{id: m.id(), delta: 1 - 2*m.rnd.Intn(2), tag: string(rune('a' + m.rnd.Intn(4)))}
		in.tagOps = append(slices.Clone(in.tagOps), op)
		key := map[int]string{1: "tags+", -1: "tags-"}[op.delta]
		in.record.Set(key, op.tag)
		m.logf("%s %d %s", key, i, op.tag)
	case 6, 7, 8:
		m.save(app, i)
	case 9:
		if len(m.instances) == 5 {
			return
		}
		c := *in
		if m.rnd.Intn(2) == 0 {
			c.record = in.record.Clone()
		} else {
			c.record = in.record.Fresh()
		}
		m.instances = append(m.instances, &c)
		m.known, m.parents = append(m.known, maps.Clone(m.known[i])), append(m.parents, i)
		m.logf("copy %d -> %d", i, len(m.instances)-1)
	case 10, 11:
		id := m.id()
		set, apply := "n = n + 100", func() { m.state.number += 100 }
		if m.rnd.Intn(2) == 0 {
			set = "title = 'f" + strconv.Itoa(id) + "'"
			apply = func() { m.state.title = "f" + strconv.Itoa(id) }
		}
		if _, err := app.NonconcurrentDB().NewQuery("UPDATE patched SET " + set + " WHERE id = '" + m.f.id + "'").Execute(); err != nil {
			m.f.t.Fatal(err)
		}
		apply()
		m.logf("other %s", set)
	default:
		if depth == 2 {
			return
		}
		before, known, count := m.state.clone(), slices.Clone(m.known), len(m.instances)
		for i := range known {
			known[i] = maps.Clone(known[i])
		}
		m.logf("begin")
		rolledBack := randomTx(m.f.t, m.rnd, app, func(tx core.App) {
			for range 1 + m.rnd.Intn(6) {
				m.step(tx, depth+1)
			}
		})
		m.logf("end rolled back %v", rolledBack)
		if rolledBack {
			m.state = before
			// a copy knows what its source knew before the transaction
			for j := count; j < len(m.instances); j++ {
				known = append(known, maps.Clone(known[m.parents[j]]))
			}
			m.known = known
		}
	}
}

func (m *valueModel) check() {
	m.f.t.Helper()
	r := m.f.find()
	tags := map[string]bool{}
	for _, tag := range r.GetStringSlice("tags") {
		tags[tag] = true
	}
	if r.GetString("title") != m.state.title || r.GetInt("n") != m.state.number || !maps.Equal(tags, m.state.tags) {
		m.f.t.Fatalf("got %q %d %v, want %q %d %v\n%q", r.GetString("title"), r.GetInt("n"), tags,
			m.state.title, m.state.number, m.state.tags, m.log)
	}
}

func TestRecordSaveModelValues(t *testing.T) {
	f := newPatchFixture(t)
	for seed := range modelRuns(t, 80) {
		f.foreign("title = '', n = 5, tags = '[]'")
		m := &valueModel{f: f, rnd: rand.New(rand.NewSource(int64(seed))), known: []map[int]bool{{}}, parents: []int{0}}
		m.state = modelState{number: 5, tags: map[string]bool{}, stored: map[int]bool{}}
		if m.rnd.Intn(2) == 0 {
			r := f.find()
			core.ArmRecordWrite(r)
			m.instances = []*modelInstance{{record: r}}
		} else {
			m.instances = []*modelInstance{{record: f.patched(increment(1)), numberOps: []modelOp{{id: m.id(), delta: 1}}}}
		}
		m.logf("seed %d", seed)
		for range 14 {
			m.step(f.app, 0)
			m.check()
		}
	}
}
