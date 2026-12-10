package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
)

// statsWindow maps a range to the resolution it is read at and its start.
// 1h shows one-minute points, 24h five-minute points, longer ranges hourly.
func statsWindow(r string, now time.Time) (res int32, since time.Time) {
	switch r {
	case "1h":
		return 60, now.Add(-time.Hour)
	case "7d":
		return 3600, now.Add(-7 * 24 * time.Hour)
	case "30d":
		return 3600, now.Add(-30 * 24 * time.Hour)
	default: // 24h
		return 300, now.Add(-24 * time.Hour)
	}
}

type statsIn struct {
	Range string `query:"range" enum:"1h,24h,7d,30d" default:"24h" doc:"1h: one-minute points; 24h: five-minute points; 7d and 30d: hourly points"`
}

type statsByIDIn struct {
	ID    uuid.UUID `path:"id"`
	Range string    `query:"range" enum:"1h,24h,7d,30d" default:"24h" doc:"1h: one-minute points; 24h: five-minute points; 7d and 30d: hourly points"`
}

type statsHeader struct {
	Range       string
	StepSeconds int32
}

type hostPoint struct {
	T                time.Time `json:"t" doc:"Start of the bucket"`
	CPUPercent       *float64  `json:"cpu_percent,omitempty" doc:"Of all CPUs, 0-100"`
	MemoryUsedBytes  *int64    `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes *int64    `json:"memory_total_bytes,omitempty"`
	Load1            *float64  `json:"load1,omitempty"`
	NetRxBps         *float64  `json:"net_rx_bps,omitempty" doc:"Bytes per second received"`
	NetTxBps         *float64  `json:"net_tx_bps,omitempty" doc:"Bytes per second sent"`
	DiskUsedBytes    *int64    `json:"disk_used_bytes,omitempty" doc:"Of the filesystem holding the account homes"`
	DiskTotalBytes   *int64    `json:"disk_total_bytes,omitempty"`
}

type accountPoint struct {
	T                time.Time `json:"t"`
	CPUPercent       *float64  `json:"cpu_percent,omitempty" doc:"Of one CPU; above 100 when more than one is busy"`
	MemoryBytes      *int64    `json:"memory_bytes,omitempty"`
	MemoryLimitBytes *int64    `json:"memory_limit_bytes,omitempty"`
	NetRxBps         *float64  `json:"net_rx_bps,omitempty"`
	NetTxBps         *float64  `json:"net_tx_bps,omitempty"`
	DiskReadBps      *float64  `json:"disk_read_bps,omitempty"`
	DiskWriteBps     *float64  `json:"disk_write_bps,omitempty"`
}

type accountDisk struct {
	UsedBytes  int64     `json:"used_bytes"`
	LimitBytes int64     `json:"limit_bytes" doc:"limits.disk_mb in bytes; 0 when there is no limit"`
	Complete   bool      `json:"complete" doc:"False when the walk stopped early or skipped unreadable folders: used_bytes is then a lower bound"`
	MeasuredAt time.Time `json:"measured_at"`
}

type sitePoint struct {
	T        time.Time `json:"t"`
	Requests int64     `json:"requests"`
	Bytes    int64     `json:"bytes" doc:"Response bytes sent"`
}

type appPoint struct {
	T                time.Time `json:"t"`
	CPUPercent       *float64  `json:"cpu_percent,omitempty" doc:"Of one CPU, all the app's containers together"`
	MemoryBytes      *int64    `json:"memory_bytes,omitempty"`
	MemoryLimitBytes *int64    `json:"memory_limit_bytes,omitempty"`
	NetRxBps         *float64  `json:"net_rx_bps,omitempty"`
	NetTxBps         *float64  `json:"net_tx_bps,omitempty"`
	Requests         int64     `json:"requests" doc:"Requests to the app's domains in the bucket"`
	Bytes            int64     `json:"bytes" doc:"Response bytes sent"`
}

func (s *Server) points(ctx context.Context, scope string, id uuid.UUID, rng string) (statsHeader, []sqlc.ListMetricPointsRow, error) {
	res, since := statsWindow(rng, time.Now())
	if rng == "" {
		rng = "24h"
	}
	rows, err := s.Q.ListMetricPoints(ctx, sqlc.ListMetricPointsParams{Scope: scope, ScopeID: id, Res: res, Since: since})
	return statsHeader{Range: rng, StepSeconds: res}, rows, err
}

func deref[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}

func (s *Server) registerStats() {
	tags := []string{"stats"}

	type hostOut struct {
		Body struct {
			Range       string      `json:"range"`
			StepSeconds int32       `json:"step_seconds" doc:"Spacing of the points; a missing point means no data (gaps are not filled)"`
			Points      []hostPoint `json:"points"`
		}
	}
	huma.Register(s.api, op("getHostStats", http.MethodGet, "/api/v1/stats/host", "Host CPU, memory, network and disk over time (admin)", tags, false),
		func(ctx context.Context, in *statsIn) (*hostOut, error) {
			if _, err := s.authorize(ctx, authz.StatsRead, authz.Resource{}, "system", ""); err != nil {
				return nil, err
			}
			h, rows, err := s.points(ctx, jobs.ScopeHost, uuid.Nil, in.Range)
			if err != nil {
				return nil, err
			}
			o := &hostOut{}
			o.Body.Range, o.Body.StepSeconds, o.Body.Points = h.Range, h.StepSeconds, make([]hostPoint, 0, len(rows))
			for _, r := range rows {
				o.Body.Points = append(o.Body.Points, hostPoint{
					T: r.Ts, CPUPercent: r.CpuPct, MemoryUsedBytes: r.MemBytes, MemoryTotalBytes: r.MemTotalBytes, Load1: r.Load1,
					NetRxBps: r.NetRxBps, NetTxBps: r.NetTxBps, DiskUsedBytes: r.DiskUsedBytes, DiskTotalBytes: r.DiskTotalBytes,
				})
			}
			return o, nil
		})

	type accountOut struct {
		Body struct {
			Range       string         `json:"range"`
			StepSeconds int32          `json:"step_seconds" doc:"Spacing of the points; a missing point means no data (gaps are not filled)"`
			Disk        *accountDisk   `json:"disk,omitempty" doc:"Measured hourly; absent until the first measurement"`
			Points      []accountPoint `json:"points"`
		}
	}
	huma.Register(s.api, op("getAccountStats", http.MethodGet, "/api/v1/accounts/{id}/stats", "A hosting account's CPU, memory, network, disk I/O and disk use", tags, false),
		func(ctx context.Context, in *statsByIDIn) (*accountOut, error) {
			a, _, err := s.loadAccountFor(ctx, in.ID, authz.StatsRead)
			if err != nil {
				return nil, err
			}
			h, rows, err := s.points(ctx, jobs.ScopeAccount, a.ID, in.Range)
			if err != nil {
				return nil, err
			}
			o := &accountOut{}
			o.Body.Range, o.Body.StepSeconds, o.Body.Points = h.Range, h.StepSeconds, make([]accountPoint, 0, len(rows))
			for _, r := range rows {
				o.Body.Points = append(o.Body.Points, accountPoint{
					T: r.Ts, CPUPercent: r.CpuPct, MemoryBytes: r.MemBytes, MemoryLimitBytes: r.MemTotalBytes,
					NetRxBps: r.NetRxBps, NetTxBps: r.NetTxBps, DiskReadBps: r.DiskReadBps, DiskWriteBps: r.DiskWriteBps,
				})
			}
			d, err := s.Q.GetAccountDiskUsage(ctx, a.ID)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
			case err != nil:
				return nil, err
			default:
				o.Body.Disk = &accountDisk{UsedBytes: d.UsedBytes, LimitBytes: jobs.DiskLimitBytes(a.Limits), Complete: d.Complete, MeasuredAt: d.MeasuredAt}
			}
			return o, nil
		})

	type siteOut struct {
		Body struct {
			Range         string      `json:"range"`
			StepSeconds   int32       `json:"step_seconds" doc:"Spacing of the points; a missing point means no data (gaps are not filled)"`
			TotalRequests int64       `json:"total_requests"`
			TotalBytes    int64       `json:"total_bytes"`
			Points        []sitePoint `json:"points"`
		}
	}
	type appOut struct {
		Body struct {
			Range         string     `json:"range"`
			StepSeconds   int32      `json:"step_seconds" doc:"Spacing of the points; a missing point means no data (gaps are not filled)"`
			TotalRequests int64      `json:"total_requests"`
			TotalBytes    int64      `json:"total_bytes"`
			Points        []appPoint `json:"points"`
		}
	}
	huma.Register(s.api, op("getAppStats", http.MethodGet, "/api/v1/apps/{id}/stats", "An app's CPU, memory, network and requests", tags, false),
		func(ctx context.Context, in *statsByIDIn) (*appOut, error) {
			app, _, err := s.loadAppFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			h, rows, err := s.points(ctx, jobs.ScopeApp, app.ID, in.Range)
			if err != nil {
				return nil, err
			}
			o := &appOut{}
			o.Body.Range, o.Body.StepSeconds, o.Body.Points = h.Range, h.StepSeconds, make([]appPoint, 0, len(rows))
			for _, r := range rows {
				p := appPoint{
					T: r.Ts, CPUPercent: r.CpuPct, MemoryBytes: r.MemBytes, MemoryLimitBytes: r.MemTotalBytes,
					NetRxBps: r.NetRxBps, NetTxBps: r.NetTxBps, Requests: deref(r.Requests), Bytes: deref(r.BytesOut),
				}
				o.Body.TotalRequests += p.Requests
				o.Body.TotalBytes += p.Bytes
				o.Body.Points = append(o.Body.Points, p)
			}
			return o, nil
		})

	huma.Register(s.api, op("getSiteStats", http.MethodGet, "/api/v1/sites/{id}/stats", "A site's requests and bandwidth (all its domains together)", tags, false),
		func(ctx context.Context, in *statsByIDIn) (*siteOut, error) {
			site, _, err := s.loadSiteFor(ctx, in.ID, authz.StatsRead)
			if err != nil {
				return nil, err
			}
			h, rows, err := s.points(ctx, jobs.ScopeSite, site.ID, in.Range)
			if err != nil {
				return nil, err
			}
			o := &siteOut{}
			o.Body.Range, o.Body.StepSeconds, o.Body.Points = h.Range, h.StepSeconds, make([]sitePoint, 0, len(rows))
			for _, r := range rows {
				p := sitePoint{T: r.Ts, Requests: deref(r.Requests), Bytes: deref(r.BytesOut)}
				o.Body.TotalRequests += p.Requests
				o.Body.TotalBytes += p.Bytes
				o.Body.Points = append(o.Body.Points, p)
			}
			return o, nil
		})
}
