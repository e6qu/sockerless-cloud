package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/placement"
	"github.com/e6qu/sockerless-cloud/sim/workload"
	"github.com/gorilla/websocket"
)

// Microsoft.ContainerInstance/containerGroups. With a container runtime the
// simulator runs the group's containers and records their output for the Logs
// API.

type ACIContainerGroup struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location,omitempty"`
	Identity   map[string]any    `json:"identity,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties map[string]any    `json:"properties,omitempty"`
	Zones      []string          `json:"zones,omitempty"`
}

// A named type makes a mistyped state literal a compile error.
type ACIContainerState string

const (
	ACIStatePending    ACIContainerState = "Pending"
	ACIStateRunning    ACIContainerState = "Running"
	ACIStateTerminated ACIContainerState = "Terminated"
	ACIStateStopped    ACIContainerState = "Stopped"
)

type aciRuntimeRecord struct {
	ContainerID string            `json:"containerId"`
	State       ACIContainerState `json:"state"`
	ExitCode    int               `json:"exitCode,omitempty"`
	StartTime   string            `json:"startTime,omitempty"`
	FinishTime  string            `json:"finishTime,omitempty"`
}

// aciExecSession is a pending exec: a command to run on a terminal of the
// size the request named, once the websocket client sends the password.
type aciExecSession struct {
	Key        string
	Command    string
	Password   string
	Rows, Cols uint16
}

// aciAttachSession is a pending websocket attach to a running container's
// output.
type aciAttachSession struct {
	Key      string
	Password string
}

var (
	aciContainerGroups sim.Store[ACIContainerGroup]
	aciRuntimeRecords  sim.Store[aciRuntimeRecord]
	aciExecSessions    sync.Map
	aciAttachSessions  sync.Map
	// aciHandles holds the placement handle of each running container, by
	// runtime key.
	aciHandles sync.Map
	// aciFollowers holds, by runtime key, the attach sessions following a
	// container's output.
	aciFollowers   = map[string]map[chan string]struct{}{}
	aciFollowersMu sync.Mutex
	aciLogMu       sync.Mutex
	// Store-backed so a SIM_PERSIST restart keeps serving a finished container's
	// logs while its group persists, as Azure does.
	aciLogs sim.Store[[]string]
)

func registerContainerInstances(srv *sim.Server) {
	aciContainerGroups = sim.MakeStore[ACIContainerGroup](srv.DB(), "aci_container_groups")
	aciRuntimeRecords = sim.MakeStore[aciRuntimeRecord](srv.DB(), "aci_runtime_records")
	aciLogs = sim.MakeStore[[]string](srv.DB(), "aci_container_logs")

	const base = "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/Microsoft.ContainerInstance/containerGroups"
	srv.HandleFunc("PUT "+base+"/{containerGroupName}", handleACIContainerGroupPut)
	srv.HandleFunc("PATCH "+base+"/{containerGroupName}", handleACIContainerGroupPatch)
	srv.HandleFunc("GET "+base+"/{containerGroupName}", handleACIContainerGroupGet)
	srv.HandleFunc("DELETE "+base+"/{containerGroupName}", handleACIContainerGroupDelete)
	srv.HandleFunc("GET "+base, handleACIContainerGroupListByRG)
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.ContainerInstance/containerGroups", handleACIContainerGroupListBySubscription)
	srv.HandleFunc("POST "+base+"/{containerGroupName}/stop", handleACIContainerGroupStop)
	srv.HandleFunc("POST "+base+"/{containerGroupName}/start", handleACIContainerGroupStart)
	srv.HandleFunc("POST "+base+"/{containerGroupName}/restart", handleACIContainerGroupRestart)
	srv.HandleFunc("GET "+base+"/{containerGroupName}/containers/{containerName}/logs", handleACIContainerLogs)
	srv.HandleFunc("POST "+base+"/{containerGroupName}/containers/{containerName}/exec", handleACIContainerExec)
	srv.HandleFunc("GET "+base+"/{containerGroupName}/containers/{containerName}/execSessions/{sessionID}", handleACIContainerExecSession)

	srv.HandleFunc("GET /providers/Microsoft.ContainerInstance/operations", handleACIOperationsList)
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.ContainerInstance/locations/{location}/usages", handleACILocationUsages)
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.ContainerInstance/locations/{location}/capabilities", handleACILocationCapabilities)
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.ContainerInstance/locations/{location}/cachedImages", handleACILocationCachedImages)
	srv.HandleFunc("GET "+base+"/{containerGroupName}/outboundNetworkDependenciesEndpoints", handleACIOutboundNetworkDeps)
	srv.HandleFunc("POST "+base+"/{containerGroupName}/containers/{containerName}/attach", handleACIContainerAttach)
	srv.HandleFunc("GET "+base+"/{containerGroupName}/containers/{containerName}/attachSessions/{sessionID}", handleACIContainerAttachSession)
	srv.HandleFunc("DELETE /subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/Microsoft.Network/virtualNetworks/{virtualNetworkName}/subnets/{subnetName}/providers/Microsoft.ContainerInstance/serviceAssociationLinks/default", handleACISubnetServiceAssociationLinkDelete)
}

func aciContainerGroupID(sub, rg, name string) string {
	return armResourceID(sub, rg, "Microsoft.ContainerInstance", "containerGroups", name)
}

func aciRuntimeKey(groupID, containerName string) string {
	return groupID + "/containers/" + containerName
}

func handleACIContainerGroupPut(w http.ResponseWriter, r *http.Request) {
	sub := sim.PathParam(r, "subscriptionId")
	rg := sim.PathParam(r, "resourceGroupName")
	name := sim.PathParam(r, "containerGroupName")
	var req ACIContainerGroup
	if err := sim.ReadJSON(r, &req); err != nil {
		AzureErrorf(w, "BadRequest", http.StatusBadRequest, "invalid request body: %v", err)
		return
	}
	if req.Properties == nil {
		AzureError(w, "InvalidContainerGroup", "properties are required.", http.StatusBadRequest)
		return
	}
	id := aciContainerGroupID(sub, rg, name)
	group := ACIContainerGroup{
		ID:         id,
		Name:       name,
		Type:       "Microsoft.ContainerInstance/containerGroups",
		Location:   req.Location,
		Identity:   req.Identity,
		Tags:       req.Tags,
		Zones:      req.Zones,
		Properties: cloneMap(req.Properties),
	}
	aciApplyGroupDefaults(r, &group)
	aciContainerGroups.Put(id, group)
	if err := aciStartGroupContainers(group); err != nil {
		aciContainerGroups.Delete(id)
		AzureErrorf(w, "ContainerGroupDeploymentFailed", http.StatusBadRequest, "%v", err)
		return
	}
	// Azure never echoes secureValue; strip it once the runtime has consumed it.
	aciContainerGroups.Update(id, func(stored *ACIContainerGroup) {
		aciStripSecureValues(stored)
	})
	group, _ = aciContainerGroups.Get(id)
	opID := issueAzureAsyncOperation(func() {
		aciContainerGroups.Update(id, func(stored *ACIContainerGroup) {
			aciSetGroupProvisioning(stored, "Succeeded")
		})
	})
	opURL := azureAsyncOperationHeader(r, sub, "Microsoft.ContainerInstance", group.Location, "operationStatuses", opID, r.URL.Query().Get("api-version"))
	writeAzureAsyncCreateHeaders(w, opID, opURL, azureCurrentRequestURL(r))
	sim.WriteJSON(w, http.StatusCreated, group)
}

func handleACIContainerGroupPatch(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	var req ACIContainerGroup
	if err := sim.ReadJSON(r, &req); err != nil {
		AzureErrorf(w, "BadRequest", http.StatusBadRequest, "invalid request body: %v", err)
		return
	}
	if !aciContainerGroups.Update(id, func(group *ACIContainerGroup) {
		if req.Tags != nil {
			group.Tags = req.Tags
		}
	}) {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	group, _ := aciContainerGroups.Get(id)
	sim.WriteJSON(w, http.StatusOK, group)
}

func handleACIContainerGroupGet(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	group, ok := aciContainerGroups.Get(id)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	sim.WriteJSON(w, http.StatusOK, group)
}

func handleACIContainerGroupDelete(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	group, ok := aciContainerGroups.Get(id)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	aciStopGroupContainers(group)
	aciContainerGroups.Delete(id)
	w.WriteHeader(http.StatusOK)
}

func handleACIContainerGroupListByRG(w http.ResponseWriter, r *http.Request) {
	sub := sim.PathParam(r, "subscriptionId")
	rg := sim.PathParam(r, "resourceGroupName")
	prefix := armResourceID(sub, rg, "Microsoft.ContainerInstance", "containerGroups") + "/"
	writeACIContainerGroupList(w, prefix)
}

func handleACIContainerGroupListBySubscription(w http.ResponseWriter, r *http.Request) {
	sub := sim.PathParam(r, "subscriptionId")
	prefix := armSubscriptionID(sub) + "/resourceGroups/"
	writeACIContainerGroupList(w, prefix)
}

func writeACIContainerGroupList(w http.ResponseWriter, prefix string) {
	out := aciContainerGroups.Filter(func(group ACIContainerGroup) bool { return strings.HasPrefix(group.ID, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if out == nil {
		out = []ACIContainerGroup{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": out})
}

func handleACIContainerGroupStop(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	group, ok := aciContainerGroups.Get(id)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	aciStopGroupContainers(group)
	aciContainerGroups.Update(id, func(stored *ACIContainerGroup) {
		aciSetGroupState(stored, ACIStateStopped)
	})
	w.WriteHeader(http.StatusNoContent)
}

func handleACIContainerGroupStart(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	group, ok := aciContainerGroups.Get(id)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	if err := aciStartGroupContainers(group); err != nil {
		AzureErrorf(w, "ContainerGroupStartFailed", http.StatusBadRequest, "%v", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleACIContainerGroupRestart(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	group, ok := aciContainerGroups.Get(id)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	aciStopGroupContainers(group)
	if err := aciStartGroupContainers(group); err != nil {
		AzureErrorf(w, "ContainerGroupRestartFailed", http.StatusBadRequest, "%v", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleACIContainerLogs(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	containerName := sim.PathParam(r, "containerName")
	if _, ok := aciContainerGroups.Get(id); !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	key := aciRuntimeKey(id, containerName)
	lines, _ := aciLogs.Get(key)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"content": strings.Join(lines, "\n")})
}

func handleACIContainerExec(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	containerName := sim.PathParam(r, "containerName")
	if _, ok := aciContainerGroups.Get(id); !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	var req struct {
		Command      string `json:"command"`
		TerminalSize struct {
			Rows int `json:"rows"`
			Cols int `json:"cols"`
		} `json:"terminalSize"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AzureErrorf(w, "BadRequest", http.StatusBadRequest, "invalid request body: %v", err)
		return
	}
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" {
		AzureError(w, "BadRequest", "command is required.", http.StatusBadRequest)
		return
	}
	rec, ok := aciRuntimeRecords.Get(aciRuntimeKey(id, containerName))
	if !ok || rec.ContainerID == "" || rec.State != ACIStateRunning {
		AzureErrorf(w, "ContainerNotRunning", http.StatusBadRequest, "Container %q is not running.", containerName)
		return
	}

	sessionID := sim.NewUUID()
	password := sim.NewUUID()
	aciExecSessions.Store(sessionID, aciExecSession{
		Key:      aciRuntimeKey(id, containerName),
		Command:  req.Command,
		Password: password,
		Rows:     aciTerminalDimension(req.TerminalSize.Rows),
		Cols:     aciTerminalDimension(req.TerminalSize.Cols),
	})
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"webSocketUri": aciSessionURI(r, id, containerName, "execSessions", sessionID),
		"password":     password,
	})
}

func aciTerminalDimension(n int) uint16 {
	if n <= 0 || n > 0xffff {
		return 0
	}
	return uint16(n)
}

// aciSessionURI is the websocket a client opens for an exec or attach
// session; the client proves itself with the password as its first message.
func aciSessionURI(r *http.Request, groupID, containerName, kind, sessionID string) string {
	scheme := "ws"
	if strings.EqualFold(azureRequestScheme(r), "https") {
		scheme = "wss"
	}
	query := url.Values{}
	if apiVersion := r.URL.Query().Get("api-version"); apiVersion != "" {
		query.Set("api-version", apiVersion)
	}
	return fmt.Sprintf("%s://%s%s/containers/%s/%s/%s?%s", scheme, r.Host, groupID, containerName, kind, sessionID, query.Encode())
}

// aciAcceptSession upgrades the session's websocket and reads the password
// the client sends first, as the Azure CLI does; a wrong one closes it.
func aciAcceptSession(w http.ResponseWriter, r *http.Request, password string) *websocket.Conn {
	conn, err := acaWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return nil
	}
	_, first, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return nil
	}
	if subtle.ConstantTimeCompare(first, []byte(password)) != 1 {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "invalid session password"),
			time.Now().Add(5*time.Second))
		_ = conn.Close()
		return nil
	}
	return conn
}

func aciCloseSession(conn *websocket.Conn, code int, text string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(5*time.Second))
}

// aciSessionWriter sends what a session writes as binary websocket messages.
type aciSessionWriter struct {
	conn *websocket.Conn
	mu   *sync.Mutex
}

func (w aciSessionWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func handleACIContainerExecSession(w http.ResponseWriter, r *http.Request) {
	sessionID := sim.PathParam(r, "sessionID")
	v, ok := aciExecSessions.LoadAndDelete(sessionID)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Exec session %q not found.", sessionID)
		return
	}
	session, ok := v.(aciExecSession)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Exec session %q not found.", sessionID)
		return
	}
	conn := aciAcceptSession(w, r, session.Password)
	if conn == nil {
		return
	}
	defer conn.Close() //nolint:errcheck
	h, ok := aciHandle(session.Key)
	if !ok {
		aciCloseSession(conn, websocket.CloseInternalServerErr, "the container is not running")
		return
	}
	exec, err := h.Session(r.Context(), placement.SessionSpec{
		Command: strings.Fields(session.Command),
		TTY:     true,
		Rows:    session.Rows,
		Cols:    session.Cols,
	})
	if err != nil {
		aciCloseSession(conn, websocket.CloseInternalServerErr, err.Error())
		return
	}
	defer exec.Close() //nolint:errcheck
	bg.Go(func() {
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				_ = exec.Close()
				return
			}
			if _, err := exec.Write(msg); err != nil {
				return
			}
		}
	})
	out := aciSessionWriter{conn: conn, mu: &sync.Mutex{}}
	if _, err := exec.Stream(out, out); err != nil {
		aciCloseSession(conn, websocket.CloseInternalServerErr, err.Error())
		return
	}
	aciCloseSession(conn, websocket.CloseNormalClosure, "")
}

func handleACIOperationsList(w http.ResponseWriter, _ *http.Request) {
	op := func(name, resource, operation, description string) map[string]any {
		return map[string]any{
			"name": name,
			"display": map[string]any{
				"provider":    "Microsoft Container Instance",
				"resource":    resource,
				"operation":   operation,
				"description": description,
			},
			"origin": "User, System",
		}
	}
	value := []map[string]any{
		op("Microsoft.ContainerInstance/register/action", "Microsoft Container Instance", "Registers the subscription for the container instance resource provider and enables the creation of container groups.", "Registers the subscription for the container instance resource provider and enables the creation of container groups."),
		op("Microsoft.ContainerInstance/containerGroups/read", "Container Groups", "Get Container Groups", "Get all container groups."),
		op("Microsoft.ContainerInstance/containerGroups/write", "Container Groups", "Create or Update Container Groups", "Create or update a specific container group."),
		op("Microsoft.ContainerInstance/containerGroups/delete", "Container Groups", "Delete Container Groups", "Delete the specified container group."),
		op("Microsoft.ContainerInstance/containerGroups/restart/action", "Container Groups", "Restart Container Groups", "Restarts a specific container group."),
		op("Microsoft.ContainerInstance/containerGroups/stop/action", "Container Groups", "Stop Container Groups", "Stops a specific container group."),
		op("Microsoft.ContainerInstance/containerGroups/start/action", "Container Groups", "Start Container Groups", "Starts a specific container group."),
		op("Microsoft.ContainerInstance/containerGroups/containers/exec/action", "Container", "Exec Container", "Exec a specific container."),
		op("Microsoft.ContainerInstance/containerGroups/containers/attach/action", "Container", "Attach Container", "Attach to the output stream of a container."),
		op("Microsoft.ContainerInstance/containerGroups/containers/logs/read", "Container Logs", "Get Container Logs", "Get logs for a specific container."),
		op("Microsoft.ContainerInstance/locations/usages/read", "Location Usages", "Get Usages", "Get the usage of the specific resource type under a subscription."),
		op("Microsoft.ContainerInstance/locations/capabilities/read", "Location Capabilities", "Get Capabilities", "Get the capabilities for a region."),
		op("Microsoft.ContainerInstance/operations/read", "Operations", "List Operations", "List the operations for Azure Container Instance service."),
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

// handleACILocationUsages (Location_ListUsage) counts the groups held in the
// region against the published per-region default quotas.
func handleACILocationUsages(w http.ResponseWriter, r *http.Request) {
	sub := sim.PathParam(r, "subscriptionId")
	location := sim.PathParam(r, "location")
	prefix := armSubscriptionID(sub) + "/resourceGroups/"
	groupCount := int32(0)
	var cores float64
	for _, group := range aciContainerGroups.Filter(func(group ACIContainerGroup) bool {
		return strings.HasPrefix(group.ID, prefix) && aciLocationMatches(group.Location, location)
	}) {
		groupCount++
		cores += aciGroupCPU(&group)
	}
	usage := func(name string, current, limit int32) map[string]any {
		return map[string]any{
			"id":           armSubscriptionResourceID(sub, "Microsoft.ContainerInstance", "locations", location, "usages", name),
			"unit":         "Count",
			"currentValue": current,
			"limit":        limit,
			"name": map[string]any{
				"value":          name,
				"localizedValue": name,
			},
		}
	}
	value := []map[string]any{
		usage("ContainerGroups", groupCount, 100),
		usage("StandardCores", int32(cores), 100),
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

func handleACILocationCapabilities(w http.ResponseWriter, r *http.Request) {
	location := sim.PathParam(r, "location")
	capability := func(osType, ipType string) map[string]any {
		return map[string]any{
			"resourceType":  "containerGroups",
			"osType":        osType,
			"location":      location,
			"ipAddressType": ipType,
			"gpu":           "None",
			"capabilities": map[string]any{
				"maxMemoryInGB": 16,
				"maxCpu":        4,
				"maxGpuCount":   4,
			},
		}
	}
	value := []map[string]any{
		capability("Linux", "Public"),
		capability("Linux", "Private"),
		capability("Windows", "Public"),
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

// The simulator keeps no Azure-managed image cache, so the list is empty.
func handleACILocationCachedImages(w http.ResponseWriter, _ *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": []any{}})
}

// The Azure contract keeps this list empty.
func handleACIOutboundNetworkDeps(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	if _, ok := aciContainerGroups.Get(id); !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	sim.WriteJSON(w, http.StatusOK, []string{})
}

func handleACIContainerAttach(w http.ResponseWriter, r *http.Request) {
	id := aciContainerGroupID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "containerGroupName"))
	containerName := sim.PathParam(r, "containerName")
	if _, ok := aciContainerGroups.Get(id); !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Container group %q not found.", sim.PathParam(r, "containerGroupName"))
		return
	}
	rec, ok := aciRuntimeRecords.Get(aciRuntimeKey(id, containerName))
	if !ok || rec.ContainerID == "" || rec.State != ACIStateRunning {
		AzureErrorf(w, "ContainerNotRunning", http.StatusBadRequest, "Container %q is not running.", containerName)
		return
	}
	sessionID := sim.NewUUID()
	password := sim.NewUUID()
	aciAttachSessions.Store(sessionID, aciAttachSession{Key: aciRuntimeKey(id, containerName), Password: password})
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"webSocketUri": aciSessionURI(r, id, containerName, "attachSessions", sessionID),
		"password":     password,
	})
}

// handleACIContainerAttachSession streams what the container writes from the
// moment the client attaches until the container exits. An ACI container
// has no standard input, so what the client sends goes nowhere.
func handleACIContainerAttachSession(w http.ResponseWriter, r *http.Request) {
	sessionID := sim.PathParam(r, "sessionID")
	v, ok := aciAttachSessions.LoadAndDelete(sessionID)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Attach session %q not found.", sessionID)
		return
	}
	session, ok := v.(aciAttachSession)
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "Attach session %q not found.", sessionID)
		return
	}
	conn := aciAcceptSession(w, r, session.Password)
	if conn == nil {
		return
	}
	defer conn.Close() //nolint:errcheck
	h, ok := aciHandle(session.Key)
	if !ok {
		aciCloseSession(conn, websocket.CloseInternalServerErr, "the container is not running")
		return
	}
	lines := aciFollow(session.Key)
	defer aciUnfollow(session.Key, lines)
	left := make(chan struct{})
	bg.Go(func() {
		defer close(left)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})
	exited := h.Exited()
	for {
		select {
		case line := <-lines:
			if err := conn.WriteMessage(websocket.BinaryMessage, []byte(line+"\n")); err != nil {
				return
			}
		case <-exited:
			// The backend hands the sink every line before it reports the exit.
			for {
				select {
				case line := <-lines:
					if err := conn.WriteMessage(websocket.BinaryMessage, []byte(line+"\n")); err != nil {
						return
					}
					continue
				default:
				}
				break
			}
			aciCloseSession(conn, websocket.CloseNormalClosure, "")
			return
		case <-left:
			return
		}
	}
}

func aciHandle(key string) (placement.Handle, bool) {
	v, ok := aciHandles.Load(key)
	if !ok {
		return nil, false
	}
	h, ok := v.(placement.Handle)
	return h, ok
}

// aciFollow subscribes to the lines a container writes from now on.
func aciFollow(key string) chan string {
	ch := make(chan string, 256)
	aciFollowersMu.Lock()
	defer aciFollowersMu.Unlock()
	if aciFollowers[key] == nil {
		aciFollowers[key] = map[chan string]struct{}{}
	}
	aciFollowers[key][ch] = struct{}{}
	return ch
}

func aciUnfollow(key string, ch chan string) {
	aciFollowersMu.Lock()
	defer aciFollowersMu.Unlock()
	delete(aciFollowers[key], ch)
	if len(aciFollowers[key]) == 0 {
		delete(aciFollowers, key)
	}
}

// aciPublishLine hands a container's line to each attach session following
// it; a session that has fallen a buffer behind misses the line rather than
// stalling the container's log.
func aciPublishLine(key, line string) {
	aciFollowersMu.Lock()
	defer aciFollowersMu.Unlock()
	for ch := range aciFollowers[key] {
		select {
		case ch <- line:
		default:
		}
	}
}

// The link lives on the subnet, so the subnet has to exist; answering 204 for
// any URL of the right shape would report a delete that removed nothing.
func handleACISubnetServiceAssociationLinkDelete(w http.ResponseWriter, r *http.Request) {
	subnetName := sim.PathParam(r, "subnetName")
	vnetName := sim.PathParam(r, "virtualNetworkName")
	id := armResourceID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), "Microsoft.Network", "virtualNetworks", vnetName, "subnets", subnetName)
	if azureSubnets == nil {
		AzureError(w, "ResourceNotFound", "No virtual networks exist.", http.StatusNotFound)
		return
	}
	if _, ok := azureSubnets.Get(id); !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
			"The Resource 'subnets/%s' under virtualNetworks '%s' was not found.", subnetName, vnetName)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Azure permits spaces in display-form locations ("East US" == "eastus").
func aciLocationMatches(a, b string) bool {
	norm := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), " ", "") }
	return norm(a) == norm(b)
}

func aciGroupCPU(group *ACIContainerGroup) float64 {
	var total float64
	for _, c := range aciContainers(group) {
		props, _ := c["properties"].(map[string]any)
		if props == nil {
			continue
		}
		resources, _ := props["resources"].(map[string]any)
		if resources == nil {
			continue
		}
		requests, _ := resources["requests"].(map[string]any)
		if requests == nil {
			continue
		}
		switch cpu := requests["cpu"].(type) {
		case float64:
			total += cpu
		case int:
			total += float64(cpu)
		}
	}
	return total
}

func aciApplyGroupDefaults(r *http.Request, group *ACIContainerGroup) {
	props := group.Properties
	props["provisioningState"] = "Creating"
	if _, ok := props["restartPolicy"]; !ok {
		props["restartPolicy"] = "Always"
	}
	if _, ok := props["osType"]; !ok {
		props["osType"] = "Linux"
	}
	if _, ok := props["instanceView"]; !ok {
		props["instanceView"] = map[string]any{"state": ACIStatePending}
	}
	if ip, ok := props["ipAddress"].(map[string]any); ok {
		if ip["fqdn"] == nil {
			ip["fqdn"] = azureEndpointHostname(r, group.Name, "aci")
		}
		if _, ok := ip["ports"]; !ok {
			ip["ports"] = []any{}
		}
		props["ipAddress"] = ip
	}
	containers := aciContainers(group)
	for i, c := range containers {
		containers[i] = aciNormalizeContainer(c)
	}
	if containers == nil {
		containers = []map[string]any{}
	}
	props["containers"] = containers
}

func aciSetGroupProvisioning(group *ACIContainerGroup, state string) {
	if group.Properties == nil {
		group.Properties = map[string]any{}
	}
	group.Properties["provisioningState"] = state
}

func aciSetGroupState(group *ACIContainerGroup, state ACIContainerState) {
	if group.Properties == nil {
		group.Properties = map[string]any{}
	}
	group.Properties["instanceView"] = map[string]any{"state": state}
	containers := aciContainers(group)
	for i, c := range containers {
		c = aciNormalizeContainer(c)
		props, ok := c["properties"].(map[string]any)
		if !ok {
			continue
		}
		name, _ := c["name"].(string)
		currentState := map[string]any{
			"state":        state,
			"startTime":    time.Now().UTC().Format(time.RFC3339Nano),
			"detailStatus": state,
		}
		props["instanceView"] = map[string]any{
			"currentState": currentState,
		}
		if name != "" {
			if rec, ok := aciRuntimeRecords.Get(aciRuntimeKey(group.ID, name)); ok && rec.ExitCode != 0 {
				currentState["exitCode"] = rec.ExitCode
			}
		}
		c["properties"] = props
		containers[i] = c
	}
	group.Properties["containers"] = containers
}

// aciGroupNetwork: the virtual network of the subnet subnetIds names, where
// each container leases its address, or the platform network.
func aciGroupNetwork(ctx context.Context, group ACIContainerGroup) (azureWorkloadNetwork, string, error) {
	for _, entry := range propertyObjectSlice(group.Properties, "subnetIds") {
		subnetID := stringProperty(entry, "id")
		if subnetID == "" {
			continue
		}
		network, err := azureSubnetNetwork(ctx, placementContainerInstances, subnetID)
		if err != nil {
			return azureWorkloadNetwork{}, "", fmt.Errorf("subnet %s of container group %s: %w", subnetID, group.Name, err)
		}
		return network, subnetID, nil
	}
	network, err := azurePlatformNetwork(ctx)
	return network, "", err
}

func aciStartGroupContainers(group ACIContainerGroup) error {
	if err := sim.RequireContainerRuntime("running a container group's containers"); err != nil {
		return err
	}
	network, subnetID, err := aciGroupNetwork(context.Background(), group)
	if err != nil {
		return err
	}
	backend, err := azurePlacementBackend(placementContainerInstances)
	if err != nil {
		return err
	}
	groupAddress := ""
	// The group's containers share the first container's network namespace, so
	// they reach each other on localhost.
	owner := ""
	for _, c := range aciContainers(&group) {
		key, cfg, err := aciContainerWorkload(group, c, network)
		if err != nil {
			return err
		}
		if rec, ok := aciRuntimeRecords.Get(key); ok && rec.ContainerID != "" && rec.State == ACIStateRunning {
			if owner == "" {
				owner = rec.ContainerID
			}
			continue
		}
		sink := aciLogSink(key)
		var handle placement.Handle
		if owner == "" {
			address, release, err := azureWorkloadAddress(context.Background(), network, subnetID, cfg.Name)
			if err != nil {
				return err
			}
			cfg.IPv4Address = address
			handle, err = backend.Place(context.Background(), cfg, sink)
			if err != nil {
				release()
				return err
			}
			azureReleaseOnExit(handle.Exited(), release)
			owner = handle.ID()
			groupAddress = cfg.IPv4Address
		} else {
			cfg.Network, cfg.DNS = "", nil
			handle, err = backend.PlaceMember(context.Background(), owner, cfg, sink)
			if err != nil {
				return fmt.Errorf("start container %q in the group's network namespace: %w", cfg.Labels["aci-container"], err)
			}
		}
		start := time.Now().UTC().Format(time.RFC3339Nano)
		aciRuntimeRecords.Put(key, aciRuntimeRecord{ContainerID: handle.ID(), State: ACIStateRunning, StartTime: start})
		aciTrack(group.ID, key, handle)
	}
	aciContainerGroups.Update(group.ID, func(stored *ACIContainerGroup) {
		aciSetGroupState(stored, ACIStateRunning)
		aciSetGroupProvisioning(stored, "Succeeded")
		if ip, ok := stored.Properties["ipAddress"].(map[string]any); ok && groupAddress != "" {
			ip["ip"] = groupAddress
			stored.Properties["ipAddress"] = ip
		}
	})
	return nil
}

// aciContainerWorkload is the workload a group's container runs as, on the
// group's network, with its runtime key; the caller adds the address.
func aciContainerWorkload(group ACIContainerGroup, c map[string]any, network azureWorkloadNetwork) (string, sim.ContainerConfig, error) {
	name, _ := c["name"].(string)
	props, _ := c["properties"].(map[string]any)
	image, _ := props["image"].(string)
	if name == "" || image == "" {
		return "", sim.ContainerConfig{}, fmt.Errorf("container name and image are required")
	}
	command := stringSlice(props["command"])
	env := map[string]string{}
	if vals, ok := props["environmentVariables"].([]any); ok {
		for _, item := range vals {
			m, _ := item.(map[string]any)
			n, _ := m["name"].(string)
			v, _ := m["value"].(string)
			if v == "" {
				if sv, ok := m["secureValue"].(string); ok {
					v = sv
				}
			}
			if n != "" {
				env[n] = v
			}
		}
	}
	localImage := sim.ResolveLocalImage(image)
	// The platform comes from the image's own manifest; the host's architecture
	// may not be one the image was built for.
	platform, err := workload.LocalImagePlatform(context.Background(), localImage, "")
	if err != nil {
		return "", sim.ContainerConfig{}, fmt.Errorf("inspect container %q image platform: %w", name, err)
	}
	cfg := sim.ContainerConfig{
		CancelGracePeriod: 5 * time.Second,
		Image:             localImage,
		Architecture:      platform,
		Env:               env,
		Labels: map[string]string{
			"sockerless-sim": "true",
			"aci-group":      group.ID,
			"aci-container":  name,
		},
		Name:    "sockerless-aci-" + sanitizeContainerName(group.Name) + "-" + sanitizeContainerName(name),
		Network: network.Network,
		DNS:     network.resolvers(),
		Sandbox: SandboxACA,
	}
	if len(command) > 0 {
		cfg.Command = command[:1]
		if len(command) > 1 {
			cfg.Args = command[1:]
		}
	}
	return aciRuntimeKey(group.ID, name), cfg, nil
}

func aciLogSink(key string) sim.LogSink {
	return sim.FuncSink(func(line sim.LogLine) {
		// The mutex keeps concurrent sink callbacks from dropping lines in this
		// read-modify-write.
		aciLogMu.Lock()
		lines, _ := aciLogs.Get(key)
		aciLogs.Put(key, append(lines, line.Text))
		aciLogMu.Unlock()
		aciPublishLine(key, line.Text)
	})
}

// aciTrack holds a running container's handle and settles its record when
// the container exits on its own; one the group's stop ended stays Stopped.
func aciTrack(groupID, key string, h placement.Handle) {
	aciHandles.Store(key, h)
	var res sim.ProcessResult
	bg.WatchThen(func() { res = h.Wait() }, func() {
		aciHandles.CompareAndDelete(key, h)
		if aciSettleExit(key, h.ID(), res.ExitCode) {
			aciContainerGroups.Update(groupID, func(stored *ACIContainerGroup) {
				aciSetGroupState(stored, ACIStateTerminated)
			})
		}
	})
}

// aciSettleExit records a running container's exit and reports whether the
// record was still the running container id names.
func aciSettleExit(key, id string, exitCode int) bool {
	exited := false
	aciRuntimeRecords.Update(key, func(rec *aciRuntimeRecord) {
		if rec.State != ACIStateRunning || rec.ContainerID != id {
			return
		}
		exited = true
		rec.State = ACIStateTerminated
		rec.ExitCode = exitCode
		rec.FinishTime = time.Now().UTC().Format(time.RFC3339Nano)
	})
	return exited
}

// adoptACIContainerGroups takes over the containers an earlier persistent
// process left running: each record still Running whose workload runs is
// adopted, its log rebuilt from the workload's own, and the first container
// holds its address again; a workload that exited meanwhile reports its exit
// through the adopted handle, and a record whose workload is gone reads
// Terminated.
func adoptACIContainerGroups(ctx context.Context) {
	if !sim.HasPersistentWorkloadIdentity() {
		return
	}
	backend, err := azurePlacementBackend(placementContainerInstances)
	if err != nil {
		log.Printf("Container Instances: adopt containers: %v", err)
		return
	}
	existing, err := backend.Find(ctx, map[string]string{"aci-group": ""})
	if err != nil {
		log.Printf("Container Instances: find the containers an earlier process left: %v", err)
		return
	}
	byID := map[string]placement.Existing{}
	for _, e := range existing {
		byID[e.ID] = e
	}
	adopted := map[string]bool{}
	for _, group := range aciContainerGroups.List() {
		for i, c := range aciContainers(&group) {
			name, _ := c["name"].(string)
			key := aciRuntimeKey(group.ID, name)
			rec, ok := aciRuntimeRecords.Get(key)
			if !ok || rec.State != ACIStateRunning {
				continue
			}
			e, found := byID[rec.ContainerID]
			if !found {
				if aciSettleExit(key, rec.ContainerID, rec.ExitCode) {
					aciContainerGroups.Update(group.ID, func(stored *ACIContainerGroup) {
						aciSetGroupState(stored, ACIStateTerminated)
					})
				}
				continue
			}
			if err := adoptACIContainer(ctx, backend, group, c, i == 0, e); err != nil {
				log.Printf("Container Instances: adopt container %s of %s: %v", name, group.Name, err)
				continue
			}
			adopted[e.ID] = true
		}
	}
	for _, e := range existing {
		if !adopted[e.ID] {
			if err := backend.Remove(ctx, e.ID); err != nil {
				log.Printf("Container Instances: remove container %s: %v", e.ID, err)
			}
		}
	}
}

func adoptACIContainer(ctx context.Context, backend placement.Backend, group ACIContainerGroup, c map[string]any, first bool, e placement.Existing) error {
	network, subnetID, err := aciGroupNetwork(ctx, group)
	if err != nil {
		return err
	}
	key, cfg, err := aciContainerWorkload(group, c, network)
	if err != nil {
		return err
	}
	// The workload's log is the container's whole log; adoption replays it.
	aciLogMu.Lock()
	aciLogs.Put(key, nil)
	aciLogMu.Unlock()
	handle, err := backend.Adopt(ctx, e.ID, cfg, aciLogSink(key))
	if err != nil {
		return err
	}
	if first && e.Running {
		address, err := handle.Address(ctx)
		if err != nil {
			handle.Cancel()
			return err
		}
		release, err := azureAdoptWorkloadAddress(ctx, network, subnetID, cfg.Name, address)
		if err != nil {
			handle.Cancel()
			return err
		}
		azureReleaseOnExit(handle.Exited(), release)
	}
	aciTrack(group.ID, key, handle)
	return nil
}

// aciStopGroupContainers stops each container through its handle, the
// members before the first container whose namespace they share; a handle
// removes its workload once it exits.
func aciStopGroupContainers(group ACIContainerGroup) {
	containers := aciContainers(&group)
	for i := len(containers) - 1; i >= 0; i-- {
		name, _ := containers[i]["name"].(string)
		key := aciRuntimeKey(group.ID, name)
		rec, ok := aciRuntimeRecords.Get(key)
		if !ok || rec.ContainerID == "" {
			continue
		}
		rec.State = ACIStateStopped
		aciRuntimeRecords.Put(key, rec)
		if h, ok := aciHandle(key); ok {
			aciHandles.CompareAndDelete(key, h)
			h.Stop()
			<-h.Exited()
		}
		aciRuntimeRecords.Update(key, func(rec *aciRuntimeRecord) {
			rec.FinishTime = time.Now().UTC().Format(time.RFC3339Nano)
		})
	}
	aciContainerGroups.Update(group.ID, func(stored *ACIContainerGroup) {
		aciSetGroupState(stored, ACIStateStopped)
		aciSetGroupProvisioning(stored, "Succeeded")
	})
}

func aciContainers(group *ACIContainerGroup) []map[string]any {
	props := group.Properties
	if props == nil {
		return nil
	}
	raw, ok := props["containers"].([]any)
	if !ok {
		if typed, ok := props["containers"].([]map[string]any); ok {
			return typed
		}
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// Azure accepts secureValue on PUT and never returns it.
func aciStripSecureValues(group *ACIContainerGroup) {
	for _, c := range aciContainers(group) {
		props, _ := c["properties"].(map[string]any)
		if props == nil {
			continue
		}
		vals, ok := props["environmentVariables"].([]any)
		if !ok {
			continue
		}
		for _, item := range vals {
			if m, ok := item.(map[string]any); ok {
				delete(m, "secureValue")
			}
		}
	}
}

func aciNormalizeContainer(c map[string]any) map[string]any {
	props, _ := c["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	if _, ok := props["ports"]; !ok {
		props["ports"] = []any{}
	}
	if _, ok := props["environmentVariables"]; !ok {
		props["environmentVariables"] = []any{}
	}
	c["properties"] = props
	return c
}

func stringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func sanitizeContainerName(s string) string {
	var b bytes.Buffer
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return sim.NewUUID()
	}
	return b.String()
}
