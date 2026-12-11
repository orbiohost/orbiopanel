// Package commands implements the agent's allow-listed operations.
// Each RPC in agent.proto has exactly one handler here.
package commands

import (
	"context"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/version"
)

// Service implements agentv1.AgentServiceServer.
type Service struct {
	agentv1.UnimplementedAgentServiceServer

	// ProcRoot and EtcRoot let tests point at fixture trees. Production: "/proc", "/etc".
	ProcRoot string
	EtcRoot  string
	// Accounts configures hosting accounts (Phase 1).
	Accounts AccountConfig
	// Runtime configures account containers (Phase 1).
	Runtime RuntimeConfig
	// Edge configures Caddy (Phase 1).
	Edge EdgeConfig
	// Files limits the file manager (Phase 1).
	Files FilesConfig
	// Databases configures customer databases (Phase 1); see UseDatabases.
	Databases DatabasesConfig
	// Backups configures restic backups (Phase 3); an empty Image turns them off.
	Backups BackupConfig
	// Firewall manages the nftables table (Phase 3); a nil Nft turns it off.
	Firewall FirewallConfig
	// CrowdSec lists and lifts CrowdSec's decisions; a nil Cscli turns it off.
	CrowdSec CrowdSecConfig
	// Malware configures ClamAV scans (Phase 3); an empty Image turns them off.
	Malware MalwareConfig
	// Mail manages the mail server's lists (Phase 4); a nil Run turns it off.
	Mail MailConfig
	// DiskQuota lets the agent set user quotas on the accounts' file system.
	DiskQuota bool

	host   hostOps
	docker dockerOps // nil when no runtime image is configured
	caddy  caddyOps  // nil when the edge is off
	db     dbOps     // nil when databases are off
	// edgeMu serialises ApplyEdge: writing and loading must not interleave.
	edgeMu sync.Mutex
	// mailMu serialises mail changes; mailLoaded is false until the servers
	// have reloaded the lists as they are on disk.
	mailMu     sync.Mutex
	mailLoaded bool
	// fileOps bounds concurrent file calls; nil means no bound (tests).
	fileOps chan struct{}
}

// New returns a Service working on the real host. A nil docker turns the
// runtime commands off; an empty edge.Dir turns the edge off.
func New(accounts AccountConfig, runtime RuntimeConfig, edge EdgeConfig, files FilesConfig, docker *Docker) *Service {
	s := &Service{
		ProcRoot: "/proc", EtcRoot: "/etc", Accounts: accounts, Runtime: runtime, Edge: edge, Files: files,
		host: newHost(), fileOps: make(chan struct{}, maxFileOps),
	}
	if docker != nil {
		s.docker = docker
	}
	if edge.Dir != "" {
		s.caddy = NewCaddyAdmin(edge.AdminSocket)
	}
	return s
}

// UseDatabases turns customer databases on, with MariaDB at cfg.Socket.
func (s *Service) UseDatabases(cfg DatabasesConfig, db *MariaDB) {
	s.Databases = cfg
	s.db = db
}

// SystemInfo returns read-only host facts. It starts no processes.
func (s *Service) SystemInfo(_ context.Context, _ *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	uptimeB, err := readCapped(s.ProcRoot + "/uptime")
	if err != nil {
		return nil, status.Error(codes.Internal, "read uptime")
	}
	uptime, err := ParseUptime(uptimeB)
	if err != nil {
		return nil, status.Error(codes.Internal, "parse uptime")
	}
	loadB, err := readCapped(s.ProcRoot + "/loadavg")
	if err != nil {
		return nil, status.Error(codes.Internal, "read loadavg")
	}
	l1, l5, l15, err := ParseLoadavg(loadB)
	if err != nil {
		return nil, status.Error(codes.Internal, "parse loadavg")
	}
	memB, err := readCapped(s.ProcRoot + "/meminfo")
	if err != nil {
		return nil, status.Error(codes.Internal, "read meminfo")
	}
	memTotal, memAvail, err := ParseMeminfo(memB)
	if err != nil {
		return nil, status.Error(codes.Internal, "parse meminfo")
	}
	osB, _ := readCapped(s.EtcRoot + "/os-release") // optional

	u, err := uname()
	if err != nil {
		return nil, status.Error(codes.Internal, "uname")
	}
	return &agentv1.SystemInfoResponse{
		Hostname:             sanitizePrintable(u.nodename, 253),
		OsPrettyName:         ParseOSReleasePrettyName(osB),
		KernelRelease:        sanitizePrintable(u.release, 128),
		Arch:                 runtime.GOARCH,
		UptimeSeconds:        uptime,
		CpuCount:             uint32(runtime.NumCPU()), //nolint:gosec // NumCPU is small and positive
		MemoryTotalBytes:     memTotal,
		MemoryAvailableBytes: memAvail,
		Load1:                l1,
		Load5:                l5,
		Load15:               l15,
		AgentVersion:         version.Version,
		ServerTime:           timestamppb.New(time.Now()),
		PhpVersions:          s.phpVersions(),
		NodeVersions:         s.appVersions("node"),
		PythonVersions:       s.appVersions("python"),
		RubyVersions:         s.appVersions("ruby"),
		Backups:              s.docker != nil && s.Backups.Image != "" && s.Backups.Root != "",
		Firewall:             s.Firewall.Nft != nil,
		Malware:              s.docker != nil && s.Malware.Image != "",
		Crowdsec:             s.CrowdSec.Cscli != nil,
		Mail:                 s.Mail.Run != nil,
		DiskQuota:            s.diskQuotaOn(),
	}, nil
}

func (s *Service) phpVersions() []string {
	if s.docker == nil || s.Runtime.Image == "" {
		return nil
	}
	return s.Runtime.PHPVersions
}

func (s *Service) appVersions(runtime string) []string {
	rt, ok := s.Runtime.appRuntime(runtime)
	if s.docker == nil || !ok {
		return nil
	}
	return rt.versions
}

func readCapped(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // fixed paths built from constant roots
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxProcFile))
}

type unameInfo struct{ nodename, release string }
