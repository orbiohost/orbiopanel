//go:build integration

package httpapi

import (
	"context"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// fakeCrowdSec holds decisions like CrowdSec's local API.
type fakeCrowdSec struct {
	agentv1.UnimplementedAgentServiceServer
	mu        sync.Mutex
	decisions []*agentv1.CrowdSecDecision
	bouncers  int32
}

func (f *fakeCrowdSec) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{Crowdsec: true}, nil
}

func (f *fakeCrowdSec) SecurityChecks(context.Context, *agentv1.SecurityChecksRequest) (*agentv1.SecurityChecksResponse, error) {
	return &agentv1.SecurityChecksResponse{}, nil
}

func (f *fakeCrowdSec) CrowdSecStatus(context.Context, *agentv1.CrowdSecStatusRequest) (*agentv1.CrowdSecStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &agentv1.CrowdSecStatusResponse{Decisions: f.decisions, Bouncers: f.bouncers}, nil
}

func (f *fakeCrowdSec) CrowdSecDeleteDecision(_ context.Context, r *agentv1.CrowdSecDeleteDecisionRequest) (*agentv1.CrowdSecDeleteDecisionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.decisions {
		if d.GetId() == r.GetId() {
			f.decisions = append(f.decisions[:i], f.decisions[i+1:]...)
			return &agentv1.CrowdSecDeleteDecisionResponse{}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "decision_not_found")
}

func TestCrowdSec(t *testing.T) {
	agent := &fakeCrowdSec{decisions: []*agentv1.CrowdSecDecision{
		{Id: 7, Type: "ban", Scope: "Ip", Value: "198.51.100.7", Origin: "crowdsec", Scenario: "crowdsecurity/ssh-bf", ExpiresInSeconds: 3600},
		{Id: 8, Type: "ban", Scope: "Range", Value: "203.0.113.0/24", Origin: "cscli", Scenario: "manual", ExpiresInSeconds: 60},
	}}
	e := newEnvWith(t, agent)
	_, adminEmail := e.createUser(authz.RoleAdmin)
	b := e.browser()
	b.login(adminEmail)

	got := b.must(200, "GET", "/api/v1/security/crowdsec", nil)
	ds := got["decisions"].([]any)
	if got["available"] != true || got["bouncers"] != float64(0) || len(ds) != 2 || ds[0].(map[string]any)["value"] != "198.51.100.7" {
		t.Fatalf("state %v", got)
	}
	// No bouncer: the checklist warns.
	if c := findCheck(t, b, "crowdsec"); c["status"] != "warn" || c["count"] != float64(2) {
		t.Fatalf("check %v", c)
	}
	agent.mu.Lock()
	agent.bouncers = 1
	agent.mu.Unlock()
	if c := findCheck(t, b, "crowdsec"); c["status"] != "pass" {
		t.Fatalf("check %v", c)
	}

	b.must(204, "DELETE", "/api/v1/security/crowdsec/decisions/7", nil)
	b.must(404, "DELETE", "/api/v1/security/crowdsec/decisions/7", nil)
	b.must(422, "DELETE", "/api/v1/security/crowdsec/decisions/0", nil)
	b.must(422, "DELETE", "/api/v1/security/crowdsec/decisions/1e3", nil)
	if ds := b.must(200, "GET", "/api/v1/security/crowdsec", nil)["decisions"].([]any); len(ds) != 1 {
		t.Fatalf("after delete %v", ds)
	}
	if e.auditCount("security.crowdsec.delete", "7") < 2 {
		t.Error("audit missing")
	}

	// Customers see none of it.
	_, email := e.createUser(authz.RoleUser)
	u := e.browser()
	u.login(email)
	u.must(403, "GET", "/api/v1/security/crowdsec", nil)
	u.must(403, "DELETE", "/api/v1/security/crowdsec/decisions/8", nil)
}

func findCheck(t *testing.T, b *browser, id string) map[string]any {
	t.Helper()
	for _, c := range b.must(200, "GET", "/api/v1/security/overview", nil)["checks"].([]any) {
		if m := c.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no check %s", id)
	return nil
}
