package placement

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"sync/atomic"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/netrules"
	"github.com/e6qu/sockerless-cloud/sim/sidecar"
)

// ContainerBackend places workloads as containers on the engine the
// simulator started against.
type ContainerBackend struct{}

func (ContainerBackend) Kind() Kind { return Container }

func (b ContainerBackend) Place(ctx context.Context, w Workload, sink sim.LogSink) (Handle, error) {
	if (w.Gateway != "" || len(w.Routes) > 0) && w.NetworkMode == "" {
		return b.placeInNamespace(ctx, w, nil, sink)
	}
	h, err := sim.StartContainerSyncContext(ctx, w, sink)
	if err != nil {
		return nil, err
	}
	for _, extra := range w.ExtraNetworks {
		var at netip.Addr
		if extra.IPv4Address != "" {
			if at, err = netip.ParseAddr(extra.IPv4Address); err != nil {
				h.Cancel()
				return nil, fmt.Errorf("join %s at %q: %w", extra.Network, extra.IPv4Address, err)
			}
		}
		if err := sim.ConnectContainerToNetworkAt(h.ContainerID, extra.Network, nil, at); err != nil {
			h.Cancel()
			return nil, fmt.Errorf("join %s: %w", extra.Network, err)
		}
	}
	return containerHandle{h, w.CancelGracePeriod, w.Network, false}, nil
}

// PlaceMember starts w as a container in the owner container's network
// namespace: the namespace of the forwarder the owner joined, when it was
// placed with forwards.
func (ContainerBackend) PlaceMember(ctx context.Context, owner string, w Workload, sink sim.LogSink) (Handle, error) {
	if err := memberShape(w); err != nil {
		return nil, err
	}
	forwarder, err := forwarderOf(ctx, owner)
	if err != nil {
		return nil, err
	}
	if forwarder != "" {
		owner = forwarder
	}
	w.NetworkMode = "container:" + owner
	h, err := sim.StartContainerSyncContext(ctx, w, sink)
	if err != nil {
		return nil, err
	}
	return containerHandle{h, w.CancelGracePeriod, "", true}, nil
}

// PlaceForwarded places a forwarder that owns the workload's network
// namespace, with every network setting w names, and starts w joined to it
// once the forwards listen. A workload that keeps its filesystem across stops
// or names a network mode of its own has no namespace a forwarder can own.
func (b ContainerBackend) PlaceForwarded(ctx context.Context, w Workload, forwards []Forward, sink sim.LogSink) (Handle, error) {
	if len(forwards) == 0 {
		return b.Place(ctx, w, sink)
	}
	if w.KeepOnExit || w.NetworkMode != "" {
		return nil, fmt.Errorf("place %s with forwards: a workload that keeps its filesystem or names its own network mode has no namespace a forwarder can own", w.Name)
	}
	return b.placeInNamespace(ctx, w, forwards, sink)
}

// placeInNamespace places a sidecar that owns the workload's network
// namespace, with every network setting w names: a forwarder relaying the
// forwards, or a holder when there are none. It routes the namespace through
// w.Gateway, then starts w joined to it, so the workload's first packet
// already takes the route its subnet names.
//
// The holder of a workload that keeps its filesystem is kept too: it stays,
// and keeps the route, while the workload stops, and goes when the workload
// is removed.
func (ContainerBackend) placeInNamespace(ctx context.Context, w Workload, forwards []Forward, sink sim.LogSink) (Handle, error) {
	namespace := sim.ContainerConfig{
		KeepOnExit:     w.KeepOnExit,
		Network:        w.Network,
		NetworkAliases: w.NetworkAliases,
		IPv4Address:    w.IPv4Address,
		IPv6Address:    w.IPv6Address,
		MACAddress:     w.MACAddress,
		Hostname:       w.Hostname,
		ExtraHosts:     w.ExtraHosts,
		DNS:            w.DNS,
		PublishPorts:   w.PublishPorts,
	}
	if w.Name != "" {
		// A dot keeps the name apart from every workload name a cloud
		// derives from its own resource names, none of which carry one.
		namespace.Name = w.Name + ".forwarder"
	}
	forwarder, err := sidecar.StartForwarder(ctx, sidecar.ForwarderSpec{Namespace: namespace, Forwards: forwards, Workload: w.Name}, sim.NoopSink{})
	if err != nil {
		return nil, fmt.Errorf("forwarder for %s: %w", w.Name, err)
	}
	release := func() {
		forwarder.Cancel()
		<-forwarder.Exited()
		if w.KeepOnExit {
			_ = sim.RemoveContainer(forwarder.ContainerID)
		}
	}
	for _, extra := range w.ExtraNetworks {
		var at netip.Addr
		if extra.IPv4Address != "" {
			if at, err = netip.ParseAddr(extra.IPv4Address); err != nil {
				release()
				return nil, fmt.Errorf("join %s at %q: %w", extra.Network, extra.IPv4Address, err)
			}
		}
		if err := sim.ConnectContainerToNetworkAt(forwarder.ContainerID, extra.Network, nil, at); err != nil {
			release()
			return nil, fmt.Errorf("join %s: %w", extra.Network, err)
		}
	}
	if w.Gateway != "" || len(w.Routes) > 0 {
		if err := sidecar.SetRoute(ctx, forwarder.ContainerID, w.Gateway, w.Routes); err != nil {
			release()
			return nil, err
		}
	}
	member := w
	member.Labels = make(map[string]string, len(w.Labels)+1)
	for k, v := range w.Labels {
		member.Labels[k] = v
	}
	member.Labels[ForwardedLabel] = forwarder.ContainerID
	member.Network, member.NetworkAliases, member.IPv4Address, member.IPv6Address, member.MACAddress = "", nil, "", "", ""
	member.Hostname, member.ExtraHosts, member.DNS, member.PublishPorts, member.ExtraNetworks = "", nil, nil, nil, nil
	member.NetworkMode = "container:" + forwarder.ContainerID
	if w.KeepOnExit {
		member.Labels[keptNamespaceLabel] = "true"
	}
	h, err := sim.StartContainerSyncContext(ctx, member, sink)
	if err != nil {
		release()
		return nil, err
	}
	handle := containerHandle{h, w.CancelGracePeriod, w.Network, false}
	if w.KeepOnExit {
		return handle, nil
	}
	return newForwardedHandle(handle, forwarder), nil
}

// keptNamespaceLabel marks a workload that keeps its filesystem and joined a
// kept holder: its exit leaves the holder in place.
const keptNamespaceLabel = "sockerless-sim-kept-namespace"

// ForwardedLabel marks a workload placed behind a forwarder or holder that
// owns its network namespace; its value is that container's ID, the container
// the engine lists at the workload's address. A member placed beside the workload joins the
// same forwarder and carries no such label: the forwarder goes with the
// workload alone.
const ForwardedLabel = "sockerless-sim-forwarded-by"

// Adopt takes over a container, and the forwarder it was placed with.
func (ContainerBackend) Adopt(ctx context.Context, id string, w Workload, sink sim.LogSink) (Handle, error) {
	forwarderID, err := adoptedForwarder(ctx, id)
	if err != nil {
		return nil, err
	}
	h, err := sim.AdoptContainer(id, w, sink)
	if err != nil {
		return nil, err
	}
	member := containerHandle{h, w.CancelGracePeriod, w.Network, w.NetworkMode != ""}
	if forwarderID == "" || containerLabel(ctx, id, keptNamespaceLabel) == "true" {
		return member, nil
	}
	forwarder, err := sim.AdoptContainer(forwarderID, sim.ContainerConfig{}, sim.NoopSink{})
	if err != nil {
		h.Cancel()
		return nil, fmt.Errorf("adopt the forwarder of %s: %w", id, err)
	}
	return newForwardedHandle(member, forwarder), nil
}

// adoptedForwarder is the forwarder a container was placed with that still
// exists, or empty.
func adoptedForwarder(ctx context.Context, containerID string) (string, error) {
	forwarderID, err := forwarderOf(ctx, containerID)
	if err != nil || forwarderID == "" {
		return "", err
	}
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := sim.DockerClient().ContainerInspect(inspectCtx, forwarderID, client.ContainerInspectOptions{}); err != nil {
		if cerrdefs.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("inspect the forwarder of %s: %w", containerID, err)
	}
	return forwarderID, nil
}

// containerLabel is one label of a container, or empty when the engine holds
// no such container or label.
func containerLabel(ctx context.Context, containerID, label string) string {
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	inspected, err := sim.DockerClient().ContainerInspect(inspectCtx, containerID, client.ContainerInspectOptions{})
	if err != nil || inspected.Container.Config == nil {
		return ""
	}
	return inspected.Container.Config.Labels[label]
}

// forwarderOf is the forwarder a container was placed with, or empty.
func forwarderOf(ctx context.Context, containerID string) (string, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a container's network namespace"); err != nil {
		return "", err
	}
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	inspected, err := cli.ContainerInspect(inspectCtx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return "", fmt.Errorf("inspect container %s: %w", containerID, err)
	}
	if inspected.Container.Config == nil {
		return "", nil
	}
	return inspected.Container.Config.Labels[ForwardedLabel], nil
}

// forwardedHandle is a workload placed behind a forwarder: the workload's
// handle, whose exit takes the forwarder with it before it reports.
type forwardedHandle struct {
	containerHandle
	forwarder *sim.ContainerHandle
	exited    chan struct{}
}

func newForwardedHandle(member containerHandle, forwarder *sim.ContainerHandle) *forwardedHandle {
	h := &forwardedHandle{containerHandle: member, forwarder: forwarder, exited: make(chan struct{})}
	go func() {
		<-member.ContainerHandle.Exited()
		forwarder.Cancel()
		<-forwarder.Exited()
		close(h.exited)
	}()
	return h
}

func (h *forwardedHandle) Exited() <-chan struct{} { return h.exited }

// PublishedPort is the forwarder's: the forwarder owns the namespace the
// workload's ports are published from.
func (h *forwardedHandle) PublishedPort(ctx context.Context, port int) (int, error) {
	return h.forwarder.PublishedPort(ctx, port)
}

func (h *forwardedHandle) Wait() sim.ProcessResult {
	<-h.exited
	return h.containerHandle.Wait()
}

func (ContainerBackend) Restart(ctx context.Context, id string, w Workload, sink sim.LogSink) (Handle, error) {
	holder, err := forwarderOf(ctx, id)
	if err != nil {
		return nil, err
	}
	// A holder the engine stopped comes back with a fresh namespace and the
	// network's own default route; one that kept running keeps the route the
	// workload's last placement set, which w's routing replaces.
	if holder != "" {
		gateway := w.Gateway
		if containerIsRunning(ctx, holder) {
			if gateway == "" {
				if gateway, err = networkGateway(ctx, holder, w.Network); err != nil {
					return nil, err
				}
			}
		} else if err := sim.StartExistingContainer(holder); err != nil {
			return nil, fmt.Errorf("restart the namespace holder of %s: %w", id, err)
		}
		if gateway != "" || len(w.Routes) > 0 {
			if err := sidecar.SetRoute(ctx, holder, gateway, w.Routes); err != nil {
				return nil, err
			}
		}
	}
	if err := sim.StartExistingContainer(id); err != nil {
		return nil, fmt.Errorf("restart container %s: %w", id, err)
	}
	h, err := sim.AdoptContainer(id, w, sink)
	if err != nil {
		return nil, err
	}
	return containerHandle{h, w.CancelGracePeriod, w.Network, w.NetworkMode != ""}, nil
}

// containerIsRunning reports whether the engine runs the container.
func containerIsRunning(ctx context.Context, id string) bool {
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	inspected, err := sim.DockerClient().ContainerInspect(inspectCtx, id, client.ContainerInspectOptions{})
	return err == nil && inspected.Container.State != nil && inspected.Container.State.Running
}

func (ContainerBackend) Remove(ctx context.Context, id string) error {
	holder, err := forwarderOf(ctx, id)
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	if err := sim.RemoveContainer(id); err != nil {
		return err
	}
	if holder != "" {
		return sim.RemoveContainer(holder)
	}
	return nil
}

func (ContainerBackend) Find(_ context.Context, labels map[string]string) ([]Existing, error) {
	found, err := sim.FindExistingContainers(labels)
	if err != nil {
		return nil, err
	}
	out := make([]Existing, 0, len(found))
	for _, c := range found {
		out = append(out, Existing{ID: c.ID, Running: c.Running, Labels: c.Labels})
	}
	return out, nil
}

func (ContainerBackend) Console(ctx context.Context, id string) (string, error) {
	return ContainerConsole(ctx, id)
}

func (ContainerBackend) Capture(ctx context.Context, id, reference string) error {
	_, err := sim.CommitContainer(ctx, id, reference)
	return err
}

// ContainerConsole is everything a container wrote, which the engine keeps
// across its stops and starts.
func ContainerConsole(ctx context.Context, containerID string) (string, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a workload's console"); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	logs, err := cli.ContainerLogs(ctx, containerID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return "", fmt.Errorf("read the console of %s: %w", containerID, err)
	}
	defer func() { _ = logs.Close() }()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, logs); err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the console of %s: %w", containerID, err)
	}
	return out.String(), nil
}

type containerHandle struct {
	*sim.ContainerHandle
	grace time.Duration
	// network is the engine network whose gateway is the workload's default
	// route when its subnet names none of its own.
	network string
	// member marks a workload that joined another's namespace, whose routes
	// are the owner's.
	member bool
}

func (c containerHandle) ID() string              { return c.ContainerID }
func (c containerHandle) Kind() Kind              { return Container }
func (c containerHandle) Wait() sim.ProcessResult { return c.ContainerHandle.Wait() }
func (c containerHandle) Exited() <-chan struct{} { return c.ContainerHandle.Exited() }
func (c containerHandle) Cancel()                 { c.ContainerHandle.Cancel() }
func (c containerHandle) SetIngress(context.Context, [][]netrules.PacketRule) error {
	return ErrNoIngressFilter
}

// SetGateway reroutes the namespace the workload runs in: its forwarder's or
// holder's when it was placed with one, its own otherwise. The empty gateway
// is the network's own.
func (c containerHandle) SetGateway(ctx context.Context, gateway string) error {
	if c.member {
		return ErrNoRouteControl
	}
	owner, err := forwarderOf(ctx, c.ContainerID)
	if err != nil {
		return err
	}
	if owner == "" {
		owner = c.ContainerID
	}
	if gateway == "" {
		if gateway, err = networkGateway(ctx, owner, c.network); err != nil {
			return err
		}
	}
	return sidecar.SetRoute(ctx, owner, gateway, nil)
}

// networkGateway is the address the engine gives a container's network as
// its gateway: the default route the engine itself sets.
func networkGateway(ctx context.Context, containerID, network string) (string, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a network's gateway"); err != nil {
		return "", err
	}
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	inspected, err := cli.ContainerInspect(inspectCtx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return "", fmt.Errorf("inspect container %s: %w", containerID, err)
	}
	if settings := inspected.Container.NetworkSettings; settings != nil {
		if ep := settings.Networks[network]; ep != nil && ep.Gateway.IsValid() {
			return ep.Gateway.String(), nil
		}
	}
	return "", fmt.Errorf("container %s has no gateway on network %q", containerID, network)
}
func (c containerHandle) Stop() { sim.StopContainer(c.ContainerID, c.grace) }

func (c containerHandle) Kill() { sim.KillContainer(c.ContainerID) }

func (c containerHandle) PublishedPort(ctx context.Context, port int) (int, error) {
	return c.ContainerHandle.PublishedPort(ctx, port)
}

// Address is the container's address on its network; a member's container
// has none of its own, and the engine names the owner whose namespace it
// joined.
func (c containerHandle) Address(ctx context.Context) (string, error) {
	return ContainerAddress(ctx, c.ContainerID)
}

// ContainerAddress is a container's IPv4 address on its network, following
// a member container to the owner whose namespace it joined.
func ContainerAddress(ctx context.Context, containerID string) (string, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a container's address"); err != nil {
		return "", err
	}
	id := containerID
	for range 8 {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		inspected, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		cancel()
		if err != nil {
			return "", fmt.Errorf("inspect container %s: %w", id, err)
		}
		if settings := inspected.Container.NetworkSettings; settings != nil {
			for _, ep := range settings.Networks {
				if ep != nil && ep.IPAddress.IsValid() {
					return ep.IPAddress.String(), nil
				}
			}
		}
		if inspected.Container.HostConfig == nil || !inspected.Container.HostConfig.NetworkMode.IsContainer() {
			return "", fmt.Errorf("container %s has no address on a network", containerID)
		}
		id = inspected.Container.HostConfig.NetworkMode.ConnectedContainer()
	}
	return "", fmt.Errorf("container %s joins a chain of namespaces too long to follow", containerID)
}

func (c containerHandle) Exec(ctx context.Context, command []string) (ExecResult, error) {
	return ExecInContainer(ctx, c.ContainerID, command)
}

// ExecInContainer runs a command in a running container through the engine
// and returns what it wrote and how it exited.
func ExecInContainer(ctx context.Context, containerID string, command []string) (ExecResult, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("running a command in a container"); err != nil {
		return ExecResult{}, err
	}
	created, err := cli.ExecCreate(ctx, containerID, client.ExecCreateOptions{Cmd: command, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec create: %w", err)
	}
	attached, err := cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec attach: %w", err)
	}
	defer attached.Close()
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attached.Reader); err != nil && err != io.EOF {
		return ExecResult{}, fmt.Errorf("exec read: %w", err)
	}
	code, err := execExitCode(ctx, cli, created.ID)
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}, nil
}

// execExitCode reads how an exec whose output has ended exited. The engine
// closes the output as the process ends and records the exit just after,
// with no event to wait on, so it reads the exec's state until it shows.
func execExitCode(ctx context.Context, cli *client.Client, execID string) (int, error) {
	for {
		inspected, err := cli.ExecInspect(ctx, execID, client.ExecInspectOptions{})
		if err != nil {
			return 0, fmt.Errorf("exec inspect: %w", err)
		}
		if !inspected.Running {
			return inspected.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (c containerHandle) Session(ctx context.Context, spec SessionSpec) (Session, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("running a command in a container"); err != nil {
		return nil, err
	}
	opts := client.ExecCreateOptions{Cmd: spec.Command, TTY: spec.TTY, AttachStdin: true, AttachStdout: true, AttachStderr: true}
	if spec.TTY && spec.Rows > 0 && spec.Cols > 0 {
		opts.ConsoleSize = client.ConsoleSize{Height: uint(spec.Rows), Width: uint(spec.Cols)}
	}
	created, err := cli.ExecCreate(ctx, c.ContainerID, opts)
	if err != nil {
		return nil, fmt.Errorf("exec create: %w", err)
	}
	attached, err := cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: spec.TTY, ConsoleSize: opts.ConsoleSize})
	if err != nil {
		return nil, fmt.Errorf("exec attach: %w", err)
	}
	return &containerSession{cli: cli, id: created.ID, tty: spec.TTY, attached: attached}, nil
}

type containerSession struct {
	cli      *client.Client
	id       string
	tty      bool
	attached client.ExecAttachResult
	closed   atomic.Bool
}

func (s *containerSession) Write(p []byte) (int, error) { return s.attached.Conn.Write(p) }
func (s *containerSession) CloseStdin() error           { return s.attached.CloseWrite() }

func (s *containerSession) Close() error {
	s.closed.Store(true)
	s.attached.Close()
	return nil
}

func (s *containerSession) Resize(rows, cols uint16) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.cli.ExecResize(ctx, s.id, client.ExecResizeOptions{Height: uint(rows), Width: uint(cols)})
	return err
}

// Stream copies the exec's output: raw from a terminal, else demultiplexed
// from the engine's stream framing.
func (s *containerSession) Stream(stdout, stderr io.Writer) (int, error) {
	var err error
	if s.tty {
		_, err = io.Copy(stdout, s.attached.Reader)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, s.attached.Reader)
	}
	if s.closed.Load() {
		return 0, errSessionClosed
	}
	if err != nil && err != io.EOF {
		return 0, fmt.Errorf("exec read: %w", err)
	}
	return execExitCode(context.Background(), s.cli, s.id)
}

// The engine keeps an exec running once its caller detaches, so a closed
// session has no exit to report.
var errSessionClosed = errors.New("the session was closed before its command exited")
