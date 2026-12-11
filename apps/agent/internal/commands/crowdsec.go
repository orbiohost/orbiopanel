package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// CrowdSec (PLAN P3-D5, Phase 3 step 6): the panel lists CrowdSec's
// decisions and lifts them, through cscli. Blocking itself is the job of a
// CrowdSec bouncer (crowdsec-firewall-bouncer), which the panel only counts.

// CrowdSecConfig turns CrowdSec on; a nil Cscli leaves it off.
type CrowdSecConfig struct {
	Cscli func(ctx context.Context, args []string) ([]byte, error)
}

const (
	cscliTimeout = 30 * time.Second
	maxCscliOut  = 16 << 20
	// maxDecisions bounds the list sent to the panel.
	maxDecisions = 1000
)

var (
	errCrowdSecOff       = status.Error(codes.FailedPrecondition, "crowdsec_unavailable")
	errCrowdSecFailed    = status.Error(codes.Unavailable, "crowdsec_failed")
	errDecisionNotFound  = status.Error(codes.NotFound, "decision_not_found")
	errInvalidCrowdSec   = status.Error(codes.InvalidArgument, "invalid_crowdsec_request")
	cscliDeleted         = regexp.MustCompile(`(\d+) decision\(s\) deleted`)
	errUnexpectedCscliIO = errors.New("unexpected cscli output")
)

// HostCscli runs /usr/bin/cscli through execsafe.
func HostCscli(ctx context.Context, args []string) ([]byte, error) {
	res, err := execsafe.Run(ctx, execsafe.Cscli, args, execsafe.Options{Timeout: cscliTimeout, MaxOutput: maxCscliOut})
	if err != nil {
		return nil, err
	}
	// cscli logs to stderr; callers that look for a message see both.
	return append(res.Stdout, res.Stderr...), nil
}

// ContainerCscli runs cscli in a CrowdSec container (development).
func ContainerCscli(d *Docker, name string) func(ctx context.Context, args []string) ([]byte, error) {
	return func(ctx context.Context, args []string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, cscliTimeout)
		defer cancel()
		res, err := d.exec(ctx, name, execSpec{User: "0:0", Cmd: append([]string{"cscli"}, args...), MaxStdout: maxCscliOut, MaxStderr: 64 << 10})
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("cscli exited with %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		return append(res.Stdout, res.Stderr...), nil
	}
}

type cscliAlert struct {
	Decisions []struct {
		ID        int64  `json:"id"`
		Type      string `json:"type"`
		Scope     string `json:"scope"`
		Value     string `json:"value"`
		Origin    string `json:"origin"`
		Scenario  string `json:"scenario"`
		Duration  string `json:"duration"`
		Simulated bool   `json:"simulated"`
	} `json:"decisions"`
}

// decodeCscli reads the JSON list at the start of cscli's output (its log
// lines may follow); "null" is an empty list.
func decodeCscli(out []byte, v any) error {
	s := bytes.TrimSpace(out)
	if bytes.HasPrefix(s, []byte("null")) {
		return nil
	}
	if !bytes.HasPrefix(s, []byte("[")) {
		return errUnexpectedCscliIO
	}
	if err := json.NewDecoder(bytes.NewReader(s)).Decode(v); err != nil {
		return errUnexpectedCscliIO
	}
	return nil
}

func clipTo(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ParseDecisions turns `cscli decisions list -o json` into decisions, newest
// alert first as cscli lists them. Values that are not addresses or networks
// (a country, an AS) are kept as they are.
func ParseDecisions(out []byte) ([]*agentv1.CrowdSecDecision, bool, error) {
	var alerts []cscliAlert
	if err := decodeCscli(out, &alerts); err != nil {
		return nil, false, err
	}
	var res []*agentv1.CrowdSecDecision
	for _, a := range alerts {
		for _, d := range a.Decisions {
			if d.ID <= 0 || d.Simulated || d.Value == "" {
				continue
			}
			if len(res) == maxDecisions {
				return res, true, nil
			}
			left, err := time.ParseDuration(d.Duration)
			if err != nil || left < 0 {
				left = 0
			}
			v := d.Value
			if p, err := netip.ParsePrefix(v); err == nil {
				v = p.Masked().String()
			} else if ip, err := netip.ParseAddr(v); err == nil {
				v = ip.String()
			}
			res = append(res, &agentv1.CrowdSecDecision{
				Id: d.ID, Type: clipTo(d.Type, 40), Scope: clipTo(d.Scope, 40), Value: clipTo(v, 200),
				Origin: clipTo(d.Origin, 60), Scenario: clipTo(d.Scenario, 200), ExpiresInSeconds: int64(left / time.Second),
			})
		}
	}
	return res, false, nil
}

// ParseBouncers counts the bouncers that are not revoked.
func ParseBouncers(out []byte) (int32, error) {
	var bs []struct {
		Revoked bool `json:"revoked"`
	}
	if err := decodeCscli(out, &bs); err != nil {
		return 0, err
	}
	var n int32
	for _, b := range bs {
		if !b.Revoked {
			n++
		}
	}
	return n, nil
}

// CrowdSecStatus lists the active decisions and counts the bouncers.
func (s *Service) CrowdSecStatus(ctx context.Context, _ *agentv1.CrowdSecStatusRequest) (*agentv1.CrowdSecStatusResponse, error) {
	if s.CrowdSec.Cscli == nil {
		return nil, errCrowdSecOff
	}
	out, err := s.CrowdSec.Cscli(ctx, []string{"decisions", "list", "-o", "json", "--limit", "0"})
	if err != nil {
		slog.Warn("crowdsec.list", "err", err)
		return nil, errCrowdSecFailed
	}
	ds, truncated, err := ParseDecisions(out)
	if err != nil {
		return nil, errCrowdSecFailed
	}
	res := &agentv1.CrowdSecStatusResponse{Decisions: ds, Truncated: truncated, Bouncers: -1}
	if out, err := s.CrowdSec.Cscli(ctx, []string{"bouncers", "list", "-o", "json"}); err == nil {
		if n, err := ParseBouncers(out); err == nil {
			res.Bouncers = n
		}
	}
	return res, nil
}

// CrowdSecDeleteDecision lifts one decision.
func (s *Service) CrowdSecDeleteDecision(ctx context.Context, req *agentv1.CrowdSecDeleteDecisionRequest) (*agentv1.CrowdSecDeleteDecisionResponse, error) {
	if s.CrowdSec.Cscli == nil {
		return nil, errCrowdSecOff
	}
	if req.GetId() <= 0 {
		return nil, errInvalidCrowdSec
	}
	out, err := s.CrowdSec.Cscli(ctx, []string{"decisions", "delete", "--id", strconv.FormatInt(req.GetId(), 10)})
	if err != nil {
		slog.Warn("crowdsec.delete", "err", err)
		return nil, errCrowdSecFailed
	}
	m := cscliDeleted.FindSubmatch(out)
	if m == nil {
		return nil, errCrowdSecFailed
	}
	if string(m[1]) == "0" {
		return nil, errDecisionNotFound
	}
	return &agentv1.CrowdSecDeleteDecisionResponse{}, nil
}
