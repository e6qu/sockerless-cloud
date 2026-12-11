package main

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Metadata CRUD for Compute Engine collections: each handler stores the
// resource the client sent, stamps the server-owned members (kind, id,
// selfLink, creationTimestamp, scope URL), and answers the scope's Operation.

// computeScopeKind distinguishes the three Compute resource scopes. Using a
// named type makes a mistyped scope a compile error.
type computeScopeKind int

const (
	cScopeGlobal computeScopeKind = iota
	cScopeRegion
	cScopeZone
)

// gcpComputeImages backs the user-created images collection. The catalog
// GET handler (registerComputeCatalog) consults it before falling back to
// the public-image catalog shape, so an image inserted via images.insert
// reads back faithfully.
var gcpComputeImages sim.Store[map[string]any]

// computeMetaResource describes one metadata-only Compute collection and the
// verbs to register for it. The store holds the client's map plus the
// server-stamped members, all Discovery-schema fields.
type computeMetaResource struct {
	collection string // URL collection segment, e.g. "snapshots"
	kind       string // resource kind, e.g. "compute#snapshot"
	scope      computeScopeKind
	store      sim.Store[map[string]any]
	// Verb toggles. insert/get/list/delete are registered unless the
	// corresponding skip flag is set; the rest are opt-in.
	skipGet    bool // image GET is owned by the catalog handler
	skipDelete bool // some collections (e.g. commitments) have no Discovery DELETE
	// skipList suppresses the scoped list for a collection whose document
	// declares only the aggregated one, so the simulator mounts no route
	// Google does not publish.
	skipList bool
	// skipInsert suppresses the create for a collection the service creates
	// some other way — a rollout is produced by the change it rolls out, and
	// the document declares no insert for it.
	skipInsert bool
	// iam registers the getIamPolicy / setIamPolicy / testIamPermissions
	// triple Compute Engine mounts beneath the resource itself, backed by
	// the same policy store every other Google IAM surface reads.
	iam bool
	// testIamOnly registers the permission check alone, for the collections
	// that declare only that one: mounting the policy reader and writer for
	// them would publish routes Google does not.
	testIamOnly bool
	patch       bool
	// setVerbs are the "set<Thing>" verbs a collection declares beside its
	// lifecycle. Each reads one member from its request body, writes it onto
	// the resource and answers with an Operation, which is the whole of what
	// Compute Engine's set-verbs do.
	setVerbs []computeSetVerb
	// stateVerbs are the verbs that move a resource between the states of its
	// lifecycle — announcing a prefix, cancelling a reservation. Each refuses
	// the transition it cannot make, because a no-op would hide the mistake.
	stateVerbs []computeStateVerb
	// statusReads are the GET verbs that report what a resource's parts are
	// doing, derived from the resource rather than stored beside it.
	statusReads []computeStatusRead
	// scopeless marks a scoped collection whose resource declares no zone or
	// region member of its own. Most do, so the registrar stamps one by
	// default; stamping a resource whose schema has no such member puts a
	// field on the wire the cloud never sends.
	scopeless bool
	// update registers the PUT that replaces the resource whole, for the
	// collections whose document declares one beside patch.
	update     bool
	setLabels  bool
	aggregated bool
	// listUsableKind is the `kind` of the listUsable response, set only for the
	// collections whose Discovery document declares the method. It is spelled
	// out rather than derived from res.kind because Google does not derive it:
	// backendServices answers compute#usableBackendServiceList.
	listUsableKind string
	// resourceMetadata stamps the standardized ResourceMetadata on the three
	// schemas that declare it: a reservation, a future reservation and an
	// accelerator type.
	resourceMetadata bool
	// reconcile, when set, runs after a verb has changed the store, with the
	// resource's key. A collection whose resource does something in the world
	// — a packet mirroring policy really mirroring traffic — brings the world
	// in line with the record here, so the record and the behaviour cannot
	// drift apart.
	reconcile func(key string)
	// prepare settles the members an insert's server decides, and refuses
	// a body the collection's own rules reject, before the insert stores it.
	prepare func(project string, body map[string]any) error
}

// computeScopeSegment renders the scope path segment(s) for a request's
// scope params: "global", "regions/{region}", or "zones/{zone}".
func computeScopeSegment(scope computeScopeKind, r *http.Request) string {
	switch scope {
	case cScopeRegion:
		return "regions/" + sim.PathParam(r, "region")
	case cScopeZone:
		return "zones/" + sim.PathParam(r, "zone")
	default:
		return "global"
	}
}

// computeScopeMux renders the mux path prefix for a collection at a scope,
// e.g. "/compute/v1/projects/{project}/regions/{region}/snapshots".
func computeScopeMux(scope computeScopeKind, collection string) string {
	switch scope {
	case cScopeRegion:
		return "/compute/v1/projects/{project}/regions/{region}/" + collection
	case cScopeZone:
		return "/compute/v1/projects/{project}/zones/{zone}/" + collection
	default:
		return "/compute/v1/projects/{project}/global/" + collection
	}
}

func computeSelfLink(relPath string) string {
	return "https://www.googleapis.com/compute/v1/" + relPath
}

// stampComputeScopeURL sets the zone/region member (full URL) on a stored
// resource map, matching real read-back. Global resources carry neither.
func stampComputeScopeURL(m map[string]any, scope computeScopeKind, project string, r *http.Request) {
	switch scope {
	case cScopeRegion:
		m["region"] = computeSelfLink(fmt.Sprintf("projects/%s/regions/%s", project, sim.PathParam(r, "region")))
	case cScopeZone:
		m["zone"] = computeSelfLink(fmt.Sprintf("projects/%s/zones/%s", project, sim.PathParam(r, "zone")))
	}
}

// computeSetVerb describes one "set<Thing>" verb: the member its request body
// carries, and the member that writes on the resource. The two are the same
// name almost everywhere — setUrlMap sends urlMap and stores urlMap — and
// differ only where Compute Engine reuses a request shape, as
// setEdgeSecurityPolicy does by sending a SecurityPolicyReference.
type computeSetVerb struct {
	verb   string
	member string
	into   string
}

// target is the resource member the verb writes.
func (v computeSetVerb) target() string {
	if v.into != "" {
		return v.into
	}
	return v.member
}

// computeStateVerb is a verb that moves a resource's status from one state to
// another, refusing any other starting state.
type computeStateVerb struct {
	verb string
	from string
	to   string
	// done names the transition in the refusal, in the past tense a person
	// would use: "announced", "withdrawn", "cancelled".
	done string
	// initial is the status a resource that has never been moved is in.
	initial string
	// at is where the status lives on the resource. Most collections keep it
	// in a "status" member of their own; a future reservation's is nested
	// inside its status object, at status.procurementStatus. Empty means
	// "status".
	at []string
}

// read returns the status a resource is currently in, and where it is kept.
func (v computeStateVerb) read(held map[string]any) string {
	at := v.at
	if len(at) == 0 {
		at = []string{"status"}
	}
	node := held
	for _, step := range at[:len(at)-1] {
		next, ok := node[step].(map[string]any)
		if !ok {
			return ""
		}
		node = next
	}
	status, _ := node[at[len(at)-1]].(string)
	return status
}

// write records the status the verb moves the resource to, creating the
// intermediate members if the resource has never carried one.
func (v computeStateVerb) write(held map[string]any, status string) {
	at := v.at
	if len(at) == 0 {
		at = []string{"status"}
	}
	node := held
	for _, step := range at[:len(at)-1] {
		next, ok := node[step].(map[string]any)
		if !ok {
			next = map[string]any{}
			node[step] = next
		}
		node = next
	}
	node[at[len(at)-1]] = status
}

// computeStatusRead is a GET verb reporting what a resource's parts are doing.
// The status is derived from the resource each time rather than stored, so it
// cannot drift from what the resource says.
type computeStatusRead struct {
	verb string
	// wrap is the member the status sits under in the response.
	wrap string
	// status builds it from the stored resource.
	status func(map[string]any) map[string]any
	// etag marks the responses whose schema carries one beside the result.
	etag bool
}

// computeResourceMetadata builds the ResourceMetadata Compute Engine returns
// beside a resource, its resourceType in AIP-123 form ("compute#reservation"
// is "compute.googleapis.com/Reservation"). apiVersion stays absent: the
// Discovery document shows it only by example.
func computeResourceMetadata(kind string) map[string]any {
	name := strings.TrimPrefix(kind, "compute#")
	if name == "" {
		return nil
	}
	return map[string]any{
		"resourceType": "compute.googleapis.com/" + strings.ToUpper(name[:1]) + name[1:],
	}
}

func (res computeMetaResource) register(srv *sim.Server) {
	base := computeScopeMux(res.scope, res.collection)
	listKind := res.kind + "List"

	relPath := func(r *http.Request, name string) string {
		project := sim.PathParam(r, "project")
		return fmt.Sprintf("projects/%s/%s/%s/%s", project, computeScopeSegment(res.scope, r), res.collection, name)
	}
	listPrefix := func(r *http.Request) string {
		project := sim.PathParam(r, "project")
		return computeSelfLink(fmt.Sprintf("projects/%s/%s/%s/", project, computeScopeSegment(res.scope, r), res.collection))
	}

	if !res.skipInsert {
		srv.HandleFunc("POST "+base, func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			if body == nil {
				body = map[string]any{}
			}
			name, _ := body["name"].(string)
			if computeRefuseNameOf(w, res.kind, name) {
				return
			}
			key := relPath(r, name)
			if _, exists := res.store.Get(key); computeConflict(w, exists, res.collection, name) {
				return
			}
			body["kind"] = res.kind
			if res.resourceMetadata {
				body["resourceMetadata"] = computeResourceMetadata(res.kind)
			}
			body["id"] = computeNumericID()
			body["selfLink"] = computeSelfLink(key)
			body["creationTimestamp"] = time.Now().UTC().Format(time.RFC3339)
			if res.setLabels {
				body["labelFingerprint"] = computeFingerprint()
			}
			if !res.scopeless {
				stampComputeScopeURL(body, res.scope, project, r)
			}
			if res.prepare != nil {
				if err := res.prepare(project, body); err != nil {
					computeFieldError(w, "invalid", err.Error())
					return
				}
			}
			res.store.Put(key, body)
			if res.reconcile != nil {
				res.reconcile(key)
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), "insert"))
		})
	}

	if !res.skipGet {
		srv.HandleFunc("GET "+base+"/{name}", func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			m, ok := res.store.Get(key)
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, m)
		})
	}

	if !res.skipList {
		srv.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
			prefix := listPrefix(r)
			items := res.store.Filter(func(m map[string]any) bool {
				sl, _ := m["selfLink"].(string)
				return strings.HasPrefix(sl, prefix)
			})
			sort.Slice(items, func(i, j int) bool {
				ni, _ := items[i]["name"].(string)
				nj, _ := items[j]["name"].(string)
				return ni < nj
			})
			listed, listOK := gcpApplyComputeListParams(w, r, items)
			if !listOK {
				return
			}
			items = listed
			page, next, ok := paginateListCompute(w, r, items, gcpAsc(gcpField("name")), gcpAsc(gcpField("selfLink")))
			if !ok {
				return
			}
			if page == nil {
				page = []map[string]any{}
			}
			resp := map[string]any{"kind": listKind, "items": page}
			if next != "" {
				resp["nextPageToken"] = next
			}
			sim.WriteJSON(w, http.StatusOK, resp)
		})
	}

	// listUsable answers the subset the caller may attach to a load balancer: the
	// project's own resources, under the response kind the Discovery document
	// declares. The literal segment wins over the `{name}` get.
	if res.listUsableKind != "" {
		srv.HandleFunc("GET "+base+"/listUsable", func(w http.ResponseWriter, r *http.Request) {
			prefix := listPrefix(r)
			items := res.store.Filter(func(m map[string]any) bool {
				sl, _ := m["selfLink"].(string)
				return strings.HasPrefix(sl, prefix)
			})
			sort.Slice(items, func(i, j int) bool {
				ni, _ := items[i]["name"].(string)
				nj, _ := items[j]["name"].(string)
				return ni < nj
			})
			listed, listOK := gcpApplyComputeListParams(w, r, items)
			if !listOK {
				return
			}
			items = listed
			page, next, ok := paginateListCompute(w, r, items, gcpAsc(gcpField("name")), gcpAsc(gcpField("selfLink")))
			if !ok {
				return
			}
			if page == nil {
				page = []map[string]any{}
			}
			resp := map[string]any{"kind": res.listUsableKind, "items": page}
			if next != "" {
				resp["nextPageToken"] = next
			}
			sim.WriteJSON(w, http.StatusOK, resp)
		})
	}

	// Compute Engine mounts the IAM triple under the resource rather than as
	// AIP-151 colon verbs; the policies live in the shared store.
	if res.iam || res.testIamOnly {
		policyName := func(r *http.Request) string {
			return "compute/" + relPath(r, sim.PathParam(r, "resource"))
		}
		if res.iam {
			srv.HandleFunc("GET "+base+"/{resource}/getIamPolicy", func(w http.ResponseWriter, r *http.Request) {
				handleComputeResourceIAM(srv, w, r, policyName(r), "getIamPolicy")
			})
			srv.HandleFunc("POST "+base+"/{resource}/setIamPolicy", func(w http.ResponseWriter, r *http.Request) {
				handleComputeResourceIAM(srv, w, r, policyName(r), "setIamPolicy")
			})
		}
		srv.HandleFunc("POST "+base+"/{resource}/testIamPermissions", func(w http.ResponseWriter, r *http.Request) {
			handleComputeResourceIAM(srv, w, r, policyName(r), "testIamPermissions")
		})
	}

	if !res.skipDelete {
		srv.HandleFunc("DELETE "+base+"/{name}", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			key := relPath(r, sim.PathParam(r, "name"))
			if computeNotFound(w, res.store.Delete(key), res.collection, sim.PathParam(r, "name")) {
				return
			}
			if res.reconcile != nil {
				res.reconcile(key)
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), "delete"))
		})
	}

	// Patch merges the top-level members the client sent.
	if res.patch {
		srv.HandleFunc("PATCH "+base+"/{name}", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			key := relPath(r, sim.PathParam(r, "name"))
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			ok := res.store.Update(key, func(m *map[string]any) {
				cur := *m
				for k, v := range body {
					switch k {
					case "kind", "id", "selfLink", "creationTimestamp", "name":
						continue
					}
					cur[k] = v
				}
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, sim.PathParam(r, "name"))
				return
			}
			if res.reconcile != nil {
				res.reconcile(key)
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), "patch"))
		})
	}

	// Update replaces the resource, keeping only its identity, so a member the
	// client left out is gone, unlike patch.
	if res.update {
		srv.HandleFunc("PUT "+base+"/{name}", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			name := sim.PathParam(r, "name")
			key := relPath(r, name)
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			ok := res.store.Update(key, func(m *map[string]any) {
				cur := *m
				replaced := map[string]any{}
				for _, identity := range []string{"kind", "id", "selfLink", "creationTimestamp", "name", "region", "zone"} {
					if v, held := cur[identity]; held {
						replaced[identity] = v
					}
				}
				for k, v := range body {
					switch k {
					case "kind", "id", "selfLink", "creationTimestamp", "name":
						continue
					}
					replaced[k] = v
				}
				*m = replaced
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, name)
				return
			}
			if res.reconcile != nil {
				res.reconcile(key)
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), "update"))
		})
	}

	for _, verb := range res.setVerbs {
		verb := verb
		srv.HandleFunc("POST "+base+"/{name}/"+verb.verb, func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			name := sim.PathParam(r, "name")
			key := relPath(r, name)
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			value, sent := body[verb.member]
			if !sent {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT",
					"%s needs %s in its request body", verb.verb, verb.member)
				return
			}
			if !res.store.Update(key, func(m *map[string]any) { (*m)[verb.target()] = value }) {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, name)
				return
			}
			if res.reconcile != nil {
				res.reconcile(key)
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), verb.verb))
		})
	}

	for _, verb := range res.stateVerbs {
		verb := verb
		srv.HandleFunc("POST "+base+"/{name}/"+verb.verb, func(w http.ResponseWriter, r *http.Request) {
			project, name := sim.PathParam(r, "project"), sim.PathParam(r, "name")
			key := relPath(r, name)
			held, ok := res.store.Get(key)
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, name)
				return
			}
			status := verb.read(held)
			if status == "" {
				status = verb.initial
			}
			if status != verb.from {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT",
					"a %s in %s cannot be %s", res.collection, status, verb.done)
				return
			}
			verb.write(held, verb.to)
			res.store.Put(key, held)
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), verb.verb))
		})
	}

	for _, read := range res.statusReads {
		read := read
		srv.HandleFunc("GET "+base+"/{name}/"+read.verb, func(w http.ResponseWriter, r *http.Request) {
			name := sim.PathParam(r, "name")
			held, ok := res.store.Get(relPath(r, name))
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, name)
				return
			}
			body := map[string]any{read.wrap: read.status(held)}
			if read.etag {
				body["etag"] = computeFingerprint()
			}
			sim.WriteJSON(w, http.StatusOK, body)
		})
	}

	if res.setLabels {
		srv.HandleFunc("POST "+base+"/{name}/setLabels", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			key := relPath(r, sim.PathParam(r, "name"))
			var req struct {
				Labels           map[string]string `json:"labels"`
				LabelFingerprint string            `json:"labelFingerprint"`
			}
			if err := sim.ReadJSON(r, &req); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			ok := res.store.Update(key, func(m *map[string]any) {
				cur := *m
				labels := map[string]any{}
				for k, v := range req.Labels {
					labels[k] = v
				}
				cur["labels"] = labels
				cur["labelFingerprint"] = computeFingerprint()
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", res.collection, sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(res.scope, r), computeSelfLink(key), "setLabels"))
		})
	}

	// Aggregated list — items keyed by scope ("zones/x" / "regions/x" /
	// "global"), each value a scoped list under the collection member.
	if res.aggregated {
		srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/"+res.collection, func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			prefix := computeSelfLink(fmt.Sprintf("projects/%s/", project))
			all := res.store.Filter(func(m map[string]any) bool {
				sl, _ := m["selfLink"].(string)
				return strings.HasPrefix(sl, prefix)
			})
			grouped := map[string]map[string]any{}
			for _, m := range all {
				sl, _ := m["selfLink"].(string)
				rest := strings.TrimPrefix(sl, prefix)
				key := computeScopeKeyFromRest(rest)
				entry, ok := grouped[key]
				if !ok {
					entry = map[string]any{res.collection: []map[string]any{}}
					grouped[key] = entry
				}
				list, _ := entry[res.collection].([]map[string]any)
				entry[res.collection] = append(list, m)
			}
			sim.WriteJSON(w, http.StatusOK, map[string]any{
				"kind":  res.kind + "AggregatedList",
				"items": grouped,
			})
		})
	}
}

// computeScopeKeyFromRest derives the aggregated-list scope key from the
// selfLink remainder after the "projects/{project}/" prefix:
// "zones/us-central1-a/disks/d" -> "zones/us-central1-a";
// "global/images/i" -> "global".
func computeScopeKeyFromRest(rest string) string {
	parts := strings.Split(rest, "/")
	if len(parts) == 0 {
		return "global"
	}
	switch parts[0] {
	case "zones", "regions":
		if len(parts) >= 2 {
			return parts[0] + "/" + parts[1]
		}
	}
	return "global"
}

func registerComputeMore(srv *sim.Server) {
	mk := func(table string) sim.Store[map[string]any] {
		return sim.MakeStore[map[string]any](srv.DB(), table)
	}

	gcpComputeImages = mk("compute_images")
	gcpComputeTargetHTTPSProxies = mk("compute_target_https_proxies")
	gcpComputeGlobalAddresses = mk("compute_global_addresses")
	// A packet mirroring policy's collectorIlb resolves through the regional
	// backend services to the instances behind it, so the resolver reads them.
	gcpRegionBackendServices = mk("compute_region_backend_services")
	// The health checker probes through the checks these collections hold.
	gcpRegionHealthChecks = mk("compute_region_health_checks")
	gcpHTTPHealthChecks = mk("compute_http_health_checks")

	// Shared so the verbs in the files beside this one write the same records
	// the lifecycle here serves.
	gcpComputeTargetPools = mk("compute_target_pools")
	gcpComputeSnapshots = mk("compute_snapshots")
	gcpComputeRegionDisks = mk("compute_region_disks")

	resources := []computeMetaResource{
		// compute.go mounts the image IAM verbs beside the family lookup, which shares
		// their path shape.
		{collection: "images", kind: "compute#image", scope: cScopeGlobal, store: gcpComputeImages, skipGet: true, skipList: true, skipInsert: true, skipDelete: true, patch: true, setLabels: true},
		{collection: "snapshots", kind: "compute#snapshot", scope: cScopeGlobal, store: gcpComputeSnapshots, setLabels: true},
		{collection: "machineImages", kind: "compute#machineImage", scope: cScopeGlobal, store: mk("compute_machine_images"), setLabels: true},
		{collection: "disks", kind: "compute#disk", scope: cScopeRegion, store: gcpComputeRegionDisks, patch: true, setLabels: true, prepare: computePrepareRegionDisk},
		{collection: "addresses", kind: "compute#address", scope: cScopeGlobal, store: gcpComputeGlobalAddresses, setLabels: true},
		{collection: "routes", kind: "compute#route", scope: cScopeGlobal, store: mk("compute_routes")},
		{collection: "targetPools", kind: "compute#targetPool", scope: cScopeRegion, store: gcpComputeTargetPools, aggregated: true},
		{collection: "backendServices", kind: "compute#backendService", scope: cScopeRegion, store: gcpRegionBackendServices, patch: true, update: true, listUsableKind: "compute#usableBackendServiceList",
			setVerbs: []computeSetVerb{{verb: "setSecurityPolicy", member: "securityPolicy"}}},
		{collection: "healthChecks", kind: "compute#healthCheck", scope: cScopeRegion, store: gcpRegionHealthChecks, patch: true, update: true},
		{collection: "httpHealthChecks", kind: "compute#httpHealthCheck", scope: cScopeGlobal, store: gcpHTTPHealthChecks, patch: true, update: true, testIamOnly: true},
		{collection: "httpsHealthChecks", kind: "compute#httpsHealthCheck", scope: cScopeGlobal, store: mk("compute_https_health_checks"), patch: true, update: true, testIamOnly: true},
		{collection: "urlMaps", kind: "compute#urlMap", scope: cScopeRegion, store: mk("compute_region_url_maps"), patch: true, update: true},
		{collection: "targetHttpProxies", kind: "compute#targetHttpProxy", scope: cScopeRegion, store: mk("compute_region_target_http_proxies"),
			setVerbs: []computeSetVerb{{verb: "setUrlMap", member: "urlMap"}}},
		{collection: "targetHttpsProxies", kind: "compute#targetHttpsProxy", scope: cScopeGlobal, store: gcpComputeTargetHTTPSProxies, patch: true, aggregated: true,
			setVerbs: []computeSetVerb{
				{verb: "setSslPolicy", member: "sslPolicy"},
				{verb: "setQuicOverride", member: "quicOverride"},
				{verb: "setCertificateMap", member: "certificateMap"},
			}},
		{collection: "sslCertificates", kind: "compute#sslCertificate", scope: cScopeGlobal, store: mk("compute_ssl_certificates"), aggregated: true},
		{collection: "targetTcpProxies", kind: "compute#targetTcpProxy", scope: cScopeGlobal, store: mk("compute_target_tcp_proxies"),
			setVerbs: []computeSetVerb{
				{verb: "setBackendService", member: "service"},
				{verb: "setProxyHeader", member: "proxyHeader"},
			}},
		{collection: "targetGrpcProxies", kind: "compute#targetGrpcProxy", scope: cScopeGlobal, store: mk("compute_target_grpc_proxies"), patch: true},
		{collection: "instanceTemplates", kind: "compute#instanceTemplate", scope: cScopeRegion, store: mk("compute_region_instance_templates")},
	}
	for _, res := range resources {
		res.register(srv)
	}

	registerComputeInstanceGroupManagers(srv)
	registerComputeCatalogMore(srv)
	registerComputeOperationsMore(srv)
	registerComputeAggregatedExisting(srv)
	registerComputeInstanceActions(srv)
}

// registerComputeInstanceGroupManagers serves the zonal and regional managed
// instance groups. resize sets targetSize, setInstanceTemplate swaps the
// template, and listManagedInstances reports the instances the verbs in
// compute_igm_instances.go manage.
func registerComputeInstanceGroupManagers(srv *sim.Server) {
	store := sim.MakeStore[map[string]any](srv.DB(), "compute_instance_group_managers")
	// A regional instance group is the group a regional manager keeps, so it
	// is derived from this same store rather than held in one of its own.
	registerComputeRegionInstanceGroups(srv, store)

	for _, scope := range []computeScopeKind{cScopeZone, cScopeRegion} {
		scope := scope
		base := computeScopeMux(scope, "instanceGroupManagers")
		// The instances the group manages follow its target size, on every
		// path that can change it — insert, patch, delete, and the resize
		// below.
		reconcile := func(key string) { computeReconcileManagedInstances(store, key) }
		(computeMetaResource{collection: "instanceGroupManagers", kind: "compute#instanceGroupManager", scope: scope, store: store, patch: true, aggregated: scope == cScopeZone, reconcile: reconcile}).register(srv)

		relPath := func(r *http.Request) string {
			return fmt.Sprintf("projects/%s/%s/instanceGroupManagers/%s", sim.PathParam(r, "project"), computeScopeSegment(scope, r), sim.PathParam(r, "name"))
		}

		srv.HandleFunc("POST "+base+"/{name}/resize", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			key := relPath(r)
			size := r.URL.Query().Get("size")
			ok := store.Update(key, func(m *map[string]any) {
				if size != "" {
					if n, err := parseComputeInt(size); err == nil {
						(*m)["targetSize"] = n
					}
				}
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instanceGroupManager %q not found", sim.PathParam(r, "name"))
				return
			}
			reconcile(key)
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(scope, r), computeSelfLink(key), "resize"))
		})

		srv.HandleFunc("POST "+base+"/{name}/setInstanceTemplate", func(w http.ResponseWriter, r *http.Request) {
			project := sim.PathParam(r, "project")
			key := relPath(r)
			var req struct {
				InstanceTemplate string `json:"instanceTemplate"`
			}
			if err := sim.ReadJSON(r, &req); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			ok := store.Update(key, func(m *map[string]any) {
				if req.InstanceTemplate != "" {
					(*m)["instanceTemplate"] = req.InstanceTemplate
				}
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instanceGroupManager %q not found", sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(scope, r), computeSelfLink(key), "setInstanceTemplate"))
		})

		srv.HandleFunc("POST "+base+"/{name}/listManagedInstances", func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r)
			if _, ok := store.Get(key); !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instanceGroupManager %q not found", sim.PathParam(r, "name"))
				return
			}
			computeListManagedInstances(w, key)
		})
	}

	registerComputeInstanceGroupInstances(srv, store)
}

// registerComputeCatalogMore serves the read-only catalogs clients probe
// before creating resources: acceleratorTypes, and the diskTypes and
// machineTypes lists and aggregated lists.
func registerComputeCatalogMore(srv *sim.Server) {
	accelJSON := func(project, zone, name string) map[string]any {
		return map[string]any{
			"kind":                    "compute#acceleratorType",
			"id":                      computePublishedID(fmt.Sprintf("projects/%s/zones/%s/acceleratorTypes/%s", project, zone, name)),
			"name":                    name,
			"description":             "NVIDIA " + name,
			"zone":                    computeSelfLink(fmt.Sprintf("projects/%s/zones/%s", project, zone)),
			"selfLink":                computeSelfLink(fmt.Sprintf("projects/%s/zones/%s/acceleratorTypes/%s", project, zone, name)),
			"maximumCardsPerInstance": 8,
			"resourceMetadata":        computeResourceMetadata("compute#acceleratorType"),
		}
	}
	accelNames := []string{"nvidia-tesla-t4", "nvidia-tesla-v100"}
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/acceleratorTypes/{acceleratorType}", func(w http.ResponseWriter, r *http.Request) {
		project, zone, name := sim.PathParam(r, "project"), sim.PathParam(r, "zone"), sim.PathParam(r, "acceleratorType")
		if computeCatalogMissing(w, accelNames, name, fmt.Sprintf("projects/%s/zones/%s/acceleratorTypes/%s", project, zone, name)) {
			return
		}
		sim.WriteJSON(w, http.StatusOK, accelJSON(project, zone, name))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/acceleratorTypes", func(w http.ResponseWriter, r *http.Request) {
		project, zone := sim.PathParam(r, "project"), sim.PathParam(r, "zone")
		computeWriteCatalogList(w, r, "compute#acceleratorTypeList", "projects/"+project+"/zones/"+zone+"/acceleratorTypes", accelNames,
			func(name string) map[string]any { return accelJSON(project, zone, name) })
	})

	zones := computeZones().zones
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/acceleratorTypes", func(w http.ResponseWriter, r *http.Request) {
		computeWriteCatalogAggregate(w, sim.PathParam(r, "project"), "acceleratorTypes", "compute#acceleratorTypeAggregatedList", zones, accelNames, accelJSON)
	})

	diskTypeJSON := func(project, zone, name string) map[string]any {
		t, _ := computeLookupDiskType(name, false)
		return computeDiskTypeJSON(project, "zones", zone, t)
	}
	diskTypeNames := computeDiskTypeNames(false)
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/diskTypes/{diskType}", func(w http.ResponseWriter, r *http.Request) {
		project, zone, name := sim.PathParam(r, "project"), sim.PathParam(r, "zone"), sim.PathParam(r, "diskType")
		if computeCatalogMissing(w, diskTypeNames, name, fmt.Sprintf("projects/%s/zones/%s/diskTypes/%s", project, zone, name)) {
			return
		}
		sim.WriteJSON(w, http.StatusOK, diskTypeJSON(project, zone, name))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/diskTypes", func(w http.ResponseWriter, r *http.Request) {
		project, zone := sim.PathParam(r, "project"), sim.PathParam(r, "zone")
		computeWriteCatalogList(w, r, "compute#diskTypeList", "projects/"+project+"/zones/"+zone+"/diskTypes", diskTypeNames,
			func(name string) map[string]any { return diskTypeJSON(project, zone, name) })
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/diskTypes", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		grouped := map[string]map[string]any{}
		for _, scope := range []struct {
			segment   string
			locations []string
			regional  bool
		}{{"zones", zones, false}, {"regions", computeZones().regions, true}} {
			for _, location := range scope.locations {
				var items []map[string]any
				for _, name := range computeDiskTypeNames(scope.regional) {
					t, _ := computeLookupDiskType(name, scope.regional)
					items = append(items, computeDiskTypeJSON(project, scope.segment, location, t))
				}
				grouped[scope.segment+"/"+location] = map[string]any{"diskTypes": items}
			}
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"kind": "compute#diskTypeAggregatedList", "id": computePublishedID("projects/" + project + "/aggregated/diskTypes"),
			"items": grouped, "selfLink": computeSelfLink("projects/" + project + "/aggregated/diskTypes"),
		})
	})

	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/machineTypes", func(w http.ResponseWriter, r *http.Request) {
		computeWriteCatalogAggregate(w, sim.PathParam(r, "project"), "machineTypes", "compute#machineTypeAggregatedList", zones, gcpMachineTypeNames(),
			func(project, zone, name string) map[string]any {
				mt, ok := gcpZoneMachineType(name, zone)
				if !ok {
					return nil
				}
				return gcpMachineTypeJSON(project, zone, mt)
			})
	})
}

func computeCatalogEntries(names []string, entry func(name string) map[string]any) []map[string]any {
	items := make([]map[string]any, 0, len(names))
	for _, name := range names {
		if item := entry(name); item != nil {
			items = append(items, item)
		}
	}
	return items
}

// computeWriteCatalogList answers the list of a published catalogue's entries
// in one scope, whose path is scopePath, through the request's filter and
// orderBy.
func computeWriteCatalogList(w http.ResponseWriter, r *http.Request, kind, scopePath string, names []string, entry func(name string) map[string]any) {
	items, ok := gcpApplyComputeListParams(w, r, computeCatalogEntries(names, entry))
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"kind": kind, "id": computePublishedID(scopePath), "items": items, "selfLink": computeSelfLink(scopePath),
	})
}

// computeWriteCatalogAggregate answers the aggregatedList of a zonal published
// catalogue, in which every zone offers every entry.
func computeWriteCatalogAggregate(w http.ResponseWriter, project, collection, kind string, zones, names []string, entry func(project, zone, name string) map[string]any) {
	grouped := map[string]map[string]any{}
	for _, zone := range zones {
		grouped["zones/"+zone] = map[string]any{collection: computeCatalogEntries(names, func(name string) map[string]any {
			return entry(project, zone, name)
		})}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"kind": kind, "id": computePublishedID("projects/" + project + "/aggregated/" + collection), "items": grouped, "selfLink": computeSelfLink("projects/" + project + "/aggregated/" + collection),
	})
}

// registerComputeOperationsMore serves operations list and delete and the
// global wait and aggregated list. A list reports the operations its scope
// holds, and delete answers 204, as Compute Engine does.
func registerComputeOperationsMore(srv *sim.Server) {
	listScope := func(w http.ResponseWriter, project, scope string) {
		items := []map[string]any{}
		for _, rec := range computeOpRegistry.List() {
			if rec.Project == project && rec.Scope == scope {
				items = append(items, computeOpJSON(rec))
			}
		}
		sort.Slice(items, func(i, j int) bool {
			return fmt.Sprint(items[i]["name"]) < fmt.Sprint(items[j]["name"])
		})
		sim.WriteJSON(w, http.StatusOK, map[string]any{"kind": "compute#operationList", "items": items})
	}
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/operations", func(w http.ResponseWriter, r *http.Request) {
		listScope(w, sim.PathParam(r, "project"), "zones/"+sim.PathParam(r, "zone"))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/regions/{region}/operations", func(w http.ResponseWriter, r *http.Request) {
		listScope(w, sim.PathParam(r, "project"), "regions/"+sim.PathParam(r, "region"))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/global/operations", func(w http.ResponseWriter, r *http.Request) {
		listScope(w, sim.PathParam(r, "project"), "global")
	})

	delOp := func(w http.ResponseWriter, r *http.Request) {
		name := sim.PathParam(r, "name")
		if !computeOpRegistry.Delete(name) {
			GCPErrorf(w, http.StatusNotFound, "notFound", "operation %q not found", name)
			return
		}
		gcpOperationDone.Announce(name)
		w.WriteHeader(http.StatusNoContent)
	}
	srv.HandleFunc("DELETE /compute/v1/projects/{project}/zones/{zone}/operations/{name}", delOp)
	srv.HandleFunc("DELETE /compute/v1/projects/{project}/regions/{region}/operations/{name}", delOp)
	srv.HandleFunc("DELETE /compute/v1/projects/{project}/global/operations/{name}", delOp)

	srv.HandleFunc("POST /compute/v1/projects/{project}/global/operations/{name}/wait", func(w http.ResponseWriter, r *http.Request) {
		computeWaitOperation(w, r, sim.PathParam(r, "name"))
	})

	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/operations", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		grouped := map[string]map[string]any{}
		for _, rec := range computeOpRegistry.List() {
			if rec.Project != project {
				continue
			}
			entry, ok := grouped[rec.Scope]
			if !ok {
				entry = map[string]any{"operations": []map[string]any{}}
				grouped[rec.Scope] = entry
			}
			list, _ := entry["operations"].([]map[string]any)
			entry["operations"] = append(list, computeOpJSON(rec))
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"kind": "compute#operationAggregatedList", "items": grouped})
	})
}

// registerComputeAggregatedExisting serves the aggregated lists of the
// resources compute.go and compute_loadbalancing.go hold.
func registerComputeAggregatedExisting(srv *sim.Server) {
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/subnetworks", func(w http.ResponseWriter, r *http.Request) {
		computeWriteRegionalAggregate(w, gcpSubnetworks, sim.PathParam(r, "project"), "compute#subnetworkAggregatedList", "subnetworks", func(v ComputeSubnetwork) string { return v.SelfLink })
	})

	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/addresses", func(w http.ResponseWriter, r *http.Request) {
		computeWriteRegionalAggregate(w, gcpAddresses, sim.PathParam(r, "project"), "compute#addressAggregatedList", "addresses", func(v ComputeAddress) string { return v.SelfLink })
	})

	globalGroup := func(w http.ResponseWriter, collection, kind string, items any) {
		grouped := map[string]map[string]any{"global": {collection: items}}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"kind": kind, "items": grouped})
	}
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/backendServices", func(w http.ResponseWriter, r *http.Request) {
		globalGroup(w, "backendServices", "compute#backendServiceAggregatedList", gcpBackendServices.List())
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/healthChecks", func(w http.ResponseWriter, r *http.Request) {
		globalGroup(w, "healthChecks", "compute#healthChecksAggregatedList", gcpHealthChecks.List())
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/urlMaps", func(w http.ResponseWriter, r *http.Request) {
		globalGroup(w, "urlMaps", "compute#urlMapsAggregatedList", gcpURLMaps.List())
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/targetHttpProxies", func(w http.ResponseWriter, r *http.Request) {
		globalGroup(w, "targetHttpProxies", "compute#targetHttpProxyAggregatedList", gcpTargetHTTPProxies.List())
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/forwardingRules", func(w http.ResponseWriter, r *http.Request) {
		globalGroup(w, "forwardingRules", "compute#forwardingRuleAggregatedList", gcpForwardingRules.List())
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/instanceGroups", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		prefix := fmt.Sprintf("projects/%s/zones/", project)
		grouped := map[string]map[string]any{}
		if gcpInstanceGroups != nil {
			for _, g := range gcpInstanceGroups.Filter(func(g storedComputeInstanceGroup) bool { return strings.HasPrefix(g.SelfLink, prefix) }) {
				key := computeScopeKeyFromRest(strings.TrimPrefix(g.SelfLink, fmt.Sprintf("projects/%s/", project)))
				entry, ok := grouped[key]
				if !ok {
					entry = map[string]any{"instanceGroups": []ComputeInstanceGroup{}}
					grouped[key] = entry
				}
				list, _ := entry["instanceGroups"].([]ComputeInstanceGroup)
				entry["instanceGroups"] = append(list, wireInstanceGroup(g))
			}
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"kind": "compute#instanceGroupAggregatedList", "items": grouped})
	})
}

// registerComputeInstanceActions serves setMachineType, setMetadata,
// attachDisk, detachDisk and getSerialPortOutput, each answering a zonal
// Operation.
func registerComputeInstanceActions(srv *sim.Server) {
	instSelfLink := func(r *http.Request) string {
		return fmt.Sprintf("projects/%s/zones/%s/instances/%s", sim.PathParam(r, "project"), sim.PathParam(r, "zone"), sim.PathParam(r, "name"))
	}
	zoneOp := func(w http.ResponseWriter, r *http.Request, opType string) {
		sim.WriteJSON(w, http.StatusOK, computeZoneOp(sim.PathParam(r, "project"), sim.PathParam(r, "zone"), computeSelfLink(instSelfLink(r)), opType))
	}
	notFound := func(w http.ResponseWriter, r *http.Request) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "instance %q not found", sim.PathParam(r, "name"))
	}
	exists := func(r *http.Request) bool {
		if gcpInstances == nil {
			return false
		}
		_, ok := gcpInstances.Get(instSelfLink(r))
		return ok
	}

	srv.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{name}/setMachineType", func(w http.ResponseWriter, r *http.Request) {
		if !exists(r) {
			notFound(w, r)
			return
		}
		var req struct {
			MachineType string `json:"machineType"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		zone := sim.PathParam(r, "zone")
		if req.MachineType != "" {
			if _, ok := gcpZoneMachineType(req.MachineType, zone); !ok {
				computeFieldError(w, "invalid", fmt.Sprintf(
					"Invalid value for field 'resource.machineType': '%s'. Machine type with name '%s' does not exist in zone '%s'.",
					req.MachineType, req.MachineType[strings.LastIndex(req.MachineType, "/")+1:], zone))
				return
			}
		}
		gcpInstances.Update(instSelfLink(r), func(in *ComputeInstance) {
			if req.MachineType != "" {
				in.MachineType = req.MachineType
				in.CpuPlatform = gcpInstanceCPUPlatform(*in)
			}
		})
		zoneOp(w, r, "setMachineType")
	})

	srv.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{name}/setMetadata", func(w http.ResponseWriter, r *http.Request) {
		if !exists(r) {
			notFound(w, r)
			return
		}
		var req ComputeInstanceMetadata
		if err := sim.ReadJSON(r, &req); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		gcpInstances.Update(instSelfLink(r), func(in *ComputeInstance) {
			md := req
			md.Kind = "compute#metadata"
			md.Fingerprint = computeFingerprint()
			in.Metadata = &md
		})
		zoneOp(w, r, "setMetadata")
	})

	srv.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{name}/attachDisk", func(w http.ResponseWriter, r *http.Request) {
		if !exists(r) {
			notFound(w, r)
			return
		}
		var disk ComputeInstanceDisk
		if err := sim.ReadJSON(r, &disk); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		gcpInstances.Update(instSelfLink(r), func(in *ComputeInstance) {
			disk.Kind = "compute#attachedDisk"
			disk.Index = int64(len(in.Disks))
			in.Disks = append(append([]ComputeInstanceDisk{}, in.Disks...), disk)
		})
		zoneOp(w, r, "attachDisk")
	})

	srv.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{name}/detachDisk", func(w http.ResponseWriter, r *http.Request) {
		if !exists(r) {
			notFound(w, r)
			return
		}
		deviceName := r.URL.Query().Get("deviceName")
		gcpInstances.Update(instSelfLink(r), func(in *ComputeInstance) {
			var kept []ComputeInstanceDisk
			for _, d := range in.Disks {
				if d.DeviceName != deviceName {
					kept = append(kept, d)
				}
			}
			in.Disks = kept
		})
		zoneOp(w, r, "detachDisk")
	})

	// Port 1 carries what the machine wrote to its console since creation, of
	// which Compute Engine keeps the last 1 MB; `start` moves up to the oldest
	// byte kept, and `next` is where the next read continues. Nothing in a
	// container writes ports 2 to 4.
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/instances/{name}/serialPort", func(w http.ResponseWriter, r *http.Request) {
		if !exists(r) {
			notFound(w, r)
			return
		}
		port := int64(1)
		if v := r.URL.Query().Get("port"); v != "" {
			parsed, err := parseComputeInt(v)
			if err != nil || parsed < 1 || parsed > 4 {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for field 'port': '%s'", v)
				return
			}
			port = parsed
		}
		output := ""
		if port == 1 {
			var err error
			if output, err = gcpInstanceSerialPortOutput(r.Context(), instSelfLink(r)); err != nil {
				GCPErrorf(w, http.StatusInternalServerError, "INTERNAL", "%v", err)
				return
			}
		}
		start := int64(0)
		if v := r.URL.Query().Get("start"); v != "" {
			parsed, err := parseComputeInt(v)
			if err != nil || parsed < 0 {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for field 'start': '%s'", v)
				return
			}
			start = parsed
		}
		total := int64(len(output))
		if start > total {
			start = total
		}
		if oldest := total - gcpSerialPortBuffer; start < oldest {
			start = oldest
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":     "compute#serialPortOutput",
			"contents": output[start:],
			"start":    strconv.FormatInt(start, 10),
			"next":     strconv.FormatInt(total, 10),
			"selfLink": computeSelfLink(instSelfLink(r) + "/serialPort"),
		})
	})
}

// gcpSerialPortBuffer is how much of a serial port's output Compute Engine
// keeps: "If the amount of serial console output exceeds the size of the
// buffer (1 MB), the oldest output is discarded".
const gcpSerialPortBuffer = 1 << 20

func parseComputeInt(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
