package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// apigwCustomTarget is the API stage a request to a custom domain name
// reaches: stage is empty when the caller names the stage after the base
// path, and path is what remains of the escaped request path once the
// matched base path is stripped.
type apigwCustomTarget struct {
	apiID           string
	stage           string
	basePathMatched string
	path            string
	lowerHeaders    bool
}

func registerAPIGatewayCustomDomains(srv *sim.Server) {
	srv.WrapHandler(lbplane.HostRouter{
		Route: func(r *http.Request, hostname string) (http.Handler, bool) {
			if ep, _, ok := ec2EndpointArrivedThrough(r); ok {
				if d, ok := apigwPrivateDomainFor(ep, hostname); ok {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServePrivateCustomDomain(w, r, d, ep, hostname) }), true
				}
			}
			d, ok := apigwCustomDomainFor(hostname)
			if !ok {
				return nil, false
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServeCustomDomain(w, r, d, hostname) }), true
		},
	}.Wrap)
}

// Every request into the simulator meets this lookup, so it must not query
// the domain name store.
var apigwPublicDomainNames sim.GenerationIndex[APIGWv1DomainName]

// apigwCustomDomainFor finds the public custom domain name a hostname
// reaches: the name itself, else the wildcard name of its parent domain.
func apigwCustomDomainFor(hostname string) (APIGWv1DomainName, bool) {
	keysOf := func(d APIGWv1DomainName) []string {
		if d.DomainNameId != "" {
			return nil
		}
		return []string{d.DomainName}
	}
	if d, ok := apigwPublicDomainNames.Lookup(apigwV1DomainNames, hostname, keysOf); ok {
		return d, true
	}
	if i := strings.IndexByte(hostname, '.'); i > 0 {
		return apigwPublicDomainNames.Lookup(apigwV1DomainNames, "*"+hostname[i:], keysOf)
	}
	return APIGWv1DomainName{}, false
}

func apigwServeCustomDomain(w http.ResponseWriter, r *http.Request, d APIGWv1DomainName, hostname string) {
	target, ok := apigwSelectCustomTarget(d, d.DomainName, r)
	if !ok {
		apigwCustomDomainForbidden(w)
		return
	}
	if api, ok := apigwRestApis.Get(target.apiID); ok {
		apigwServeCustomDomainRest(w, r, api, hostname, target)
		return
	}
	if api, ok := apigwv2Apis.Get(target.apiID); ok {
		switch api.ProtocolType {
		case "HTTP":
			apigwv2ServeCustomDomain(w, r, hostname, target)
			return
		case "WEBSOCKET":
			apigwWSServeCustomDomain(w, r, hostname, target)
			return
		}
	}
	apigwCustomDomainForbidden(w)
}

func apigwCustomDomainForbidden(w http.ResponseWriter) {
	sim.WriteJSON(w, http.StatusForbidden, map[string]string{"message": "Forbidden"})
}

// apigwSelectCustomTarget evaluates the domain's routing rules in priority
// order and then its API mappings, as its routing mode allows.
func apigwSelectCustomTarget(d APIGWv1DomainName, domainKey string, r *http.Request) (apigwCustomTarget, bool) {
	escaped := r.URL.EscapedPath()
	if escaped == "" {
		escaped = "/"
	}
	mappings := apigwMappingsOf(domainKey)
	multiLevel := false
	for _, m := range mappings {
		if strings.Contains(m.Item.ApiMappingKey, "/") {
			multiLevel = true
		}
	}
	if d.RoutingMode == "ROUTING_RULE_ONLY" || d.RoutingMode == "ROUTING_RULE_THEN_BASE_PATH_MAPPING" {
		if t, ok := apigwMatchRoutingRules(domainKey, r, escaped); ok {
			t.lowerHeaders = multiLevel
			return t, true
		}
	}
	if d.RoutingMode == "ROUTING_RULE_ONLY" {
		return apigwCustomTarget{}, false
	}
	t, ok := apigwMatchMappings(mappings, escaped, multiLevel)
	t.lowerHeaders = multiLevel
	return t, ok
}

// apigwMatchMappings picks the mapping with the longest key the path
// matches, else the empty key. A domain with multi-level mappings matches a
// key as a prefix of the path; one with single-level mappings only matches
// whole first segments.
func apigwMatchMappings(mappings []sim.Keyed[APIGWv2ApiMapping], escaped string, multiLevel bool) (apigwCustomTarget, bool) {
	trimmed := strings.TrimPrefix(escaped, "/")
	var best *APIGWv2ApiMapping
	for i := range mappings {
		m := &mappings[i].Item
		key := m.ApiMappingKey
		var matched bool
		switch {
		case key == "":
			matched = true
		case multiLevel:
			matched = strings.HasPrefix(trimmed, key)
		default:
			matched = trimmed == key || strings.HasPrefix(trimmed, key+"/")
		}
		if matched && (best == nil || len(key) > len(best.ApiMappingKey)) {
			best = m
		}
	}
	if best == nil {
		return apigwCustomTarget{}, false
	}
	stage := best.Stage
	if stage == "(none)" {
		stage = ""
	}
	return apigwCustomTarget{
		apiID: best.ApiId, stage: stage, basePathMatched: best.ApiMappingKey,
		path: apigwStripBasePath(trimmed, best.ApiMappingKey),
	}, true
}

func apigwStripBasePath(trimmed, basePath string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(trimmed, basePath), "/")
	return "/" + rest
}

type apigwRoutingRuleCondition struct {
	MatchBasePaths *struct {
		AnyOf []string `json:"anyOf"`
	} `json:"matchBasePaths"`
	MatchHeaders *struct {
		AnyOf []struct {
			Header    string `json:"header"`
			ValueGlob string `json:"valueGlob"`
		} `json:"anyOf"`
	} `json:"matchHeaders"`
}

type apigwRoutingRuleAction struct {
	InvokeApi *struct {
		ApiId         string `json:"apiId"`
		Stage         string `json:"stage"`
		StripBasePath bool   `json:"stripBasePath"`
	} `json:"invokeApi"`
}

// apigwMatchRoutingRules returns the action of the first rule, lowest
// priority first, whose every condition the request meets.
func apigwMatchRoutingRules(domainKey string, r *http.Request, escaped string) (apigwCustomTarget, bool) {
	rules := apigwv2RoutingRules.ListPrefix(domainKey + "/")
	sort.Slice(rules, func(i, j int) bool { return rules[i].Item.Priority < rules[j].Item.Priority })
	trimmed := strings.TrimPrefix(escaped, "/")
	for _, rule := range rules {
		var conditions []apigwRoutingRuleCondition
		var actions []apigwRoutingRuleAction
		if len(rule.Item.Conditions) > 0 && json.Unmarshal(rule.Item.Conditions, &conditions) != nil {
			continue
		}
		if json.Unmarshal(rule.Item.Actions, &actions) != nil || len(actions) == 0 || actions[0].InvokeApi == nil {
			continue
		}
		basePath, ok := apigwRuleConditionsMet(conditions, r, trimmed)
		if !ok {
			continue
		}
		invoke := actions[0].InvokeApi
		t := apigwCustomTarget{apiID: invoke.ApiId, stage: invoke.Stage, basePathMatched: basePath, path: escaped}
		if invoke.StripBasePath && basePath != "" {
			t.path = apigwStripBasePath(trimmed, basePath)
		}
		return t, true
	}
	return apigwCustomTarget{}, false
}

// apigwRuleConditionsMet reports whether every condition holds, and the
// base path a base path condition matched.
func apigwRuleConditionsMet(conditions []apigwRoutingRuleCondition, r *http.Request, trimmed string) (string, bool) {
	basePath := ""
	for _, c := range conditions {
		switch {
		case c.MatchBasePaths != nil:
			matched := false
			for _, p := range c.MatchBasePaths.AnyOf {
				p = strings.Trim(p, "/")
				if trimmed == p || strings.HasPrefix(trimmed, p+"/") {
					matched, basePath = true, p
					break
				}
			}
			if !matched {
				return "", false
			}
		case c.MatchHeaders != nil:
			matched := false
			for _, h := range c.MatchHeaders.AnyOf {
				if apigwHeaderGlobMatches(apigwRequestHeaderValues(r, h.Header), h.ValueGlob) {
					matched = true
					break
				}
			}
			if !matched {
				return "", false
			}
		}
	}
	return basePath, true
}

func apigwRequestHeaderValues(r *http.Request, name string) []string {
	if strings.EqualFold(name, "Host") {
		return []string{lbplane.Hostname(r.Host)}
	}
	return r.Header.Values(name)
}

// apigwHeaderGlobMatches matches each header line literally against a glob
// that is `*`, a literal, `prefix*`, `*suffix` or `*infix*`; the value is
// case sensitive.
func apigwHeaderGlobMatches(values []string, glob string) bool {
	for _, v := range values {
		var ok bool
		switch {
		case glob == "*":
			ok = true
		case len(glob) > 1 && strings.HasPrefix(glob, "*") && strings.HasSuffix(glob, "*"):
			ok = strings.Contains(v, glob[1:len(glob)-1])
		case strings.HasPrefix(glob, "*"):
			ok = strings.HasSuffix(v, glob[1:])
		case strings.HasSuffix(glob, "*"):
			ok = strings.HasPrefix(v, glob[:len(glob)-1])
		default:
			ok = v == glob
		}
		if ok {
			return true
		}
	}
	return false
}
