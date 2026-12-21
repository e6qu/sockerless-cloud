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
// namespace. It long-polls the simulator for their ingress stages; a change
// to a group's rules, to its members or to the interface's groups answers the
// poll, and the change that made it returns once every node of the VPC holds
// it, as a microVM guest's tap filter does.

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
	_, eni, ok := ec2EndpointArrivedThrough(r)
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
		state := ec2EndpointIngressState(current)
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

// ec2EndpointIngressState is what a node at the interface enforces.
func ec2EndpointIngressState(eni EC2NetworkInterface) vpce.State {
	stages := ec2IngressStages(eni.SecurityGroupIds)
	data, _ := json.Marshal(stages)
	sum := sha256.Sum256(data)
	return vpce.State{Version: hex.EncodeToString(sum[:8]), Ingress: stages}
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

// ec2ReapplyEndpointIngress answers every node's poll and waits until each
// running node of the VPC holds its interface's current groups.
func ec2ReapplyEndpointIngress(vpcID string) {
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

// ec2EndpointIngressHeldByVPC reports whether every serving node of the VPC
// holds its interface's current state.
func ec2EndpointIngressHeldByVPC(vpcID string) bool {
	ec2EndpointNodesMu.Lock()
	var interfaces []string
	for id, node := range ec2EndpointNodes {
		if node.design.vpcID != vpcID || node.handle == nil {
			continue
		}
		select {
		case <-node.handle.Exited():
			continue
		default:
		}
		interfaces = append(interfaces, id)
	}
	ec2EndpointNodesMu.Unlock()
	for _, id := range interfaces {
		eni, ok := ec2NetworkInterfaces.Get(id)
		if !ok {
			continue
		}
		want := ec2EndpointIngressState(eni).Version
		ec2EndpointIngressMu.Lock()
		held := ec2EndpointIngressHeld[id]
		ec2EndpointIngressMu.Unlock()
		if held != want {
			return false
		}
	}
	return true
}
