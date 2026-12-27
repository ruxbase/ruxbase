package apis_test

import (
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// The "exp" claim has a one second precision, so a token of this duration is
// valid for at least 2 seconds.
const rtxShort = 3 * time.Second

type rtxEnv struct {
	app     core.App
	url     string
	private *core.Collection
	public  *core.Collection
}

func newRtxEnv(t *testing.T) *rtxEnv {
	t.Helper()
	node := rtNodes(t, 1, false)[0]
	return &rtxEnv{
		app:     node.app,
		url:     node.url,
		private: rtCollection(t, node.app, "rtx_private", "@request.auth.id != ''"),
		public:  rtCollection(t, node.app, "rtx_public", ""),
	}
}

// rtxToken returns a token of the fixture account and the time when it expires.
func rtxToken(t *testing.T, app core.App, collection string, duration time.Duration) (string, time.Time) {
	t.Helper()
	record, err := app.FindAuthRecordByEmail(collection, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Unix(time.Now().Add(duration).Unix(), 0)
	token, err := record.NewStaticAuthToken(duration)
	if err != nil {
		t.Fatal(err)
	}
	return token, expiry
}

func rtxStream(t *testing.T, base, token, lastEventID string, subs ...string) *rtStream {
	t.Helper()
	stream := rtConnect(t, base, lastEventID)
	rtxSubscribe(t, base, stream, token, subs...)
	return stream
}

func rtxSubscribe(t *testing.T, base string, stream *rtStream, token string, subs ...string) {
	t.Helper()
	if code, body, _ := rtSubscribe(t, base, stream.clientID, token, "", subs...); code != http.StatusNoContent {
		t.Fatalf("subscribe: %d %s", code, body)
	}
}

func rtxAssertClosed(t *testing.T, name string, stream *rtStream, deadline time.Time) {
	t.Helper()
	select {
	case <-stream.done:
	case <-time.After(time.Until(deadline)):
		t.Errorf("%s: the stream is still open", name)
	}
}

func rtxAssertOpen(t *testing.T, name string, stream *rtStream) {
	t.Helper()
	select {
	case <-stream.done:
		t.Errorf("%s: the stream was closed", name)
	default:
	}
}

func rtxTitles(events []rtEvent) string {
	var out strings.Builder
	for _, event := range events {
		if _, rest, ok := strings.Cut(event.data, `"title":"`); ok {
			title, _, _ := strings.Cut(rest, `"`)
			out.WriteString(title + ";")
		}
	}
	return out.String()
}

func rtxWaitTitle(t *testing.T, stream *rtStream, title string) []rtEvent {
	t.Helper()
	return stream.waitFor(t, 5*time.Second, func(events []rtEvent) bool {
		return strings.Contains(rtxTitles(events), title+";")
	})
}

func TestRealtimeStreamDoesNotOutliveItsToken(t *testing.T) {
	env := newRtxEnv(t)
	long, _ := rtxToken(t, env.app, "users", time.Hour)
	short, expiry := rtxToken(t, env.app, "users", rtxShort)
	superuser, superuserExpiry := rtxToken(t, env.app, core.CollectionNameSuperusers, rtxShort)
	private, public := "rtx_private/*", "rtx_public/*"

	idle := rtxStream(t, env.url, short, "", private)
	admin := rtxStream(t, env.url, superuser, "", private)
	guest := rtxStream(t, env.url, "", "", public)
	refreshed := rtxStream(t, env.url, short, "", private)
	rtxSubscribe(t, env.url, refreshed, long, private)
	shortened := rtxStream(t, env.url, long, "", private)
	rtxSubscribe(t, env.url, shortened, short, private)

	// an update of the account keeps the expiry of its connections
	user, err := env.app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	user.Set("name", "renamed")
	if err := env.app.Save(user); err != nil {
		t.Fatal(err)
	}

	rtSave(t, env.app, env.private, map[string]any{"title": "before"})
	for _, stream := range []*rtStream{idle, admin, refreshed, shortened} {
		if got := rtxTitles(rtxWaitTitle(t, stream, "before")); got != "before;" {
			t.Fatalf("expected the event before the expiry, got %q", got)
		}
	}
	rtxAssertOpen(t, "idle before the expiry", idle)

	// an idle stream closes at the expiry, without any event
	rtxAssertClosed(t, "idle", idle, expiry.Add(2*time.Second))
	if time.Now().Before(expiry) {
		t.Errorf("closed %v before the expiry", time.Until(expiry))
	}
	rtxAssertClosed(t, "superuser", admin, superuserExpiry.Add(2*time.Second))
	rtxAssertClosed(t, "shortened", shortened, expiry.Add(2*time.Second))

	rtSave(t, env.app, env.private, map[string]any{"title": "after"})
	rtSave(t, env.app, env.public, map[string]any{"title": "open"})
	rtxWaitTitle(t, refreshed, "after")
	rtxWaitTitle(t, guest, "open")
	rtxAssertOpen(t, "refreshed", refreshed)
	rtxAssertOpen(t, "guest", guest)

	for name, stream := range map[string]*rtStream{"idle": idle, "admin": admin, "shortened": shortened} {
		if got := rtxTitles(stream.snapshot()); got != "before;" {
			t.Errorf("%s: unexpected events %q", name, got)
		}
	}
	if got := rtxTitles(refreshed.snapshot()); got != "before;after;" {
		t.Errorf("refreshed: unexpected events %q", got)
	}
}

func TestRealtimeQueuedMessagesAreNotWrittenAfterTheExpiry(t *testing.T) {
	env := newRtxEnv(t)
	token, expiry := rtxToken(t, env.app, "users", rtxShort)

	var once sync.Once
	var client subscriptions.Client
	held := make(chan struct{})
	env.app.OnRealtimeMessageSend().Bind(&hook.Handler[*core.RealtimeMessageEvent]{
		Func: func(e *core.RealtimeMessageEvent) error {
			if e.Message.Name != "PB_CONNECT" {
				once.Do(func() {
					client = e.Client
					close(held)
					time.Sleep(time.Until(expiry.Add(200 * time.Millisecond)))
				})
			}
			return e.Next()
		},
	})

	stream := rtxStream(t, env.url, token, "", "rtx_private/*")
	for _, title := range []string{"first", "second", "third"} {
		rtSave(t, env.app, env.private, map[string]any{"title": title})
	}
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
	client.Send(subscriptions.Message{Name: "custom", Data: []byte(`{"title":"custom"}`)})

	rtxAssertClosed(t, "stream", stream, expiry.Add(3*time.Second))
	if events := stream.snapshot(); len(events) != 0 {
		t.Errorf("written after the expiry: %v", events)
	}
}

// The queued messages of a client keep their expiry when its account changes.
func TestRealtimeStreamExpiryAfterAccountChange(t *testing.T) {
	cases := []struct {
		name        string
		resubscribe string // "", "guest" or "other account"
		pastExpiry  bool
		want        string
	}{
		{"past the expiry", "", true, ""},
		{"subscribed as guest", "guest", true, ""},
		{"subscribed as another account", "other account", true, ""},
		{"before the expiry", "", false, "a;b;c;"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			env := newRtxEnv(t)
			token, expiry := rtxToken(t, env.app, "users", 4*time.Second)

			var once sync.Once
			var client subscriptions.Client
			held, release := make(chan struct{}), make(chan struct{})
			env.app.OnRealtimeMessageSend().BindFunc(func(e *core.RealtimeMessageEvent) error {
				if e.Message.Name != "PB_CONNECT" {
					once.Do(func() {
						client = e.Client
						close(held)
						<-release
					})
				}
				return e.Next()
			})

			stream := rtxStream(t, env.url, token, "", "rtx_private/*")
			for _, title := range []string{"a", "b", "c"} {
				rtSave(t, env.app, env.private, map[string]any{"title": title})
			}
			select {
			case <-held:
			case <-time.After(5 * time.Second):
				t.Fatal("no message")
			}

			user, err := env.app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			user.SetPassword("changed-password-123")
			if err := env.app.Save(user); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if auth, _ := client.Get(apis.RealtimeClientAuthKey).(*core.Record); auth == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the auth state was not unset")
				}
			}

			switch c.resubscribe {
			case "guest":
				rtxSubscribe(t, env.url, stream, "", "rtx_private/*")
			case "other account":
				other, err := env.app.FindAuthRecordByEmail("users", "test2@example.com")
				if err != nil {
					t.Fatal(err)
				}
				otherToken, err := other.NewStaticAuthToken(time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				rtxSubscribe(t, env.url, stream, otherToken, "rtx_private/*")
			}

			if c.pastExpiry {
				time.Sleep(time.Until(expiry.Add(200 * time.Millisecond)))
			} else if !time.Now().Before(expiry) {
				t.Fatal("too slow, the token already expired")
			}
			close(release)

			if c.pastExpiry {
				rtxAssertClosed(t, "stream", stream, expiry.Add(3*time.Second))
			} else {
				rtxWaitTitle(t, stream, "c")
				rtxAssertOpen(t, "stream", stream)
			}
			if got := rtxTitles(stream.snapshot()); got != c.want {
				t.Errorf("expected %q to be written, got %q", c.want, got)
			}
		})
	}
}

func TestRealtimeBroadcastAndPresenceStopAtTheExpiry(t *testing.T) {
	env := newRtxEnv(t)
	long, _ := rtxToken(t, env.app, "users", time.Hour)
	short, expiry := rtxToken(t, env.app, "users", rtxShort)

	expired := rtxStream(t, env.url, short, "", "broadcast:rtx", "presence:rtx")
	valid := rtxStream(t, env.url, long, "", "broadcast:rtx", "presence:rtx")

	post := func(path, body string) {
		t.Helper()
		if code, raw := sqlErrorCall(t, "POST", env.url+path, long, body); code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, code, raw)
		}
	}
	rtxAssertClosed(t, "expired", expired, expiry.Add(2*time.Second))
	post("/api/realtime/broadcast", `{"channel":"rtx","event":"after","payload":{}}`)
	post("/api/realtime/presence", `{"channel":"rtx","clientId":"`+valid.clientID+`"}`)
	events := valid.waitFor(t, 5*time.Second, func(events []rtEvent) bool { return len(events) >= 2 })
	if len(events) < 2 {
		t.Fatalf("expected the broadcast and the presence events, got %v", events)
	}
	if events := expired.snapshot(); len(events) != 0 {
		t.Errorf("unexpected events: %v", events)
	}
}

func TestRealtimeReconnectAfterExpiryReplaysTheMissedEvent(t *testing.T) {
	env := newRtxEnv(t)
	short, expiry := rtxToken(t, env.app, "users", rtxShort)

	stream := rtxStream(t, env.url, short, "", "rtx_private/*")
	rtSave(t, env.app, env.private, map[string]any{"title": "seen"})
	seen := rtxWaitTitle(t, stream, "seen")
	if len(seen) != 1 {
		t.Fatalf("expected one event, got %v", seen)
	}
	rtxAssertClosed(t, "stream", stream, expiry.Add(2*time.Second))
	rtSave(t, env.app, env.private, map[string]any{"title": "missed"})

	long, _ := rtxToken(t, env.app, "users", time.Hour)
	again := rtxStream(t, env.url, long, seen[0].id, "rtx_private/*")
	rtxWaitTitle(t, again, "missed")
	rtSave(t, env.app, env.private, map[string]any{"title": "live"})
	if got := rtxTitles(rtxWaitTitle(t, again, "live")); got != "missed;live;" {
		t.Errorf("unexpected events after the reconnect: %q", got)
	}
}

// The node that holds the connection authenticates a forwarded subscribe again.
func TestRealtimeForwardedSubscriptionExpires(t *testing.T) {
	nodes := rtNodes(t, 2, true)
	rtCollection(t, nodes[0].app, "rtx_private", "@request.auth.id != ''")
	token, expiry := rtxToken(t, nodes[0].app, "users", rtxShort)

	stream := rtConnect(t, nodes[0].url, "")
	rtxSubscribe(t, nodes[1].url, stream, token, "rtx_private/*")
	rtxAssertOpen(t, "before the expiry", stream)
	rtxAssertClosed(t, "forwarded", stream, expiry.Add(2*time.Second))
}

func TestRealtimeConnectionChurnReleasesItsResources(t *testing.T) {
	env := newRtxEnv(t)
	token, _ := rtxToken(t, env.app, "users", time.Hour)

	var mu sync.Mutex
	var clients []subscriptions.Client
	env.app.OnRealtimeConnectRequest().BindFunc(func(e *core.RealtimeConnectRequestEvent) error {
		mu.Lock()
		clients = append(clients, e.Client)
		mu.Unlock()
		return e.Next()
	})

	cycle := func() {
		stream := rtxStream(t, env.url, token, "", "rtx_private/*")
		rtxSubscribe(t, env.url, stream, token, "rtx_private/*")
		stream.cancel()
		<-stream.done
	}
	settled := func() (int, int) {
		http.DefaultClient.CloseIdleConnections()
		runtime.GC()
		return env.app.SubscriptionsBroker().TotalClients(), runtime.NumGoroutine()
	}

	cycle()
	time.Sleep(300 * time.Millisecond)
	_, baseline := settled()

	for range 300 {
		cycle()
	}

	var total, goroutines int
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		total, goroutines = settled()
		if (total == 0 && goroutines <= baseline+10) || time.Now().After(deadline) {
			break
		}
	}
	if total != 0 || goroutines > baseline+10 {
		t.Errorf("expected no clients and about %d goroutines, got %d and %d", baseline, total, goroutines)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(clients) != 301 {
		t.Fatalf("expected 301 clients, got %d", len(clients))
	}
	for _, client := range clients {
		if apis.RealtimeExpiryTimerPendingForTest(client) {
			t.Fatalf("the expiry timer of %s is still pending", client.Id())
		}
	}
}
