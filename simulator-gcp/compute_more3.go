package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

func registerComputeMore3(srv *sim.Server) {
	mk := func(table string) sim.Store[map[string]any] {
		return sim.MakeStore[map[string]any](srv.DB(), table)
	}

	// computeMetaResource.register serves the standard verbs; the sub-resource
	// verbs (associations, rules, network endpoints) share the same stores through
	// the register functions below.
	fpGlobal := mk("compute_firewall_policies")
	fpRegion := mk("compute_region_firewall_policies")
	gcpNetworkFirewallPolicies, gcpRegionNetworkFirewallPolicies = fpGlobal, fpRegion
	negGlobal := mk("compute_global_network_endpoint_groups")
	negRegion := mk("compute_region_network_endpoint_groups")
	negZone := mk("compute_network_endpoint_groups")
	fwdRegion := mk("compute_region_forwarding_rules")
	tcpRegion := mk("compute_region_target_tcp_proxies")
	// The regional forwarding rules are the collector end of a packet
	// mirroring policy's collectorIlb, so the resolver reads them.
	gcpRegionForwardingRules = fwdRegion

	// The Discovery document declares no DELETE for commitments.
	(computeMetaResource{
		collection: "commitments", kind: "compute#commitment",
		scope: cScopeRegion, store: mk("compute_commitments"), patch: true, aggregated: true,
		skipDelete: true,
	}).register(srv)

	// The regional TargetTcpProxies are a distinct resource from the global ones
	// in compute_more.go.
	(computeMetaResource{
		collection: "targetTcpProxies", kind: "compute#targetTcpProxy",
		scope: cScopeRegion, store: tcpRegion, aggregated: true,
	}).register(srv)

	// The global forwarding rules and their aggregatedList live in
	// compute_loadbalancing.go.
	(computeMetaResource{
		collection: "forwardingRules", kind: "compute#forwardingRule",
		scope: cScopeRegion, store: fwdRegion, patch: true, setLabels: true,
	}).register(srv)
	registerComputeForwardingRuleSetTarget(srv, cScopeRegion, fwdRegion)

	// NetworkEndpointGroups — three scopes, each CRUD + the
	// attach/detach/listNetworkEndpoints membership verbs. Only the zonal
	// collection carries IAM in the Discovery document. The aggregated
	// list is registered once below (it spans all scopes).
	for _, sc := range []computeScopeKind{cScopeGlobal, cScopeRegion, cScopeZone} {
		var store sim.Store[map[string]any]
		switch sc {
		case cScopeGlobal:
			store = negGlobal
		case cScopeRegion:
			store = negRegion
		default:
			store = negZone
		}
		(computeMetaResource{
			collection: "networkEndpointGroups", kind: "compute#networkEndpointGroup",
			// Only the zonal groups declare the permission check.
			scope: sc, store: store, testIamOnly: sc == cScopeZone,
		}).register(srv)
		registerComputeNetworkEndpointGroupMembers(srv, sc, store)
	}
	registerComputeMultiScopeAggregated(srv, "networkEndpointGroups", "compute#networkEndpointGroupAggregatedList", []sim.Store[map[string]any]{negGlobal, negRegion, negZone})

	// FirewallPolicies — global + regional. The shared CRUD helper covers
	// insert/get/list/delete/patch/aggregated; the association / rule /
	// packet-mirroring-rule sub-resource verbs and the IAM triplet are
	// wired by the dedicated register functions.
	registerComputeFirewallPolicies(srv, cScopeGlobal, fpGlobal, true)
	registerComputeFirewallPolicies(srv, cScopeRegion, fpRegion, false)
	registerComputeMultiScopeAggregated(srv, "firewallPolicies", "compute#firewallPolicyAggregatedList", []sim.Store[map[string]any]{fpGlobal, fpRegion})
	// Regional firewallPolicies also expose a getEffectiveFirewalls read.
	registerComputeRegionEffectiveFirewalls(srv)

	// compute.go serves the base router CRUD; this adds update (PUT),
	// aggregatedList and the route-policy, NAT-info and BGP-route verbs.
	registerComputeRouterMore(srv)

	// The Discovery document declares the full IAM triple on some collections
	// and testIamPermissions alone on others.
	fullTriplets := []struct {
		scope      computeScopeKind
		collection string
	}{
		{cScopeGlobal, "snapshots"},
		{cScopeGlobal, "machineImages"},
		{cScopeRegion, "disks"},
		{cScopeZone, "disks"},
		{cScopeRegion, "subnetworks"},
		{cScopeGlobal, "backendServices"},
		{cScopeRegion, "backendServices"},
		{cScopeGlobal, "instanceTemplates"},
	}
	for _, f := range fullTriplets {
		registerComputeIAMTriplet(srv, f.scope, f.collection)
	}

	// Collections whose Discovery document declares only testIamPermissions.
	testOnly := []struct {
		scope      computeScopeKind
		collection string
	}{
		{cScopeGlobal, "addresses"},
		{cScopeGlobal, "healthChecks"},
		{cScopeGlobal, "routes"},
		{cScopeGlobal, "targetTcpProxies"},
		{cScopeGlobal, "urlMaps"},
		{cScopeRegion, "addresses"},
		{cScopeRegion, "healthChecks"},
		{cScopeRegion, "targetPools"},
		{cScopeRegion, "instanceGroups"},
		{cScopeZone, "instanceGroups"},
	}
	for _, f := range testOnly {
		registerComputeTestIamPermissions(srv, f.scope, f.collection)
	}
}

// registerComputeFirewallPolicies wires one scope (global or regional) of
// the firewallPolicies collection: standard CRUD via computeMetaResource
// plus the association / rule sub-resource verbs, the IAM triplet, the
// aggregated list, and (global only) the packet-mirroring-rule verbs.
func registerComputeFirewallPolicies(srv *sim.Server, scope computeScopeKind, store sim.Store[map[string]any], isGlobal bool) {
	(computeMetaResource{
		collection: "firewallPolicies", kind: "compute#firewallPolicy",
		scope: scope, store: store, patch: true,
	}).register(srv)

	base := computeScopeMux(scope, "firewallPolicies")
	relPath := func(r *http.Request, name string) string {
		return fmt.Sprintf("projects/%s/%s/firewallPolicies/%s", sim.PathParam(r, "project"), computeScopeSegment(scope, r), name)
	}
	scopeOp := func(r *http.Request, key, opType string) map[string]any {
		return newComputeOpWithType(sim.PathParam(r, "project"), computeScopeSegment(scope, r), computeSelfLink(key), opType)
	}

	// Associations — stored as a list on the policy under
	// "associations"; each entry carries a name + attachment.
	addAssociation := func(verb, opType, listField string) {
		srv.HandleFunc("POST "+base+"/{name}/"+verb, func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			ok := store.Update(key, func(m *map[string]any) {
				cur := *m
				arr := computeObjectList(cur[listField])
				arr = append(arr, body)
				cur[listField] = arr
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, opType))
		})
	}
	addAssociation("addAssociation", "addAssociation", "associations")
	if isGlobal {
		addAssociation("addPacketMirroringRule", "addPacketMirroringRule", "packetMirroringRules")
	}
	addAssociation("addRule", "addRule", "rules")

	// removeAssociation / removeRule / removePacketMirroringRule — keyed
	// by the name query parameter (associations) or priority query
	// parameter (rules / packet-mirroring rules).
	remove := func(verb, opType, listField, queryParam string, byPriority bool) {
		srv.HandleFunc("POST "+base+"/{name}/"+verb, func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			q := r.URL.Query().Get(queryParam)
			if q == "" {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s query parameter is required", queryParam)
				return
			}
			ok := store.Update(key, func(m *map[string]any) {
				cur := *m
				arr := computeObjectList(cur[listField])
				kept := arr[:0]
				for _, e := range arr {
					if byPriority {
						if fmt.Sprint(e["priority"]) == q {
							continue
						}
					} else {
						if name, _ := e["name"].(string); name == q {
							continue
						}
					}
					kept = append(kept, e)
				}
				cur[listField] = kept
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, opType))
		})
	}
	// Only regionNetworkFirewallPolicies declares patchAssociation; neither
	// organization spelling nor the project-global collection has it.
	if scope == cScopeRegion {
		srv.HandleFunc("POST "+base+"/{name}/patchAssociation", func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			wanted, _ := body["name"].(string)
			if wanted == "" {
				wanted = r.URL.Query().Get("name")
			}
			patched := false
			ok := store.Update(key, func(m *map[string]any) {
				cur := *m
				arr := computeObjectList(cur["associations"])
				for i, entry := range arr {
					if got, _ := entry["name"].(string); got != wanted {
						continue
					}
					if _, named := body["name"]; !named {
						body["name"] = wanted
					}
					arr[i] = body
					patched = true
					break
				}
				cur["associations"] = arr
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
				return
			}
			if !patched {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "no association named %q on this policy", wanted)
				return
			}
			sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, "patchAssociation"))
		})
	}

	remove("removeAssociation", "removeAssociation", "associations", "name", false)
	remove("removeRule", "removeRule", "rules", "priority", true)
	if isGlobal {
		remove("removePacketMirroringRule", "removePacketMirroringRule", "packetMirroringRules", "priority", true)
	}

	// patchRule / patchPacketMirroringRule — replace the rule with the
	// matching priority in the body.
	patchRule := func(verb, opType, listField string) {
		srv.HandleFunc("POST "+base+"/{name}/"+verb, func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			var body map[string]any
			if err := sim.ReadJSON(r, &body); err != nil {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
				return
			}
			priority := r.URL.Query().Get("priority")
			if priority == "" {
				if p, ok := body["priority"]; ok {
					priority = fmt.Sprint(p)
				}
			}
			ok := store.Update(key, func(m *map[string]any) {
				cur := *m
				arr := computeObjectList(cur[listField])
				for i, e := range arr {
					if fmt.Sprint(e["priority"]) == priority {
						arr[i] = body
						return
					}
				}
				cur[listField] = append(arr, body)
			})
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
				return
			}
			sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, opType))
		})
	}
	patchRule("patchRule", "patchRule", "rules")
	if isGlobal {
		patchRule("patchPacketMirroringRule", "patchPacketMirroringRule", "packetMirroringRules")
	}

	// getAssociation / getRule / getPacketMirroringRule — read-back of a
	// single sub-resource by query parameter.
	getSub := func(verb, listField, queryParam string, byPriority bool) {
		srv.HandleFunc("GET "+base+"/{name}/"+verb, func(w http.ResponseWriter, r *http.Request) {
			key := relPath(r, sim.PathParam(r, "name"))
			m, ok := store.Get(key)
			if !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
				return
			}
			q := r.URL.Query().Get(queryParam)
			arr := computeObjectList(m[listField])
			for _, e := range arr {
				if byPriority {
					if fmt.Sprint(e["priority"]) == q {
						sim.WriteJSON(w, http.StatusOK, e)
						return
					}
				} else {
					if name, _ := e["name"].(string); name == q {
						sim.WriteJSON(w, http.StatusOK, e)
						return
					}
				}
			}
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "%s %q not found", verb, q)
		})
	}
	getSub("getAssociation", "associations", "name", false)
	getSub("getRule", "rules", "priority", true)
	if isGlobal {
		getSub("getPacketMirroringRule", "packetMirroringRules", "priority", true)
	}

	// cloneRules replaces the policy's rules with those of the policy
	// sourceFirewallPolicy names, by name or URL.
	srv.HandleFunc("POST "+base+"/{name}/cloneRules", func(w http.ResponseWriter, r *http.Request) {
		key := relPath(r, sim.PathParam(r, "name"))
		source := r.URL.Query().Get("sourceFirewallPolicy")
		if source == "" {
			GCPError(w, http.StatusBadRequest, "sourceFirewallPolicy is required to name the policy the rules are copied from", "INVALID_ARGUMENT")
			return
		}
		sourceKey := relPath(r, lastSegment(source))
		if strings.Contains(source, "/") {
			sourceKey = computeRelativeRef(source)
		}
		src, ok := store.Get(sourceKey)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "The resource '%s' was not found", computeSelfLink(sourceKey))
			return
		}
		rules := computeObjectList(src["rules"])
		if !store.Update(key, func(m *map[string]any) { (*m)["rules"] = rules }) {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "firewallPolicy %q not found", sim.PathParam(r, "name"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, "cloneRules"))
	})

	registerComputeIAMTriplet(srv, scope, "firewallPolicies")
}

// registerComputeMultiScopeAggregated wires the aggregatedList route of a
// collection whose resources live in a store per scope, merging the stores.
func registerComputeMultiScopeAggregated(srv *sim.Server, collection, kind string, stores []sim.Store[map[string]any]) {
	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/"+collection, func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		prefix := computeSelfLink(fmt.Sprintf("projects/%s/", project))
		grouped := map[string]map[string]any{}
		for _, st := range stores {
			for _, m := range st.Filter(func(m map[string]any) bool {
				sl, _ := m["selfLink"].(string)
				return strings.HasPrefix(sl, prefix)
			}) {
				sl, _ := m["selfLink"].(string)
				key := computeScopeKeyFromRest(strings.TrimPrefix(sl, prefix))
				entry, ok := grouped[key]
				if !ok {
					entry = map[string]any{collection: []map[string]any{}}
					grouped[key] = entry
				}
				list, _ := entry[collection].([]map[string]any)
				entry[collection] = append(list, m)
			}
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":  kind,
			"id":    computeNumericID(),
			"items": grouped,
		})
	})
}

// registerComputeRegionEffectiveFirewalls serves
// regionNetworkFirewallPolicies.getEffectiveFirewalls: the network named in
// the query, with the regional policies of the path's region besides the
// global and hierarchical ones.
func registerComputeRegionEffectiveFirewalls(srv *sim.Server) {
	srv.HandleFunc("GET /compute/v1/projects/{project}/regions/{region}/firewallPolicies/getEffectiveFirewalls", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		ref := r.URL.Query().Get("network")
		if ref == "" {
			GCPError(w, http.StatusBadRequest, "network is required", "INVALID_ARGUMENT")
			return
		}
		network := computeNetworkRef(project, ref)
		if _, ok := gcpComputeNetworks.Get(network); !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "network %q not found", ref)
			return
		}
		target := computeEffectiveTarget{project: project, network: network, region: sim.PathParam(r, "region")}
		policies := computeEffectiveFirewallPolicies(target)
		// The regional response's EffectiveFirewallPolicy declares no shortName,
		// where the instance and network responses' do.
		for _, policy := range policies {
			delete(policy, "shortName")
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"firewalls":       computeEffectiveVPCFirewalls(target),
			"firewallPolicys": policies,
		})
	})
}

// registerComputeNetworkEndpointGroupMembers wires the
// attachNetworkEndpoints / detachNetworkEndpoints / listNetworkEndpoints
// verbs for one scope of the networkEndpointGroups collection. Membership
// is stored on the NEG under "networkEndpoints".
func registerComputeNetworkEndpointGroupMembers(srv *sim.Server, scope computeScopeKind, store sim.Store[map[string]any]) {
	base := computeScopeMux(scope, "networkEndpointGroups")
	relPath := func(r *http.Request) string {
		return fmt.Sprintf("projects/%s/%s/networkEndpointGroups/%s", sim.PathParam(r, "project"), computeScopeSegment(scope, r), sim.PathParam(r, "name"))
	}
	scopeOp := func(r *http.Request, key, opType string) map[string]any {
		return newComputeOpWithType(sim.PathParam(r, "project"), computeScopeSegment(scope, r), computeSelfLink(key), opType)
	}

	srv.HandleFunc("POST "+base+"/{name}/attachNetworkEndpoints", func(w http.ResponseWriter, r *http.Request) {
		key := relPath(r)
		var req struct {
			NetworkEndpoints []map[string]any `json:"networkEndpoints"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		ok := store.Update(key, func(m *map[string]any) {
			cur := *m
			arr := computeObjectList(cur["networkEndpoints"])
			cur["networkEndpoints"] = append(arr, req.NetworkEndpoints...)
		})
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "networkEndpointGroup %q not found", sim.PathParam(r, "name"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, "attachNetworkEndpoints"))
	})

	srv.HandleFunc("POST "+base+"/{name}/detachNetworkEndpoints", func(w http.ResponseWriter, r *http.Request) {
		key := relPath(r)
		var req struct {
			NetworkEndpoints []map[string]any `json:"networkEndpoints"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		ok := store.Update(key, func(m *map[string]any) {
			cur := *m
			arr := computeObjectList(cur["networkEndpoints"])
			kept := arr[:0]
			for _, e := range arr {
				drop := false
				for _, rm := range req.NetworkEndpoints {
					if endpointMatches(e, rm) {
						drop = true
						break
					}
				}
				if !drop {
					kept = append(kept, e)
				}
			}
			cur["networkEndpoints"] = kept
		})
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "networkEndpointGroup %q not found", sim.PathParam(r, "name"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, scopeOp(r, key, "detachNetworkEndpoints"))
	})

	srv.HandleFunc("POST "+base+"/{name}/listNetworkEndpoints", func(w http.ResponseWriter, r *http.Request) {
		key := relPath(r)
		m, ok := store.Get(key)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "networkEndpointGroup %q not found", sim.PathParam(r, "name"))
			return
		}
		endpoints := computeObjectList(m["networkEndpoints"])
		items := make([]map[string]any, 0, len(endpoints))
		for _, e := range endpoints {
			items = append(items, map[string]any{"networkEndpoint": e})
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":  "compute#networkEndpointGroupsListNetworkEndpoints",
			"items": items,
			"id":    computeNumericID(),
		})
	})
}

// endpointMatches reports whether two network-endpoint maps identify the
// same endpoint (match on ipAddress + port, the documented key).
func endpointMatches(a, b map[string]any) bool {
	return a["ipAddress"] == b["ipAddress"] && fmt.Sprint(a["port"]) == fmt.Sprint(b["port"])
}

// registerComputeForwardingRuleSetTarget wires the setTarget verb for a
// forwarding-rule scope (used here for the regional collection).
func registerComputeForwardingRuleSetTarget(srv *sim.Server, scope computeScopeKind, store sim.Store[map[string]any]) {
	base := computeScopeMux(scope, "forwardingRules")
	srv.HandleFunc("POST "+base+"/{name}/setTarget", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		key := fmt.Sprintf("projects/%s/%s/forwardingRules/%s", project, computeScopeSegment(scope, r), sim.PathParam(r, "name"))
		var req struct {
			Target string `json:"target"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		ok := store.Update(key, func(m *map[string]any) {
			if req.Target != "" {
				(*m)["target"] = req.Target
			}
		})
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "forwardingRule %q not found", sim.PathParam(r, "name"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, computeScopeSegment(scope, r), computeSelfLink(key), "setTarget"))
	})
}

// registerComputeRouterMore serves the router verbs compute.go does not:
// update (PUT), aggregatedList, and the route-policy, NAT-info and BGP-route
// verbs.
func registerComputeRouterMore(srv *sim.Server) {
	// Reuse registerCompute's router store, so these verbs see its routers.
	routers := gcpRouters
	if routers == nil {
		routers = sim.MakeStore[ComputeRouter](srv.DB(), "compute_routers")
	}

	srv.HandleFunc("PUT /compute/v1/projects/{project}/regions/{region}/routers/{router}", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		region := sim.PathParam(r, "region")
		name := sim.PathParam(r, "router")
		key := fmt.Sprintf("projects/%s/regions/%s/routers/%s", project, region, name)
		var router ComputeRouter
		if err := sim.ReadJSON(r, &router); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		existing, ok := routers.Get(key)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", name)
			return
		}
		// selfLink, id, region and creationTimestamp are output-only: an update keeps
		// the server's own members, so the router keeps its identity.
		router.Name = name
		router.Kind = "compute#router"
		router.SelfLink = existing.SelfLink
		router.Region = existing.Region
		router.Id = existing.Id
		router.CreationTimestamp = existing.CreationTimestamp
		defaultRouterNATTypes(router.Nats)
		routers.Put(key, router)
		gcpReapplyNAT()
		sim.WriteJSON(w, http.StatusOK, newComputeOpWithType(project, "regions/"+region, computeSelfLink(key), "update"))
	})

	srv.HandleFunc("GET /compute/v1/projects/{project}/aggregated/routers", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		prefix := fmt.Sprintf("projects/%s/regions/", project)
		grouped := map[string]map[string]any{}
		for _, rt := range routers.Filter(func(rt ComputeRouter) bool {
			return strings.HasPrefix(rt.SelfLink, prefix)
		}) {
			key := computeScopeKeyFromRest(strings.TrimPrefix(rt.SelfLink, fmt.Sprintf("projects/%s/", project)))
			entry, ok := grouped[key]
			if !ok {
				entry = map[string]any{"routers": []ComputeRouter{}}
				grouped[key] = entry
			}
			list, _ := entry["routers"].([]ComputeRouter)
			entry["routers"] = append(list, rt)
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":  "compute#routerAggregatedList",
			"id":    computeNumericID(),
			"items": grouped,
		})
	})

	relPath := func(r *http.Request) string {
		return fmt.Sprintf("projects/%s/regions/%s/routers/%s", sim.PathParam(r, "project"), sim.PathParam(r, "region"), sim.PathParam(r, "router"))
	}
	regionOp := func(r *http.Request, opType string) map[string]any {
		return newComputeOpWithType(sim.PathParam(r, "project"), "regions/"+sim.PathParam(r, "region"), computeSelfLink(relPath(r)), opType)
	}

	// Route policies — stored in a dedicated table keyed by router + policy
	// name. updateRoutePolicy creates/replaces; patchRoutePolicy merges;
	// getRoutePolicy returns the named policy; deleteRoutePolicy removes it;
	// listRoutePolicies returns all policies on the router.
	routePolicies := sim.MakeStore[map[string]any](srv.DB(), "compute_router_route_policies")
	rpKey := func(routerKey, name string) string { return routerKey + "/routePolicies/" + name }
	rpExists := func(r *http.Request) (string, bool) {
		rk := relPath(r)
		_, ok := routers.Get(rk)
		return rk, ok
	}

	srv.HandleFunc("POST /compute/v1/projects/{project}/regions/{region}/routers/{router}/updateRoutePolicy", func(w http.ResponseWriter, r *http.Request) {
		rk, ok := rpExists(r)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		var rp map[string]any
		if err := sim.ReadJSON(r, &rp); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		name, _ := rp["name"].(string)
		if name == "" {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "route policy name is required")
			return
		}
		rp["kind"] = "compute#routePolicy"
		routePolicies.Put(rpKey(rk, name), rp)
		sim.WriteJSON(w, http.StatusOK, regionOp(r, "updateRoutePolicy"))
	})

	srv.HandleFunc("POST /compute/v1/projects/{project}/regions/{region}/routers/{router}/patchRoutePolicy", func(w http.ResponseWriter, r *http.Request) {
		rk, ok := rpExists(r)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		var rp map[string]any
		if err := sim.ReadJSON(r, &rp); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		name, _ := rp["name"].(string)
		if name == "" {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "route policy name is required")
			return
		}
		key := rpKey(rk, name)
		if existing, ok := routePolicies.Get(key); ok {
			for k, v := range rp {
				existing[k] = v
			}
			rp = existing
		}
		rp["kind"] = "compute#routePolicy"
		routePolicies.Put(key, rp)
		sim.WriteJSON(w, http.StatusOK, regionOp(r, "patchRoutePolicy"))
	})

	srv.HandleFunc("POST /compute/v1/projects/{project}/regions/{region}/routers/{router}/deleteRoutePolicy", func(w http.ResponseWriter, r *http.Request) {
		rk, ok := rpExists(r)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		name := r.URL.Query().Get("policy")
		if name == "" {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "policy query parameter is required")
			return
		}
		routePolicies.Delete(rpKey(rk, name))
		sim.WriteJSON(w, http.StatusOK, regionOp(r, "deleteRoutePolicy"))
	})

	srv.HandleFunc("GET /compute/v1/projects/{project}/regions/{region}/routers/{router}/getRoutePolicy", func(w http.ResponseWriter, r *http.Request) {
		rk, ok := rpExists(r)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		name := r.URL.Query().Get("policy")
		if name == "" {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "policy query parameter is required")
			return
		}
		rp, ok := routePolicies.Get(rpKey(rk, name))
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "route policy %q not found", name)
			return
		}
		respRP := map[string]any{}
		for k, v := range rp {
			if k != "kind" {
				respRP[k] = v
			}
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"resource": respRP,
		})
	})

	// The router introspection reads answer the documented shape with an empty
	// result: the simulator learns no routes, mappings or IP allocations.
	for _, rv := range []struct {
		path       string
		kind       string
		itemsField string
	}{
		{"GET /compute/v1/projects/{project}/regions/{region}/routers/{router}/listRoutePolicies", "compute#routersListRoutePolicies", "result"},
		{"GET /compute/v1/projects/{project}/regions/{region}/routers/{router}/listBgpRoutes", "compute#routersListBgpRoutes", "result"},
		{"GET /compute/v1/projects/{project}/regions/{region}/routers/{router}/getNatMappingInfo", "compute#routersGetNatMappingInfoResponse", "result"},
	} {
		rv := rv
		srv.HandleFunc(rv.path, func(w http.ResponseWriter, r *http.Request) {
			if _, ok := routers.Get(relPath(r)); !ok {
				GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
				return
			}
			resp := map[string]any{
				"kind": rv.kind,
				"id":   computeNumericID(),
			}
			resp[rv.itemsField] = []map[string]any{}
			sim.WriteJSON(w, http.StatusOK, resp)
		})
	}

	srv.HandleFunc("GET /compute/v1/projects/{project}/regions/{region}/routers/{router}/getNatIpInfo", func(w http.ResponseWriter, r *http.Request) {
		rt, ok := routers.Get(relPath(r))
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"result": gcpRouterNATIPInfo(rt, r.URL.Query().Get("natName"))})
	})

	// preview — returns the documented RouterPreviewResponse shape,
	// echoing the previewed config without applying it.
	srv.HandleFunc("POST /compute/v1/projects/{project}/regions/{region}/routers/{router}/preview", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := routers.Get(relPath(r)); !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "router %q not found", sim.PathParam(r, "router"))
			return
		}
		var body ComputeRouter
		if err := sim.ReadJSON(r, &body); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
			return
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"resource": body,
		})
	})
}
