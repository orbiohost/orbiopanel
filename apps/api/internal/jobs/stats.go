package jobs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
)

// Stats (PLAN P1-D13). Every minute the worker reads counters from the
// agent, turns them into rates against the previous read (metric_counters)
// and stores one raw point per host, account and site, then refreshes the
// 5-minute and hourly roll-ups. Every hour it applies retention and
// measures each account's disk use.
const (
	TypeStatsCollect  = "system:stats_collect"
	StatsCollectEvery = time.Minute
	TypeStatsHourly   = "system:stats_hourly"
	StatsHourlyEvery  = time.Hour
	// DiskWarnPercent of limits.disk_mb sends the owner a warning (once a
	// day at most).
	DiskWarnPercent = 90
	// maxRateGap: a previous read older than this gives no rate (the
	// worker was down; an average over hours would mislead).
	maxRateGap = 5 * time.Minute
	minRateGap = 10 * time.Second
)

// Scopes of metric_points.
const (
	ScopeHost    = "host"
	ScopeAccount = "account"
	ScopeSite    = "site"
	ScopeApp     = "app"
)

// Counters is one read of cumulative counters.
type Counters struct {
	At                    time.Time
	CPUSeconds            float64
	Rx, Tx                uint64
	ReadBytes, WriteBytes uint64
	Requests              uint64 // sites: requests; Rx then holds nothing and Tx response bytes
}

// Rates are per-second rates (and, for requests and bytes, the counts)
// between two reads.
type Rates struct {
	Seconds                      float64
	CPU                          float64 // CPU seconds per second (cores in use)
	RxBps, TxBps, ReadBps, WrBps float64
	Requests, TxBytes            uint64
}

// delta is how much a counter grew; a smaller value means it was reset
// (restart), so the new value is all growth since then.
func delta(prev, cur uint64) uint64 {
	if cur >= prev {
		return cur - prev
	}
	return cur
}

// RatesBetween returns the rates from prev to cur, or false when there is
// no usable previous read.
func RatesBetween(prev *Counters, cur Counters) (Rates, bool) {
	if prev == nil {
		return Rates{}, false
	}
	gap := cur.At.Sub(prev.At)
	if gap < minRateGap || gap > maxRateGap {
		return Rates{}, false
	}
	s := gap.Seconds()
	cpu := cur.CPUSeconds - prev.CPUSeconds
	if cpu < 0 {
		cpu = cur.CPUSeconds
	}
	r := Rates{
		Seconds: s, CPU: cpu / s,
		RxBps: float64(delta(prev.Rx, cur.Rx)) / s, TxBps: float64(delta(prev.Tx, cur.Tx)) / s,
		ReadBps: float64(delta(prev.ReadBytes, cur.ReadBytes)) / s, WrBps: float64(delta(prev.WriteBytes, cur.WriteBytes)) / s,
		Requests: delta(prev.Requests, cur.Requests), TxBytes: delta(prev.Tx, cur.Tx),
	}
	return r, true
}

func toInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func fromInt64(v int64) uint64 { return uint64(max(v, 0)) }

func counterParams(key string, c Counters) sqlc.PutMetricCountersParams {
	return sqlc.PutMetricCountersParams{
		Key: key, ReadAt: c.At, CpuSeconds: c.CPUSeconds, RxBytes: toInt64(c.Rx), TxBytes: toInt64(c.Tx),
		ReadBytes: toInt64(c.ReadBytes), WriteBytes: toInt64(c.WriteBytes), Requests: toInt64(c.Requests),
	}
}

func ptr[T any](v T) *T { return &v }

// CollectStats runs the per-minute read now (tests and tools).
func (w *Worker) CollectStats(ctx context.Context) error { return w.statsCollect(ctx, nil) }

// StatsHourly runs the hourly prune and disk measurement now.
func (w *Worker) StatsHourly(ctx context.Context) error { return w.statsHourly(ctx, nil) }

// statsCollect is the per-minute read. Each point is stored in the minute
// the agent read it. Each part (host, accounts, sites)
// fails on its own.
func (w *Worker) statsCollect(ctx context.Context, _ *asynq.Task) error {
	keys := []string{"host"}
	accounts, err := w.Q.StatsAccounts(ctx)
	if err != nil {
		return err
	}
	byName := map[string]sqlc.StatsAccountsRow{}
	for _, a := range accounts {
		byName[a.Name] = a
		keys = append(keys, "account:"+a.ID.String())
	}
	domains, err := w.Q.StatsDomains(ctx)
	if err != nil {
		return err
	}
	for _, d := range domains {
		keys = append(keys, "edge:"+d.Name)
	}
	rows, err := w.Q.GetMetricCounters(ctx, keys)
	if err != nil {
		return err
	}
	prev := map[string]*Counters{}
	for _, r := range rows {
		prev[r.Key] = &Counters{
			At: r.ReadAt, CPUSeconds: r.CpuSeconds, Rx: fromInt64(r.RxBytes), Tx: fromInt64(r.TxBytes),
			ReadBytes: fromInt64(r.ReadBytes), WriteBytes: fromInt64(r.WriteBytes), Requests: fromInt64(r.Requests),
		}
	}
	now := time.Now()
	if err := w.collectHost(ctx, prev); err != nil {
		w.Log.Warn("stats.host", "code", agentclient.ErrorCode(err))
	}
	if err := w.collectAccounts(ctx, prev, byName); err != nil {
		w.Log.Warn("stats.accounts", "code", agentclient.ErrorCode(err))
	}
	if !w.edgeSynced.Load() {
		// Once per worker start: re-send the edge config so Caddy runs the
		// current one (an upgraded agent adds the per-host metrics). The
		// agent leaves an unchanged config as it is.
		if err := w.applyEdge(ctx, nil); err == nil || errors.Is(err, errEdgeOff) {
			w.edgeSynced.Store(true)
		} else {
			w.Log.Warn("stats.edge_sync", "code", agentclient.ErrorCode(err))
		}
	}
	if err := w.collectSites(ctx, prev, domains); err != nil {
		w.Log.Warn("stats.sites", "code", agentclient.ErrorCode(err))
	}
	// Re-roll the buckets the new points fall in (and the previous one, for
	// points that arrived late).
	if err := w.Q.RollupMetrics5m(ctx, now.Add(-5*time.Minute).Truncate(5*time.Minute)); err != nil {
		return err
	}
	return w.Q.RollupMetrics1h(ctx, now.Add(-time.Hour).Truncate(time.Hour))
}

func (w *Worker) collectHost(ctx context.Context, prev map[string]*Counters) error {
	h, err := w.Agent.HostMetrics(ctx)
	if err != nil {
		return err
	}
	cur := Counters{At: time.Unix(0, h.GetReadUnixNano()), CPUSeconds: h.GetCpuBusySeconds(), Rx: h.GetNetRxBytes(), Tx: h.GetNetTxBytes()}
	if err := w.Q.PutMetricCounters(ctx, counterParams("host", cur)); err != nil {
		return err
	}
	p := sqlc.InsertMetricPointParams{
		Scope: ScopeHost, ScopeID: uuid.Nil, Ts: cur.At,
		MemBytes:      ptr(toInt64(h.GetMemoryTotalBytes() - min(h.GetMemoryAvailableBytes(), h.GetMemoryTotalBytes()))),
		MemTotalBytes: ptr(toInt64(h.GetMemoryTotalBytes())), Load1: ptr(h.GetLoad1()),
	}
	if t := h.GetDiskTotalBytes(); t > 0 {
		p.DiskTotalBytes, p.DiskUsedBytes = ptr(toInt64(t)), ptr(toInt64(h.GetDiskUsedBytes()))
	}
	if r, ok := RatesBetween(prev["host"], cur); ok && h.GetCpuCount() > 0 {
		p.CpuPct = ptr(min(r.CPU/float64(h.GetCpuCount())*100, 100))
		p.NetRxBps, p.NetTxBps = ptr(r.RxBps), ptr(r.TxBps)
	}
	return w.Q.InsertMetricPoint(ctx, p)
}

func (w *Worker) collectAccounts(ctx context.Context, prev map[string]*Counters, byName map[string]sqlc.StatsAccountsRow) error {
	us, apps, err := w.Agent.AccountMetrics(ctx)
	if err != nil {
		return err
	}
	if err := w.collectApps(ctx, apps); err != nil {
		w.Log.Warn("stats.apps", "err", err)
	}
	for _, u := range us {
		a, ok := byName[u.GetAccount()]
		if !ok {
			continue
		}
		key := "account:" + a.ID.String()
		cur := Counters{
			At: time.Unix(0, u.GetReadUnixNano()), CPUSeconds: u.GetCpuSeconds(), Rx: u.GetNetRxBytes(), Tx: u.GetNetTxBytes(),
			ReadBytes: u.GetDiskReadBytes(), WriteBytes: u.GetDiskWriteBytes(),
		}
		if err := w.Q.PutMetricCounters(ctx, counterParams(key, cur)); err != nil {
			return err
		}
		p := sqlc.InsertMetricPointParams{Scope: ScopeAccount, ScopeID: a.ID, Ts: cur.At, MemBytes: ptr(toInt64(u.GetMemoryBytes()))}
		if l := u.GetMemoryLimitBytes(); l > 0 {
			p.MemTotalBytes = ptr(toInt64(l))
		}
		if r, ok := RatesBetween(prev[key], cur); ok {
			p.CpuPct = ptr(r.CPU * 100)
			p.NetRxBps, p.NetTxBps, p.DiskReadBps, p.DiskWriteBps = ptr(r.RxBps), ptr(r.TxBps), ptr(r.ReadBps), ptr(r.WrBps)
		}
		if err := w.Q.InsertMetricPoint(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// collectApps stores one point per app: the sum of its running containers.
// Counters are kept per container (a deploy starts a new one, whose
// counters start at zero); a container's first read gives no rates yet.
func (w *Worker) collectApps(ctx context.Context, us []*agentv1.AppUsage) error {
	if len(us) == 0 {
		return nil
	}
	rows, err := w.Q.StatsApps(ctx)
	if err != nil {
		return err
	}
	owner := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		owner[r.ID] = r.Account
	}
	keys := make([]string, 0, len(us))
	for _, u := range us {
		keys = append(keys, "appctr:"+u.GetContainer())
	}
	prevRows, err := w.Q.GetMetricCounters(ctx, keys)
	if err != nil {
		return err
	}
	prev := map[string]*Counters{}
	for _, r := range prevRows {
		prev[r.Key] = &Counters{
			At: r.ReadAt, CPUSeconds: r.CpuSeconds, Rx: fromInt64(r.RxBytes), Tx: fromInt64(r.TxBytes),
			ReadBytes: fromInt64(r.ReadBytes), WriteBytes: fromInt64(r.WriteBytes),
		}
	}
	type sum struct {
		at                  time.Time
		mem, limit          uint64
		cpu, rx, tx, rd, wr float64
		rated               bool
	}
	sums := map[uuid.UUID]*sum{}
	for _, u := range us {
		id, err := uuid.Parse(u.GetAppId())
		if err != nil || owner[id] != u.GetAccount() {
			continue // gone, or not this account's
		}
		key := "appctr:" + u.GetContainer()
		cur := Counters{
			At: time.Unix(0, u.GetReadUnixNano()), CPUSeconds: u.GetCpuSeconds(), Rx: u.GetNetRxBytes(), Tx: u.GetNetTxBytes(),
			ReadBytes: u.GetDiskReadBytes(), WriteBytes: u.GetDiskWriteBytes(),
		}
		if err := w.Q.PutMetricCounters(ctx, counterParams(key, cur)); err != nil {
			return err
		}
		s := sums[id]
		if s == nil {
			s = &sum{at: cur.At}
			sums[id] = s
		}
		s.mem += u.GetMemoryBytes()
		s.limit = max(s.limit, u.GetMemoryLimitBytes())
		if r, ok := RatesBetween(prev[key], cur); ok {
			s.rated = true
			s.cpu += r.CPU
			s.rx, s.tx, s.rd, s.wr = s.rx+r.RxBps, s.tx+r.TxBps, s.rd+r.ReadBps, s.wr+r.WrBps
		}
	}
	for id, s := range sums {
		p := sqlc.InsertMetricPointParams{Scope: ScopeApp, ScopeID: id, Ts: s.at, MemBytes: ptr(toInt64(s.mem))}
		if s.limit > 0 {
			p.MemTotalBytes = ptr(toInt64(s.limit))
		}
		if s.rated {
			p.CpuPct = ptr(s.cpu * 100)
			p.NetRxBps, p.NetTxBps, p.DiskReadBps, p.DiskWriteBps = ptr(s.rx), ptr(s.tx), ptr(s.rd), ptr(s.wr)
		}
		if err := w.Q.InsertMetricPoint(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// collectSites sums each site's hosts. A host Caddy has no counter for yet
// (no request since Caddy started) counts as zero.
func (w *Worker) collectSites(ctx context.Context, prev map[string]*Counters, domains []sqlc.StatsDomainsRow) error {
	t, err := w.Agent.EdgeTraffic(ctx)
	if err != nil {
		return err
	}
	at := time.Unix(0, t.GetReadUnixNano())
	byHost := map[string]Counters{}
	for _, h := range t.GetHosts() {
		byHost[h.GetHost()] = Counters{At: at, Requests: h.GetRequests(), Tx: h.GetResponseBytes()}
	}
	type sum struct {
		req, bytes uint64
		ok         bool
	}
	sites := map[uuid.UUID]*sum{}
	apps := map[uuid.UUID]*sum{}
	for _, d := range domains {
		var s *sum
		switch {
		case d.SiteID != nil:
			if s = sites[*d.SiteID]; s == nil {
				s = &sum{ok: true}
				sites[*d.SiteID] = s
			}
		case d.AppID != nil:
			if s = apps[*d.AppID]; s == nil {
				s = &sum{ok: true}
				apps[*d.AppID] = s
			}
		default:
			continue
		}
		cur := byHost[d.Name]
		cur.At = at
		key := "edge:" + d.Name
		if err := w.Q.PutMetricCounters(ctx, counterParams(key, cur)); err != nil {
			return err
		}
		r, ok := RatesBetween(prev[key], cur)
		if !ok {
			s.ok = false
			continue
		}
		s.req += r.Requests
		s.bytes += r.TxBytes
	}
	for scope, m := range map[string]map[uuid.UUID]*sum{ScopeSite: sites, ScopeApp: apps} {
		for id, s := range m {
			if !s.ok {
				continue // first read after a start or a gap: no counts yet
			}
			if err := w.Q.InsertMetricPoint(ctx, sqlc.InsertMetricPointParams{
				Scope: scope, ScopeID: id, Ts: at, Requests: ptr(toInt64(s.req)), BytesOut: ptr(toInt64(s.bytes)),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// statsHourly prunes old points and measures every active account's disk.
func (w *Worker) statsHourly(ctx context.Context, _ *asynq.Task) error {
	if n, err := w.Q.PruneMetrics(ctx); err != nil {
		return err
	} else if n > 0 {
		w.Log.Info("stats.pruned", "points", n)
	}
	if err := w.Q.PruneMetricCounters(ctx); err != nil {
		return err
	}
	accounts, err := w.Q.StatsAccounts(ctx)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.Status != AccountActive && a.Status != AccountSuspended {
			continue
		}
		if err := w.measureDisk(ctx, a); err != nil {
			w.Log.Warn("stats.disk", "account", a.Name, "code", agentclient.ErrorCode(err))
		}
	}
	return nil
}

// DiskLimitBytes returns limits.disk_mb in bytes, 0 when unset.
func DiskLimitBytes(raw []byte) int64 {
	return limits.Parse(raw).Disk() << 20
}

func (w *Worker) measureDisk(ctx context.Context, a sqlc.StatsAccountsRow) error {
	r, err := w.Agent.DiskUsage(ctx, agentclient.Account{Name: a.Name, UID: uint32(a.LinuxUid)}) //nolint:gosec // CHECK constraint keeps it in 20000..59999
	if err != nil {
		return err
	}
	used := toInt64(r.GetUsedBytes())
	if err := w.Q.PutAccountDiskUsage(ctx, sqlc.PutAccountDiskUsageParams{AccountID: a.ID, UsedBytes: used, Complete: r.GetComplete()}); err != nil {
		return err
	}
	limit := DiskLimitBytes(a.Limits)
	// Again every hour, so that quotas turned on later, or a restored disk,
	// get the limits without anybody asking.
	if _, err := w.Agent.SetDiskLimit(ctx, agentclient.Account{Name: a.Name, UID: uint32(a.LinuxUid)}, uint64(limit>>20)); err != nil { //nolint:gosec // as above, and never negative
		w.Log.Warn("stats.disk_limit", "account", a.Name, "code", agentclient.ErrorCode(err))
	}
	if limit == 0 || used*100 < limit*DiskWarnPercent {
		return nil
	}
	claimed, err := w.Q.ClaimDiskNotice(ctx, a.ID)
	if err != nil || len(claimed) == 0 {
		return err
	}
	link := "/dashboard?account=" + a.ID.String()
	return w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: a.OwnerID, Kind: "disk", Title: "Disk almost full",
		Body: fmt.Sprintf("%s uses %d%% of its %d MB disk limit.", a.Name, used*100/limit, limit>>20),
		Link: &link,
	})
}
