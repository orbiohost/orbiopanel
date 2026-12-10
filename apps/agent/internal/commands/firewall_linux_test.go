package commands

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// TestFirewallInContainer applies the real table with the real nft inside
// the dev firewall container's network namespace (make dev-up starts it)
// and checks what a second container can reach. The machine's own
// firewall is never touched.
func TestFirewallInContainer(t *testing.T) {
	fw, client := os.Getenv("ORBIO_TEST_FW_CONTAINER"), os.Getenv("ORBIO_TEST_FW_CLIENT")
	if fw == "" || client == "" {
		t.Skip("set ORBIO_TEST_FW_CONTAINER and ORBIO_TEST_FW_CLIENT (see deploy/compose.dev.yaml)")
	}
	d, err := NewDocker("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s := &Service{Firewall: FirewallConfig{SSHPort: 22, Nft: ContainerNft(d, fw)}}
	t.Cleanup(func() { _, _ = s.FirewallApply(context.Background(), &agentv1.FirewallApplyRequest{}) })

	sh := func(name string, cmd ...string) (int, string) {
		res, err := d.exec(ctx, name, execSpec{User: "0:0", Cmd: cmd, MaxStdout: 1 << 16, MaxStderr: 4096})
		if err != nil {
			t.Fatal(err)
		}
		return res.ExitCode, strings.TrimSpace(string(res.Stdout))
	}
	reach := func(port string) bool {
		code, _ := sh(client, "nc", "-z", "-w", "2", "fw", port)
		return code == 0
	}
	_, clientIP := sh(client, "hostname", "-i")
	clientIP = strings.Fields(clientIP)[0]

	if _, err := s.FirewallApply(ctx, &agentv1.FirewallApplyRequest{Enabled: true, TcpPorts: []uint32{8080}}); err != nil {
		t.Fatal(err)
	}
	if !reach("8080") || reach("9090") {
		t.Fatal("with the table: 8080 should be open and 9090 closed")
	}
	st, err := s.FirewallStatus(ctx, nil)
	if err != nil || !st.GetActive() || !strings.Contains(st.GetRuleset(), "8080") {
		t.Fatalf("status %v %v", st, err)
	}
	// Docker's own tables in the namespace are left alone.
	if _, all := sh(fw, "nft", "list", "tables"); !strings.Contains(all, "table ip nat") {
		t.Errorf("tables after apply: %s", all)
	}

	// Applying again is idempotent; blocking the client cuts it off.
	if _, err := s.FirewallApply(ctx, &agentv1.FirewallApplyRequest{Enabled: true, TcpPorts: []uint32{8080}, Blocked: []string{clientIP}}); err != nil {
		t.Fatal(err)
	}
	if reach("8080") {
		t.Fatalf("blocked client %s still reaches 8080", clientIP)
	}
	if _, set := sh(fw, "nft", "list", "set", "inet", "orbiopanel", "blocked4"); !strings.Contains(set, clientIP) {
		t.Errorf("blocked4: %s", set)
	}

	// Turning it off removes the table and everything is open again.
	if _, err := s.FirewallApply(ctx, &agentv1.FirewallApplyRequest{}); err != nil {
		t.Fatal(err)
	}
	if !reach("8080") || !reach("9090") {
		t.Fatal("after disable everything should be reachable")
	}
	if st, _ := s.FirewallStatus(ctx, nil); st.GetActive() {
		t.Fatal("table still there after disable")
	}
	// Disabling twice is fine.
	if _, err := s.FirewallApply(ctx, &agentv1.FirewallApplyRequest{}); err != nil {
		t.Fatal(err)
	}
}
