# A11 secondary certification report: PR 132

- Candidate commit: b6e73b2635a7155b4532c68b09683bc503d18f82
- Candidate tree: d3c24e8d31c91db309b18427b89e62e84c448f51
- Merge base: f819e3f04064e9a843ae5d1030c8138a0d73fd7c
- Agent: A11 (claude-opus-5-6), session a57285c2170ecb201, invoked 2026-12-28T06:00:25Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment.

## Scope

Third round. The record covers the whole pull request, 20 changed files. The first two rounds reviewed all of them, this one the changes
since 5c1a3f52: the query for the writing savepoint, two tests, and the text about copies in docs/COMPATIBILITY.md.

## Review

- Writing savepoint. The innermost query reads one table under an alias with qualified columns, and the outer ones see only its two
  results. No name of a collection or field can collide. The arithmetic is unchanged.
- Shared modifiers. One increment of a record and its copies is stored once in every order of the saves, with savepoints and rollbacks.
  Increments of others are kept, and only the row of the record is locked.
- Update rule. A save that applies a pending modifier of the request is checked on the locked row. The text now describes the limits.
- Replication. The leader waits only for the transactions of its batch and does not confirm events before they are stored.
- New tests. The names test and the test of a copy that is inserted again cover the corrected cases. No existing assertion was weakened.

## Tests

- go test ./apis, 45 selected tests: copies, names, savepoints, rollbacks, hooks, rules, dry submit (PostgreSQL 17 and 18): passed.
- own probe, a pair in collections with colliding field and collection names, in and outside of a transaction (PostgreSQL 17 and 18): passed.
- own probe, requests whose hook saves a copy before or after the request, in 14 collections named like aliases, columns and key words, with 16 lower case or 7 upper case field names of that kind; plain, batch, tenant and strict row level security requests (PostgreSQL 17 and 18): passed.
- own probe, a pair saved by a scoped role in four collections with colliding names (PostgreSQL 17 and 18): passed.
- own probe, duplicates of the record of the request, and dry submit in a transaction (PostgreSQL 17 and 18): passed.
- own probe, five hook patterns with copies and 12 concurrent requests with direct increments, in the same four variants: one increment per request, exact totals (PostgreSQL 17 and 18): passed.
- go vet of ./core and ./apis, gofmt, and the source hash of docs/COMPATIBILITY.md: passed.
- from the second round, on commit 5c1a3f52: 76 selected tests of ./core and all tests of ./forms (PostgreSQL 17 and 18): passed.
- from the first round, on commit c593dba0, the replication code is unchanged: visibility, cancellation, heartbeat and leader failover: passed.
- full suites on PostgreSQL 17 and 18: not run, not run locally; the required CI jobs were still running when this record was written.

## Findings

### S-132-6 (low, not mandatory, open): A copy that dropped one of two request modifiers can make the save of the request fail

The copy is saved first and stores one modifier. The save of the request applies the other one, and the rule is checked on the row that the copy changed, so the save can be refused. The merge base stores both. The refusal is visible, no value is written without a check, and it needs a hook that replaces a modified field together with a rule on the changed column. Skipping the check would store a sum that no rule has seen. docs/COMPATIBILITY.md now describes it.

### S-132-8 (low, not mandatory, open): Values that a later save writes without a pending modifier are not checked again

If a copy has stored the modifiers and another writer then changes the row so that the rule forbids the update, the save of the request writes its other columns. The merge base gives the same result when the copy was saved first, and a request without modifiers has the same window. docs/COMPATIBILITY.md says that the later saves are not checked.

### S-132-4 (low, not mandatory, open): A failed second save of a pair removes an uploaded file that the first save references

The merge base does the same. Backlog.

### S-132-5 (high, mandatory, resolved): A save of a copied record failed in a collection with a field named top or in a collection named t

Only the innermost query reads the table, with an alias and qualified columns. The reproduction and many other names store the value once.

### S-132-7 (low, not mandatory, resolved): A hook that restores the old value of a copy by hand removes the increment of the request

The increment is applied once and an explicit value that is written later is kept. This is the intended rule, and docs/COMPATIBILITY.md now says so.

### S-132-1 (high, mandatory, resolved): The increment of a request was lost if a hook first saved a duplicate of the record twice

Corrected in the second round. The reproduction passes on this commit.

### S-132-2 (medium, mandatory, resolved): RecordUpsert.DrySubmit in a transaction made the following save lose the increment

Corrected in the second round. The reproduction passes on this commit.

### S-132-3 (low, not mandatory, resolved): A duplicate that was saved twice got the increment of the request a second time

Corrected in the second round. The reproduction passes on this commit, and a new test covers a copy that is inserted again with the same id.

## Limitations

- The probes and tests ran without the race detector.
- The results of the first two rounds that are named above were reused for unchanged code and not repeated.
- A synchronous standby and a wrap of the 32 bit transaction ids were not set up.
- The agent certification check of the pull request cannot pass before both records are committed.

## Verdict

PASS

No mandatory finding is open. The three open findings are low: two are documented limits, one exists on the merge base. This covers only
the commit and tree named above, together with the required CI on both PostgreSQL versions. Merge, release and deployment remain owner
decisions.
