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

// fakeFirewall keeps the last table the API sent.
type fakeFirewall struct {
	agentv1.UnimplementedAgentServiceServer
	mu      sync.Mutex
	last    *agentv1.FirewallApplyRequest
	applies int
	fail    bool
}

func (f *fakeFirewall) FirewallApply(_ context.Context, r *agentv1.FirewallApplyRequest) (*agentv1.FirewallApplyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies++
	if f.fail {
		return nil, status.Error(codes.Internal, "firewall_failed")
	}
	f.last = r
	return &agentv1.FirewallApplyResponse{}, nil
}

func (f *fakeFirewall) FirewallStatus(context.Context, *agentv1.FirewallStatusRequest) (*agentv1.FirewallStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &agentv1.FirewallStatusResponse{Active: f.last != nil && f.last.GetEnabled(), AlwaysTcpPorts: []uint32{22, 80, 443}}, nil
}

func (f *fakeFirewall) SecurityChecks(context.Context, *agentv1.SecurityChecksRequest) (*agentv1.SecurityChecksResponse, error) {
	no := false
	return &agentv1.SecurityChecksResponse{SshPermitRootLogin: "yes", SshPasswordAuthentication: &no, PendingUpdates: 4, PendingSecurityUpdates: 0}, nil
}

func (f *fakeFirewall) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{Firewall: true}, nil
}

func (f *fakeFirewall) blocked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last == nil {
		return nil
	}
	return f.last.GetBlocked()
}

func TestSecurityCentre(t *testing.T) {
	agent := &fakeFirewall{}
	e := newEnvWith(t, agent)
	ctx := context.Background()
	// Tests share one database: start from the default settings and no blocks.
	if _, err := e.pool.Exec(ctx, "DELETE FROM firewall_blocks; UPDATE firewall_settings SET enabled = false, tcp_ports = '{53,80,443}', udp_ports = '{53,443}', applied_at = NULL, apply_error = NULL"); err != nil {
		t.Fatal(err)
	}
	_, adminEmail := e.createUser(authz.RoleAdmin)
	a := e.browser()
	a.login(adminEmail)
	_, userEmail := e.createUser(authz.RoleUser)
	u := e.browser()
	u.login(userEmail)
	for _, path := range []string{"/api/v1/security/overview", "/api/v1/security/firewall", "/api/v1/security/sign-ins"} {
		u.must(403, "GET", path, nil)
	}
	u.must(403, "POST", "/api/v1/security/firewall/blocks", map[string]any{"address": "203.0.113.9"})

	ov := a.must(200, "GET", "/api/v1/security/overview", nil)
	checks := map[string]map[string]any{}
	for _, c := range ov["checks"].([]any) {
		m := c.(map[string]any)
		checks[m["id"].(string)] = m
	}
	// Tests share the database, so other admins without MFA show up too.
	if checks["admins_mfa"]["status"] != "fail" || checks["admins_mfa"]["count"].(float64) < 1 || len(checks["admins_mfa"]["items"].([]any)) > 20 {
		t.Errorf("admins_mfa %v", checks["admins_mfa"])
	}
	if checks["ssh_root_login"]["status"] != "fail" || checks["ssh_password_auth"]["status"] != "pass" ||
		checks["updates"]["status"] != "warn" || checks["updates"]["count"] != float64(4) || checks["firewall"]["status"] != "warn" {
		t.Errorf("checks %v", checks)
	}

	fw := a.must(200, "GET", "/api/v1/security/firewall", nil)
	if fw["available"] != true || fw["enabled"] != false || len(fw["blocks"].([]any)) != 0 {
		t.Fatalf("firewall %v", fw)
	}
	// Turning it on needs a recent sign-in.
	e.expireReauth(a)
	if _, r := a.do("PUT", "/api/v1/security/firewall", map[string]any{"enabled": true, "tcp_ports": []int{8080}, "udp_ports": []int{}}); r["detail"] != "reauth_required" {
		t.Fatalf("no reauth: %v", r)
	}
	a.login(adminEmail)
	fw = a.must(200, "PUT", "/api/v1/security/firewall", map[string]any{"enabled": true, "tcp_ports": []int{8080, 25, 8080}, "udp_ports": []int{53}})
	if fw["enabled"] != true || fw["active"] != true || len(fw["tcp_ports"].([]any)) != 2 || agent.last.GetTcpPorts()[0] != 25 {
		t.Fatalf("enabled %v / %v", fw, agent.last)
	}
	a.must(422, "PUT", "/api/v1/security/firewall", map[string]any{"enabled": true, "tcp_ports": []int{0}, "udp_ports": []int{}})

	// Blocks: normalised, sent to the agent, never the caller or the server.
	blk := a.must(201, "POST", "/api/v1/security/firewall/blocks", map[string]any{"address": "203.0.113.9/24", "reason": "scanner", "hours": 24})
	if blk["address"] != "203.0.113.0/24" || blk["expires_at"] == nil || blk["created_by"] != adminEmail {
		t.Fatalf("block %v", blk)
	}
	if b := agent.blocked(); len(b) != 1 || b[0] != "203.0.113.0/24" {
		t.Fatalf("agent got %v", b)
	}
	for addr, want := range map[string]string{
		a.ip: "block_self", "0.0.0.0/0": "block_too_wide", "127.0.0.1": "invalid_block", "nope": "invalid_block",
	} {
		if _, r := a.do("POST", "/api/v1/security/firewall/blocks", map[string]any{"address": addr}); r["detail"] != want {
			t.Errorf("%s: %v", addr, r)
		}
	}
	// The agent refusing leaves nothing stored.
	agent.mu.Lock()
	agent.fail = true
	agent.mu.Unlock()
	if c, r := a.do("POST", "/api/v1/security/firewall/blocks", map[string]any{"address": "192.0.2.1"}); c != 502 || r["detail"] != "firewall_failed" {
		t.Fatalf("refused: %d %v", c, r)
	}
	agent.mu.Lock()
	agent.fail = false
	agent.mu.Unlock()
	fw = a.must(200, "GET", "/api/v1/security/firewall", nil)
	if len(fw["blocks"].([]any)) != 1 {
		t.Fatalf("refused block was stored: %v", fw["blocks"])
	}
	a.must(204, "DELETE", "/api/v1/security/firewall/blocks/"+blk["id"].(string), nil)
	a.must(404, "DELETE", "/api/v1/security/firewall/blocks/"+blk["id"].(string), nil)
	if b := agent.blocked(); len(b) != 0 {
		t.Fatalf("after delete agent has %v", b)
	}

	// Sign-in activity: failed attempts are counted and grouped by address.
	bad := e.browser()
	for range 3 {
		bad.do("POST", "/api/v1/auth/login", map[string]any{"email": userEmail, "password": "wrong password 123"})
	}
	si := a.must(200, "GET", "/api/v1/security/sign-ins?failed=true", nil)
	// Other tests share the database: look for this address in the events.
	mine := 0
	for _, ev := range si["events"].([]any) {
		if m := ev.(map[string]any); m["ip"] == bad.ip && m["result"] == "bad_credentials" && m["email"] == userEmail {
			mine++
		}
	}
	if mine != 3 || si["failed_24h"].(float64) < 3 || len(si["top_failed_ips"].([]any)) == 0 {
		t.Fatalf("sign-ins: %d of ours, %v failed, %d top", mine, si["failed_24h"], len(si["top_failed_ips"].([]any)))
	}
	for _, ev := range si["events"].([]any) {
		if ev.(map[string]any)["result"] == "success" {
			t.Fatal("failed=true listed a success")
		}
	}

	a.must(200, "PUT", "/api/v1/security/firewall", map[string]any{"enabled": false, "tcp_ports": []int{}, "udp_ports": []int{}})
	if agent.last.GetEnabled() {
		t.Fatal("disable not sent")
	}
	for _, act := range []string{"security.firewall.update", "security.block.create", "security.block.delete"} {
		var n int
		if err := e.pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = $1", act).Scan(&n); err != nil || n == 0 {
			t.Errorf("audit %s missing", act)
		}
	}
}
