package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
)

// A node holds its network interface's security groups in force in its own
// namespace and serves its endpoint's certificates. It long-polls the
// simulator for both; a change to a group's rules, to its members, to the
// interface's groups or to the endpoint's certificates answers the poll, and
// the change that made it returns once every node of the VPC holds it, as a
// microVM guest's tap filter does.

// ec2EndpointIngressApplyLimit bounds how long a change waits for the nodes
// of its VPC to hold it.
const ec2EndpointIngressApplyLimit = 10 * time.Second

var (
	ec2EndpointIngressMu sync.Mutex
	// Closed and replaced whenever a group change may move a node's state.
	ec2EndpointIngressChanged = make(chan struct{})
	// The state version each node last asked from, which it has applied, and
	// a channel closed and replaced whenever a node reports one.
	ec2EndpointIngressHeld        = map[string]string{}
	ec2EndpointIngressHeldChanged = make(chan struct{})
)

func registerEC2EndpointNodeState(srv *sim.Server) {
	srv.HandleFunc("GET "+vpce.StatePath, handleEC2EndpointNodeState)
}

// handleEC2EndpointNodeState answers a node's long poll with the ingress
// stages of its interface's groups once they differ from the version the node
// holds, or after a while unchanged.
func handleEC2EndpointNodeState(w http.ResponseWriter, r *http.Request) {
	ep, eni, ok := ec2EndpointArrivedThrough(r)
	if !ok {
		http.Error(w, "only an interface endpoint node asks here, for itself", http.StatusUnauthorized)
		return
	}
	held := r.URL.Query().Get("version")
	if held != "" {
		ec2EndpointIngressHolds(eni.NetworkInterfaceId, held)
	}
	deadline := time.NewTimer(vpce.StateWaitSeconds * time.Second)
	defer deadline.Stop()
	for {
		changed := ec2EndpointIngressSignal()
		current, ok := ec2NetworkInterfaces.Get(eni.NetworkInterfaceId)
		if !ok {
			http.Error(w, "no such network interface", http.StatusNotFound)
			return
		}
		state, err := ec2EndpointNodeState(ep, current)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if state.Version != held {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state)
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state)
			return
		case <-r.Context().Done():
			return
		}
	}
}

// ec2EndpointNodeState is what a node of ep at the interface enforces and
// serves.
func ec2EndpointNodeState(ep EC2VpcEndpoint, eni EC2NetworkInterface) (vpce.State, error) {
	certs, err := ec2EndpointNodeCertificates(ep)
	if err != nil {
		return vpce.State{}, err
	}
	state := vpce.State{Ingress: ec2IngressStages(eni.SecurityGroupIds), Certificates: certs}
	data, err := json.Marshal(state)
	if err != nil {
		return vpce.State{}, err
	}
	sum := sha256.Sum256(data)
	state.Version = hex.EncodeToString(sum[:8])
	return state, nil
}

func ec2EndpointIngressSignal() <-chan struct{} {
	ec2EndpointIngressMu.Lock()
	defer ec2EndpointIngressMu.Unlock()
	return ec2EndpointIngressChanged
}

func ec2EndpointIngressHolds(interfaceID, version string) {
	ec2EndpointIngressMu.Lock()
	defer ec2EndpointIngressMu.Unlock()
	if ec2EndpointIngressHeld[interfaceID] == version {
		return
	}
	ec2EndpointIngressHeld[interfaceID] = version
	close(ec2EndpointIngressHeldChanged)
	ec2EndpointIngressHeldChanged = make(chan struct{})
}

func ec2EndpointIngressForget(interfaceID string) {
	ec2EndpointIngressMu.Lock()
	defer ec2EndpointIngressMu.Unlock()
	delete(ec2EndpointIngressHeld, interfaceID)
}

// ec2ReapplyEndpointNodeState answers every node's poll and waits until each
// running node of the VPC, or of every VPC for "", holds its current state.
func ec2ReapplyEndpointNodeState(vpcID string) {
	ec2EndpointIngressMu.Lock()
	close(ec2EndpointIngressChanged)
	ec2EndpointIngressChanged = make(chan struct{})
	ec2EndpointIngressMu.Unlock()
	limit := time.NewTimer(ec2EndpointIngressApplyLimit)
	defer limit.Stop()
	for {
		ec2EndpointIngressMu.Lock()
		reported := ec2EndpointIngressHeldChanged
		ec2EndpointIngressMu.Unlock()
		if ec2EndpointIngressHeldByVPC(vpcID) {
			return
		}
		select {
		case <-reported:
		case <-limit.C:
			return
		}
	}
}

// ec2EndpointIngressHeldByVPC reports whether every serving node of the VPC,
// or of every VPC for "", holds its current state.
func ec2EndpointIngressHeldByVPC(vpcID string) bool {
	ec2EndpointNodesMu.Lock()
	interfaces := map[string]string{}
	for id, node := range ec2EndpointNodes {
		if (vpcID != "" && node.design.vpcID != vpcID) || node.handle == nil {
			continue
		}
		select {
		case <-node.handle.Exited():
			continue
		default:
		}
		interfaces[id] = node.design.endpointID
	}
	ec2EndpointNodesMu.Unlock()
	for id, endpointID := range interfaces {
		eni, ok := ec2NetworkInterfaces.Get(id)
		ep, found := ec2VpcEndpoints.Get(endpointID)
		if !ok || !found {
			continue
		}
		state, err := ec2EndpointNodeState(ep, eni)
		if err != nil {
			return false
		}
		want := state.Version
		ec2EndpointIngressMu.Lock()
		held := ec2EndpointIngressHeld[id]
		ec2EndpointIngressMu.Unlock()
		if held != want {
			return false
		}
	}
	return true
}
