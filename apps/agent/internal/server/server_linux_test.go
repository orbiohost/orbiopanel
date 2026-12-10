//go:build linux

package server_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/commands"
	"github.com/orbiopanel/orbiopanel/apps/agent/internal/server"
)

func startAgent(t *testing.T, allowed uint32) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "run", "agent.sock")
	l, err := server.ListenUnix(sock, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o660 {
		t.Fatalf("socket mode %v, want 0660", st.Mode().Perm())
	}
	s := server.New(commands.New(commands.DefaultAccounts, commands.RuntimeConfig{}, commands.EdgeConfig{}, commands.FilesConfig{}, nil), server.Options{
		AllowedUIDs: []uint32{allowed},
		Logger:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	return sock
}

func dial(t *testing.T, sock string) *grpc.ClientConn {
	t.Helper()
	cc, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return cc
}

func validMeta() *agentv1.RequestMeta {
	return &agentv1.RequestMeta{RequestId: "req-test-1", ActorUserId: "0190f5a4-1c2b-7d3e-8f40-123456789abc"}
}

func TestSystemInfoAllowedPeer(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())) //nolint:gosec
	c := agentv1.NewAgentServiceClient(dial(t, sock))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := c.SystemInfo(ctx, &agentv1.SystemInfoRequest{Meta: validMeta()})
	if err != nil {
		t.Fatalf("SystemInfo: %v", err)
	}
	if resp.GetHostname() == "" || resp.GetKernelRelease() == "" || resp.GetCpuCount() == 0 || resp.GetMemoryTotalBytes() == 0 {
		t.Fatalf("incomplete response: %+v", resp)
	}
	if resp.GetMemoryAvailableBytes() > resp.GetMemoryTotalBytes() {
		t.Fatalf("available > total")
	}
}

func TestRejectsWrongPeerUID(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())+4242) //nolint:gosec
	c := agentv1.NewAgentServiceClient(dial(t, sock))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := c.SystemInfo(ctx, &agentv1.SystemInfoRequest{Meta: validMeta()})
	if err == nil {
		t.Fatal("expected rejection for disallowed uid")
	}
	if code := status.Code(err); code != codes.Unavailable && code != codes.DeadlineExceeded {
		t.Fatalf("unexpected code %v (%v)", code, err)
	}
}

func TestRejectsInvalidMeta(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())) //nolint:gosec
	c := agentv1.NewAgentServiceClient(dial(t, sock))
	bad := []*agentv1.RequestMeta{
		nil,
		{RequestId: ""},
		{RequestId: "has space"},
		{RequestId: "ok", ActorUserId: "not-a-uuid"},
		{RequestId: string(make([]byte, 65))},
	}
	for i, m := range bad {
		_, err := c.SystemInfo(context.Background(), &agentv1.SystemInfoRequest{Meta: m})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("case %d: got %v, want InvalidArgument", i, err)
		}
	}
}

func TestUnknownMethodRejected(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())) //nolint:gosec
	cc := dial(t, sock)
	var out agentv1.SystemInfoResponse
	err := cc.Invoke(context.Background(), "/orbiopanel.agent.v1.AgentService/RunShell", &agentv1.SystemInfoRequest{Meta: validMeta()}, &out)
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("got %v, want Unimplemented", err)
	}
}

func TestListenRefusesNonSocket(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "agent.sock")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ListenUnix(p, os.Getgid()); err == nil {
		t.Fatal("expected refusal to replace a regular file")
	}
}

func TestStreamValidatesMeta(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())) //nolint:gosec
	c := agentv1.NewAgentServiceClient(dial(t, sock))
	read := func(m *agentv1.RequestMeta) error {
		st, err := c.ReadFile(context.Background(), &agentv1.ReadFileRequest{Meta: m, Account: &agentv1.AccountRef{Name: "site", Uid: 20010}, Path: "x"})
		if err != nil {
			return err
		}
		_, err = st.Recv()
		return err
	}
	for i, m := range []*agentv1.RequestMeta{nil, {RequestId: "has space"}} {
		if err := read(m); status.Code(err) != codes.InvalidArgument || !strings.HasPrefix(status.Convert(err).Message(), "meta") {
			t.Errorf("case %d: got %v, want a meta error", i, err)
		}
	}
	// A valid request reaches the command (which then refuses for its own reasons).
	if err := read(validMeta()); err == nil || strings.HasPrefix(status.Convert(err).Message(), "meta") {
		t.Fatalf("valid meta: %v", err)
	}
}

func TestShellStreamValidatesFirstMeta(t *testing.T) {
	sock := startAgent(t, uint32(os.Getuid())) //nolint:gosec
	c := agentv1.NewAgentServiceClient(dial(t, sock))
	open := func(m *agentv1.RequestMeta) error {
		st, err := c.OpenShell(context.Background())
		if err != nil {
			return err
		}
		err = st.Send(&agentv1.OpenShellRequest{Meta: m, Msg: &agentv1.OpenShellRequest_Open{Open: &agentv1.ShellOpen{
			Account: &agentv1.AccountRef{Name: "site", Uid: 20010}, Cols: 80, Rows: 24,
		}}})
		if err != nil {
			return err
		}
		_, err = st.Recv()
		return err
	}
	if err := open(nil); status.Code(err) != codes.InvalidArgument || !strings.HasPrefix(status.Convert(err).Message(), "meta") {
		t.Errorf("no meta: got %v, want a meta error", err)
	}
	// A valid first message reaches the command (which then refuses for its own reasons).
	if err := open(validMeta()); err == nil || strings.HasPrefix(status.Convert(err).Message(), "meta") {
		t.Fatalf("valid meta: %v", err)
	}
}
