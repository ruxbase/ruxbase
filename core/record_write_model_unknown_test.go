package core_test

// ruxbase: the random sequences of the values model with saves whose answer is
// lost, of a single statement or of a commit, stored or not.
//
// What a stored write held is stored once. A change of a write that wasn't stored
// is stored by a later save. If others wrote the column since, that save can
// instead give the value and its operations up, for good. A modifier of an open
// write is applied once, or the save is refused.

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/dbproxy"
)

type lostState struct {
	modelState
	titleWrites, numberWrites int
}

func (s lostState) clone() lostState {
	return lostState{s.modelState.clone(), s.titleWrites, s.numberWrites}
}

type lostInstance struct {
	modelInstance
	// the writes of the columns that it has seen, the row has its base value
	// if there were no others
	titleSeen, numberSeen int
}

func (in *lostInstance) copy(record *core.Record) *lostInstance {
	c := *in
	c.record = record
	return &c
}

type lostModel struct {
	t         *testing.T
	app       core.App
	proxy     *dbproxy.Proxy
	id        string
	rnd       *rand.Rand
	state     lostState
	instances []*lostInstance
	ids       int
	// held by a write that wasn't stored, with the writes of its column that the
	// writer had seen: the oldest, if several weren't stored
	open map[int]int
	lost map[int]bool // operations of a write with a lost answer
	log  []string
}

func (m *lostModel) nextID() int { m.ids++; return m.ids }

func (m *lostModel) logf(format string, args ...any) {
	m.log = append(m.log, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

func (m *lostModel) exec(query string) {
	m.t.Helper()
	if _, err := m.app.NonconcurrentDB().NewQuery(query).Execute(); err != nil {
		m.t.Fatalf("%v\n%q", err, m.log)
	}
}

type lostRow struct {
	title  string
	number int
	tags   map[string]bool
}

func (m *lostModel) row(app core.App) lostRow {
	m.t.Helper()
	r, err := app.FindRecordById("outcome", m.id)
	if err != nil {
		m.t.Fatalf("%v\n%q", err, m.log)
	}
	tags := map[string]bool{}
	for _, tag := range r.GetStringSlice("tags") {
		tags[tag] = true
	}
	return lostRow{r.GetString("title"), r.GetInt("n"), tags}
}

func (s lostState) is(row lostRow) bool {
	return s.title == row.title && s.number == row.number && maps.Equal(s.tags, row.tags)
}

// titleResults are the allowed results of a save for the title.
func (m *lostModel) titleResults(in *lostInstance, s lostState) []lostState {
	id := in.titleID
	if id == 0 || s.stored[id] {
		return []lostState{s}
	}
	write := s.clone()
	write.title, write.stored[id] = in.title, true
	write.titleWrites++
	since, open := m.open[id]
	if !open {
		return []lostState{write}
	}

	result := []lostState{write}
	if s.titleWrites != since { // another one wrote: given up
		left := s.clone()
		left.stored[id] = true
		result = append(result, left)
	}
	return result
}

// relative applies the operations that aren't stored.
func relative(in *lostInstance, s lostState) lostState {
	for _, op := range in.numberOps {
		if !s.stored[op.id] {
			s.number, s.stored[op.id] = s.number+op.delta, true
			s.numberWrites++
		}
	}
	return s
}

// numberResults are the allowed results of a save for n.
func (m *lostModel) numberResults(in *lostInstance, s lostState) []lostState {
	id := in.numberID
	if id == 0 || s.stored[id] {
		return []lostState{relative(in, s.clone())}
	}
	write := s.clone()
	write.number, write.stored[id] = in.number, true
	write.numberWrites++
	for _, op := range in.numberOps {
		write.number, write.stored[op.id] = write.number+op.delta, true
	}
	since, open := m.open[id]
	if !open {
		return []lostState{write}
	}

	result := []lostState{write}
	if s.numberWrites != since { // another one wrote: given up
		left := s.clone()
		left.stored[id] = true
		result = append(result, relative(in, left.clone()))
		// the oldest operations of the open writes can be given up with it
		for _, op := range in.numberOps {
			if _, open := m.open[op.id]; open && !left.stored[op.id] {
				left.stored[op.id] = true
				result = append(result, relative(in, left.clone()))
			}
		}
	}
	return result
}

// results are the allowed results of a save of the instance.
func (m *lostModel) results(in *lostInstance) []lostState {
	var result []lostState
	for _, titled := range m.titleResults(in, m.state.clone()) {
		for _, s := range m.numberResults(in, titled) {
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
			result = append(result, s)
		}
	}
	return result
}

// take sets the state to the allowed result that the row has.
func (m *lostModel) take(results []lostState, row lostRow) {
	m.t.Helper()
	i := slices.IndexFunc(results, func(s lostState) bool { return s.is(row) })
	if i < 0 {
		var allowed []string
		for _, s := range results {
			allowed = append(allowed, fmt.Sprintf("%q %d %v", s.title, s.number, s.tags))
		}
		m.t.Fatalf("got %q %d %v, allowed %v\n%q", row.title, row.number, row.tags, allowed, m.log)
	}
	m.state = results[i]
}

// refused reports whether err is the allowed refusal of an instance that holds
// an operation of a write with a lost answer.
func (m *lostModel) refused(in *lostInstance, err error) bool {
	lost := func(op modelOp) bool { return m.lost[op.id] }
	return err != nil && strings.Contains(err.Error(), "reload the record") &&
		(slices.ContainsFunc(in.numberOps, lost) || slices.ContainsFunc(in.tagOps, lost))
}

func (m *lostModel) see(in *lostInstance) {
	in.titleSeen, in.numberSeen = m.state.titleWrites, m.state.numberWrites
}

func (m *lostModel) save(app core.App, i int) {
	m.t.Helper()
	in := m.instances[i]
	m.logf("save %d", i)
	if err := app.Save(in.record); err != nil {
		if !m.refused(in, err) {
			m.t.Fatalf("%v\n%q", err, m.log)
		}
		m.logf("refused")
		m.take([]lostState{m.state}, m.row(app))
		return
	}
	m.take(m.results(in), m.row(app))
	m.see(in)
}

// fault makes the answer of the next save get lost and returns what removes it.
func (m *lostModel) fault(stored, inTx bool) func() {
	if stored {
		marker := "UPDATE 1\x00"
		if inTx {
			marker = "COMMIT\x00"
		}
		m.proxy.DropOnReply("", marker)
		return func() { m.proxy.DropOnReply("", "no reply has this") }
	}
	m.exec(`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON outcome
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`)
	return func() { m.exec("DROP TRIGGER test_commit_fail ON outcome") }
}

// version of the row, after the writes that hold it are done.
func (m *lostModel) version() string {
	m.t.Helper()
	var xmin string
	err := m.app.NonconcurrentDB().NewQuery("SELECT xmin::text FROM outcome WHERE id={:id} FOR UPDATE").
		Bind(dbx.Params{"id": m.id}).Row(&xmin)
	if err != nil {
		m.t.Fatalf("%v\n%q", err, m.log)
	}
	return xmin
}

// lostSave saves with a lost answer: of the statement, or of the commit of a
// transaction of the caller.
func (m *lostModel) lostSave(i int) {
	m.t.Helper()
	in := m.instances[i]
	stored, inTx := m.rnd.Intn(2) == 0, m.rnd.Intn(2) == 0
	before := m.version()
	restore := m.fault(stored, inTx)
	var err error
	if inTx {
		err = m.app.RunInTransaction(func(tx core.App) error { return tx.Save(in.record) })
	} else {
		err = m.app.Save(in.record)
	}
	restore()
	written := m.version() != before
	m.logf("lost save %d, in tx %v, stored %v (%v)", i, inTx, written, err != nil)

	switch {
	case m.refused(in, err):
		m.take([]lostState{m.state}, m.row(m.app))
	case err == nil: // nothing was written
		m.take(m.results(in), m.row(m.app))
		m.see(in)
	default:
		m.lostWrite(in, written)
	}
}

func (m *lostModel) lostWrite(in *lostInstance, written bool) {
	m.t.Helper()
	pending := func(id int) bool { return id != 0 && !m.state.stored[id] }
	for _, op := range append(slices.Clone(in.numberOps), in.tagOps...) {
		if pending(op.id) {
			m.lost[op.id] = true
		}
	}
	if written {
		m.take(m.results(in), m.row(m.app))
		return
	}
	m.take([]lostState{m.state}, m.row(m.app))
	hold := func(id, since int) {
		if old, ok := m.open[id]; pending(id) && (!ok || since < old) {
			m.open[id] = since
		}
	}
	hold(in.titleID, in.titleSeen)
	if pending(in.numberID) {
		hold(in.numberID, in.numberSeen)
		for _, op := range in.numberOps {
			hold(op.id, in.numberSeen)
		}
	}
}

func (m *lostModel) other(app core.App) {
	id := strconv.Itoa(m.nextID())
	set := "n = n + 100"
	if m.rnd.Intn(2) == 0 {
		set = "title = 'f" + id + "'"
		m.state.title = "f" + id
		m.state.titleWrites++
	} else {
		m.state.number += 100
		m.state.numberWrites++
	}
	if _, err := app.NonconcurrentDB().NewQuery("UPDATE outcome SET " + set + " WHERE id = '" + m.id + "'").Execute(); err != nil {
		m.t.Fatalf("%v\n%q", err, m.log)
	}
	m.logf("other %s", set)
}

func (m *lostModel) change(i, kind int) {
	in := m.instances[i]
	switch kind {
	case 0:
		in.titleID = m.nextID()
		in.title = "t" + strconv.Itoa(in.titleID)
		in.record.Set("title", in.title)
		m.logf("title %d %s", i, in.title)
	case 1, 2:
		in.numberID = m.nextID()
		in.number, in.numberOps = in.numberID*1000, nil
		in.record.Set("n", in.number)
		m.logf("n= %d %d", i, in.number)
	case 3, 4:
		in.numberOps = append(slices.Clone(in.numberOps), modelOp{id: m.nextID(), delta: 1})
		in.record.Set("n+", 1)
		m.logf("n+ %d", i)
	default:
		op := modelOp{id: m.nextID(), delta: 1 - 2*m.rnd.Intn(2), tag: string(rune('a' + m.rnd.Intn(4)))}
		in.tagOps = append(slices.Clone(in.tagOps), op)
		key := map[int]string{1: "tags+", -1: "tags-"}[op.delta]
		in.record.Set(key, op.tag)
		m.logf("%s %d %s", key, i, op.tag)
	}
}

func (m *lostModel) addCopy(i int) {
	if len(m.instances) == 5 {
		return
	}
	record := m.instances[i].record
	if m.rnd.Intn(2) == 0 {
		record = record.Clone()
	} else {
		record = record.Fresh()
	}
	m.instances = append(m.instances, m.instances[i].copy(record))
	m.logf("copy %d -> %d", i, len(m.instances)-1)
}

// olderCopy starts with a copy that is older than what the original has read,
// and a lost save of a change of the original, after which the copy is saved.
func (m *lostModel) olderCopy(app core.App) {
	m.t.Helper()
	m.addCopy(0)
	m.other(app)
	m.save(app, 0)
	m.change(0, m.rnd.Intn(6))
	m.lostSave(0)
	m.save(app, 1)
}

func (m *lostModel) step(app core.App, depth int) {
	m.t.Helper()
	i := m.rnd.Intn(len(m.instances))
	switch kind := m.rnd.Intn(17); kind {
	case 0, 1, 2, 3, 4, 5:
		m.change(i, kind)
	case 6, 7, 8:
		m.save(app, i)
	case 9:
		m.addCopy(i)
	case 16: // an older copy: another one writes and the instance reads it
		m.addCopy(i)
		m.other(app)
		m.save(app, i)
	case 10, 11:
		m.other(app)
	case 12:
		if depth < 2 {
			m.transaction(app, depth)
		}
	default:
		if depth == 0 {
			m.lostSave(i)
		}
	}
}

func (m *lostModel) transaction(app core.App, depth int) {
	m.t.Helper()
	before := m.state.clone()
	seen := map[*lostInstance][2]int{}
	for _, in := range m.instances {
		seen[in] = [2]int{in.titleSeen, in.numberSeen}
	}
	m.logf("begin")
	rolledBack := randomTx(m.t, m.rnd, app, func(tx core.App) {
		for range 1 + m.rnd.Intn(6) {
			m.step(tx, depth+1)
		}
	})
	m.logf("end rolled back %v", rolledBack)
	if rolledBack {
		m.state = before
		// what the instances have read in it is undone as well
		for in, writes := range seen {
			in.titleSeen, in.numberSeen = writes[0], writes[1]
		}
	}
}

func (m *lostModel) start() {
	m.t.Helper()
	m.exec("UPDATE outcome SET title = '', n = 5, tags = '[]'")
	record, err := m.app.FindRecordById("outcome", m.id)
	if err != nil {
		m.t.Fatal(err)
	}
	core.ArmRecordWrite(record)
	m.state = lostState{modelState: modelState{number: 5, tags: map[string]bool{}, stored: map[int]bool{}}}
	m.open, m.lost = map[int]int{}, map[int]bool{}
	in := &lostInstance{}
	in.record = record
	m.instances = []*lostInstance{in}
}

func TestRecordSaveModelLostAnswers(t *testing.T) {
	f := newUnknownFixture(t, true)
	f.collection.Fields.Add(&core.SelectField{Name: "tags", MaxSelect: 4, Values: []string{"a", "b", "c", "d"}})
	f.must(f.app.Save(f.collection))
	f.exec(`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`)

	for seed := range modelRuns(t, 300) {
		m := &lostModel{t: t, app: f.app, proxy: f.proxy, id: f.id, rnd: rand.New(rand.NewSource(int64(seed)))}
		m.start()
		m.logf("seed %d", seed)
		if m.rnd.Intn(2) == 0 {
			m.olderCopy(f.app)
		}
		for range 16 {
			m.step(f.app, 0)
			m.take([]lostState{m.state}, m.row(f.app))
		}
	}
}
