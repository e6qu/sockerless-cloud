package main

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
	"github.com/e6qu/sockerless-cloud/sim/fieldmask"
	"google.golang.org/grpc/status"
)

type spannerInstance struct {
	Name        string            `json:"name"`
	Config      string            `json:"config,omitempty"`
	DisplayName string            `json:"displayName,omitempty"`
	NodeCount   int               `json:"nodeCount,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	State       string            `json:"state,omitempty"`
}

type spannerDatabase struct {
	Name                   string              `json:"name"`
	State                  string              `json:"state,omitempty"`
	CreateTime             string              `json:"createTime,omitempty"`
	VersionRetentionPeriod string              `json:"versionRetentionPeriod,omitempty"`
	EarliestVersionTime    string              `json:"earliestVersionTime,omitempty"`
	DatabaseDialect        string              `json:"databaseDialect,omitempty"`
	EnableDropProtection   bool                `json:"enableDropProtection,omitempty"`
	Reconciling            bool                `json:"reconciling,omitempty"`
	RestoreInfo            *spannerRestoreInfo `json:"restoreInfo,omitempty"`
	// QuorumInfo is the quorum the database is in, which changequorum moves and
	// a read reports.
	QuorumInfo map[string]any `json:"quorumInfo,omitempty"`
}

// spannerRestoreInfo mirrors the Discovery RestoreInfo schema: how a database
// that was created by RestoreDatabase came to be.
type spannerRestoreInfo struct {
	SourceType string             `json:"sourceType,omitempty"`
	BackupInfo *spannerBackupInfo `json:"backupInfo,omitempty"`
}

// spannerBackupInfo mirrors the Discovery BackupInfo schema.
type spannerBackupInfo struct {
	Backup         string `json:"backup,omitempty"`
	VersionTime    string `json:"versionTime,omitempty"`
	CreateTime     string `json:"createTime,omitempty"`
	SourceDatabase string `json:"sourceDatabase,omitempty"`
}

type spannerDatabaseDDL struct {
	Database         string   `json:"database"`
	Statements       []string `json:"statements,omitempty"`
	ProtoDescriptors string   `json:"protoDescriptors,omitempty"`
}

type spannerSession struct {
	Name       string            `json:"name"`
	CreateTime string            `json:"createTime"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// spannerReplicaInfo mirrors the Discovery ReplicaInfo schema (replica
// placement within an instance configuration).
type spannerReplicaInfo struct {
	Location              string `json:"location,omitempty"`
	Type                  string `json:"type,omitempty"`
	DefaultLeaderLocation bool   `json:"defaultLeaderLocation,omitempty"`
}

// spannerInstanceConfig mirrors the Discovery InstanceConfig schema.
type spannerInstanceConfig struct {
	Name             string               `json:"name"`
	DisplayName      string               `json:"displayName,omitempty"`
	ConfigType       string               `json:"configType,omitempty"`
	Replicas         []spannerReplicaInfo `json:"replicas,omitempty"`
	OptionalReplicas []spannerReplicaInfo `json:"optionalReplicas,omitempty"`
	BaseConfig       string               `json:"baseConfig,omitempty"`
	Labels           map[string]string    `json:"labels,omitempty"`
	Etag             string               `json:"etag,omitempty"`
	LeaderOptions    []string             `json:"leaderOptions,omitempty"`
	Reconciling      bool                 `json:"reconciling,omitempty"`
	State            string               `json:"state,omitempty"`
}

var (
	spannerInstances          sim.Store[spannerInstance]
	spannerDatabases          sim.Store[spannerDatabase]
	spannerDDLs               sim.Store[spannerDatabaseDDL]
	spannerSessions           sim.Store[spannerSession]
	spannerInstanceConfigs    sim.Store[spannerInstanceConfig]
	spannerInstancePartitions sim.Store[spannerInstancePartition]
	spannerBackups            sim.Store[spannerBackup]
	spannerBackupImages       sim.Store[spannerBackupImage]
	spannerBackupSchedules    sim.Store[spannerBackupSchedule]
	spannerBackupScheduleRuns sim.Store[cron.Record]
)

func registerSpanner(srv *sim.Server) {
	spannerInstances = sim.MakeStore[spannerInstance](srv.DB(), "spanner_instances")
	spannerDatabases = sim.MakeStore[spannerDatabase](srv.DB(), "spanner_databases")
	spannerDDLs = sim.MakeStore[spannerDatabaseDDL](srv.DB(), "spanner_database_ddls")
	spannerSessions = sim.MakeStore[spannerSession](srv.DB(), "spanner_sessions")
	spannerInstanceConfigs = sim.MakeStore[spannerInstanceConfig](srv.DB(), "spanner_instance_configs")
	spannerInstancePartitions = sim.MakeStore[spannerInstancePartition](srv.DB(), "spanner_instance_partitions")
	spannerBackups = sim.MakeStore[spannerBackup](srv.DB(), "spanner_backups")
	spannerBackupImages = sim.MakeStore[spannerBackupImage](srv.DB(), "spanner_backup_images")
	spannerBackupSchedules = sim.MakeStore[spannerBackupSchedule](srv.DB(), "spanner_backup_schedules")
	spannerBackupScheduleRuns = sim.MakeStore[cron.Record](srv.DB(), "spanner_backup_schedule_occurrences")
	spannerAdoptLegacyScheduleRuns(srv.DB(), spannerBackupSchedules, spannerBackupScheduleRuns)

	// Cloud SQL Admin publishes the same /v1/projects/{project}/instances paths,
	// so Spanner's REST routes take its host, which Google Cloud tells the two
	// APIs apart by.
	srv.WrapHandler(spannerHostRouting)
	const base = spannerHost + "/v1/projects/{project}/instances"
	srv.HandleFunc("POST "+base, handleSpannerCreateInstance)
	srv.HandleFunc("GET "+base, handleSpannerListInstances)
	srv.HandleFunc("GET "+base+"/{rest...}", handleSpannerInstanceChild)
	srv.HandleFunc("POST "+base+"/{rest...}", handleSpannerInstanceChild)
	srv.HandleFunc("PATCH "+base+"/{rest...}", handleSpannerInstanceChild)
	srv.HandleFunc("DELETE "+base+"/{rest...}", handleSpannerInstanceChild)

	// Instance configurations, their operations and ssdCaches operations, in
	// flatPath form to match the Discovery method URIs.
	const cfgBase = spannerHost + "/v1/projects/{project}/instanceConfigs"
	srv.HandleFunc("POST "+cfgBase, handleSpannerCreateInstanceConfig)
	srv.HandleFunc("GET "+cfgBase, handleSpannerListInstanceConfigs)
	srv.HandleFunc("GET "+cfgBase+"/{config}", handleSpannerGetInstanceConfig)
	srv.HandleFunc("PATCH "+cfgBase+"/{config}", handleSpannerUpdateInstanceConfig)
	srv.HandleFunc("DELETE "+cfgBase+"/{config}", handleSpannerDeleteInstanceConfig)
	srv.HandleFunc("GET "+cfgBase+"/{config}/operations", handleSpannerListInstanceConfigOperations)
	srv.HandleFunc("GET "+cfgBase+"/{config}/operations/{operation}", handleSpannerGetInstanceConfigOperation)
	srv.HandleFunc("DELETE "+cfgBase+"/{config}/operations/{operation}", handleSpannerDeleteInstanceConfigOperation)
	srv.HandleFunc("POST "+cfgBase+"/{config}/operations/{operation}", handleSpannerInstanceConfigOperationAction)
	srv.HandleFunc("GET "+cfgBase+"/{config}/ssdCaches/{ssdCache}/operations", handleSpannerListInstanceConfigOperations)
	srv.HandleFunc("GET "+cfgBase+"/{config}/ssdCaches/{ssdCache}/operations/{operation}", handleSpannerGetInstanceConfigOperation)
	srv.HandleFunc("DELETE "+cfgBase+"/{config}/ssdCaches/{ssdCache}/operations/{operation}", handleSpannerDeleteInstanceConfigOperation)
	srv.HandleFunc("POST "+cfgBase+"/{config}/ssdCaches/{ssdCache}/operations/{operation}", handleSpannerInstanceConfigOperationAction)

	srv.HandleFunc("GET "+spannerHost+"/v1/projects/{project}/instanceConfigOperations", handleSpannerListInstanceConfigOperationsCollection)
	srv.HandleFunc("GET "+spannerHost+"/v1/scans", handleSpannerListScans)
}

const spannerHost = "spanner.googleapis.com"

// spannerHostRouting hands the route table Spanner's canonical host for a
// request any spelling of it addresses.
func spannerHostRouting(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, gcpRoutedRequest(r))
	})
}

// gcpRoutedRequest is the request as the route table matches it: one that
// names Spanner by a port, the mutual-TLS or a regional endpoint, or the
// simulator's own universe domain carries Spanner's canonical host, which its
// routes are registered on.
func gcpRoutedRequest(r *http.Request) *http.Request {
	if r.Host == spannerHost || gcpServiceFromHost(r) != "spanner" {
		return r
	}
	routed := r.Clone(r.Context())
	routed.Host = spannerHost
	return routed
}

func spannerInstanceName(project, instance string) string {
	return fmt.Sprintf("projects/%s/instances/%s", project, instance)
}

func spannerDatabaseName(project, instance, database string) string {
	return fmt.Sprintf("%s/databases/%s", spannerInstanceName(project, instance), database)
}

func spannerSessionName(project, instance, database, session string) string {
	return fmt.Sprintf("%s/sessions/%s", spannerDatabaseName(project, instance, database), session)
}

func handleSpannerDatabases(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		handleSpannerCreateDatabase(w, r)
	case http.MethodGet:
		handleSpannerListDatabases(w, r)
	default:
		GCPError(w, http.StatusMethodNotAllowed, "method not allowed", "METHOD_NOT_ALLOWED")
	}
}

func handleSpannerSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		handleSpannerCreateSession(w, r)
	case http.MethodGet:
		handleSpannerListSessions(w, r)
	default:
		GCPError(w, http.StatusMethodNotAllowed, "method not allowed", "METHOD_NOT_ALLOWED")
	}
}

// handleSpannerInstanceChild routes everything below projects/{project}/
// instances by the tail's segment count and shape. A ":verb" tail reaches the
// matching fan-in, which rejects a verb it does not serve as unknown.
func handleSpannerInstanceChild(w http.ResponseWriter, r *http.Request) {
	parts := spannerRestParts(r)
	var routed bool
	switch len(parts) {
	case 1:
		routed = spannerRouteInstance(w, r, parts)
	case 2:
		routed = spannerRouteInstanceCollection(w, r, parts)
	case 3:
		routed = spannerRouteInstanceChildResource(w, r, parts)
	case 4:
		routed = spannerRouteDatabaseCollection(w, r, parts)
	case 5:
		routed = spannerRouteDatabaseChildResource(w, r, parts)
	}
	if routed {
		return
	}
	// No Cloud Spanner method the simulator serves has this shape; Google's
	// frontend answers an unmatched URI the same way.
	gcpMethodNotFound(w)
}

func spannerRouteInstance(w http.ResponseWriter, r *http.Request, parts []string) bool {
	instance, verb := spannerColonVerb(parts[0])
	if verb != "" {
		if r.Method != http.MethodPost {
			return false
		}
		handleSpannerInstanceAction(w, r, instance, verb)
		return true
	}
	switch r.Method {
	case http.MethodGet:
		handleSpannerGetInstance(w, r)
	case http.MethodPatch:
		handleSpannerUpdateInstance(w, r)
	case http.MethodDelete:
		handleSpannerDeleteInstance(w, r)
	default:
		return false
	}
	return true
}

// spannerRouteInstanceCollection routes "{instance}/{collection}" and the
// collection-level colon verbs ("databases:restore", "backups:copy").
func spannerRouteInstanceCollection(w http.ResponseWriter, r *http.Request, parts []string) bool {
	instance := parts[0]
	collection, verb := spannerColonVerb(parts[1])
	if verb != "" {
		if r.Method != http.MethodPost {
			return false
		}
		switch {
		case collection == "databases" && verb == "restore":
			handleSpannerRestoreDatabase(w, r, instance)
		case collection == "backups" && verb == "copy":
			handleSpannerCopyBackup(w, r, instance)
		default:
			return false
		}
		return true
	}
	switch collection {
	case "databases":
		handleSpannerDatabases(w, r)
	case "backups":
		switch r.Method {
		case http.MethodPost:
			handleSpannerCreateBackup(w, r, instance)
		case http.MethodGet:
			handleSpannerListBackups(w, r, instance)
		default:
			return false
		}
	case "instancePartitions":
		switch r.Method {
		case http.MethodPost:
			handleSpannerCreateInstancePartition(w, r, instance)
		case http.MethodGet:
			handleSpannerListInstancePartitions(w, r, instance)
		default:
			return false
		}
	case "operations", "databaseOperations", "backupOperations", "instancePartitionOperations":
		if r.Method != http.MethodGet {
			return false
		}
		handleSpannerListInstanceScopedOperations(w, r, instance, collection)
	default:
		return false
	}
	return true
}

// spannerRouteInstanceChildResource routes "{instance}/{collection}/{id}" and
// its colon verbs.
func spannerRouteInstanceChildResource(w http.ResponseWriter, r *http.Request, parts []string) bool {
	instance, collection := parts[0], parts[1]
	id, verb := spannerColonVerb(parts[2])
	project := sim.PathParam(r, "project")
	switch collection {
	case "operations":
		return spannerRouteOperation(w, r, verb,
			fmt.Sprintf("%s/operations/%s", spannerInstanceName(project, instance), id))
	case "databases":
		if verb != "" {
			if r.Method != http.MethodPost {
				return false
			}
			handleSpannerDatabaseAction(w, r, instance, id, verb)
			return true
		}
		switch r.Method {
		case http.MethodGet:
			handleSpannerGetDatabase(w, r)
		case http.MethodDelete:
			handleSpannerDeleteDatabase(w, r)
		case http.MethodPatch:
			handleSpannerUpdateDatabase(w, r, instance, id)
		default:
			return false
		}
		return true
	case "backups":
		if verb != "" {
			if r.Method != http.MethodPost {
				return false
			}
			handleSpannerBackupIAM(w, r, instance, id, verb)
			return true
		}
		switch r.Method {
		case http.MethodGet:
			handleSpannerGetBackup(w, r, instance, id)
		case http.MethodPatch:
			handleSpannerUpdateBackup(w, r, instance, id)
		case http.MethodDelete:
			handleSpannerDeleteBackup(w, r, instance, id)
		default:
			return false
		}
		return true
	case "instancePartitions":
		if verb != "" {
			return false
		}
		switch r.Method {
		case http.MethodGet:
			handleSpannerGetInstancePartition(w, r, instance, id)
		case http.MethodPatch:
			handleSpannerUpdateInstancePartition(w, r, instance, id)
		case http.MethodDelete:
			handleSpannerDeleteInstancePartition(w, r, instance, id)
		default:
			return false
		}
		return true
	}
	return false
}

// spannerRouteDatabaseCollection routes "{instance}/{collection}/{id}/{child}"
// — the database's sessions, DDL, operations, roles and backup schedules, plus
// the per-backup and per-instance-partition operation collections.
func spannerRouteDatabaseCollection(w http.ResponseWriter, r *http.Request, parts []string) bool {
	instance, collection, id := parts[0], parts[1], parts[2]
	child, verb := spannerColonVerb(parts[3])
	project := sim.PathParam(r, "project")
	switch collection {
	case "backups":
		if child == "operations" && verb == "" && r.Method == http.MethodGet {
			handleSpannerListOperationsUnder(w, r,
				fmt.Sprintf("%s/backups/%s/operations/", spannerInstanceName(project, instance), id))
			return true
		}
		return false
	case "instancePartitions":
		if child == "operations" && verb == "" && r.Method == http.MethodGet {
			handleSpannerListOperationsUnder(w, r,
				fmt.Sprintf("%s/instancePartitions/%s/operations/", spannerInstanceName(project, instance), id))
			return true
		}
		return false
	case "databases":
	default:
		return false
	}
	if verb != "" {
		if child == "sessions" && verb == "batchCreate" && r.Method == http.MethodPost {
			handleSpannerBatchCreateSessionsREST(w, r)
			return true
		}
		if child == "sessions" && verb == "adapter" && r.Method == http.MethodPost {
			handleSpannerCreateAdapterSession(w, r,
				spannerDatabaseName(project, instance, id))
			return true
		}
		return false
	}
	switch child {
	case "ddl":
		switch r.Method {
		case http.MethodPatch:
			handleSpannerUpdateDatabaseDdl(w, r)
		case http.MethodGet:
			handleSpannerGetDatabaseDdl(w, r, instance, id)
		default:
			return false
		}
	case "sessions":
		handleSpannerSessions(w, r)
	case "operations":
		if r.Method != http.MethodGet {
			return false
		}
		handleSpannerListOperationsUnder(w, r,
			spannerDatabaseName(project, instance, id)+"/operations/")
	case "databaseRoles":
		if r.Method != http.MethodGet {
			return false
		}
		handleSpannerListDatabaseRoles(w, r, instance, id)
	case "backupSchedules":
		switch r.Method {
		case http.MethodPost:
			handleSpannerCreateBackupSchedule(w, r, instance, id)
		case http.MethodGet:
			handleSpannerListBackupSchedules(w, r, instance, id)
		default:
			return false
		}
	case "scans":
		// Spanner builds a key-visualizer scan from observed traffic; the simulator
		// observes none, so the scan resource carries no scanData.
		if r.Method != http.MethodGet {
			return false
		}
		database := spannerDatabaseName(project, instance, id)
		if _, ok := spannerDatabases.Get(database); !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "database %q not found", database)
			return true
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"name": database + "/scans"})
	default:
		return false
	}
	return true
}

// spannerRouteDatabaseChildResource routes
// "{instance}/{collection}/{id}/{child}/{childId}" and its colon verbs.
func spannerRouteDatabaseChildResource(w http.ResponseWriter, r *http.Request, parts []string) bool {
	instance, collection, id, child := parts[0], parts[1], parts[2], parts[3]
	childID, verb := spannerColonVerb(parts[4])
	project := sim.PathParam(r, "project")
	switch {
	case collection == "backups" && child == "operations":
		return spannerRouteOperation(w, r, verb,
			fmt.Sprintf("%s/backups/%s/operations/%s", spannerInstanceName(project, instance), id, childID))
	case collection == "instancePartitions" && child == "operations":
		return spannerRouteOperation(w, r, verb,
			fmt.Sprintf("%s/instancePartitions/%s/operations/%s", spannerInstanceName(project, instance), id, childID))
	case collection != "databases":
		return false
	}
	database := spannerDatabaseName(project, instance, id)
	switch child {
	case "sessions":
		if verb != "" {
			if r.Method != http.MethodPost {
				return false
			}
			handleSpannerSessionActionREST(w, r)
			return true
		}
		switch r.Method {
		case http.MethodGet:
			handleSpannerGetSession(w, r)
		case http.MethodDelete:
			handleSpannerDeleteSession(w, r)
		default:
			return false
		}
		return true
	case "operations":
		return spannerRouteOperation(w, r, verb, database+"/operations/"+childID)
	case "backupSchedules":
		if verb != "" {
			if r.Method != http.MethodPost {
				return false
			}
			handleSpannerBackupScheduleIAM(w, r, database+"/backupSchedules/"+childID, verb)
			return true
		}
		switch r.Method {
		case http.MethodGet:
			handleSpannerGetBackupSchedule(w, r, database, childID)
		case http.MethodPatch:
			handleSpannerUpdateBackupSchedule(w, r, database, childID)
		case http.MethodDelete:
			handleSpannerDeleteBackupSchedule(w, r, database, childID)
		default:
			return false
		}
		return true
	case "databaseRoles":
		if r.Method != http.MethodPost {
			return false
		}
		handleSpannerDatabaseRoleIAM(w, r, database+"/databaseRoles/"+childID, verb)
		return true
	}
	return false
}

// spannerColonVerb splits an AIP-136 URI segment into the resource id and the
// custom-method verb that follows the colon ("db1:getIamPolicy" → "db1",
// "getIamPolicy"). A segment without a colon yields an empty verb.
func spannerColonVerb(segment string) (string, string) {
	id, verb, _ := strings.Cut(segment, ":")
	return id, verb
}

func spannerRestParts(r *http.Request) []string {
	rest := strings.Trim(sim.PathParam(r, "rest"), "/")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, "/")
}

func spannerPathPart(r *http.Request, name string, index int) string {
	if value := sim.PathParam(r, name); value != "" {
		return value
	}
	parts := spannerRestParts(r)
	if index >= 0 && index < len(parts) {
		return parts[index]
	}
	return ""
}

func handleSpannerCreateInstance(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	instanceID := r.URL.Query().Get("instanceId")
	var req struct {
		InstanceID string          `json:"instanceId"`
		Instance   spannerInstance `json:"instance"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	if instanceID == "" {
		instanceID = req.InstanceID
	}
	if instanceID == "" {
		GCPError(w, http.StatusBadRequest, "instanceId is required", "INVALID_ARGUMENT")
		return
	}
	inst := req.Instance
	inst.Name = spannerInstanceName(project, instanceID)
	if inst.DisplayName == "" {
		inst.DisplayName = instanceID
	}
	if inst.Config == "" {
		inst.Config = fmt.Sprintf("projects/%s/instanceConfigs/regional-us-central1", project)
	}
	if inst.NodeCount == 0 {
		inst.NodeCount = 1
	}
	inst.State = "READY"
	spannerInstances.Put(inst.Name, inst)
	op := newSpannerInstanceLRO(project, instanceID, inst, "type.googleapis.com/google.spanner.admin.instance.v1.Instance", "CreateInstanceMetadata")
	sim.WriteJSON(w, http.StatusOK, op)
}

// newSpannerInstanceLRO records a finished instance operation. Its
// CreateInstanceMetadata or UpdateInstanceMetadata carries the instance and
// the operation's start and end times.
func newSpannerInstanceLRO(project, instance string, resource any, typeName, metadataMessage string) Operation {
	op := newLRO(project, "global", resource, typeName, func(response map[string]any) map[string]any {
		now := nowTimestamp()
		instance := cloneAnyMap(response)
		delete(instance, "@type")
		return map[string]any{
			"@type":     "type.googleapis.com/google.spanner.admin.instance.v1." + metadataMessage,
			"instance":  instance,
			"startTime": now,
			"endTime":   now,
		}
	})
	return renameGCPOperation(op, fmt.Sprintf("projects/%s/instances/%s/operations", project, instance))
}

func newSpannerDatabaseLRO(project, instance, database string, resource any, typeName string) Operation {
	databaseName := spannerDatabaseName(project, instance, database)
	op := newLRO(project, "global", resource, typeName, gcpFixedOperationMetadata(map[string]any{
		"@type":    "type.googleapis.com/google.spanner.admin.database.v1.CreateDatabaseMetadata",
		"database": databaseName,
	}))
	return renameGCPOperation(op, fmt.Sprintf("projects/%s/instances/%s/databases/%s/operations", project, instance, database))
}

func handleSpannerListInstances(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/instances/", sim.PathParam(r, "project"))
	out := spannerInstances.Filter(func(inst spannerInstance) bool { return strings.HasPrefix(inst.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"instances": out})
}

func handleSpannerGetInstance(w http.ResponseWriter, r *http.Request) {
	name := spannerInstanceName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0))
	inst, ok := spannerInstances.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance %q not found", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, inst)
}

func handleSpannerDeleteInstance(w http.ResponseWriter, r *http.Request) {
	name := spannerInstanceName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0))
	if _, ok := spannerInstances.Get(name); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance %q not found", name)
		return
	}
	// Drop protection on any database blocks the instance delete, as in Cloud
	// Spanner.
	for _, db := range spannerDatabases.List() {
		if strings.HasPrefix(db.Name, name+"/databases/") && db.EnableDropProtection {
			GCPErrorf(w, http.StatusBadRequest, "FAILED_PRECONDITION",
				"database %q has drop protection enabled and must be updated before its instance can be deleted", db.Name)
			return
		}
	}
	spannerInstances.Delete(name)
	for _, db := range spannerDatabases.List() {
		if strings.HasPrefix(db.Name, name+"/databases/") {
			spannerDatabases.Delete(db.Name)
			spannerDDLs.Delete(db.Name)
			spannerDeleteBackupSchedulesFor(db.Name)
			if err := spannerDropBackend(db.Name); err != nil {
				GCPErrorf(w, http.StatusInternalServerError, "INTERNAL", "release backing store for %q: %v", db.Name, err)
				return
			}
		}
	}
	spannerDeleteBackupsUnder(name + "/backups/")
	for _, partition := range spannerInstancePartitions.List() {
		if strings.HasPrefix(partition.Name, name+"/instancePartitions/") {
			spannerInstancePartitions.Delete(partition.Name)
		}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleSpannerUpdateInstance(w http.ResponseWriter, r *http.Request) {
	project, instanceID := sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0)
	name := spannerInstanceName(project, instanceID)
	inst, ok := spannerInstances.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance %q not found", name)
		return
	}
	var req struct {
		Instance  spannerInstance `json:"instance"`
		FieldMask string          `json:"fieldMask"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	for _, field := range fieldmask.Parse(req.FieldMask) {
		switch field {
		case "nodeCount":
			inst.NodeCount = req.Instance.NodeCount
		case "displayName":
			inst.DisplayName = req.Instance.DisplayName
		case "labels":
			inst.Labels = req.Instance.Labels
		}
	}
	spannerInstances.Put(name, inst)
	op := newSpannerInstanceLRO(project, instanceID, inst, "type.googleapis.com/google.spanner.admin.instance.v1.Instance", "UpdateInstanceMetadata")
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleSpannerCreateDatabase(w http.ResponseWriter, r *http.Request) {
	project, instance := sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0)
	if _, ok := spannerInstances.Get(spannerInstanceName(project, instance)); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance %q not found", instance)
		return
	}
	var req struct {
		CreateStatement  string   `json:"createStatement"`
		ExtraStatements  []string `json:"extraStatements"`
		DatabaseDialect  string   `json:"databaseDialect"`
		ProtoDescriptors string   `json:"protoDescriptors"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	dbID := spannerDatabaseIDFromStatement(req.CreateStatement)
	if dbID == "" {
		GCPError(w, http.StatusBadRequest, "CREATE DATABASE statement is required", "INVALID_ARGUMENT")
		return
	}
	name := spannerDatabaseName(project, instance, dbID)
	if _, exists := spannerDatabases.Get(name); exists {
		GCPErrorf(w, http.StatusConflict, "ALREADY_EXISTS", "database %q already exists", name)
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	db := spannerDatabase{
		Name:                   name,
		State:                  "READY",
		CreateTime:             now,
		VersionRetentionPeriod: "1h",
		EarliestVersionTime:    now,
		DatabaseDialect:        req.DatabaseDialect,
	}
	if db.DatabaseDialect == "" {
		db.DatabaseDialect = "GOOGLE_STANDARD_SQL"
	}
	spannerDatabases.Put(db.Name, db)
	// Apply the initial schema to the engine the data plane queries, so the tables
	// exist once the create operation is done.
	if len(req.ExtraStatements) > 0 {
		if err := spannerApplyDDLStatements(db.Name, req.ExtraStatements); err != nil {
			// Cloud Spanner fails the create and leaves no database when its initial
			// schema is rejected.
			spannerDatabases.Delete(db.Name)
			if dropErr := spannerDropBackend(db.Name); dropErr != nil {
				GCPErrorf(w, http.StatusInternalServerError, "INTERNAL", "release backing store for %q: %v", db.Name, dropErr)
				return
			}
			op := newSpannerDatabaseLRO(project, instance, dbID, nil, "type.googleapis.com/google.spanner.admin.database.v1.Database")
			st := status.Convert(err)
			op.Response = nil
			op.Error = &OperationError{Code: int(st.Code()), Message: st.Message()}
			crOperations.Put(op.Name, op)
			sim.WriteJSON(w, http.StatusOK, op)
			return
		}
		spannerDDLs.Put(db.Name, spannerDatabaseDDL{
			Database:         db.Name,
			Statements:       req.ExtraStatements,
			ProtoDescriptors: req.ProtoDescriptors,
		})
	} else if req.ProtoDescriptors != "" {
		spannerDDLs.Put(db.Name, spannerDatabaseDDL{Database: db.Name, ProtoDescriptors: req.ProtoDescriptors})
	}
	op := newSpannerDatabaseLRO(project, instance, dbID, db, "type.googleapis.com/google.spanner.admin.database.v1.Database")
	sim.WriteJSON(w, http.StatusOK, op)
}

var createDatabaseRe = regexp.MustCompile(`(?i)^\s*CREATE\s+DATABASE\s+` + "`?" + `([A-Za-z0-9_-]+)` + "`?")

func spannerDatabaseIDFromStatement(stmt string) string {
	m := createDatabaseRe.FindStringSubmatch(stmt)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func handleSpannerListDatabases(w http.ResponseWriter, r *http.Request) {
	prefix := spannerInstanceName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0)) + "/databases/"
	out := spannerDatabases.Filter(func(db spannerDatabase) bool { return strings.HasPrefix(db.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"databases": out})
}

func handleSpannerGetDatabase(w http.ResponseWriter, r *http.Request) {
	name := spannerDatabaseName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2))
	db, ok := spannerDatabases.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "database %q not found", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, db)
}

func handleSpannerDeleteDatabase(w http.ResponseWriter, r *http.Request) {
	name := spannerDatabaseName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2))
	db, ok := spannerDatabases.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "database %q not found", name)
		return
	}
	if db.EnableDropProtection {
		GCPErrorf(w, http.StatusBadRequest, "FAILED_PRECONDITION",
			"database %q has drop protection enabled and cannot be dropped", name)
		return
	}
	spannerDatabases.Delete(name)
	spannerDDLs.Delete(name)
	spannerDeleteBackupSchedulesFor(name)
	if err := spannerDropBackend(name); err != nil {
		GCPErrorf(w, http.StatusInternalServerError, "INTERNAL", "release backing store for %q: %v", name, err)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleSpannerUpdateDatabaseDdl(w http.ResponseWriter, r *http.Request) {
	project, instance, database := sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2)
	name := spannerDatabaseName(project, instance, database)
	if _, ok := spannerDatabases.Get(name); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "database %q not found", name)
		return
	}
	var req struct {
		OperationID      string   `json:"operationId"`
		ProtoDescriptors string   `json:"protoDescriptors"`
		Statements       []string `json:"statements"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	if len(req.Statements) == 0 {
		GCPError(w, http.StatusBadRequest, "statements is required", "INVALID_ARGUMENT")
		return
	}
	if req.OperationID != "" {
		opName := fmt.Sprintf("%s/operations/%s", name, req.OperationID)
		if _, ok := crOperations.Get(opName); ok {
			GCPErrorf(w, http.StatusConflict, "ALREADY_EXISTS", "operation %q already exists", opName)
			return
		}
	}
	if err := spannerApplyDDLStatements(name, req.Statements); err != nil {
		op := newSpannerDatabaseDDLOperation(name, req.OperationID, req.Statements, err)
		sim.WriteJSON(w, http.StatusOK, op)
		return
	}
	ddl, _ := spannerDDLs.Get(name)
	ddl.Database = name
	ddl.Statements = append(ddl.Statements, req.Statements...)
	if req.ProtoDescriptors != "" {
		ddl.ProtoDescriptors = req.ProtoDescriptors
	}
	spannerDDLs.Put(name, ddl)
	op := newSpannerDatabaseDDLOperation(name, req.OperationID, req.Statements, nil)
	sim.WriteJSON(w, http.StatusOK, op)
}

func newSpannerDatabaseDDLOperation(database, operationID string, statements []string, operationErr error) Operation {
	if operationID == "" {
		operationID = "_" + strings.ReplaceAll(sim.NewUUID(), "-", "_")
	}
	name := fmt.Sprintf("%s/operations/%s", database, operationID)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	op := Operation{
		Name: name,
		Metadata: map[string]any{
			"@type":      "type.googleapis.com/google.spanner.admin.database.v1.UpdateDatabaseDdlMetadata",
			"database":   database,
			"statements": statements,
			"commitTime": now,
		},
		Done:     true,
		Response: map[string]any{"@type": "type.googleapis.com/google.protobuf.Empty"},
	}
	if operationErr != nil {
		st := status.Convert(operationErr)
		delete(op.Metadata, "commitTime")
		op.Response = nil
		op.Error = &OperationError{Code: int(st.Code()), Message: st.Message()}
	}
	if crOperations != nil {
		crOperations.Put(op.Name, op)
	}
	return op
}

func handleSpannerCreateSession(w http.ResponseWriter, r *http.Request) {
	project, instance, database := sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2)
	if _, ok := spannerDatabases.Get(spannerDatabaseName(project, instance, database)); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "database %q not found", database)
		return
	}
	var req struct {
		Session spannerSession `json:"session"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	sessionID := sim.NewUUID()
	sess := req.Session
	sess.Name = spannerSessionName(project, instance, database, sessionID)
	sess.CreateTime = time.Now().UTC().Format(time.RFC3339Nano)
	spannerSessions.Put(sess.Name, sess)
	sim.WriteJSON(w, http.StatusOK, sess)
}

func handleSpannerListSessions(w http.ResponseWriter, r *http.Request) {
	prefix := spannerDatabaseName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2)) + "/sessions/"
	out := spannerSessions.Filter(func(sess spannerSession) bool { return strings.HasPrefix(sess.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func handleSpannerGetSession(w http.ResponseWriter, r *http.Request) {
	name := spannerSessionName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2), spannerPathPart(r, "session", 4))
	sess, ok := spannerSessions.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "session %q not found", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, sess)
}

func handleSpannerDeleteSession(w http.ResponseWriter, r *http.Request) {
	name := spannerSessionName(sim.PathParam(r, "project"), spannerPathPart(r, "instance", 0), spannerPathPart(r, "database", 2), spannerPathPart(r, "session", 4))
	if !spannerSessions.Delete(name) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "session %q not found", name)
		return
	}
	spannerRollbackSessionTransactions(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func spannerInstanceConfigName(project, config string) string {
	return fmt.Sprintf("projects/%s/instanceConfigs/%s", project, config)
}

// newSpannerInstanceConfigLRO records a finished instance configuration
// operation. Its CreateInstanceConfigMetadata or UpdateInstanceConfigMetadata
// carries the configuration and the operation's completed progress.
func newSpannerInstanceConfigLRO(project, config string, resource any, typeName, metadataMessage string) Operation {
	op := newLRO(project, "global", resource, typeName, func(response map[string]any) map[string]any {
		now := nowTimestamp()
		instanceConfig := cloneAnyMap(response)
		delete(instanceConfig, "@type")
		return map[string]any{
			"@type":          "type.googleapis.com/google.spanner.admin.instance.v1." + metadataMessage,
			"instanceConfig": instanceConfig,
			"progress":       map[string]any{"progressPercent": 100, "startTime": now, "endTime": now},
		}
	})
	return renameGCPOperation(op, fmt.Sprintf("projects/%s/instanceConfigs/%s/operations", project, config))
}

func handleSpannerCreateInstanceConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	var req struct {
		InstanceConfigID string                `json:"instanceConfigId"`
		InstanceConfig   spannerInstanceConfig `json:"instanceConfig"`
		ValidateOnly     bool                  `json:"validateOnly"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	configID := req.InstanceConfigID
	if configID == "" {
		GCPError(w, http.StatusBadRequest, "instanceConfigId is required", "INVALID_ARGUMENT")
		return
	}
	cfg := req.InstanceConfig
	cfg.Name = spannerInstanceConfigName(project, configID)
	if cfg.DisplayName == "" {
		cfg.DisplayName = configID
	}
	if _, ok := spannerInstanceConfigs.Get(cfg.Name); ok {
		GCPErrorf(w, http.StatusConflict, "ALREADY_EXISTS", "instance config %q already exists", cfg.Name)
		return
	}
	cfg.ConfigType = "USER_MANAGED"
	cfg.State = "READY"
	cfg.Reconciling = false
	if cfg.Etag == "" {
		cfg.Etag = sim.NewUUID()
	}
	if req.ValidateOnly {
		op := newSpannerInstanceConfigLRO(project, configID, cfg, "type.googleapis.com/google.spanner.admin.instance.v1.InstanceConfig", "CreateInstanceConfigMetadata")
		sim.WriteJSON(w, http.StatusOK, op)
		return
	}
	spannerInstanceConfigs.Put(cfg.Name, cfg)
	op := newSpannerInstanceConfigLRO(project, configID, cfg, "type.googleapis.com/google.spanner.admin.instance.v1.InstanceConfig", "CreateInstanceConfigMetadata")
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleSpannerListInstanceConfigs(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/instanceConfigs/", sim.PathParam(r, "project"))
	out := spannerInstanceConfigs.Filter(func(c spannerInstanceConfig) bool { return strings.HasPrefix(c.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"instanceConfigs": out})
}

func handleSpannerGetInstanceConfig(w http.ResponseWriter, r *http.Request) {
	name := spannerInstanceConfigName(sim.PathParam(r, "project"), sim.PathParam(r, "config"))
	cfg, ok := spannerInstanceConfigs.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance config %q not found", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cfg)
}

func handleSpannerUpdateInstanceConfig(w http.ResponseWriter, r *http.Request) {
	project, configID := sim.PathParam(r, "project"), sim.PathParam(r, "config")
	name := spannerInstanceConfigName(project, configID)
	cfg, ok := spannerInstanceConfigs.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance config %q not found", name)
		return
	}
	var req struct {
		InstanceConfig spannerInstanceConfig `json:"instanceConfig"`
		UpdateMask     string                `json:"updateMask"`
		ValidateOnly   bool                  `json:"validateOnly"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	for _, field := range fieldmask.Parse(req.UpdateMask) {
		switch field {
		case "displayName":
			cfg.DisplayName = req.InstanceConfig.DisplayName
		case "labels":
			cfg.Labels = req.InstanceConfig.Labels
		}
	}
	cfg.Etag = sim.NewUUID()
	if !req.ValidateOnly {
		spannerInstanceConfigs.Put(name, cfg)
	}
	op := newSpannerInstanceConfigLRO(project, configID, cfg, "type.googleapis.com/google.spanner.admin.instance.v1.InstanceConfig", "UpdateInstanceConfigMetadata")
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleSpannerDeleteInstanceConfig(w http.ResponseWriter, r *http.Request) {
	name := spannerInstanceConfigName(sim.PathParam(r, "project"), sim.PathParam(r, "config"))
	if !spannerInstanceConfigs.Delete(name) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance config %q not found", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleSpannerListInstanceConfigOperations(w http.ResponseWriter, r *http.Request) {
	base := spannerInstanceConfigName(sim.PathParam(r, "project"), sim.PathParam(r, "config"))
	var prefix string
	if ssd := sim.PathParam(r, "ssdCache"); ssd != "" {
		prefix = fmt.Sprintf("%s/ssdCaches/%s/operations/", base, ssd)
	} else {
		prefix = base + "/operations/"
	}
	out := crOperations.Filter(func(op Operation) bool { return strings.HasPrefix(op.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"operations": out})
}

func handleSpannerGetInstanceConfigOperation(w http.ResponseWriter, r *http.Request) {
	base := spannerInstanceConfigName(sim.PathParam(r, "project"), sim.PathParam(r, "config"))
	var name string
	if ssd := sim.PathParam(r, "ssdCache"); ssd != "" {
		name = fmt.Sprintf("%s/ssdCaches/%s/operations/%s", base, ssd, sim.PathParam(r, "operation"))
	} else {
		name = fmt.Sprintf("%s/operations/%s", base, sim.PathParam(r, "operation"))
	}
	if op, ok := crOperations.Get(name); ok {
		sim.WriteJSON(w, http.StatusOK, op)
		return
	}
	GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "operation %q not found", name)
}

func handleSpannerDeleteInstanceConfigOperation(w http.ResponseWriter, r *http.Request) {
	base := spannerInstanceConfigName(sim.PathParam(r, "project"), sim.PathParam(r, "config"))
	var name string
	if ssd := sim.PathParam(r, "ssdCache"); ssd != "" {
		name = fmt.Sprintf("%s/ssdCaches/%s/operations/%s", base, ssd, sim.PathParam(r, "operation"))
	} else {
		name = fmt.Sprintf("%s/operations/%s", base, sim.PathParam(r, "operation"))
	}
	crOperations.Delete(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleSpannerListInstanceConfigOperationsCollection(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/instanceConfigs/", sim.PathParam(r, "project"))
	out := crOperations.Filter(func(op Operation) bool { return strings.HasPrefix(op.Name, prefix) })
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"operations": out})
}

func handleSpannerListScans(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"scans": []any{}})
}
