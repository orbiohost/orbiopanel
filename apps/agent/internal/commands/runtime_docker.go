package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// DefaultDockerHost is the Docker Engine socket. Only root can use it, and
// only the agent talks to Docker (PLAN.md P1-D3).
const DefaultDockerHost = "unix:///var/run/docker.sock"

// ctrPort is the port OpenLiteSpeed listens on inside the container.
var ctrPort = network.MustParsePort("8080/tcp")

// Docker drives the Docker Engine API for account containers.
type Docker struct{ c *client.Client }

// NewDocker connects lazily to the Engine at host (DefaultDockerHost if
// empty). The environment (DOCKER_HOST and friends) is ignored on purpose.
func NewDocker(host string) (*Docker, error) {
	if host == "" {
		host = DefaultDockerHost
	}
	c, err := client.New(client.WithHost(host), client.WithUserAgent("orbiopanel-agent"))
	if err != nil {
		return nil, err
	}
	return &Docker{c: c}, nil
}

// Close releases the client's connections.
func (d *Docker) Close() error { return d.c.Close() }

func (d *Docker) imageID(ctx context.Context, ref string) (string, error) {
	r, err := d.c.ImageInspect(ctx, ref)
	if cerrdefs.IsNotFound(err) {
		return "", errImageMissing
	}
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func (d *Docker) inspect(ctx context.Context, name string) (ctrState, error) {
	r, err := d.c.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return ctrState{}, nil
	}
	if err != nil {
		return ctrState{}, err
	}
	st := ctrState{Exists: true}
	if r.Container.State != nil {
		st.State = string(r.Container.State.Status)
	}
	if r.Container.Config != nil {
		st.Labels = r.Container.Config.Labels
	}
	return st, nil
}

func (d *Docker) create(ctx context.Context, s ctrSpec) error {
	mounts := make([]mount.Mount, 0, len(s.Binds))
	for _, b := range s.Binds {
		mounts = append(mounts, mount.Mount{
			Type: mount.TypeBind, Source: b.Source, Target: b.Target, ReadOnly: b.ReadOnly,
			// Never create a missing source: a typo must fail, not mount an empty dir.
			BindOptions: &mount.BindOptions{CreateMountpoint: false},
		})
	}
	pids := s.Pids
	stopTimeout := 20
	initProc := true
	cfg := &container.Config{
		Image:       s.ImageID,
		User:        s.User,
		Hostname:    s.Name,
		Labels:      s.Labels,
		StopTimeout: &stopTimeout,
		Entrypoint:  s.Entrypoint,
		Cmd:         s.Cmd,
		Env:         s.Env,
		WorkingDir:  s.WorkDir,
	}
	var ports network.PortMap
	// Port 0: nothing published (build containers).
	if s.HostPort != 0 {
		cfg.ExposedPorts = network.PortSet{ctrPort: {}}
		ports = network.PortMap{ctrPort: {{
			HostIP:   netip.MustParseAddr("127.0.0.1"),
			HostPort: strconv.FormatUint(uint64(s.HostPort), 10),
		}}}
	}
	restart := container.RestartPolicy{Name: container.RestartPolicyUnlessStopped}
	logFiles := 3
	if s.LogFiles > 0 {
		logFiles = s.LogFiles
	}
	if s.NoRestart {
		restart = container.RestartPolicy{Name: container.RestartPolicyDisabled}
	}
	_, err := d.c.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:   s.Name,
		Config: cfg,
		HostConfig: &container.HostConfig{
			NetworkMode:    container.NetworkMode(s.Network),
			PortBindings:   ports,
			RestartPolicy:  restart,
			LogConfig:      container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": strconv.Itoa(logFiles)}},
			Mounts:         mounts,
			Tmpfs:          s.Tmpfs,
			ReadonlyRootfs: s.ReadOnly,
			CapDrop:        s.CapDrop,
			SecurityOpt:    s.SecurityOpt,
			Init:           &initProc,
			IpcMode:        container.IPCModePrivate,
			Resources: container.Resources{
				Memory:     s.MemoryBytes,
				MemorySwap: s.MemoryBytes, // no swap beyond the memory limit
				NanoCPUs:   s.NanoCPUs,
				PidsLimit:  &pids,
			},
		},
	})
	return err
}

func (d *Docker) start(ctx context.Context, name string) error {
	_, err := d.c.ContainerStart(ctx, name, client.ContainerStartOptions{})
	if err != nil && isPortConflict(err) {
		return errPortInUse
	}
	return err
}

func isPortConflict(err error) bool {
	m := err.Error()
	return strings.Contains(m, "port is already allocated") || strings.Contains(m, "address already in use")
}

func (d *Docker) stop(ctx context.Context, name string) error {
	timeout := 20
	_, err := d.c.ContainerStop(ctx, name, client.ContainerStopOptions{Timeout: &timeout})
	return err
}

func (d *Docker) remove(ctx context.Context, name string) (bool, error) {
	_, err := d.c.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true})
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (d *Docker) ensureNetwork(ctx context.Context, name string, labels map[string]string) error {
	_, err := d.c.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
	if err == nil {
		return nil
	}
	if !cerrdefs.IsNotFound(err) {
		return err
	}
	ipv6 := false
	_, err = d.c.NetworkCreate(ctx, name, client.NetworkCreateOptions{
		Driver:     "bridge",
		EnableIPv6: &ipv6,
		Labels:     labels,
		// No traffic between containers on this network (there is only one,
		// but this keeps it so if that ever changes).
		Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"},
	})
	if cerrdefs.IsConflict(err) {
		return nil // created concurrently
	}
	if err != nil && isPoolExhausted(err) {
		return errNetworkPoolFull
	}
	return err
}

// isPoolExhausted reports Docker's error when its address pools have no
// subnet left for another network (each account has its own).
func isPoolExhausted(err error) bool {
	return strings.Contains(err.Error(), "non-overlapping IPv4 address pool")
}

func (d *Docker) removeNetwork(ctx context.Context, name string) (bool, error) {
	_, err := d.c.NetworkRemove(ctx, name, client.NetworkRemoveOptions{})
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (d *Docker) states(ctx context.Context) (map[string]string, error) {
	r, err := d.c.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add("label", labelAccount),
	})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range r.Items {
		name := c.Labels[labelAccount]
		// Only containers named the way the agent names them count.
		if slices.Contains(c.Names, "/"+containerName(name)) {
			out[name] = string(c.State)
		}
	}
	return out, nil
}

// capWriter keeps the first max bytes written to it and drops the rest.
type capWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room < len(p) {
		w.truncated = true
		w.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return w.buf.Write(p)
}

func (d *Docker) exec(ctx context.Context, name string, s execSpec) (execResult, error) {
	if s.User == "" || len(s.Cmd) == 0 {
		return execResult{}, errors.New("exec: user and command are required")
	}
	created, err := d.c.ExecCreate(ctx, name, client.ExecCreateOptions{
		User: s.User, Cmd: s.Cmd, Env: s.Env, WorkingDir: s.WorkDir,
		AttachStdin: s.Stdin != nil, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return execResult{}, err
	}
	att, err := d.c.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return execResult{}, err
	}
	defer att.Close()
	// Closing the connection when ctx ends unblocks the copy below. The
	// process itself is bounded by the timeout(1) wrapper callers put in
	// front of the command.
	stop := context.AfterFunc(ctx, att.Close)
	defer stop()
	if s.Stdin != nil {
		go func() {
			_, _ = att.Conn.Write(s.Stdin)
			_ = att.CloseWrite()
		}()
	}
	out := &capWriter{max: s.MaxStdout}
	errw := &capWriter{max: s.MaxStderr}
	if _, err := stdcopy.StdCopy(out, errw, att.Reader); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return execResult{}, ctx.Err()
		}
		return execResult{}, err
	}
	if ctx.Err() != nil {
		return execResult{}, ctx.Err()
	}
	ins, err := d.c.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil {
		return execResult{}, err
	}
	if ins.Running {
		return execResult{}, errors.New("exec: still running after its output closed")
	}
	return execResult{
		ExitCode: ins.ExitCode, Stdout: out.buf.Bytes(), Stderr: errw.buf.Bytes(),
		Truncated: out.truncated || errw.truncated,
	}, nil
}

func (d *Docker) tty(ctx context.Context, name string, s ttySpec) (ttyConn, error) {
	if s.User == "" || len(s.Cmd) == 0 {
		return nil, errors.New("tty: user and command are required")
	}
	size := client.ConsoleSize{Height: s.Rows, Width: s.Cols}
	created, err := d.c.ExecCreate(ctx, name, client.ExecCreateOptions{
		User: s.User, Cmd: s.Cmd, Env: s.Env, WorkingDir: s.WorkDir, TTY: true, ConsoleSize: size,
		AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return nil, err
	}
	att, err := d.c.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: true, ConsoleSize: size})
	if err != nil {
		return nil, err
	}
	return &dockerTTY{d: d, id: created.ID, att: att}, nil
}

// dockerTTY is an exec with a terminal: one raw stream each way (no
// stdout/stderr framing).
type dockerTTY struct {
	d    *Docker
	id   string
	att  client.ExecAttachResult
	once sync.Once
}

func (t *dockerTTY) Read(p []byte) (int, error)  { return t.att.Reader.Read(p) }
func (t *dockerTTY) Write(p []byte) (int, error) { return t.att.Conn.Write(p) }
func (t *dockerTTY) Close() error {
	t.once.Do(t.att.Close)
	return nil
}

func (t *dockerTTY) Resize(ctx context.Context, cols, rows uint) error {
	_, err := t.d.c.ExecResize(ctx, t.id, client.ExecResizeOptions{Height: rows, Width: cols})
	return err
}

func (t *dockerTTY) ExitCode(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		ins, err := t.d.c.ExecInspect(ctx, t.id, client.ExecInspectOptions{})
		if err != nil {
			return 0, err
		}
		if !ins.Running {
			return ins.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (d *Docker) execStream(ctx context.Context, name string, s execSpec, stdout, stderr io.Writer) (int, error) {
	if s.User == "" || len(s.Cmd) == 0 {
		return 0, errors.New("exec: user and command are required")
	}
	created, err := d.c.ExecCreate(ctx, name, client.ExecCreateOptions{
		User: s.User, Cmd: s.Cmd, Env: s.Env, WorkingDir: s.WorkDir, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return 0, err
	}
	att, err := d.c.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return 0, err
	}
	defer att.Close()
	stop := context.AfterFunc(ctx, att.Close)
	defer stop()
	if _, err := stdcopy.StdCopy(stdout, stderr, att.Reader); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	// The output closes as the process ends; its exit code follows shortly.
	for range 50 {
		ins, err := d.c.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
		if err != nil {
			return 0, err
		}
		if !ins.Running {
			return ins.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return 0, errors.New("exec: still running after its output closed")
}

func (d *Docker) logTail(ctx context.Context, name string, lines int) ([]byte, error) {
	r, err := d.c.ContainerLogs(ctx, name, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(lines),
	})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := &capWriter{max: 256 << 10}
	if _, err := stdcopy.StdCopy(out, out, r); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

func (d *Docker) logStream(ctx context.Context, name string, tail int, follow bool, stdout, stderr io.Writer) error {
	r, err := d.c.ContainerLogs(ctx, name, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail), Follow: follow, Timestamps: true,
	})
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := stdcopy.StdCopy(stdout, stderr, r); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (d *Docker) listLabeled(ctx context.Context, key, value string) ([]ctrInfo, error) {
	r, err := d.c.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add("label", key+"="+value),
	})
	if err != nil {
		return nil, err
	}
	out := make([]ctrInfo, 0, len(r.Items))
	for _, c := range r.Items {
		if len(c.Names) == 0 || c.Labels[key] != value {
			continue
		}
		out = append(out, ctrInfo{Name: strings.TrimPrefix(c.Names[0], "/"), State: string(c.State), Labels: c.Labels})
	}
	return out, nil
}

var _ dockerOps = (*Docker)(nil)

// usageConcurrency bounds parallel one-shot stats calls.
const usageConcurrency = 4

// usage returns one-shot stats of every running managed container.
func (d *Docker) usage(ctx context.Context) ([]ctrUsage, error) {
	r, err := d.c.ContainerList(ctx, client.ContainerListOptions{
		Filters: make(client.Filters).Add("label", labelAccount).Add("status", "running"),
	})
	if err != nil {
		return nil, err
	}
	var (
		mu  sync.Mutex
		out []ctrUsage
		wg  sync.WaitGroup
		sem = make(chan struct{}, usageConcurrency)
	)
	for _, c := range r.Items {
		name := c.Labels[labelAccount]
		var app, cname string
		switch {
		case slices.Contains(c.Names, "/"+containerName(name)):
		case c.Labels[labelKind] == "app" && c.Labels[labelApp] != "" && len(c.Names) > 0:
			app, cname = c.Labels[labelApp], strings.TrimPrefix(c.Names[0], "/")
		default:
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(id, name, app, cname string) {
			defer func() { <-sem; wg.Done() }()
			u, err := d.oneStats(ctx, id)
			if err != nil {
				return // left out; the next minute tries again
			}
			u.Account, u.App, u.Container = name, app, cname
			mu.Lock()
			out = append(out, u)
			mu.Unlock()
		}(c.ID, name, app, cname)
	}
	wg.Wait()
	return out, ctx.Err()
}

func (d *Docker) oneStats(ctx context.Context, id string) (ctrUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := d.c.ContainerStats(ctx, id, client.ContainerStatsOptions{})
	if err != nil {
		return ctrUsage{}, err
	}
	defer res.Body.Close()
	var st container.StatsResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&st); err != nil {
		return ctrUsage{}, err
	}
	return usageFrom(&st), nil
}

// usageFrom converts a Docker stats answer. Memory leaves out the page
// cache the kernel can reclaim, as `docker stats` does.
func usageFrom(st *container.StatsResponse) ctrUsage {
	u := ctrUsage{Read: st.Read, CPUNanos: st.CPUStats.CPUUsage.TotalUsage, MemoryLimit: st.MemoryStats.Limit}
	if u.Read.IsZero() {
		u.Read = time.Now()
	}
	mem := st.MemoryStats.Usage
	cache := st.MemoryStats.Stats["inactive_file"]
	if v, ok := st.MemoryStats.Stats["total_inactive_file"]; ok {
		cache = v
	}
	if cache < mem {
		mem -= cache
	}
	u.MemoryBytes = mem
	for _, n := range st.Networks {
		u.RxBytes += n.RxBytes
		u.TxBytes += n.TxBytes
	}
	for _, e := range st.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(e.Op) {
		case "read":
			u.ReadBytes += e.Value
		case "write":
			u.WriteBytes += e.Value
		}
	}
	return u
}
