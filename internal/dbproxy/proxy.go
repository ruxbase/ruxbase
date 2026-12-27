// Package dbproxy is a TCP proxy that tests place between the app and
// PostgreSQL to reproduce connection failures.
package dbproxy

import (
	"bytes"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
)

// Proxy forwards the connections to the database server until it is cut.
type Proxy struct {
	ln net.Listener

	mu        sync.Mutex
	statement []byte
	marker    []byte
	conns     []net.Conn
}

// New starts a proxy in front of the server of the database URL and
// returns it together with the URL that goes through it. The URL makes the
// client send the text of every statement, so that the proxy can match it.
func New(t testing.TB, databaseURL string) (*Proxy, string) {
	t.Helper()

	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("invalid database url")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	p := &Proxy{ln: ln}
	t.Cleanup(p.Cut)

	target := u.Host
	u.Host = ln.Addr().String()

	query := u.Query()
	query.Set("default_query_exec_mode", "describe_exec")
	u.RawQuery = query.Encode()

	go p.accept(target)

	return p, u.String()
}

// Cut closes the existing connections and refuses the new ones.
func (p *Proxy) Cut() {
	p.ln.Close()

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

// DropOnReply closes a connection instead of forwarding its next server reply
// that contains the marker, eg. to lose the confirmation of a commit. Only a
// connection that sent the statement after this call is closed ("" for any),
// so that the writes of other connections can't use up the drop.
func (p *Proxy) DropOnReply(statement, marker string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statement = []byte(statement)
	p.marker = []byte(marker)
}

// Dropped reports whether the marker of [Proxy.DropOnReply] was seen.
func (p *Proxy) Dropped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marker == nil
}

func (p *Proxy) accept(target string) {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}

		server, err := net.Dial("tcp", target)
		if err != nil {
			client.Close()
			continue
		}

		p.mu.Lock()
		p.conns = append(p.conns, client, server)
		p.mu.Unlock()

		sent := new(atomic.Bool) // the client sent the statement
		go func() {
			_, _ = io.Copy(server, &requests{proxy: p, client: client, sent: sent})
			server.Close()
			client.Close()
		}()
		go p.replies(client, server, sent)
	}
}

// requests reads from a client and notes when it sends the statement.
type requests struct {
	proxy  *Proxy
	client net.Conn
	sent   *atomic.Bool
}

func (r *requests) Read(buf []byte) (int, error) {
	n, err := r.client.Read(buf)

	r.proxy.mu.Lock()
	defer r.proxy.mu.Unlock()
	if r.proxy.marker != nil && bytes.Contains(buf[:n], r.proxy.statement) {
		r.sent.Store(true)
	}

	return n, err
}

func (p *Proxy) replies(client, server net.Conn, sent *atomic.Bool) {
	defer client.Close()
	defer server.Close()

	buf := make([]byte, 64<<10)
	for {
		n, err := server.Read(buf)
		if n > 0 {
			if sent.Load() && p.matches(buf[:n]) {
				return
			}
			if _, werr := client.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *Proxy) matches(reply []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.marker == nil || !bytes.Contains(reply, p.marker) {
		return false
	}
	p.marker = nil

	return true
}
