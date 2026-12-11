package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
)

// CrowdSec (PLAN P3-D5, Phase 3 step 6): its decisions, listed and lifted
// through the agent's cscli. Admins only.

type crowdSecDecisionBody struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type" doc:"ban, captcha, ..."`
	Scope     string    `json:"scope" doc:"Ip, Range, Country, AS, ..."`
	Value     string    `json:"value"`
	Origin    string    `json:"origin" doc:"crowdsec (a scenario on this server), cscli (by hand), CAPI or lists (community)"`
	Scenario  string    `json:"scenario"`
	ExpiresAt time.Time `json:"expires_at"`
}

type crowdSecBody struct {
	Available bool                   `json:"available" doc:"False when the agent was started without --crowdsec"`
	Bouncers  int32                  `json:"bouncers" doc:"Bouncers that enforce decisions; 0 means nothing is blocked; -1 unknown"`
	Truncated bool                   `json:"truncated" doc:"Over 1,000 decisions: only the first are listed"`
	Decisions []crowdSecDecisionBody `json:"decisions"`
}

func (s *Server) crowdSecAvailable(ctx context.Context) bool {
	if s.Agent == nil {
		return false
	}
	si, err := s.Agent.SystemInfo(ctx)
	return err == nil && si.GetCrowdsec()
}

func (s *Server) crowdSecState(ctx context.Context) (*crowdSecBody, error) {
	b := &crowdSecBody{Decisions: []crowdSecDecisionBody{}}
	if !s.crowdSecAvailable(ctx) {
		return b, nil
	}
	res, err := s.Agent.CrowdSecStatus(ctx)
	if err != nil {
		return nil, apiErr(http.StatusBadGateway, agentclient.ErrorCode(err))
	}
	b.Available, b.Bouncers, b.Truncated = true, res.GetBouncers(), res.GetTruncated()
	now := s.now()
	for _, d := range res.GetDecisions() {
		b.Decisions = append(b.Decisions, crowdSecDecisionBody{
			ID: d.GetId(), Type: d.GetType(), Scope: d.GetScope(), Value: d.GetValue(), Origin: d.GetOrigin(), Scenario: d.GetScenario(),
			ExpiresAt: now.Add(time.Duration(d.GetExpiresInSeconds()) * time.Second).Truncate(time.Second),
		})
	}
	return b, nil
}

func (s *Server) registerCrowdSec() {
	tags := []string{"security"}
	type stateOut struct{ Body crowdSecBody }
	huma.Register(s.api, op("getCrowdSec", http.MethodGet, "/api/v1/security/crowdsec", "CrowdSec's active decisions", tags, false),
		func(ctx context.Context, _ *struct{}) (*stateOut, error) {
			if _, err := s.securityAdmin(ctx, false); err != nil {
				return nil, err
			}
			b, err := s.crowdSecState(ctx)
			if err != nil {
				return nil, err
			}
			return &stateOut{Body: *b}, nil
		})

	// A string, so that authentication runs before the id is checked.
	type idIn struct {
		ID string `path:"id" maxLength:"64" doc:"The decision id, a positive integer"`
	}
	del := op("deleteCrowdSecDecision", http.MethodDelete, "/api/v1/security/crowdsec/decisions/{id}", "Lift a CrowdSec decision", tags, false)
	del.DefaultStatus = http.StatusNoContent
	huma.Register(s.api, del, func(ctx context.Context, in *idIn) (*struct{}, error) {
		if _, err := s.securityAdmin(ctx, true); err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(in.ID, 10, 64)
		if err != nil || id <= 0 {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_crowdsec_request")
		}
		if !s.crowdSecAvailable(ctx) {
			return nil, apiErr(http.StatusServiceUnavailable, "crowdsec_unavailable")
		}
		target := strconv.FormatInt(id, 10)
		if err := s.Agent.CrowdSecDeleteDecision(ctx, id); err != nil {
			code := agentclient.ErrorCode(err)
			_ = s.Audit.Write(ctx, audit.Entry{Action: "security.crowdsec.delete", TargetType: "crowdsec_decision", TargetID: target, Result: audit.Error,
				Metadata: map[string]any{"error": code}})
			switch code {
			case "decision_not_found":
				return nil, errNotFound()
			case "crowdsec_unavailable":
				return nil, apiErr(http.StatusServiceUnavailable, code)
			}
			return nil, apiErr(http.StatusBadGateway, code)
		}
		_ = s.Audit.Write(ctx, audit.Entry{Action: "security.crowdsec.delete", TargetType: "crowdsec_decision", TargetID: target, Result: audit.Success})
		return nil, nil //nolint:nilnil // 204
	})
}
