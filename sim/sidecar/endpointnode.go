package sidecar

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim"
)

// endpointServingPrefix opens the line the endpoint mode prints once it
// listens.
const endpointServingPrefix = "sidecar: endpoint serving"

// InterfaceEndpointNodeSpec places the node that stands at one network
// interface of an interface endpoint: on the endpoint's network at the
// interface's address, serving TLS on the ports the endpoint's service
// serves with the certificates of the state it polls the simulator for.
type InterfaceEndpointNodeSpec struct {
	Name    string
	Network string
	Address netip.Addr
	// Address6 is the interface's IPv6 address on a dual-stack network, if
	// it holds one.
	Address6 netip.Addr
	Ports    []int
	// HTTPUpstream is the simulator's HTTP origin as the node reaches it.
	HTTPUpstream string
	// Token is the credential the simulator minted for this node; it names
	// the interface the node stands at.
	Token      string
	ExtraHosts []string
	Labels     map[string]string
}

// StartInterfaceEndpointNode runs a node and returns its handle once it
// listens, or when ctx ends first; the container goes with the handle's
// Cancel. The node holds no capability but binding the service's ports and
// filtering what reaches its own namespace.
func StartInterfaceEndpointNode(ctx context.Context, spec InterfaceEndpointNodeSpec, sink sim.LogSink) (*sim.ContainerHandle, error) {
	if spec.Network == "" || !spec.Address.IsValid() || len(spec.Ports) == 0 || spec.HTTPUpstream == "" || spec.Token == "" {
		return nil, errors.New("sidecar: an interface endpoint node needs a network, an address, ports, the HTTP upstream and a token")
	}
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("starting an interface endpoint node"); err != nil {
		return nil, err
	}
	image, platform, err := EnsureImage(ctx, cli)
	if err != nil {
		return nil, err
	}
	listen := make([]string, 0, len(spec.Ports))
	for _, port := range spec.Ports {
		listen = append(listen, net.JoinHostPort(spec.Address.String(), strconv.Itoa(port)))
		if spec.Address6.IsValid() {
			listen = append(listen, net.JoinHostPort(spec.Address6.String(), strconv.Itoa(port)))
		}
	}
	var address6 string
	if spec.Address6.IsValid() {
		address6 = spec.Address6.String()
	}
	labels := map[string]string{"sockerless-sim-endpoint-node": spec.Network}
	for k, v := range spec.Labels {
		labels[k] = v
	}
	serving := make(chan struct{})
	var once sync.Once
	var last lastLines
	handle, err := sim.StartContainerSyncContext(ctx, sim.ContainerConfig{
		Image:        image,
		Architecture: platform,
		Name:         spec.Name,
		Network:      spec.Network,
		IPv4Address:  spec.Address.String(),
		IPv6Address:  address6,
		Args:         []string{"endpoint"},
		ExtraHosts:   spec.ExtraHosts,
		Labels:       labels,
		Env: map[string]string{
			"SIDECAR_ENDPOINT_LISTEN": strings.Join(listen, ","),
			"SIDECAR_HTTP_UPSTREAM":   spec.HTTPUpstream,
			"SIDECAR_TOKEN":           spec.Token,
		},
		Sandbox: sim.SandboxProfile{
			CapDrop:          []string{"ALL"},
			CapAdd:           []string{"NET_BIND_SERVICE", "NET_ADMIN"},
			NoNewPrivileges:  true,
			DenyDockerSocket: true,
			DenyHostNetwork:  true,
			ReadonlyRootfs:   true,
		},
	}, sim.FuncSink(func(line sim.LogLine) {
		last.add(line.Text)
		sink.WriteLog(line)
		if strings.HasPrefix(line.Text, endpointServingPrefix) {
			once.Do(func() { close(serving) })
		}
	}))
	if err != nil {
		return nil, err
	}
	select {
	case <-serving:
		return handle, nil
	case <-handle.Exited():
		handle.Cancel()
		return nil, fmt.Errorf("sidecar: the interface endpoint node %s ended before it served: %s", spec.Name, &last)
	case <-ctx.Done():
		handle.Cancel()
		return nil, ctx.Err()
	}
}
