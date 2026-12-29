package apis

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the subscribers of one record event read their identity and check
// their rule with many small statements. The combiner of an event sends the reads
// that are waiting at the same time as one statement. Every subscriber keeps its
// own complete read and gets only its own answer: nothing is decided here, nothing
// is shared between subscribers and nothing outlives the event.
//
// A combined read gives no subscriber a less complete or usefully older answer
// than its own single read. A request is answered only by a statement that started
// after the request was made, so that a change committed before a check is always
// seen by it. A statement must return one row for each of its requests; any other
// result, and any error, is thrown away: each of its requests then runs its
// present single statement, with the present error handling.
//
// Identity and membership are checked again right before queueing; the rule and
// the content are not checked again. The recheck keeps its connection slot while
// it waits for a statement, so it never waits behind another subscriber's hook.
// For a single event, nothing except the recheck's statement lies between that
// check and queueing; in a batch of events, prepared messages wait for the other
// events' preparation as before.

const (
	// realtimeCombineStatements bounds the statements of one event that run at once.
	realtimeCombineStatements = 2
	// realtimeCombineSize bounds the requests of one combined statement.
	realtimeCombineSize = 32
	// realtimeCombineProbe bounds the rule checks of a statement until one of the
	// event showed that they are fast.
	realtimeCombineProbe = 2
	// The rule checks of an event aren't combined anymore once a statement takes
	// longer than one check alone by more than realtimeCombineSlow for each
	// further check, and by more than realtimeCombineNoise.
	realtimeCombineSlow  = 2 * time.Millisecond
	realtimeCombineNoise = 5 * time.Millisecond
	// realtimeCombineAge is how long an answer can wait for a connection slot.
	realtimeCombineAge = 50 * time.Millisecond

	realtimeRuleGroup = "rule"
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
	// budget is the connection budget of the fan-out that enabled the combiner,
	// shared with the other events of the same batch. A caller holds one of its
	// slots; prepare reads give it up while waiting for a statement, while
	// rechecks before queueing keep it.
	budget chan struct{}

	mu      sync.Mutex
	pending []*realtimeCombined
	running int
	// how long a single rule check of the event took, and what its combined
	// statements showed
	ruleAlone time.Duration
	ruleFast  bool
	ruleSlow  bool
}

// realtimeCombined is the read of one subscriber.
type realtimeCombined struct {
	// group separates the reads that one statement can't answer together.
	group string
	// run answers a whole batch with one statement. It marks the requests as
	// answered only if the statement succeeded.
	run func(batch []*realtimeCombined) error

	wake       chan struct{}
	holdsSlot  bool // true for the recheck before queueing, which keeps its slot
	leads      bool // the request has to run the next statement (caller holds a slot)
	retry      bool // a slotless waiter must retake its slot and join again
	answered   bool
	answeredAt time.Time

	// identity read
	collection, id, tenant string
	record                 *core.Record

	// snapshot read
	snapCol    *core.Collection
	snapExists bool
	snapValue  string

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
// holds a budget slot when calling do and still holds it when do returns.
//
// queueing is the check right before a message is queued. It keeps its budget
// slot while waiting for a running statement, so it never waits behind another
// subscriber's slow hook between its answer and queueing. Other reads give up
// their slot while waiting and discard a combined answer if the slot isn't
// regained within realtimeCombineAge.
func (c *realtimeCombiner) do(r *realtimeCombined, single func(), queueing bool) {
	r.holdsSlot = queueing
	held := true
	retake := func() {
		if !held {
			c.budget <- struct{}{}
			held = true
		}
	}
	defer retake() // also after a panic: the caller releases its slot

	// r.leads and r.retry of a queued request are written by next; read them only after the wake
	for c.join(r) {
		if !queueing {
			<-c.budget
			held = false
		}
		<-r.wake
		if !r.retry {
			break
		}
		retake()
	}
	if r.leads {
		defer c.next()
		retake()
		batch := c.take(r)
		start := time.Now()
		var batchErr error
		if len(batch) > 1 {
			batchErr = c.execute(batch)
		} else {
			single()
		}
		if r.group == realtimeRuleGroup && batchErr == nil {
			c.judge(len(batch), time.Since(start))
		}
		if len(batch) == 1 {
			return
		}
	}
	if r.answered && !held {
		retake()
		r.answered = time.Since(r.answeredAt) <= realtimeCombineAge
	}
	if !r.answered {
		retake()
		single()
	}
}

// statements bounds the statements of the event that run at once. Their callers
// keep their slots, so one slot stays for the requests that wait for them.
func (c *realtimeCombiner) statements() int {
	return max(1, min(realtimeCombineStatements, cap(c.budget)-1))
}

// join queues the request and returns true if it has to wait. Otherwise it may
// run the next statement, or, for a slow rule check, its single read.
func (c *realtimeCombiner) join(r *realtimeCombined) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	r.leads = false
	r.retry = false
	if r.group == realtimeRuleGroup && c.ruleSlow {
		return false
	}
	if c.running < c.statements() {
		c.running++
		r.leads = true
		return false
	}
	r.wake = make(chan struct{})
	c.pending = append(c.pending, r)
	return true
}

// take moves the waiting requests of the group of head into its batch. It is
// called right before the statement starts.
func (c *realtimeCombiner) take(head *realtimeCombined) []*realtimeCombined {
	c.mu.Lock()
	defer c.mu.Unlock()

	limit := realtimeCombineSize
	if head.group == realtimeRuleGroup && !c.ruleFast {
		limit = realtimeCombineProbe
	}
	batch := []*realtimeCombined{head}
	var rest []*realtimeCombined
	for _, r := range c.pending {
		if r.group == head.group && len(batch) < limit {
			batch = append(batch, r)
		} else {
			rest = append(rest, r)
		}
	}
	c.pending = rest
	return batch
}

// judge learns from a statement of n rule checks. Slow checks run one after
// another in a combined statement but at once on their own, so the waiting and
// the later ones of the event are read one by one.
func (c *realtimeCombiner) judge(n int, elapsed time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if n == 1 {
		if c.ruleAlone == 0 || elapsed < c.ruleAlone {
			c.ruleAlone = elapsed
		}
		return
	}
	further := n
	if c.ruleAlone > 0 {
		further = n - 1
	}
	if elapsed-c.ruleAlone <= max(realtimeCombineNoise, time.Duration(further)*realtimeCombineSlow) {
		c.ruleFast = true
		return
	}

	c.ruleSlow = true
	var rest []*realtimeCombined
	for _, r := range c.pending {
		if r.group == realtimeRuleGroup {
			close(r.wake) // without leading: it runs its single read
		} else {
			rest = append(rest, r)
		}
	}
	c.pending = rest
}

// execute runs the combined statement of the batch, its first request is the caller.
func (c *realtimeCombiner) execute(batch []*realtimeCombined) error {
	defer func() {
		// also after a panic: nobody may stay waiting
		for _, waiter := range batch[1:] {
			close(waiter.wake)
		}
	}()

	err := batch[0].run(batch)
	now := time.Now()
	for _, r := range batch {
		r.answeredAt = now
	}
	if err != nil {
		c.app.Logger().Debug("Combined realtime read failed, reading one by one", "error", err.Error())
	}
	return err
}

// next hands the statement slot to the oldest waiter that already holds a
// budget slot, so a running leader never waits behind another caller's hook.
// When only slotless waiters remain, running drops and the oldest is woken to
// retake a slot and join again.
func (c *realtimeCombiner) next() {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i, r := range c.pending {
		if r.holdsSlot {
			copy(c.pending[i:], c.pending[i+1:])
			c.pending[len(c.pending)-1] = nil
			c.pending = c.pending[:len(c.pending)-1]
			r.leads = true
			close(r.wake)
			return
		}
	}

	c.running--
	if len(c.pending) == 0 {
		return
	}

	head := c.pending[0]
	c.pending[0] = nil
	c.pending = c.pending[1:]
	head.retry = true
	close(head.wake)
}

// findAuth is app.FindRecordById of the auth record of one subscriber. tenant is
// set when filters require an active membership of it. For queueing, see do.
func (c *realtimeCombiner) findAuth(
	app core.App,
	collection, id, tenant string,
	filters []func(*dbx.SelectQuery) error,
	queueing bool,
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
	c.do(r, single, queueing)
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
// also when two of them ask for the same id. The left join returns one row for
// every request, an empty one if there is no record, which shows that the result
// is complete.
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

	on := "[[" + collection.Name + ".id]] = [[__rt_want.id]]"
	if tenant := batch[0].tenant; tenant != "" {
		params["tenant"] = tenant
		on += " AND " + realtimeMemberPredicate("[[__rt_want.id]]")
	}
	query := c.app.RecordQuery(collection).
		From("(VALUES "+strings.Join(values, ",")+") AS {{__rt_want}}([[id]])").
		LeftJoin(collection.Name, dbx.NewExp(on, params))

	records := []*core.Record{}
	if err := query.All(&records); err != nil {
		return err
	}
	if len(records) != len(batch) {
		return fmt.Errorf("combined identity statement returned %d rows for %d requests", len(records), len(batch))
	}

	byID := make(map[string][]*core.Record, len(records))
	for _, record := range records {
		if record.Id != "" {
			byID[record.Id] = append(byID[record.Id], record)
		}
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

	r := &realtimeCombined{group: realtimeRuleGroup, run: c.readRules, sql: built.SQL(), params: built.Params()}
	c.do(r, single, false)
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
// statement. It returns one row for every request, "index:value" if the select of
// the request found its record and "index" otherwise, which shows that the result
// is complete. It is built as a record query, so that it has the timeout and the
// lock retry of the single rule queries.
func (c *realtimeCombiner) readRules(batch []*realtimeCombined) error {
	params := dbx.Params{}
	selects := make([]string, len(batch))
	for i, r := range batch {
		index := strconv.Itoa(i)
		query, err := realtimeRenameParams(r.sql, r.params, "c"+index+"_", params)
		if err != nil {
			return err
		}
		selects[i] = "SELECT COALESCE((SELECT '" + index + ":' || [[q.v]]::text FROM (" + query +
			") AS {{q}}([[v]]) LIMIT 1), '" + index + "') AS [[r]]"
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
	// the result isn't checked for an error after its last row, so count it
	if len(rows) != len(batch) {
		return fmt.Errorf("combined rule statement returned %d rows for %d requests", len(rows), len(batch))
	}

	found, values := make([]bool, len(batch)), make([]string, len(batch))
	seen := make([]bool, len(batch))
	for _, row := range rows {
		index, value, ok := strings.Cut(row, ":")
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(batch) || seen[i] {
			return errors.New("unexpected row of a combined rule statement")
		}
		seen[i], found[i], values[i] = true, ok, value
	}
	for i, r := range batch {
		r.found, r.value, r.answered = found[i], values[i], true
	}
	return nil
}

// findSnapshot is realtimeStoredSnapshot of the current row of one event. Every
// caller still runs its own authorization, hooks, and content encoding.
func (c *realtimeCombiner) findSnapshot(
	app core.App,
	collection *core.Collection,
	id string,
) (snapshot string, exists bool, err error) {
	single := func() {
		snapshot, exists, err = realtimeStoredSnapshot(app, collection, id)
	}
	if !c.enabled() {
		single()
		return snapshot, exists, err
	}

	r := &realtimeCombined{
		group:   "snap\x00" + collection.Name + "\x00" + id,
		run:     c.readSnapshots,
		snapCol: collection,
		id:      id,
	}
	c.do(r, single, false)
	if !r.answered {
		return snapshot, exists, err
	}
	return r.snapValue, r.snapExists, nil
}

// readSnapshots loads the current JSONB snapshot once for every queued request
// waiting on the same collection and record id. All callers share only the raw
// database row snapshot fetched after they queued; each caller still runs its
// own authorization, hooks, and encoding. Uses a single non-sleeping read so the
// leader never holds a budget slot across retry sleeps.
func (c *realtimeCombiner) readSnapshots(batch []*realtimeCombined) error {
	snapshot, err := realtimeRecordSnapshot(c.app, batch[0].snapCol, batch[0].id)
	exists := true
	if errors.Is(err, sql.ErrNoRows) {
		snapshot, exists, err = "", false, nil
	} else if err != nil {
		return err
	}
	for _, r := range batch {
		r.snapValue = snapshot
		r.snapExists = exists
		r.answered = true
	}
	return nil
}
