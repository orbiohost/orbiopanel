package agentclient

import (
	"context"
	"errors"
	"sync"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Shell is an open shell in an account's container. Recv may run in one
// goroutine while Write, Resize and Close run in another.
type Shell struct {
	st     agentv1.AgentService_OpenShellClient
	cancel context.CancelFunc
	mu     sync.Mutex // Send and CloseSend
	closed bool
}

// OpenShell starts a shell in the account's container and waits until it
// runs. The caller must Close it.
func (c *Client) OpenShell(ctx context.Context, a Account, cols, rows uint32) (*Shell, error) {
	ctx, cancel := context.WithCancel(ctx)
	st, err := c.api.OpenShell(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	err = st.Send(&agentv1.OpenShellRequest{Meta: Meta(ctx), Msg: &agentv1.OpenShellRequest_Open{Open: &agentv1.ShellOpen{
		Account: a.ref(), Cols: cols, Rows: rows,
	}}})
	if err == nil {
		var first *agentv1.OpenShellResponse
		if first, err = st.Recv(); err == nil && !first.GetStarted() {
			err = errors.New("agent: shell did not start")
		}
	}
	if err != nil {
		cancel()
		return nil, err
	}
	return &Shell{st: st, cancel: cancel}, nil
}

func (s *Shell) send(m *agentv1.OpenShellRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("agent: shell closed")
	}
	return s.st.Send(m)
}

// Write sends keystrokes.
func (s *Shell) Write(p []byte) error {
	return s.send(&agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Data{Data: p}})
}

// Resize changes the terminal's size.
func (s *Shell) Resize(cols, rows uint32) error {
	return s.send(&agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Resize{Resize: &agentv1.ShellResize{Cols: cols, Rows: rows}}})
}

// Recv returns the next output: data, or the exit at the end.
func (s *Shell) Recv() (*agentv1.OpenShellResponse, error) { return s.st.Recv() }

// Close ends the shell: the agent hangs it up and kills what is left.
func (s *Shell) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		_ = s.st.CloseSend()
	}
	s.mu.Unlock()
	s.cancel()
}
