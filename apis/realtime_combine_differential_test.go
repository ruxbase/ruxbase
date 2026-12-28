package apis_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the same random events, delivered once with the reads of an event
// combined and once one by one, give every subscriber the same messages.

const combineSteps = 45

type combineScript struct {
	*combineWorld
	rand                                      *rand.Rand
	items, docs, grants, posts, comments, ten *core.Collection
	userList                                  []*core.Record
	tenants                                   []string
	live                                      map[string][]string // record ids by collection
	next                                      int
}

func (s *combineScript) newID() string {
	s.next++
	return fmt.Sprintf("cmbrec%09d", s.next)
}

func (s *combineScript) create(col *core.Collection, values map[string]any) string {
	record := core.NewRecord(col)
	record.Id = s.newID()
	record.Load(values)
	s.save(record)
	s.live[col.Name] = append(s.live[col.Name], record.Id)
	return record.Id
}

func (s *combineScript) pick(values ...string) string {
	return values[s.rand.IntN(len(values))]
}

func (s *combineScript) pickRecord(col *core.Collection) *core.Record {
	ids := s.live[col.Name]
	if len(ids) == 0 {
		return nil
	}
	record, err := s.app.FindRecordById(col, ids[s.rand.IntN(len(ids))])
	if err != nil {
		s.t.Fatal(err)
	}
	return record
}

func (s *combineScript) update(col *core.Collection, values map[string]any) {
	if record := s.pickRecord(col); record != nil {
		record.Load(values)
		s.save(record)
	}
}

func (s *combineScript) item() map[string]any {
	return map[string]any{
		"aud":   s.pick("all", "red", "blue", "pub"),
		"title": s.pick("a", "b", "c"),
		"num":   s.rand.IntN(8),
		"owner": s.userList[s.rand.IntN(len(s.userList))].Id,
	}
}

func (s *combineScript) step() {
	switch s.rand.IntN(12) {
	case 0, 1:
		s.create(s.items, s.item())
	case 2:
		s.update(s.items, s.item())
	case 3:
		if record := s.pickRecord(s.items); record != nil {
			if err := s.app.Delete(record); err != nil {
				s.t.Fatal(err)
			}
			s.live[s.items.Name] = slices.DeleteFunc(s.live[s.items.Name], func(id string) bool { return id == record.Id })
		}
	case 4:
		s.create(s.docs, map[string]any{"tag": s.pick("x", "y")})
	case 5:
		user := s.userList[s.rand.IntN(len(s.userList))]
		s.create(s.grants, map[string]any{"user": user.Id, "tag": s.pick("x", "y")})
		s.update(s.docs, map[string]any{"tag": s.pick("x", "y")})
	case 6:
		post := s.create(s.posts, map[string]any{"title": "p"})
		s.settle()
		s.create(s.comments, map[string]any{"post": post, "author": s.userList[s.rand.IntN(len(s.userList))].Id})
		s.settle()
		s.update(s.posts, map[string]any{"title": s.pick("q", "r")})
	case 7:
		s.create(s.ten, map[string]any{core.TenantIdField: s.pick(s.tenants...), "title": s.pick("a", "b")})
	case 8:
		s.update(s.ten, map[string]any{core.TenantIdField: s.pick(s.tenants...), "title": s.pick("a", "b")})
	case 9:
		user, err := s.app.FindRecordById(s.users, s.userList[s.rand.IntN(len(s.userList))].Id)
		if err != nil {
			s.t.Fatal(err)
		}
		user.Set("team", s.pick("red", "blue"))
		s.save(user)
	case 10:
		s.exec("UPDATE _tenant_memberships SET status = {:status} WHERE user_id = {:user}", dbx.Params{
			"status": s.pick("active", "active", "suspended"),
			"user":   s.userList[s.rand.IntN(len(s.userList))].Id,
		})
		s.create(s.ten, map[string]any{core.TenantIdField: s.pick(s.tenants...), "title": "m"})
	case 11:
		s.update(s.items, map[string]any{"title": s.pick("d", "e")})
	}
}

func newCombineScript(t *testing.T, seed uint64) *combineScript {
	t.Helper()
	w := newCombineWorld(t)
	s := &combineScript{combineWorld: w, rand: rand.New(rand.NewPCG(seed, 7)), live: map[string][]string{}}

	s.items = w.collection("cmb_items",
		"@request.auth.id != '' && (aud = 'all' || aud = @request.auth.team) || @request.auth.role = 'admin' || aud = 'pub' && @request.query.pub = 'yes' || aud = @request.headers.x_team",
		&core.TextField{Name: "aud"}, &core.TextField{Name: "title"}, &core.TextField{Name: "secret", Hidden: true},
		&core.NumberField{Name: "num"}, &core.RelationField{Name: "owner", CollectionId: w.users.Id, MaxSelect: 1})
	s.grants = w.collection("cmb_grants", "-",
		&core.RelationField{Name: "user", CollectionId: w.users.Id, MaxSelect: 1}, &core.TextField{Name: "tag"})
	s.docs = w.collection("cmb_docs",
		"@request.auth.id != '' && @collection.cmb_grants.user ?= @request.auth.id && @collection.cmb_grants.tag ?= tag",
		&core.TextField{Name: "tag"})
	s.posts = w.collection("cmb_posts", "-", &core.TextField{Name: "title"})
	s.comments = w.collection("cmb_comments", "-",
		&core.RelationField{Name: "post", CollectionId: s.posts.Id, MaxSelect: 1},
		&core.RelationField{Name: "author", CollectionId: w.users.Id, MaxSelect: 1})
	backRelation := "cmb_comments_via_post.author ?= @request.auth.id"
	s.posts.ListRule, s.posts.ViewRule = &backRelation, &backRelation
	w.save(s.posts)
	s.ten = core.NewBaseCollection("cmb_tenant")
	s.ten.TenantScoped = true
	member := "@request.auth.id != ''"
	s.ten.ListRule, s.ten.ViewRule = &member, &member
	s.ten.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"})
	w.save(s.ten)

	w.app.OnRecordEnrich(s.items.Name).BindFunc(func(e *core.RecordEnrichEvent) error {
		if e.RequestInfo.RuleQueryRunner != nil {
			return fmt.Errorf("the rule query runner reached an enrich hook")
		}
		e.Record.WithCustomData(true)
		if e.RequestInfo.Auth != nil {
			e.Record.Set("viewer", e.RequestInfo.Auth.Id)
			if e.RequestInfo.Auth.GetString("role") == "admin" {
				e.Record.Unhide("secret")
			}
		}
		return e.Next()
	})

	s.subscribers(t)
	return s
}

func (s *combineScript) subscribers(t *testing.T) {
	t.Helper()
	tenantA, err := s.app.CreateTenant("Combine A", "combine-a")
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := s.app.CreateTenant("Combine B", "combine-b")
	if err != nil {
		t.Fatal(err)
	}
	s.tenants = []string{tenantA.Id, tenantB.Id}
	s.replace = strings.NewReplacer(tenantA.Id, "TENANT_A", tenantB.Id, "TENANT_B")

	profiles := []struct {
		team, role string
		tenants    []string
		bound      string
	}{
		{"red", "admin", []string{tenantA.Id}, ""},
		{"blue", "", []string{tenantA.Id}, tenantA.Id},
		{"red", "", []string{tenantB.Id}, tenantB.Id},
		{"blue", "", []string{tenantA.Id}, ""},
		{"red", "", nil, ""},
		{"blue", "", []string{tenantA.Id, tenantB.Id}, ""},
	}
	topics := []string{"cmb_items/*", "cmb_docs/*", "cmb_posts/*", "cmb_tenant/*", "users/*"}
	for i, p := range profiles {
		user := s.user(i, map[string]any{"team": p.team, "role": p.role, "emailVisibility": i == 4})
		for _, tenant := range p.tenants {
			if _, err := s.app.AddTenantMember(tenant, user.Id, core.RoleMember); err != nil {
				t.Fatal(err)
			}
		}
		s.userList = append(s.userList, user)
		s.add(fmt.Sprintf("u%d", i), user, p.bound, topics...)
	}
	s.exec("UPDATE _tenant_memberships SET status = 'suspended' WHERE user_id = {:user}", dbx.Params{"user": s.userList[3].Id})

	super, err := s.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	s.replace = strings.NewReplacer(tenantA.Id, "TENANT_A", tenantB.Id, "TENANT_B", super.Id, "SUPERUSER")
	s.add("super", super, "", topics...)

	items := "cmb_items/*"
	s.add("guest", nil, "", topics...)
	s.add("guest-query", nil, "", combineSubscription(items, map[string]string{"pub": "yes"}, nil))
	s.add("guest-header", nil, "", combineSubscription(items, nil, map[string]string{"x-team": "red"}))
	s.add("u1-second", s.userList[1], "", items)
	filtered := func(name string, user int, query map[string]string) {
		s.add(name, s.userList[user], "", combineSubscription(items, query, nil))
	}
	filtered("filter", 0, map[string]string{"filter": "num > 3"})
	filtered("filter-invalid", 1, map[string]string{"filter": "((("})
	filtered("filter-error", 0, map[string]string{"filter": "num = 'abc'"})
	filtered("fields", 2, map[string]string{"fields": "id,title"})
	filtered("expand", 0, map[string]string{"expand": "owner"})
	s.add("view", s.userList[1], "", "cmb_items/cmbrec000000001")
}

func runCombineScript(t *testing.T, seed uint64, disabled bool) map[string][]string {
	t.Helper()
	restore := apis.SetRealtimeCombineDisabled(disabled)
	defer restore()

	s := newCombineScript(t, seed)
	s.create(s.items, map[string]any{"aud": "all", "title": "a", "num": 5, "owner": s.userList[2].Id, "secret": "s"})
	s.settle()
	for range combineSteps {
		s.step()
		s.settle()
	}

	combinedAuth, combinedRules, _, _ := s.statements.counts()
	if disabled && combinedAuth+combinedRules > 0 {
		t.Fatalf("the present path ran %d combined statements", combinedAuth+combinedRules)
	}
	if !disabled && (combinedAuth == 0 || combinedRules == 0) {
		t.Fatalf("nothing was combined: %d identity and %d rule statements", combinedAuth, combinedRules)
	}

	transcripts := map[string][]string{}
	for name, c := range s.clients {
		transcripts[name] = c.received()
	}
	return transcripts
}

func TestRealtimeCombinedReadsDeliverAsSingleReads(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			present := runCombineScript(t, seed, true)
			combined := runCombineScript(t, seed, false)

			total := 0
			for name, expected := range present {
				total += len(expected)
				if got := combined[name]; !slices.Equal(got, expected) {
					i := 0
					for i < len(got) && i < len(expected) && got[i] == expected[i] {
						i++
					}
					t.Errorf("%s: %d messages instead of %d, first difference at %d\ncombined: %v\nsingle:   %v",
						name, len(got), len(expected), i, got[i:min(i+2, len(got))], expected[i:min(i+2, len(expected))])
				}
			}
			t.Logf("seed %d: %d messages of %d subscribers", seed, total, len(present))
			if total < 100 || len(present["u1"]) == 0 || len(present["super"]) <= len(present["guest"]) {
				t.Fatalf("the script delivered too little to prove anything: %d", total)
			}
		})
	}
}
