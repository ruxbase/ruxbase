package apis

import (
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the subscribers of one record event read their identity and check
// their rule with many small statements. The combiner of an event sends the reads
// that are waiting at the same time as one statement. Every subscriber keeps its
// own complete read and gets only its own answer: nothing is decided here, nothing
// is shared between subscribers and nothing outlives the event.
//
// A request is answered only by a statement that started after the request was
// made, so that a change committed before a check is always seen by it. Any error
// of a combined statement is thrown away: each of its requests then runs its
// present single statement, with the present error handling.

const (
	// realtimeCombineStatements bounds the statements of one event that run at once.
	realtimeCombineStatements = 2
	// realtimeCombineSize bounds the requests of one combined statement.
	realtimeCombineSize = 32
)

// realtimeCombineDisabled keeps every read on its single statement. Only the
// tests set it, to compare both paths.
var realtimeCombineDisabled atomic.Bool

// realtimeCombiner combines the reads of one event. A nil or not enabled combiner
// runs every read on its own.
type realtimeCombiner struct {
	app core.App
	// collection is that of the record of the event.
	collection *core.Collection
	// budget is the connection budget of the fan-out that enabled the combiner.
	// Every caller holds one of its slots, and gives it up for its read.
	budget chan struct{}

	mu      sync.Mutex
	pending []*realtimeCombined
	running int
}

// realtimeCombined is the read of one subscriber.
type realtimeCombined struct {
	// group separates the reads that one statement can't answer together.
	group string
	// run answers a whole batch with one statement. It marks the requests as
	// answered only if the statement succeeded.
	run func(batch []*realtimeCombined) error

	wake     chan struct{}
	leads    bool // the request has to run the next statement
	answered bool

	// identity read
	collection, id, tenant string
	record                 *core.Record

	// rule check
	sql    string
	params dbx.Params
	found  bool
	value  string
}

func newRealtimeCombiner(app core.App, collection *core.Collection) *realtimeCombiner {
	return &realtimeCombiner{app: app, collection: collection}
}

// enable must be called before the goroutines of the fan-out start.
func (c *realtimeCombiner) enable(budget chan struct{}) {
	if c != nil && !realtimeCombineDisabled.Load() && realtimeReadsAsBaseApp(c.app) {
		c.budget = budget
	}
}

// realtimeReadsAsBaseApp reports whether the reads of app are those of
// core.BaseApp. A combined statement doesn't go through app.FindRecordById, so a
// transaction, or an app that wraps another one and could replace that or any
// other method, keeps every read on its single statement.
func realtimeReadsAsBaseApp(app core.App) bool {
	if app.TxInfo() != nil {
		return false
	}
	switch plain := app.(type) {
	case *core.BaseApp:
		return true
	case interface{ ReadsRecordsAsBaseApp(core.App) bool }:
		return plain.ReadsRecordsAsBaseApp(app)
	}
	return false
}

func (c *realtimeCombiner) enabled() bool {
	return c != nil && c.budget != nil
}

// do answers the request with a combined statement, or runs single. The caller
// gives up its budget slot while its request waits. A statement takes a slot
// again, so the combiner uses no more connections than the fan-out did.
func (c *realtimeCombiner) do(r *realtimeCombined, single func()) {
	<-c.budget
	held := false
	acquire := func() {
		if !held {
			c.budget <- struct{}{}
			held = true
		}
	}
	defer acquire() // also after a panic: the caller releases its slot

	// r.leads of a queued request is written by next, read it only after the wake
	if !c.join(r) {
		<-r.wake
	}
	if r.leads {
		defer c.next()
		acquire()
		batch := c.take(r)
		if len(batch) > 1 {
			c.execute(batch)
		}
	}
	if !r.answered {
		acquire()
		single()
	}
}

// join lets the request run the next statement if one may start, else queues it
// and returns false.
func (c *realtimeCombiner) join(r *realtimeCombined) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.running < realtimeCombineStatements {
		c.running++
		r.leads = true
		return true
	}
	r.wake = make(chan struct{})
	c.pending = append(c.pending, r)
	return false
}

// take moves the waiting requests of the group of head into its batch. It is
// called right before the statement starts.
func (c *realtimeCombiner) take(head *realtimeCombined) []*realtimeCombined {
	c.mu.Lock()
	defer c.mu.Unlock()

	batch := []*realtimeCombined{head}
	var rest []*realtimeCombined
	for _, r := range c.pending {
		if r.group == head.group && len(batch) < realtimeCombineSize {
			batch = append(batch, r)
		} else {
			rest = append(rest, r)
		}
	}
	c.pending = rest
	return batch
}

// execute runs the combined statement of the batch, its first request is the caller.
func (c *realtimeCombiner) execute(batch []*realtimeCombined) {
	defer func() {
		// also after a panic: nobody may stay waiting
		for _, waiter := range batch[1:] {
			close(waiter.wake)
		}
	}()

	if err := batch[0].run(batch); err != nil {
		c.app.Logger().Debug("Combined realtime read failed, reading one by one", "error", err.Error())
	}
}

// next hands the statement slot to the oldest waiting request.
func (c *realtimeCombiner) next() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.pending) == 0 {
		c.running--
		return
	}

	head := c.pending[0]
	c.pending = c.pending[1:]
	head.leads = true
	close(head.wake)
}

// findAuth is app.FindRecordById of the auth record of one subscriber. tenant is
// set when filters require an active membership of it.
func (c *realtimeCombiner) findAuth(
	app core.App,
	collection, id, tenant string,
	filters []func(*dbx.SelectQuery) error,
) (record *core.Record, err error) {
	single := func() {
		record, err = app.FindRecordById(collection, id, filters...)
	}
	if !c.enabled() {
		single()
		return record, err
	}

	r := &realtimeCombined{
		group:      "auth\x00" + collection + "\x00" + tenant,
		run:        c.readAuth,
		collection: collection,
		id:         id,
		tenant:     tenant,
	}
	c.do(r, single)
	if !r.answered {
		return record, err
	}
	if r.record == nil {
		return nil, sql.ErrNoRows
	}
	return r.record, nil
}

// realtimeMemberPredicate is the membership condition of an auth row: an active
// member of an active tenant. userID is the SQL expression of the id of the row.
func realtimeMemberPredicate(userID string) string {
	return "EXISTS (SELECT 1 FROM public._tenant_memberships m JOIN public._tenants t ON t.id = m.tenant_id " +
		"WHERE m.tenant_id = {:tenant} AND m.user_id = " + userID + " AND m.status = 'active' AND t.status = 'active')"
}

// readAuth reads the auth records of one collection and tenant. The requested ids
// are joined rather than listed, so that every request gets a record of its own,
// also when two of them ask for the same id.
func (c *realtimeCombiner) readAuth(batch []*realtimeCombined) error {
	collection, err := c.app.FindCachedCollectionByNameOrId(batch[0].collection)
	if err != nil {
		return err
	}

	params := dbx.Params{}
	values := make([]string, len(batch))
	for i, r := range batch {
		name := "want" + strconv.Itoa(i)
		params[name] = r.id
		values[i] = "({:" + name + "})"
	}

	query := c.app.RecordQuery(collection).
		From(collection.Name, "(VALUES "+strings.Join(values, ",")+") AS {{__rt_want}}([[id]])").
		AndWhere(dbx.NewExp("[["+collection.Name+".id]] = [[__rt_want.id]]", params))
	if tenant := batch[0].tenant; tenant != "" {
		query.AndWhere(dbx.NewExp(realtimeMemberPredicate("[[__rt_want.id]]"), dbx.Params{"tenant": tenant}))
	}

	records := []*core.Record{}
	if err := query.All(&records); err != nil {
		return err
	}

	byID := make(map[string][]*core.Record, len(records))
	for _, record := range records {
		byID[record.Id] = append(byID[record.Id], record)
	}
	for _, r := range batch {
		if found := byID[r.id]; len(found) > 0 {
			r.record, byID[r.id] = found[0], found[1:]
		}
		r.answered = true
	}
	return nil
}

// ruleRunner is the core.RequestInfo.RuleQueryRunner of the event, or nil.
func (c *realtimeCombiner) ruleRunner() func(*dbx.SelectQuery, any) error {
	if !c.enabled() {
		return nil
	}
	return c.runRule
}

// runRule is query.Row(result) of the rule check of one subscriber.
func (c *realtimeCombiner) runRule(query *dbx.SelectQuery, result any) (err error) {
	single := func() {
		err = query.Row(result)
	}

	switch result.(type) {
	case *int, *string:
	default:
		single()
		return err
	}
	built := query.Build()
	if ctx := built.Context(); built.LastError != nil || (ctx != nil && ctx.Err() != nil) {
		single()
		return err
	}

	r := &realtimeCombined{group: "rule", run: c.readRules, sql: built.SQL(), params: built.Params()}
	c.do(r, single)
	if !r.answered {
		return err
	}
	if !r.found {
		return sql.ErrNoRows
	}
	switch target := result.(type) {
	case *int:
		*target, err = strconv.Atoi(r.value)
	case *string:
		*target = r.value
	}
	return err
}

// realtimeParamPattern is the parameter placeholder of dbx.
var realtimeParamPattern = regexp.MustCompile(`\{:\w+\}`)

// realtimeRenameParams gives the parameters of one query their own names and adds
// them to target. No value is written into the statement.
func realtimeRenameParams(query string, params dbx.Params, prefix string, target dbx.Params) (string, error) {
	var err error
	renamed := realtimeParamPattern.ReplaceAllStringFunc(query, func(placeholder string) string {
		name := placeholder[2 : len(placeholder)-1]
		value, ok := params[name]
		if !ok {
			err = errors.New("missing query parameter " + name)
			return placeholder
		}
		target[prefix+name] = value
		return "{:" + prefix + name + "}"
	})
	return renamed, err
}

// readRules runs every rule query of the batch as its own complete select in one
// statement. A row "index:value" comes back only for the selects that found their
// record. It is built as a record query, so that it has the timeout and the lock
// retry of the single rule queries.
func (c *realtimeCombiner) readRules(batch []*realtimeCombined) error {
	params := dbx.Params{}
	selects := make([]string, len(batch))
	for i, r := range batch {
		index := strconv.Itoa(i)
		query, err := realtimeRenameParams(r.sql, r.params, "c"+index+"_", params)
		if err != nil {
			return err
		}
		selects[i] = "SELECT '" + index + ":' || [[q.v]]::text AS [[r]] FROM (" + query + ") AS {{q}}([[v]])"
	}

	var rows []string
	err := c.app.RecordQuery(c.collection).
		Select("[[__rt_rules.r]]").
		From("(" + strings.Join(selects, " UNION ALL ") + ") AS {{__rt_rules}}").
		Bind(params).
		Column(&rows)
	if err != nil {
		return err
	}

	for _, row := range rows {
		index, value, _ := strings.Cut(row, ":")
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(batch) {
			return errors.New("unexpected row of a combined rule statement")
		}
		batch[i].found, batch[i].value = true, value
	}
	for _, r := range batch {
		r.answered = true
	}
	return nil
}
