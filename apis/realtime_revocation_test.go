package apis_test

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

const rvRule = "@request.auth.id != ''"

// rvAccounts creates an auth collection with the account "a" of the streams to
// revoke and returns it.
func rvAccounts(t *testing.T, app core.App) (*core.Collection, *core.Record) {
	t.Helper()
	col := core.NewAuthCollection("rv_accounts")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.SetEmail("a@example.com")
	record.SetPassword("password-1234567")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	return col, record
}

func rvToken(t *testing.T, app core.App, record *core.Record) string {
	t.Helper()
	fresh, err := app.FindRecordById(record.Collection().Name, record.Id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := fresh.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func rvChangePassword(t *testing.T, app core.App, record *core.Record) {
	t.Helper()
	fresh, err := app.FindRecordById(record.Collection().Name, record.Id)
	if err != nil {
		t.Fatal(err)
	}
	fresh.SetPassword("password-changed-123")
	if err := app.Save(fresh); err != nil {
		t.Fatal(err)
	}
}

// rvHold holds the first message of a stream in the send hook.
type rvHold struct {
	client  chan subscriptions.Client
	release chan struct{}
}

func rvHoldFirst(app core.App) *rvHold {
	hold := &rvHold{client: make(chan subscriptions.Client, 1), release: make(chan struct{})}
	var once sync.Once
	app.OnRealtimeMessageSend().BindFunc(func(e *core.RealtimeMessageEvent) error {
		if e.Message.Name != "PB_CONNECT" && strings.Contains(string(e.Message.Data), `"title":"held"`) {
			first := false
			once.Do(func() { first = true })
			if first {
				hold.client <- e.Client
				<-hold.release
			}
		}
		return e.Next()
	})
	return hold
}

func TestRealtimeRevocationClosesTheStream(t *testing.T) {
	revocations := []struct {
		name string
		// revoke returns whether a delivery is needed to observe it
		revoke func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool
	}{
		{"password change", func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool {
			rvChangePassword(t, app, record)
			return false
		}},
		{"record delete", func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool {
			if err := app.Delete(record); err != nil {
				t.Fatal(err)
			}
			return false
		}},
		{"collection secret change", func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool {
			col.AuthToken.Secret = strings.Repeat("s", 50)
			if err := app.Save(col); err != nil {
				t.Fatal(err)
			}
			return false
		}},
		{"collection delete", func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool {
			if err := app.Delete(col); err != nil {
				t.Fatal(err)
			}
			return false
		}},
		{"direct SQL", func(t *testing.T, app core.App, col *core.Collection, record *core.Record) bool {
			_, err := app.NonconcurrentDB().NewQuery(`UPDATE rv_accounts SET "tokenKey" = {:key} WHERE id = {:id}`).
				Bind(dbx.Params{"key": strings.Repeat("k", 50), "id": record.Id}).Execute()
			if err != nil {
				t.Fatal(err)
			}
			return true
		}},
	}

	for _, r := range revocations {
		for _, stalled := range []bool{false, true} {
			t.Run(r.name+"/stalled="+strconv.FormatBool(stalled), func(t *testing.T) {
				env := newRtxEnv(t)
				col, record := rvAccounts(t, env.app)
				hold := rvHoldFirst(env.app)
				other, _ := rtxToken(t, env.app, "users", time.Hour)
				unrelated := rtxStream(t, env.url, other, "", "rtx_public/*")
				stream := rtxStream(t, env.url, rvToken(t, env.app, record), "", "rtx_private/*")

				if stalled {
					rtSave(t, env.app, env.private, map[string]any{"title": "held"})
					var client subscriptions.Client
					select {
					case client = <-hold.client:
					case <-time.After(5 * time.Second):
						t.Fatal("no message")
					}
					// fill the queue, the held message is already taken from it
					for range subscriptions.DefaultChannelBufferSize - 1 {
						client.Send(subscriptions.Message{Name: "custom", Data: []byte(`{"title":"queued"}`)})
					}
				}

				if r.revoke(t, env.app, col, record) {
					rtSave(t, env.app, env.private, map[string]any{"title": "observed"})
				}
				if stalled {
					// let the delivery check of the SQL case run before the release
					time.Sleep(300 * time.Millisecond)
				}
				close(hold.release)

				rtxAssertClosed(t, "revoked", stream, time.Now().Add(3*time.Second))
				if events := stream.snapshot(); len(events) != 0 {
					t.Errorf("written after the revocation: %d events, first %v", len(events), events[0])
				}
				if code, body, _ := rtSubscribe(t, env.url, stream.clientID, "", "", "rtx_public/*"); code != http.StatusNotFound {
					t.Errorf("subscribe of a revoked client: %d %s", code, body)
				}

				rtSave(t, env.app, env.public, map[string]any{"title": "open"})
				rtxWaitTitle(t, unrelated, "open")
				rtxAssertOpen(t, "unrelated", unrelated)
			})
		}
	}
}

func TestRealtimeSameTokenUpdateAndOtherAccountsStayOpen(t *testing.T) {
	for _, nodes := range []int{1, 2} {
		t.Run(strconv.Itoa(nodes)+" nodes", func(t *testing.T) {
			all := rtNodes(t, nodes, nodes > 1)
			app, url := all[0].app, all[len(all)-1].url
			items := rtCollection(t, app, "rv_items", rvRule)
			col, record := rvAccounts(t, app)
			second := core.NewRecord(col)
			second.SetEmail("b@example.com")
			second.SetPassword("password-1234567")
			if err := app.Save(second); err != nil {
				t.Fatal(err)
			}

			revoked := rtxStream(t, url, rvToken(t, app, record), "", "rv_items/*")
			kept := rtxStream(t, url, rvToken(t, app, second), "", "rv_items/*")

			fresh, err := app.FindRecordById(col, record.Id)
			if err != nil {
				t.Fatal(err)
			}
			fresh.SetVerified(true)
			if err := app.Save(fresh); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond) // the notification of the other node
			rtxAssertOpen(t, "same token", revoked)
			rtSave(t, app, items, map[string]any{"title": "before"})
			rtxWaitTitle(t, revoked, "before")
			rtxWaitTitle(t, kept, "before")

			rvChangePassword(t, app, record)
			rtxAssertClosed(t, "revoked", revoked, time.Now().Add(3*time.Second))
			renewed := rtxStream(t, url, rvToken(t, app, record), "", "rv_items/*")
			rtSave(t, app, items, map[string]any{"title": "after"})
			rtxWaitTitle(t, kept, "after")
			rtxWaitTitle(t, renewed, "after")
			rtxAssertOpen(t, "other account", kept)
			rtxAssertOpen(t, "new token", renewed)
			if got := rtxTitles(revoked.snapshot()); got != "before;" {
				t.Errorf("revoked: unexpected events %q", got)
			}
		})
	}
}

func TestRealtimeReconnectAfterRevocationReplays(t *testing.T) {
	env := newRtxEnv(t)
	_, record := rvAccounts(t, env.app)
	stream := rtxStream(t, env.url, rvToken(t, env.app, record), "", "rtx_private/*")
	rtSave(t, env.app, env.private, map[string]any{"title": "seen"})
	seen := rtxWaitTitle(t, stream, "seen")
	if len(seen) != 1 {
		t.Fatalf("expected one event, got %v", seen)
	}
	rvChangePassword(t, env.app, record)
	rtxAssertClosed(t, "stream", stream, time.Now().Add(3*time.Second))
	rtSave(t, env.app, env.private, map[string]any{"title": "missed"})

	again := rtxStream(t, env.url, rvToken(t, env.app, record), seen[0].id, "rtx_private/*")
	if got := rtxTitles(rtxWaitTitle(t, again, "missed")); got != "missed;" {
		t.Errorf("unexpected replay %q", got)
	}
}

// A subscribe with the old token can bind it after the revocation: the next
// delivery must observe it. A subscribe with the new one must not be closed.
func TestRealtimeRevocationRacingSubscribe(t *testing.T) {
	env := newRtxEnv(t)
	_, record := rvAccounts(t, env.app)

	for i := range 20 {
		old := rtConnect(t, env.url, "")
		oldToken := rvToken(t, env.app, record)

		var oldStatus int
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			oldStatus, _, _ = rtSubscribe(t, env.url, old.clientID, oldToken, "", "rtx_private/*")
		}()
		if i%2 == 1 {
			time.Sleep(time.Duration(i) * 200 * time.Microsecond)
		}
		rvChangePassword(t, env.app, record)
		renewed := rtxStream(t, env.url, rvToken(t, env.app, record), "", "rtx_private/*")
		wg.Wait()

		title := "after" + strconv.Itoa(i)
		rtSave(t, env.app, env.private, map[string]any{"title": title})
		rtxWaitTitle(t, renewed, title)
		rtxAssertOpen(t, "new token", renewed)
		if oldStatus == http.StatusNoContent {
			rtxAssertClosed(t, "old token", old, time.Now().Add(3*time.Second))
		}
		if got := rtxTitles(old.snapshot()); strings.Contains(got, title) {
			t.Fatalf("round %d: the old session received %q", i, got)
		}
		old.cancel()
		renewed.cancel()
	}
}

// rvSecretChange changes the token secret of the collection with app.
func rvSecretChange(t *testing.T, app core.App, col *core.Collection) error {
	t.Helper()
	fresh, err := app.FindCollectionByNameOrId(col.Id)
	if err != nil {
		return err
	}
	fresh.AuthToken.Secret = strings.Repeat("s", 50)
	return app.Save(fresh)
}

// The old token is valid until the commit: a client that reconnects with it
// meanwhile is closed as well.
func TestRealtimeSecretChangeClosesAfterTheCommit(t *testing.T) {
	env := newRtxEnv(t)
	col, record := rvAccounts(t, env.app)
	token := rvToken(t, env.app, record)
	var stream *rtStream
	if err := env.app.RunInTransaction(func(txApp core.App) error {
		if err := rvSecretChange(t, txApp, col); err != nil {
			return err
		}
		stream = rtxStream(t, env.url, token, "", "rtx_private/*")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rtxAssertClosed(t, "old secret", stream, time.Now().Add(3*time.Second))
	rtSave(t, env.app, env.private, map[string]any{"title": "after"})
	if events := stream.snapshot(); len(events) != 0 {
		t.Errorf("received %v", rtxTitles(events))
	}
}

func TestRealtimeSecretChangeBeforeTheBinding(t *testing.T) {
	env := newRtxEnv(t)
	col, record := rvAccounts(t, env.app)
	token := rvToken(t, env.app, record)
	verified, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	env.app.OnRealtimeSubscribeRequest().BindFunc(func(e *core.RealtimeSubscribeRequestEvent) error {
		once.Do(func() {
			close(verified)
			<-release
		})
		return e.Next()
	})

	stream := rtConnect(t, env.url, "")
	status := make(chan int, 1)
	go func() {
		code, _, _ := rtSubscribe(t, env.url, stream.clientID, token, "", "rtx_private/*")
		status <- code
	}()
	select {
	case <-verified:
	case <-time.After(5 * time.Second):
		t.Fatal("no subscribe request")
	}
	if err := rvSecretChange(t, env.app, col); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-status

	rtSave(t, env.app, env.private, map[string]any{"title": "after"})
	rtxAssertClosed(t, "old secret", stream, time.Now().Add(3*time.Second))
	if events := stream.snapshot(); len(events) != 0 {
		t.Errorf("received %v", rtxTitles(events))
	}
}

func TestRealtimeRolledBackSecretChangeKeepsTheStream(t *testing.T) {
	env := newRtxEnv(t)
	col, record := rvAccounts(t, env.app)
	stream := rtxStream(t, env.url, rvToken(t, env.app, record), "", "rtx_private/*")

	rollback := errors.New("rollback")
	err := env.app.RunInTransaction(func(txApp core.App) error {
		if err := rvSecretChange(t, txApp, col); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	rtSave(t, env.app, env.private, map[string]any{"title": "kept"})
	rtxWaitTitle(t, stream, "kept")
	rtxAssertOpen(t, "rolled back", stream)
}

// Losing the membership of the bound tenant, or the suspension of that tenant,
// closes the stream at the next delivery check.
func TestRealtimeLostMembershipClosesTheStream(t *testing.T) {
	losses := map[string]func(app core.App, tenantId, userId string) error{
		"removed": func(app core.App, tenantId, userId string) error {
			return app.(*tests.TestApp).RemoveTenantMember(tenantId, userId)
		},
		"suspended tenant": func(app core.App, tenantId, userId string) error {
			return app.(*tests.TestApp).UpdateTenantStatus(tenantId, core.TenantStatusSuspended)
		},
	}

	for name, lose := range losses {
		t.Run(name, func(t *testing.T) {
			node := rtNodes(t, 1, false)[0]
			app := node.app
			col := rtCollection(t, app, "rv_tenant", "@request.auth.id != ''", &core.TextField{Name: core.TenantIdField})

			member := func(email, slug string) (string, *core.Record) {
				tenant, err := app.CreateTenant(slug, slug)
				if err != nil {
					t.Fatal(err)
				}
				user, err := app.FindAuthRecordByEmail("users", email)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := app.AddTenantMember(tenant.Id, user.Id, core.RoleMember); err != nil {
					t.Fatal(err)
				}
				return tenant.Id, user
			}
			tenantA, userA := member("test@example.com", "rv-a")
			tenantB, userB := member("test2@example.com", "rv-b")
			stream := func(user *core.Record, tenant string) *rtStream {
				s := rtConnect(t, node.url, "")
				if code, body, _ := rtSubscribe(t, node.url, s.clientID, rvToken(t, app, user), tenant, "rv_tenant/*"); code != http.StatusNoContent {
					t.Fatalf("subscribe: %d %s", code, body)
				}
				return s
			}

			hold := rvHoldFirst(app)
			revoked := stream(userA, tenantA)
			other := stream(userB, tenantB)
			unbound := stream(userB, "")

			rtSave(t, app, col, map[string]any{"title": "held", core.TenantIdField: tenantA})
			var client subscriptions.Client
			select {
			case client = <-hold.client:
			case <-time.After(5 * time.Second):
				t.Fatal("no message")
			}
			for range subscriptions.DefaultChannelBufferSize - 1 {
				client.Send(subscriptions.Message{Name: "custom", Data: []byte(`{"title":"queued"}`)})
			}

			if err := lose(app, tenantA, userA.Id); err != nil {
				t.Fatal(err)
			}
			rtSave(t, app, col, map[string]any{"title": "observed", core.TenantIdField: tenantA})
			time.Sleep(300 * time.Millisecond) // the delivery check
			close(hold.release)

			rtxAssertClosed(t, "lost membership", revoked, time.Now().Add(3*time.Second))
			if events := revoked.snapshot(); len(events) != 0 {
				t.Errorf("written after the loss: %v", rtxTitles(events))
			}
			rtSave(t, app, col, map[string]any{"title": "open", core.TenantIdField: tenantB})
			rtxWaitTitle(t, other, "open")
			rtxAssertOpen(t, "other tenant", other)
			rtxAssertOpen(t, "without a tenant", unbound)
		})
	}
}
