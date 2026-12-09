package server

import (
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

func FuzzValidateMeta(f *testing.F) {
	f.Add("req-1", "")
	f.Add("x", "0190f5a4-1c2b-7d3e-8f40-123456789abc")
	f.Fuzz(func(t *testing.T, rid, actor string) {
		err := ValidateMeta(&agentv1.RequestMeta{RequestId: rid, ActorUserId: actor})
		if err == nil {
			if len(rid) == 0 || len(rid) > 64 {
				t.Fatalf("accepted bad request_id length %d", len(rid))
			}
			for _, c := range rid {
				if c != '-' && c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
					t.Fatalf("accepted char %q", c)
				}
			}
			if actor != "" && len(actor) != 36 {
				t.Fatalf("accepted bad actor %q", actor)
			}
		}
	})
}
