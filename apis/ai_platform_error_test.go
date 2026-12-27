// Regression tests: the AI endpoints don't return the raw database errors to
// non-superusers.

package apis_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestAIEndpointsHideDatabaseErrors(t *testing.T) {
	n := rtNodes(t, 1, false)[0]

	token, user := authToken(t, n.app, "users", "test@example.com")
	register := func(name, status string) *core.AgentIdentity {
		t.Helper()
		agent, err := core.RegisterAgent(context.Background(), n.app, &core.AgentIdentity{Name: name, OwnerId: user.Id, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		return agent
	}
	active := register("err-active", "active")
	suspended := register("err-suspended", "suspended")

	search := n.url + "/api/ai/knowledge/search?q="
	invoke := n.url + "/api/ai/agents/" + active.Id + "/invoke"
	sensitive := `{"toolName":"t","classification":"sensitive","approvalId":`

	cases := []struct {
		name, method, url, body string
		status                  int
		want                    string
	}{
		{"search NUL", http.MethodGet, search + "%00", "", 400, "Failed to search knowledge."},
		{"search encoding", http.MethodGet, search + "%ff", "", 400, "Failed to search knowledge."},
		{"invoke database error", http.MethodPost, invoke, sensitive + `"a\u0000b"}`, 403, "Tool invocation failed."},
		{"invoke known error", http.MethodPost, invoke, sensitive + `""}`, 403, "Human approval required"},
		{"discover known error", http.MethodGet, n.url + "/api/ai/agents/" + suspended.Id + "/tools", "", 400, "Ai agent is suspended."},
	}
	for _, c := range cases {
		code, body := sqlErrorCall(t, c.method, c.url, token, c.body)
		if code != c.status || !strings.Contains(body, c.want) {
			t.Errorf("%s: expected %d with %q, got %d %s", c.name, c.status, c.want, code, body)
		}
		if strings.Contains(body, "SQLSTATE") {
			t.Errorf("%s: database text in the response: %s", c.name, body)
		}
	}
}

func TestAIWriteAndAccessOutagesAreServiceUnavailable(t *testing.T) {
	cases := []struct{ name, path, body, statement, reply string }{
		{"index", "/api/ai/knowledge", `{"namespace":"n","title":"t","content":"c"}`, `INSERT INTO "_ai_knowledge_chunks"`, "INSERT 0 1\x00"},
		{"request approval lookup", "/approvals", `{"toolName":"t","classification":"sensitive"}`, `"_ai_agents"`, "SELECT 1\x00"},
		{"request approval insert", "/approvals", `{"toolName":"t","classification":"sensitive"}`, `INSERT INTO "_ai_tool_approvals"`, "INSERT 0 1\x00"},
		{"invoke lookup", "/invoke", `{"toolName":"t"}`, `"_ai_agents"`, "SELECT 1\x00"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newProxiedApp(t)
			token, user := authToken(t, p.app, "users", "test@example.com")
			agent, err := core.RegisterAgent(context.Background(), p.app, &core.AgentIdentity{Name: "outage-agent", OwnerId: user.Id, Status: "active"})
			if err != nil {
				t.Fatal(err)
			}
			path := c.path
			if !strings.HasPrefix(path, "/api/") {
				path = "/api/ai/agents/" + agent.Id + path
			}

			p.proxy.DropOnReply(c.statement, c.reply)
			p.expect(t, c.name, "POST", path, token, c.body, http.StatusServiceUnavailable)
			if !p.proxy.Dropped() {
				t.Error("the connection was not dropped")
			}
		})
	}
}

func TestAISearchOutageIsServiceUnavailable(t *testing.T) {
	p := newProxiedApp(t)
	token, _ := authToken(t, p.app, "users", "test@example.com")

	p.proxy.DropOnReply("", "namespace")
	p.expect(t, "search", "GET", "/api/ai/knowledge/search?q=a", token, "", http.StatusServiceUnavailable)
	if !p.proxy.Dropped() {
		t.Error("the connection was not dropped")
	}
}
