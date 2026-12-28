package core_test

import (
	"net/http/httptest"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the rule query runner is internal to one rule check: neither a copy
// of a request nor the request of an HTTP client carries it.
func TestRequestInfoRuleQueryRunnerIsNotCarried(t *testing.T) {
	info := &core.RequestInfo{RuleQueryRunner: func(*dbx.SelectQuery, any) error { return nil }}
	if info.Clone().RuleQueryRunner != nil {
		t.Fatal("Clone copied the runner")
	}

	event := &core.RequestEvent{}
	event.Request = httptest.NewRequest("GET", "/?ruleQueryRunner=1", nil)
	requested, err := event.RequestInfo()
	if err != nil {
		t.Fatal(err)
	}
	if requested.RuleQueryRunner != nil {
		t.Fatal("the request of a client has a runner")
	}
}
