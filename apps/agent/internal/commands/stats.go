package commands

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Stats (PLAN P1-D13): counters only; the API's worker turns them into
// rates and stores them.
const (
	// maxDiskEntries and maxDiskWalk bound one DiskUsage walk.
	maxDiskEntries = 2_000_000
	maxDiskWalk    = 3 * time.Minute
)

// ctrUsage is one running account container's counters.
type ctrUsage struct {
	Account                  string
	App, Container           string // set for an app container
	Read                     time.Time
	CPUNanos                 uint64
	RxBytes, TxBytes         uint64
	ReadBytes, WriteBytes    uint64
	MemoryBytes, MemoryLimit uint64
}

var errStatsUnavailable = status.Error(codes.Internal, "stats_unavailable")

// HostMetrics reads /proc and statfs. It starts no processes.
func (s *Service) HostMetrics(_ context.Context, _ *agentv1.HostMetricsRequest) (*agentv1.HostMetricsResponse, error) {
	now := time.Now()
	read := func(name string) ([]byte, error) { return readCapped(s.ProcRoot + "/" + name) }
	statB, err := read("stat")
	if err != nil {
		return nil, errStatsUnavailable
	}
	busy, err := ParseProcStatCPU(statB)
	if err != nil {
		return nil, errStatsUnavailable
	}
	memB, err := read("meminfo")
	if err != nil {
		return nil, errStatsUnavailable
	}
	total, avail, err := ParseMeminfo(memB)
	if err != nil {
		return nil, errStatsUnavailable
	}
	loadB, err := read("loadavg")
	if err != nil {
		return nil, errStatsUnavailable
	}
	l1, _, _, err := ParseLoadavg(loadB)
	if err != nil {
		return nil, errStatsUnavailable
	}
	netB, err := read("net/dev")
	if err != nil {
		return nil, errStatsUnavailable
	}
	rx, tx, err := ParseNetDev(netB)
	if err != nil {
		return nil, errStatsUnavailable
	}
	res := &agentv1.HostMetricsResponse{
		ReadUnixNano: now.UnixNano(), CpuBusySeconds: busy,
		CpuCount:         uint32(runtime.NumCPU()), //nolint:gosec // NumCPU is small and positive
		MemoryTotalBytes: total, MemoryAvailableBytes: avail, Load1: l1, NetRxBytes: rx, NetTxBytes: tx,
	}
	if s.Accounts.Root != "" {
		// The accounts root may not exist yet on a fresh server.
		if t, u, err := fsSpace(s.Accounts.Root); err == nil {
			res.DiskTotalBytes, res.DiskUsedBytes = t, u
		}
	}
	return res, nil
}

// AccountMetrics returns the counters of every running account container.
func (s *Service) AccountMetrics(ctx context.Context, _ *agentv1.AccountMetricsRequest) (*agentv1.AccountMetricsResponse, error) {
	if s.docker == nil || s.Runtime.Image == "" {
		return nil, errRuntimeUnavailable
	}
	us, err := s.docker.usage(ctx)
	if err != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	out := &agentv1.AccountMetricsResponse{}
	for _, u := range us {
		if !ValidAccountName(u.Account) {
			continue
		}
		if u.App != "" {
			if !uuidRe.MatchString(u.App) || !appCtrRe.MatchString(u.Container) {
				continue
			}
			out.Apps = append(out.Apps, &agentv1.AppUsage{
				Account: u.Account, AppId: u.App, Container: u.Container, ReadUnixNano: u.Read.UnixNano(),
				CpuSeconds: float64(u.CPUNanos) / 1e9, NetRxBytes: u.RxBytes, NetTxBytes: u.TxBytes,
				DiskReadBytes: u.ReadBytes, DiskWriteBytes: u.WriteBytes, MemoryBytes: u.MemoryBytes, MemoryLimitBytes: u.MemoryLimit,
			})
			continue
		}
		out.Accounts = append(out.Accounts, &agentv1.AccountUsage{
			Account: u.Account, ReadUnixNano: u.Read.UnixNano(), CpuSeconds: float64(u.CPUNanos) / 1e9,
			NetRxBytes: u.RxBytes, NetTxBytes: u.TxBytes, DiskReadBytes: u.ReadBytes, DiskWriteBytes: u.WriteBytes,
			MemoryBytes: u.MemoryBytes, MemoryLimitBytes: u.MemoryLimit,
		})
	}
	return out, nil
}

// DiskUsage walks the account's home as the account's uid. os.Root keeps
// the walk inside the home and WalkDir never follows symlinks, so a link
// planted in the home cannot make the agent count (or reveal the size of)
// anything outside it.
func (s *Service) DiskUsage(ctx context.Context, req *agentv1.DiskUsageRequest) (*agentv1.DiskUsageResponse, error) {
	res := &agentv1.DiskUsageResponse{Complete: true}
	deadline := time.Now().Add(maxDiskWalk)
	errBudget := errors.New("budget")
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		seen := map[uint64]bool{}
		werr := fs.WalkDir(r.FS(), ".", func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				// Unreadable entry (the customer's own permissions): skip it.
				res.Complete = false
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			res.Entries++
			if res.Entries > maxDiskEntries || res.Entries%4096 == 0 && (time.Now().After(deadline) || ctx.Err() != nil) {
				return errBudget
			}
			fi, err := d.Info()
			if err != nil {
				// Gone or unreadable since it was listed: skip it.
				res.Complete = false
				return nil //nolint:nilerr // a lower bound is reported instead
			}
			n, ino, linked := allocBytes(fi)
			if linked {
				if seen[ino] {
					return nil
				}
				seen[ino] = true
			}
			res.UsedBytes += n
			return nil
		})
		if errors.Is(werr, errBudget) {
			res.Complete = false
			return nil
		}
		return werr
	})
	if err != nil {
		if _, ok := status.FromError(err); ok {
			return nil, err
		}
		return nil, errStatsUnavailable
	}
	return res, nil
}

// EdgeTraffic reads Caddy's per-host counters through its admin socket.
func (s *Service) EdgeTraffic(ctx context.Context, _ *agentv1.EdgeTrafficRequest) (*agentv1.EdgeTrafficResponse, error) {
	if s.Edge.Dir == "" || s.caddy == nil {
		return nil, errEdgeUnavailable
	}
	now := time.Now()
	b, err := s.caddy.metrics(ctx)
	if err != nil {
		return nil, errStatsUnavailable
	}
	m, err := ParseCaddyTraffic(b)
	if err != nil {
		return nil, errStatsUnavailable
	}
	out := &agentv1.EdgeTrafficResponse{ReadUnixNano: now.UnixNano()}
	for h, c := range m {
		out.Hosts = append(out.Hosts, &agentv1.HostTraffic{Host: h, Requests: c.Requests, ResponseBytes: c.Bytes})
	}
	return out, nil
}
