// Regression tests for the realtime write deadline: a subscriber that stops
// reading must be released, while slow and idle subscribers are kept.

package apis_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

func wdCollection(t *testing.T, app core.App) *core.Collection {
	t.Helper()
	rule := ""
	c := core.NewBaseCollection("wd_items")
	c.ListRule, c.ViewRule = &rule, &rule
	c.Fields.Add(&core.TextField{Name: "body", Max: 500000})
	if err := app.Save(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func wdSave(t *testing.T, app core.App, c *core.Collection, body string) {
	t.Helper()
	rec := core.NewRecord(c)
	rec.Set("body", body)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
}

func wdSubscribe(t *testing.T, client *http.Client, base, clientID, topic string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"clientId": clientID, "subscriptions": []string{topic}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Post(base+"/api/realtime", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("subscribe status %d", res.StatusCode)
	}
}

// wdClientID reads the stream up to the client id of PB_CONNECT.
func wdClientID(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if i := strings.Index(line, `"clientId":"`); i >= 0 {
			id := line[i+len(`"clientId":"`):]
			return id[:strings.Index(id, `"`)]
		}
	}
}

func wdReadUntil(r *bufio.Reader, marker string) error {
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		if strings.Contains(line, marker) {
			return nil
		}
	}
}

func TestRealtimeStalledReaderIsReleased(t *testing.T) {
	t.Cleanup(apis.SetRealtimeWriteTimeoutForTest(2 * time.Second))
	n := rtNodes(t, 1, false)[0]
	col := wdCollection(t, n.app)

	conn, err := net.Dial("tcp", strings.TrimPrefix(n.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.(*net.TCPConn).SetReadBuffer(4096); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(conn, "GET /api/realtime HTTP/1.1\r\nHost: x\r\n\r\n")
	id := wdClientID(t, bufio.NewReaderSize(conn, 512))
	wdSubscribe(t, http.DefaultClient, n.url, id, col.Name+"/*")

	// never read again
	wdSaveUntilReleased(t, n.app, col, id)
}

func TestRealtimeSlowReaderReceivesEverything(t *testing.T) {
	t.Cleanup(apis.SetRealtimeWriteTimeoutForTest(2 * time.Second))
	n := rtNodes(t, 1, false)[0]
	col := wdCollection(t, n.app)

	res, err := http.Get(n.url + "/api/realtime")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	r := bufio.NewReaderSize(&wdThrottled{res.Body}, 16*1024)
	id := wdClientID(t, r)
	wdSubscribe(t, http.DefaultClient, n.url, id, col.Name+"/*")

	const total = 60
	body := strings.Repeat("x", 60000)

	// read while saving so that the time of the saves doesn't count against
	// the write deadline
	read := make(chan error, 1)
	go func() {
		for i := range total {
			if err := wdReadUntil(r, fmt.Sprintf("marker-%03d-", i)); err != nil {
				read <- fmt.Errorf("stream ended before message %d: %w", i, err)
				return
			}
		}
		read <- nil
	}()

	// longer in total than the deadline of a single write
	started := time.Now()
	for i := range total {
		wdSave(t, n.app, col, fmt.Sprintf("marker-%03d-%s", i, body))
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	t.Logf("read %d messages in %s", total, time.Since(started))
}

type wdThrottled struct{ r io.Reader }

func (s *wdThrottled) Read(p []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return s.r.Read(p[:min(len(p), 16*1024)])
}

func TestRealtimeIdleStreamOutlivesWriteDeadline(t *testing.T) {
	t.Cleanup(apis.SetRealtimeWriteTimeoutForTest(time.Second))
	n := rtNodes(t, 1, false)[0]
	col := wdCollection(t, n.app)
	mux, err := apis.NewRouter(n.app)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := mux.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	// HTTP/2 applies the write deadline to an idle stream as well
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%v", http2), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(handler)
			srv.EnableHTTP2 = http2
			srv.StartTLS()
			defer func() { srv.CloseClientConnections(); srv.Close() }()

			res, err := srv.Client().Get(srv.URL + "/api/realtime")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if http2 != (res.ProtoMajor == 2) {
				t.Fatalf("unexpected protocol %s", res.Proto)
			}
			r := bufio.NewReader(res.Body)
			wdSubscribe(t, srv.Client(), srv.URL, wdClientID(t, r), col.Name+"/*")

			for _, marker := range []string{"after-idle-1", "after-idle-2"} {
				time.Sleep(2 * time.Second)
				wdSave(t, n.app, col, marker)
				if err := wdReadUntil(r, marker); err != nil {
					t.Fatalf("idle stream closed before %s: %v", marker, err)
				}
			}
		})
	}
}

// wdSaveUntilReleased stores large records until the subscriber is discarded and
// then waits for its handler to unregister it.
func wdSaveUntilReleased(t *testing.T, app core.App, col *core.Collection, clientID string) {
	t.Helper()
	client, err := app.SubscriptionsBroker().ClientById(clientID)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 60000)
	for i := 0; i < 600 && !client.IsDiscarded() && app.SubscriptionsBroker().TotalClients() > 0; i++ {
		wdSave(t, app, col, body)
	}

	deadline := time.Now().Add(15 * time.Second)
	for app.SubscriptionsBroker().TotalClients() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the stalled subscriber is still registered (discarded=%v)", client.IsDiscarded())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestRealtimeStalledHTTP2ReaderIsReleased(t *testing.T) {
	t.Cleanup(apis.SetRealtimeWriteTimeoutForTest(2 * time.Second))
	n := rtNodes(t, 1, false)[0]
	col := wdCollection(t, n.app)
	router, err := apis.NewRouter(n.app)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer func() { srv.CloseClientConnections(); srv.Close() }()

	// a small window so that the server is soon blocked by the unread stream
	transport, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport %T", srv.Client().Transport)
	}
	transport.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerStream: 64 << 10}

	res, err := srv.Client().Get(srv.URL + "/api/realtime")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.ProtoMajor != 2 {
		t.Fatalf("unexpected protocol %s", res.Proto)
	}
	id := wdClientID(t, bufio.NewReaderSize(res.Body, 512))
	wdSubscribe(t, srv.Client(), srv.URL, id, col.Name+"/*")

	// never read again
	wdSaveUntilReleased(t, n.app, col, id)
}
