package core_test

// ruxbase: random save orders of an auth record and its copies with other
// writers and rollbacks: a replaced credential never returns, the email and
// verified state are a pair that somebody stored, own unstored changes are
// stored.

import (
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

type accountPair struct {
	email    string
	verified bool
}

// accountState is what the row had.
type accountState struct {
	password, email string
	passwords       []string // the ones that were stored, the current one last
	emails          []string
	pairs           map[accountPair]bool // the ones that somebody stored
	stored          map[int]bool         // the changes that were stored
	known           map[int]knowledge    // by instance
}

// knowledge is the address that an instance has last read or stored.
type knowledge struct {
	email string
	at    int // the number of addresses that were stored until then
}

// knows reports whether the instance knows the current address: nobody has
// stored another one since its last read or write.
func (s accountState) knows(i int) bool {
	k, ok := s.known[i]
	return ok && k.email == s.email &&
		!slices.ContainsFunc(s.emails[k.at:], func(email string) bool { return email != k.email })
}

func (s accountState) clone() accountState {
	return accountState{
		s.password, s.email, slices.Clone(s.passwords), slices.Clone(s.emails), maps.Clone(s.pairs), maps.Clone(s.stored),
		maps.Clone(s.known),
	}
}

type accountChange struct {
	id    int
	value string
}

type accountInstance struct {
	record          *core.Record
	password, email accountChange
}

type accountModel struct {
	t         *testing.T
	f         *identityFixture
	rnd       *rand.Rand
	id        string
	kind      string
	state     accountState
	instances []*accountInstance
	ids       int
	log       []string
}

func (m *accountModel) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *accountModel) failf(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("%s: %s\n%q", m.kind, fmt.Sprintf(format, args...), m.log)
}

// observe reads the row and checks that no replaced credential returned.
func (m *accountModel) observe(app core.App) {
	m.t.Helper()
	r, err := app.FindRecordById("users", m.id)
	m.f.must(err)
	s := &m.state
	password := ""
	for _, p := range s.passwords {
		if r.ValidatePassword(p) {
			password = p
		}
	}
	if password != s.password {
		m.failf("the replaced password %q returned (current %q)", password, s.password)
	}
	if r.Email() != s.email {
		m.failf("the stored email is %q, expected %q", r.Email(), s.email)
	}
	if !s.pairs[accountPair{r.Email(), r.Verified()}] {
		m.failf("nobody stored %q verified=%v", r.Email(), r.Verified())
	}
}

func (m *accountModel) stored(password, email string) {
	s := &m.state
	if password != "" {
		s.password, s.passwords = password, append(s.passwords, password)
	}
	if email != "" {
		s.email, s.emails = email, append(s.emails, email)
	}
}

func (m *accountModel) save(app core.App, i int) {
	m.t.Helper()
	in := m.instances[i]
	m.logf("save %d", i)
	verified := in.record.Verified()
	address := in.record.Email()
	err := app.Save(in.record)
	if errors.Is(err, core.ErrRecordChanged) && (m.kind == "guarded" || m.kind == "both") {
		m.logf("refused")
		return
	}
	if err != nil {
		m.failf("%v", err)
	}
	// the pair that this save could have stored
	m.state.pairs[accountPair{address, verified}] = true
	password, email := "", ""
	// an address that was stored before, by anyone, is stored again; it can be
	// left out only if the instance doesn't know the current one
	if !m.state.stored[in.email.id] && !m.state.knows(i) && slices.Contains(m.state.emails, in.email.value) {
		row, err := app.FindRecordById("users", m.id)
		m.f.must(err)
		if row.Email() != in.email.value {
			in = &accountInstance{record: in.record, password: in.password}
		}
	}
	if in.password.id != 0 && !m.state.stored[in.password.id] {
		password, m.state.stored[in.password.id] = in.password.value, true
	}
	if in.email.id != 0 && !m.state.stored[in.email.id] {
		email, m.state.stored[in.email.id] = in.email.value, true
	}
	m.stored(password, email)
	if email != "" {
		m.state.known[i] = knowledge{email, len(m.state.emails)}
	}
	m.observe(app)
	if in.record.Verified() && !m.state.pairs[accountPair{in.record.Email(), true}] {
		m.failf("the instance %d shows %q as verified", i, in.record.Email())
	}
}

// copy clones an instance, which keeps what it knows.
func (m *accountModel) copy(i int) {
	c := *m.instances[i]
	c.record = c.record.Clone()
	if k, ok := m.state.known[i]; ok {
		m.state.known[len(m.instances)] = k
	}
	m.instances = append(m.instances, &c)
	m.logf("copy %d -> %d", i, len(m.instances)-1)
}

// saveName saves another column of an instance.
func (m *accountModel) saveName(app core.App, i int) {
	m.t.Helper()
	m.ids++
	m.instances[i].record.Set("name", fmt.Sprintf("name%d", m.ids))
	m.logf("name %d", i)
	m.save(app, i)
}

// saveWithCopy copies an instance, saves it and then another column of the
// copy, and sets an earlier address.
func (m *accountModel) saveWithCopy(app core.App, i int) {
	m.t.Helper()
	if len(m.instances) >= 4 {
		return
	}
	m.copy(i)
	m.save(app, i)
	m.saveName(app, len(m.instances)-1)
	m.setEarlier(i)
	m.save(app, i)
}

// setEarlier sets an address that was stored before, the original one too.
func (m *accountModel) setEarlier(i int) {
	in := m.instances[i]
	email := m.state.emails[m.rnd.Intn(len(m.state.emails))]
	if email == in.record.Email() {
		return
	}
	m.ids++
	in.email = accountChange{id: m.ids, value: email}
	in.record.SetEmail(email)
	in.record.SetVerified(false)
	m.logf("email again %d %s", i, email)
}

// other changes the account through another instance.
func (m *accountModel) other(app core.App) {
	m.t.Helper()
	m.ids++
	o, err := app.FindRecordById("users", m.id)
	m.f.must(err)
	password, email := "", ""
	switch m.rnd.Intn(3) {
	case 0:
		password = fmt.Sprintf("Other!password-%d", m.ids)
		o.SetPassword(password)
	case 1:
		email = fmt.Sprintf("other%d@example.com", m.ids)
		o.SetEmail(email)
		o.SetVerified(m.rnd.Intn(2) == 0)
	default:
		o.SetVerified(!o.Verified())
	}
	m.logf("other %q %q verified=%v", password, email, o.Verified())
	m.state.pairs[accountPair{o.Email(), o.Verified()}] = true
	m.f.must(app.Save(o))
	m.stored(password, email)
}

func (m *accountModel) step(app core.App, depth int) {
	m.t.Helper()
	i := m.rnd.Intn(len(m.instances))
	in := m.instances[i]
	switch m.rnd.Intn(13) {
	case 0:
		m.ids++
		in.password = accountChange{id: m.ids, value: fmt.Sprintf("Own!password-%d", m.ids)}
		in.record.SetPassword(in.password.value)
		m.logf("password %d %s", i, in.password.value)
	case 1:
		m.ids++
		in.email = accountChange{id: m.ids, value: fmt.Sprintf("own%d@example.com", m.ids)}
		in.record.SetEmail(in.email.value)
		in.record.SetVerified(false)
		m.logf("email %d %s", i, in.email.value)
	case 2:
		if len(m.instances) >= 4 {
			return
		}
		m.copy(i)
	case 3, 4, 5:
		m.save(app, i)
	case 6:
		m.other(app)
	case 7:
		m.setEarlier(i)
	case 8:
		m.saveName(app, i)
	case 9:
		m.saveWithCopy(app, i)
	default:
		if depth == 2 {
			return
		}
		before := m.state.clone()
		m.logf("begin")
		rolledBack := randomTx(m.t, m.rnd, app, func(tx core.App) {
			for range 1 + m.rnd.Intn(4) {
				m.step(tx, depth+1)
			}
		})
		m.logf("end rolled back %v", rolledBack)
		if rolledBack {
			m.state = before
		}
	}
}

func TestRecordSaveModelCredentials(t *testing.T) {
	f := newIdentityFixture(t, "users")
	f.grantScoped()
	// cheap hashes, the sequences are what is tested
	users, err := f.app.FindCollectionByNameOrId("users")
	f.must(err)
	users.Fields.GetByName(core.FieldNamePassword).(*core.PasswordField).Cost = 4
	f.must(f.app.Save(users))
	original := f.load()
	id := original.Id
	kinds := []string{"plain", "armed", "guarded", "both"}
	for seed := range modelRuns(t, 24) {
		rnd := rand.New(rand.NewSource(int64(seed)))
		email := fmt.Sprintf("seed%d@example.com", seed)
		password := fmt.Sprintf("Seed!password-%d", seed)
		reset, err := f.app.FindRecordById("users", id)
		f.must(err)
		reset.SetEmail(email)
		reset.SetPassword(password)
		reset.SetVerified(false)
		f.must(f.app.Save(reset))

		m := &accountModel{t: t, f: f, rnd: rnd, id: id, kind: kinds[seed%len(kinds)]}
		m.state = accountState{
			password: password, email: email, passwords: []string{password}, emails: []string{email},
			pairs: map[accountPair]bool{{email, false}: true}, stored: map[int]bool{},
			known: map[int]knowledge{0: {email, 1}},
		}
		r, err := f.app.FindRecordById("users", id)
		f.must(err)
		loadedKinds[m.kind](r)
		m.instances = []*accountInstance{{record: r}}
		scoped := seed%3 == 2
		m.logf("seed %d scoped %v", seed, scoped)
		for range 9 {
			if !scoped {
				m.step(f.app, 0)
			} else {
				before := m.state.clone()
				rolledBack := rnd.Intn(4) == 0
				m.logf("scoped begin")
				err := core.RunInScopedTransaction(f.app, core.TransactionScope{Role: core.RLSAuthenticatedRole}, func(tx core.App) error {
					i := rnd.Intn(len(m.instances))
					in := m.instances[i]
					switch rnd.Intn(5) {
					case 0:
						m.ids++
						in.password = accountChange{id: m.ids, value: fmt.Sprintf("Own!password-%d", m.ids)}
						in.record.SetPassword(in.password.value)
						m.logf("password %d %s", i, in.password.value)
					case 1:
						m.ids++
						in.email = accountChange{id: m.ids, value: fmt.Sprintf("own%d@example.com", m.ids)}
						in.record.SetEmail(in.email.value)
						in.record.SetVerified(false)
						m.logf("email %d %s", i, in.email.value)
					case 3:
						m.setEarlier(i)
					case 2:
						if len(m.instances) < 4 {
							m.copy(i)
						}
					}
					m.save(tx, rnd.Intn(len(m.instances)))
					if rnd.Intn(2) == 0 {
						m.saveName(tx, rnd.Intn(len(m.instances)))
						m.save(tx, rnd.Intn(len(m.instances)))
					}
					if rolledBack {
						return errAbort
					}
					return nil
				})
				if (err != nil) != rolledBack {
					m.failf("%v", err)
				}
				m.logf("scoped end rolled back %v", rolledBack)
				if rolledBack {
					m.state = before
				} else if rnd.Intn(3) == 0 {
					m.other(f.app)
				}
			}
			m.observe(f.app)
		}
	}
}
