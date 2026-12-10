package agentclient

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// App names an app to the agent.
type App struct {
	Account Account
	ID      string
	Name    string
}

func (a App) ref() *agentv1.AppRef {
	return &agentv1.AppRef{Account: a.Account.ref(), Id: a.ID, Name: a.Name}
}

// Build is what BuildRelease builds.
type Build struct {
	ReleaseID, Runtime, RuntimeVersion string
	GitURL, GitBranch, Commit          string
	BuildCmd, ReleaseCmd               string
	Env                                map[string]string
	// DeployKey (OpenSSH private key) and the pinned GitHostKey, for SSH
	// URLs only.
	DeployKey  []byte
	GitHostKey string
}

// envVars turns an app's variables into the agent's list, sorted by name.
func envVars(env map[string]string) []*agentv1.EnvVar {
	out := make([]*agentv1.EnvVar, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, &agentv1.EnvVar{Name: k, Value: env[k]})
	}
	return out
}

// BuildRelease clones and builds a release, calling onLine for every line
// of output, and returns the commit that was built. The agent ends the
// build after 15 minutes; the extra minute here covers set-up and clean-up.
func (c *Client) BuildRelease(ctx context.Context, app App, b Build, onLine func(*agentv1.BuildLine)) (*agentv1.BuildResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 17*time.Minute)
	defer cancel()
	st, err := c.api.BuildRelease(ctx, &agentv1.BuildReleaseRequest{
		Meta: Meta(ctx), App: app.ref(), ReleaseId: b.ReleaseID, Runtime: b.Runtime, RuntimeVersion: b.RuntimeVersion,
		GitUrl: b.GitURL, GitBranch: b.GitBranch, Commit: b.Commit, BuildCmd: b.BuildCmd, ReleaseCmd: b.ReleaseCmd,
		Env: envVars(b.Env), DeployKey: b.DeployKey, GitHostKey: b.GitHostKey,
	})
	if err != nil {
		return nil, err
	}
	for {
		m, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("build ended without a result")
		}
		if err != nil {
			return nil, err
		}
		if l := m.GetLine(); l != nil {
			onLine(l)
		}
		if r := m.GetResult(); r != nil {
			return r, nil
		}
	}
}

// Start is what StartAppRelease starts.
type Start struct {
	ReleaseID, Runtime, RuntimeVersion string
	StartCmd, HealthPath               string
	// HealthHost is the Host header of the health check ("" for 127.0.0.1).
	HealthHost                string
	Port                      uint32
	MemoryMB, CPUMillis, Pids uint32
	Env                       map[string]string
}

// StartAppRelease starts a release in a new container and waits for its
// health check (up to 60 s, plus starting the container).
func (c *Client) StartAppRelease(ctx context.Context, app App, s Start) (*agentv1.StartAppReleaseResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return c.api.StartAppRelease(ctx, &agentv1.StartAppReleaseRequest{
		Meta: Meta(ctx), App: app.ref(), ReleaseId: s.ReleaseID, Runtime: s.Runtime, RuntimeVersion: s.RuntimeVersion,
		StartCmd: s.StartCmd, HealthPath: s.HealthPath, HealthHost: s.HealthHost, HostPort: s.Port,
		Limits: &agentv1.RuntimeLimits{MemoryMb: s.MemoryMB, CpuMillis: s.CPUMillis, Pids: s.Pids},
		Env:    envVars(s.Env),
	})
}

// StopApp removes the app's containers except keepRelease's on keepPort
// ("" = all; port 0 = any port).
func (c *Client) StopApp(ctx context.Context, app App, keepRelease string, keepPort uint32) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	r, err := c.api.StopApp(ctx, &agentv1.StopAppRequest{Meta: Meta(ctx), App: app.ref(), KeepReleaseId: keepRelease, KeepPort: keepPort})
	return r.GetRemoved(), err
}

// PruneReleases removes the app's release folders not in keep.
func (c *Client) PruneReleases(ctx context.Context, app App, keep []string) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	r, err := c.api.PruneReleases(ctx, &agentv1.PruneReleasesRequest{Meta: Meta(ctx), App: app.ref(), Keep: keep})
	return r.GetRemoved(), err
}

// RemoveApp removes the app's containers and its folder in the home.
func (c *Client) RemoveApp(ctx context.Context, app App) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	r, err := c.api.RemoveApp(ctx, &agentv1.RemoveAppRequest{Meta: Meta(ctx), App: app.ref()})
	return r.GetRemoved(), err
}

// AppLogs streams the output of the app's container running release on
// port, calling onLine for each line until the container stops, ctx ends
// or onLine fails.
func (c *Client) AppLogs(ctx context.Context, app App, release string, port, tail uint32, follow bool, onLine func(*agentv1.AppLogsResponse) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := c.api.AppLogs(ctx, &agentv1.AppLogsRequest{
		Meta: Meta(ctx), App: app.ref(), ReleaseId: release, Port: port, Tail: tail, Follow: follow,
	})
	if err != nil {
		return err
	}
	for {
		m, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := onLine(m); err != nil {
			return err
		}
	}
}
