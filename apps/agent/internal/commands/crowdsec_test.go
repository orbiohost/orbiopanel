package commands

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Trimmed from cscli 1.8.3: decisions list -o json, newest alert first.
const cscliList = `[
 {"decisions": [{"duration": "29m59s", "id": 2, "origin": "cscli", "scenario": "manual 'ban' from 'localhost'",
   "scope": "Range", "simulated": false, "type": "ban", "value": "203.0.113.0/24"}], "id": 2},
 {"decisions": [{"duration": "1h59m59.5s", "id": 1, "origin": "crowdsec", "scenario": "crowdsecurity/ssh-bf",
   "scope": "Ip", "simulated": false, "type": "ban", "value": "198.51.100.7"},
  {"duration": "4h", "id": 3, "origin": "crowdsec", "scenario": "crowdsecurity/ssh-bf",
   "scope": "Ip", "simulated": true, "type": "ban", "value": "198.51.100.8"},
  {"duration": "-3s", "id": 4, "origin": "crowdsec", "scenario": "x", "scope": "Country", "type": "ban", "value": "XX"}], "id": 1}
]`

func TestParseDecisions(t *testing.T) {
	ds, truncated, err := ParseDecisions([]byte(cscliList + "\ntime=\"...\" level=info msg=done\n"))
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	var got []string
	for _, d := range ds {
		got = append(got, d.GetValue()+"/"+d.GetScope()+"/"+d.GetOrigin())
	}
	want := []string{"203.0.113.0/24/Range/cscli", "198.51.100.7/Ip/crowdsec", "XX/Country/crowdsec"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	if ds[1].GetExpiresInSeconds() != 7199 || ds[2].GetExpiresInSeconds() != 0 {
		t.Errorf("expiry %d %d", ds[1].GetExpiresInSeconds(), ds[2].GetExpiresInSeconds())
	}
	for _, empty := range []string{"null", "[]", "null\nlevel=info"} {
		if ds, _, err := ParseDecisions([]byte(empty)); err != nil || len(ds) != 0 {
			t.Errorf("%q: %v %v", empty, ds, err)
		}
	}
	if _, _, err := ParseDecisions([]byte("level=fatal msg=\"cannot connect\"")); err == nil {
		t.Error("an error message parsed as decisions")
	}
	if n, err := ParseBouncers([]byte(`[{"name":"fw","revoked":false},{"name":"old","revoked":true}]`)); err != nil || n != 1 {
		t.Errorf("bouncers %d %v", n, err)
	}
}

func TestCrowdSecCommands(t *testing.T) {
	var calls [][]string
	deleted := "1"
	s := &Service{CrowdSec: CrowdSecConfig{Cscli: func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, args)
		switch strings.Join(args[:2], " ") {
		case "decisions list":
			return []byte(cscliList), nil
		case "bouncers list":
			return []byte("[]"), nil
		case "decisions delete":
			return []byte(`time="x" level=info msg="` + deleted + ` decision(s) deleted"`), nil
		}
		return nil, errors.New("unexpected")
	}}}
	ctx := context.Background()
	res, err := s.CrowdSecStatus(ctx, &agentv1.CrowdSecStatusRequest{Meta: meta()})
	if err != nil || len(res.GetDecisions()) != 3 || res.GetBouncers() != 0 {
		t.Fatalf("status %v %v", res, err)
	}
	if _, err := s.CrowdSecDeleteDecision(ctx, &agentv1.CrowdSecDeleteDecisionRequest{Meta: meta(), Id: 2}); err != nil {
		t.Fatal(err)
	}
	if last := calls[len(calls)-1]; !slices.Equal(last, []string{"decisions", "delete", "--id", "2"}) {
		t.Fatalf("args %v", last)
	}
	deleted = "0"
	_, err = s.CrowdSecDeleteDecision(ctx, &agentv1.CrowdSecDeleteDecisionRequest{Meta: meta(), Id: 9})
	wantMsg(t, err, "decision_not_found")
	_, err = s.CrowdSecDeleteDecision(ctx, &agentv1.CrowdSecDeleteDecisionRequest{Meta: meta(), Id: -1})
	wantMsg(t, err, "invalid_crowdsec_request")
	_, err = (&Service{}).CrowdSecStatus(ctx, &agentv1.CrowdSecStatusRequest{Meta: meta()})
	wantMsg(t, err, "crowdsec_unavailable")
}
