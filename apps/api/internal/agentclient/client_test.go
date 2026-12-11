package agentclient

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestErrorCode(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{status.Error(codes.Unavailable, "connection refused"), "agent_unavailable"},
		{status.Error(codes.DeadlineExceeded, "deadline"), "agent_unavailable"},
		// The agent answered; something behind it is down.
		{status.Error(codes.Unavailable, "backup_destination_failed"), "backup_destination_failed"},
		{status.Error(codes.Unavailable, "crowdsec_failed"), "crowdsec_failed"},
		{status.Error(codes.Internal, "open /secret: no such file"), "agent_error"},
		{errors.New("x"), "agent_error"},
	} {
		if got := ErrorCode(c.err); got != c.want {
			t.Errorf("%v: %s, want %s", c.err, got, c.want)
		}
	}
}
