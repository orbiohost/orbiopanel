package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/auth"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

func reqctxClearCookie(ctx context.Context) { reqctx.From(ctx).SetCookie(auth.ClearCookie()) }

// authorize checks policy and audits denials.
func (s *Server) authorize(ctx context.Context, action authz.Action, res authz.Resource, targetType, targetID string) (*reqctx.Principal, error) {
	p, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	if !authz.Can(p, action, res) {
		_ = s.Audit.Write(ctx, audit.Entry{Action: string(action), TargetType: targetType, TargetID: targetID, Result: audit.Denied})
		// 404 for owned resources so existence is not revealed; 403 for system actions.
		if res.OwnerID != nil {
			return nil, errNotFound()
		}
		return nil, errForbidden()
	}
	return p, nil
}

type jobBody struct {
	ID         uuid.UUID  `json:"id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status" enum:"queued,running,succeeded,failed,cancelled"`
	Progress   int32      `json:"progress"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func toJobBody(j sqlc.Job) jobBody {
	b := jobBody{ID: j.ID, Kind: j.Kind, Status: j.Status, Progress: j.Progress, CreatedAt: j.CreatedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt}
	if j.Error != nil {
		b.Error = *j.Error
	}
	return b
}

// loadJobFor fetches a job and checks the caller may read it.
func (s *Server) loadJobFor(ctx context.Context, id uuid.UUID) (sqlc.Job, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.Job{}, err
	}
	j, err := s.Q.GetJob(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, errNotFound()
	} else if err != nil {
		return j, errInternal()
	}
	owner, err := s.Q.GetUserByID(ctx, j.OwnerID)
	if err != nil {
		return j, errInternal()
	}
	_, err = s.authorize(ctx, authz.JobRead, authz.Resource{OwnerID: &j.OwnerID, OwnerParentID: owner.ParentID}, "job", id.String())
	return j, err
}

func (s *Server) registerSystem() {
	type infoOut struct {
		Body struct {
			Hostname             string    `json:"hostname"`
			OS                   string    `json:"os"`
			Kernel               string    `json:"kernel"`
			Arch                 string    `json:"arch"`
			UptimeSeconds        uint64    `json:"uptime_seconds"`
			CPUCount             uint32    `json:"cpu_count"`
			MemoryTotalBytes     uint64    `json:"memory_total_bytes"`
			MemoryAvailableBytes uint64    `json:"memory_available_bytes"`
			Load                 []float64 `json:"load" doc:"1, 5 and 15 minute load averages"`
			AgentVersion         string    `json:"agent_version"`
			ServerTime           time.Time `json:"server_time"`
		}
	}
	huma.Register(s.api, op("getSystemInfo", http.MethodGet, "/api/v1/system/info", "Host facts from the root agent", []string{"system"}, false),
		func(ctx context.Context, _ *struct{}) (*infoOut, error) {
			if _, err := s.authorize(ctx, authz.SystemInfo, authz.Resource{}, "system", ""); err != nil {
				return nil, err
			}
			si, err := s.Agent.SystemInfo(ctx)
			if err != nil {
				s.Log.Warn("agent.system_info", "err", err)
				return nil, apiErr(http.StatusBadGateway, "agent_unavailable")
			}
			o := &infoOut{}
			b := &o.Body
			b.Hostname, b.OS, b.Kernel, b.Arch = si.GetHostname(), si.GetOsPrettyName(), si.GetKernelRelease(), si.GetArch()
			b.UptimeSeconds, b.CPUCount = si.GetUptimeSeconds(), si.GetCpuCount()
			b.MemoryTotalBytes, b.MemoryAvailableBytes = si.GetMemoryTotalBytes(), si.GetMemoryAvailableBytes()
			b.Load = []float64{si.GetLoad1(), si.GetLoad5(), si.GetLoad15()}
			b.AgentVersion, b.ServerTime = si.GetAgentVersion(), si.GetServerTime().AsTime()
			return o, nil
		})

	type jobOut struct{ Body jobBody }
	diag := op("runDiagnostics", http.MethodPost, "/api/v1/system/diagnostics", "Run system diagnostics in the background", []string{"system"}, false)
	diag.DefaultStatus = http.StatusAccepted
	huma.Register(s.api, diag, func(ctx context.Context, _ *struct{}) (*jobOut, error) {
		p, err := s.authorize(ctx, authz.SystemDiagnostics, authz.Resource{}, "system", "")
		if err != nil {
			return nil, err
		}
		if err := s.limit(ctx, ratelimit.ExpensivePerUsr, p.UserID.String()); err != nil {
			return nil, err
		}
		j, err := s.Jobs.EnqueueDiagnostics(ctx, p.UserID)
		if err != nil {
			return nil, errInternal()
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "system.diagnostics.start", TargetType: "job", TargetID: j.ID.String()})
		return &jobOut{Body: toJobBody(j)}, nil
	})

	type jobIDIn struct {
		ID uuid.UUID `path:"id"`
	}
	huma.Register(s.api, op("getJob", http.MethodGet, "/api/v1/jobs/{id}", "Get a background job", []string{"jobs"}, false),
		func(ctx context.Context, in *jobIDIn) (*jobOut, error) {
			j, err := s.loadJobFor(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			return &jobOut{Body: toJobBody(j)}, nil
		})

	type logsIn struct {
		ID    uuid.UUID `path:"id"`
		After int64     `query:"after" minimum:"0" doc:"Return lines with id greater than this"`
		Limit int32     `query:"limit" minimum:"1" maximum:"1000" default:"500"`
	}
	type logLine struct {
		ID    int64     `json:"id"`
		At    time.Time `json:"at"`
		Level string    `json:"level" enum:"info,warn,error"`
		Line  string    `json:"line"`
	}
	type logsOut struct {
		Body struct {
			Items []logLine `json:"items"`
		}
	}
	huma.Register(s.api, op("getJobLogs", http.MethodGet, "/api/v1/jobs/{id}/logs", "Get a job's log lines", []string{"jobs"}, false),
		func(ctx context.Context, in *logsIn) (*logsOut, error) {
			if _, err := s.loadJobFor(ctx, in.ID); err != nil {
				return nil, err
			}
			rows, err := s.Q.ListJobLogs(ctx, sqlc.ListJobLogsParams{JobID: in.ID, AfterID: in.After, Lim: in.Limit})
			if err != nil {
				return nil, errInternal()
			}
			o := &logsOut{}
			o.Body.Items = make([]logLine, 0, len(rows))
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, logLine{ID: r.ID, At: r.At, Level: r.Level, Line: r.Line})
			}
			return o, nil
		})
}
