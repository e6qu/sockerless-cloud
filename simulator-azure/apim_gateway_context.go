package main

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// The context variable of apim-policy-expressions.md.gz.

// csRecord is a read-only object whose properties are fixed when it is
// read.
type csRecord struct {
	typ   string
	props map[string]any
}

func (r csRecord) csTypeName() string { return r.typ }

func (r csRecord) csGet(name string) (any, error) {
	if v, ok := r.props[name]; ok {
		return v, nil
	}
	return nil, csThrow("MissingMemberException", "'%s' does not contain a definition for '%s'.", r.typ, name)
}

type apimContextObject struct{ x *apimExchange }

func (c apimContextObject) csTypeName() string { return "IProxyRequestContext" }

func (c apimContextObject) csGet(name string) (any, error) {
	x := c.x
	switch name {
	case "Api":
		return x.apiObject(), nil
	case "Operation":
		if x.op == nil {
			return nil, nil
		}
		method, _ := x.op.Properties["method"].(string)
		template, _ := x.op.Properties["urlTemplate"].(string)
		display, _ := x.op.Properties["displayName"].(string)
		return csRecord{"IOperation", map[string]any{"Id": x.opName, "Name": display, "Method": method, "UrlTemplate": template}}, nil
	case "Product":
		if x.product == nil {
			return nil, nil
		}
		p := x.product.Properties
		display, _ := p["displayName"].(string)
		required, _ := p["subscriptionRequired"].(bool)
		approval, _ := p["approvalRequired"].(bool)
		state := "NotPublished"
		if s, _ := p["state"].(string); s == "published" {
			state = "Published"
		}
		var limit any
		if l, ok := p["subscriptionsLimit"].(float64); ok {
			limit = int64(l)
		}
		return csRecord{"IProduct", map[string]any{"Id": x.product.Name, "Name": display, "State": csEnum{"ProductState", state},
			"SubscriptionRequired": required, "ApprovalRequired": approval, "SubscriptionsLimit": limit}}, nil
	case "Subscription":
		if x.sub == nil {
			return nil, nil
		}
		keys := apimSubscriptionKeysBody(x.sub.ID)
		display, _ := x.sub.Properties["displayName"].(string)
		props := map[string]any{"Id": x.sub.Name, "Name": display, "Key": x.subKey,
			"PrimaryKey": keys["primaryKey"], "SecondaryKey": keys["secondaryKey"], "StartDate": nil, "EndDate": nil}
		for prop, field := range map[string]string{"createdDate": "CreatedDate", "startDate": "StartDate", "endDate": "EndDate"} {
			if s, ok := x.sub.Properties[prop].(string); ok {
				if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
					props[field] = t.UTC()
				}
			}
		}
		if _, ok := props["CreatedDate"]; !ok {
			props["CreatedDate"] = time.Time{}
		}
		return csRecord{"ISubscription", props}, nil
	case "Request":
		return x.requestObject(), nil
	case "Response":
		x.ensureResponse()
		res := x.response
		return csRecord{"IResponse", map[string]any{
			"StatusCode": int64(res.Status), "StatusReason": res.Reason,
			"Headers": csHeaders{res.Header}, "Body": apimBodyObject(&res.apimMessage),
		}}, nil
	case "Variables":
		return csVariables{x.variables}, nil
	case "Deployment":
		region := x.service.Location
		return csRecord{"IDeployment", map[string]any{
			"Region": region, "ServiceName": x.service.Name, "ServiceId": x.service.ID, "GatewayId": "managed",
			"Gateway": csRecord{"IGateway", map[string]any{"Id": "managed", "InstanceId": "managed", "IsManaged": true}},
		}}, nil
	case "LastError":
		if x.lastError == nil {
			return nil, nil
		}
		e := x.lastError
		return csRecord{"ILastError", map[string]any{"Source": e.Source, "Reason": e.Reason, "Message": e.Message,
			"Scope": e.Scope, "Section": e.Section, "Path": e.Path, "PolicyId": e.PolicyID}}, nil
	case "Backend":
		if x.backendID == "" {
			return nil, nil
		}
		return csRecord{"IBackend", map[string]any{"Id": x.backendID, "Type": csEnum{"BackendType", "Single"}, "AzureRegion": x.service.Location}}, nil
	case "RequestId":
		return x.requestID, nil
	case "Timestamp":
		return x.timestamp, nil
	case "Elapsed":
		return time.Since(x.timestamp), nil
	case "Tracing":
		return false, nil
	case "User", "Workspace", "GraphQL":
		return nil, nil
	}
	return nil, csThrow("MissingMemberException", "'IProxyRequestContext' does not contain a definition for '%s'.", name)
}

func (x *apimExchange) apiObject() any {
	if x.api == nil {
		return nil
	}
	p := x.api.Properties
	display, _ := p["displayName"].(string)
	path, _ := p["path"].(string)
	revision, _ := p["apiRevision"].(string)
	version, _ := p["apiVersion"].(string)
	current, ok := p["isCurrent"].(bool)
	if !ok {
		current = true
	}
	var protocols []string
	if list, ok := p["protocols"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				protocols = append(protocols, s)
			}
		}
	}
	var serviceURL any
	if x.backendBase.Host != "" {
		if raw, _ := p["serviceUrl"].(string); raw != "" {
			if u, err := apimParseURL(raw); err == nil {
				serviceURL = csURL{u}
			}
		}
	}
	header, query := x.keyParameterNames()
	return csRecord{"IApi", map[string]any{
		"Id": x.apiName, "Name": display, "Path": path, "Revision": revision, "Version": version, "IsCurrentRevision": current,
		"Protocols": protocols, "ServiceUrl": serviceURL,
		"SubscriptionKeyParameterNames": csRecord{"ISubscriptionKeyParameterNames", map[string]any{"Header": header, "Query": query}},
	}}
}

func (x *apimExchange) requestObject() any {
	ip, _ := lbplane.ClientAddress(x.r)
	params := map[string]string{}
	for k, v := range x.params {
		params[k] = v
	}
	return csRecord{"IRequest", map[string]any{
		"Method": x.method, "Url": csURL{x.requestURL()}, "OriginalUrl": csURL{x.original},
		"Headers": csHeaders{x.request.Header}, "Body": apimBodyObject(&x.request), "IpAddress": ip,
		"MatchedParameters": csStringDict{params}, "Certificate": nil,
	}}
}

func apimBodyObject(msg *apimMessage) any {
	if !msg.HasBody {
		return nil
	}
	return csBody{msg}
}

// csBody is IMessageBody. As<T> reads the body and, unless preserveContent
// is true, leaves it unavailable (apim-policy-expressions.md.gz).
type csBody struct{ msg *apimMessage }

func (b csBody) csTypeName() string { return "IMessageBody" }

func (b csBody) csGet(name string) (any, error) {
	return nil, csThrow("MissingMemberException", "'IMessageBody' does not contain a definition for '%s'.", name)
}

func (b csBody) csCall(name string, typeArgs []string, args []csArg) (any, error) {
	if name != "As" || len(typeArgs) != 1 || len(args) > 1 {
		return nil, csThrow("MissingMethodException", "'IMessageBody' does not contain a definition for '%s' taking %d arguments.", name, len(args))
	}
	preserve := false
	if len(args) == 1 {
		p, ok := args[0].v.(bool)
		if !ok || args[0].name != "" && args[0].name != "preserveContent" {
			return nil, csThrow("ArgumentException", "The argument must be the Boolean preserveContent.")
		}
		preserve = p
	}
	body := b.msg.Body
	if !preserve {
		b.msg.Body = nil
	}
	switch exprKeywordTypes[typeArgs[0]] {
	case "string":
		return string(body), nil
	case "byte[]":
		return append([]byte(nil), body...), nil
	}
	return nil, csThrow("NotSupportedException", "The type '%s' is not supported.", typeArgs[0])
}

// csURL is IUrl.
type csURL struct{ u apimURL }

func (c csURL) csTypeName() string { return "IUrl" }
func (c csURL) String() string     { return c.u.String() }

func (c csURL) csGet(name string) (any, error) {
	switch name {
	case "Scheme":
		return c.u.Scheme, nil
	case "Host":
		return c.u.Host, nil
	case "Port":
		return int64(c.u.Port), nil
	case "Path":
		return c.u.Path, nil
	case "Query":
		return csQuery{c.u.Query}, nil
	case "QueryString":
		return c.u.Query.String(), nil
	}
	return nil, csThrow("MissingMemberException", "'IUrl' does not contain a definition for '%s'.", name)
}

// csHeaders is IReadOnlyDictionary<string, string[]> over headers, whose
// GetValueOrDefault joins a header's values with commas.
type csHeaders struct{ h http.Header }

func (c csHeaders) csTypeName() string { return "IReadOnlyDictionary`2" }

func (c csHeaders) keys() []string {
	var out []string
	for k := range c.h {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c csHeaders) lookup(key string) (any, bool) {
	values := c.h.Values(key)
	if len(values) == 0 {
		return nil, false
	}
	return append([]string(nil), values...), true
}

func (c csHeaders) csGet(name string) (any, error) {
	switch name {
	case "Count":
		return int64(len(c.h)), nil
	case "Keys":
		return c.keys(), nil
	}
	return nil, csThrow("MissingMemberException", "'IReadOnlyDictionary`2' does not contain a definition for '%s'.", name)
}

func (c csHeaders) csIndex(key any) (any, error) {
	k, _ := key.(string)
	if v, ok := c.lookup(k); ok {
		return v, nil
	}
	return nil, csKeyNotFound(k)
}

func (c csHeaders) csCall(name string, _ []string, args []csArg) (any, error) {
	if name == "GetValueOrDefault" && len(args) >= 1 && len(args) <= 2 {
		k, _ := args[0].v.(string)
		if values := c.h.Values(k); len(values) > 0 {
			return strings.Join(values, ","), nil
		}
		if len(args) == 2 {
			return args[1].v, nil
		}
		return nil, nil
	}
	return csDictionaryCall(c, c.csTypeName(), name, args)
}

// csQuery is the IUrl's Query dictionary.
type csQuery struct{ q *apimQuery }

func (c csQuery) csTypeName() string { return "IReadOnlyDictionary`2" }
func (c csQuery) keys() []string {
	if c.q == nil {
		return nil
	}
	return append([]string(nil), c.q.names...)
}

func (c csQuery) lookup(key string) (any, bool) {
	if c.q == nil {
		return nil, false
	}
	values, ok := c.q.values[key]
	return append([]string(nil), values...), ok
}

func (c csQuery) csGet(name string) (any, error) {
	switch name {
	case "Count":
		return int64(len(c.keys())), nil
	case "Keys":
		return c.keys(), nil
	}
	return nil, csThrow("MissingMemberException", "'IReadOnlyDictionary`2' does not contain a definition for '%s'.", name)
}

func (c csQuery) csIndex(key any) (any, error) {
	k, _ := key.(string)
	if v, ok := c.lookup(k); ok {
		return v, nil
	}
	return nil, csKeyNotFound(k)
}

func (c csQuery) csCall(name string, _ []string, args []csArg) (any, error) {
	if name == "GetValueOrDefault" && len(args) >= 1 && len(args) <= 2 {
		k, _ := args[0].v.(string)
		if c.q != nil {
			if values, ok := c.q.values[k]; ok {
				return strings.Join(values, ","), nil
			}
		}
		if len(args) == 2 {
			return args[1].v, nil
		}
		return nil, nil
	}
	return csDictionaryCall(c, c.csTypeName(), name, args)
}

// csStringDict is MatchedParameters.
type csStringDict struct{ m map[string]string }

func (c csStringDict) csTypeName() string { return "IReadOnlyDictionary`2" }
func (c csStringDict) keys() []string {
	var out []string
	for k := range c.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c csStringDict) lookup(key string) (any, bool) {
	for k, v := range c.m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func (c csStringDict) csGet(name string) (any, error) {
	switch name {
	case "Count":
		return int64(len(c.m)), nil
	case "Keys":
		return c.keys(), nil
	}
	return nil, csThrow("MissingMemberException", "'IReadOnlyDictionary`2' does not contain a definition for '%s'.", name)
}

func (c csStringDict) csIndex(key any) (any, error) {
	k, _ := key.(string)
	if v, ok := c.lookup(k); ok {
		return v, nil
	}
	return nil, csKeyNotFound(k)
}

func (c csStringDict) csCall(name string, _ []string, args []csArg) (any, error) {
	if name == "GetValueOrDefault" && len(args) >= 1 && len(args) <= 2 {
		k, _ := args[0].v.(string)
		if v, ok := c.lookup(k); ok {
			return v, nil
		}
		if len(args) == 2 {
			return args[1].v, nil
		}
		return nil, nil
	}
	return csDictionaryCall(c, c.csTypeName(), name, args)
}

// csVariables is context.Variables, whose GetValueOrDefault<T> throws when
// the variable is not a T.
type csVariables struct{ m map[string]any }

func (c csVariables) csTypeName() string { return "IReadOnlyDictionary`2" }
func (c csVariables) keys() []string {
	var out []string
	for k := range c.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c csVariables) lookup(key string) (any, bool) {
	v, ok := c.m[key]
	return v, ok
}

func (c csVariables) csGet(name string) (any, error) {
	switch name {
	case "Count":
		return int64(len(c.m)), nil
	case "Keys":
		return c.keys(), nil
	}
	return nil, csThrow("MissingMemberException", "'IReadOnlyDictionary`2' does not contain a definition for '%s'.", name)
}

func (c csVariables) csIndex(key any) (any, error) {
	k, _ := key.(string)
	if v, ok := c.m[k]; ok {
		return v, nil
	}
	return nil, csKeyNotFound(k)
}

func (c csVariables) csCall(name string, typeArgs []string, args []csArg) (any, error) {
	if name == "GetValueOrDefault" && len(args) >= 1 && len(args) <= 2 && len(typeArgs) <= 1 {
		k, _ := args[0].v.(string)
		typ := "object"
		if len(typeArgs) == 1 {
			typ = exprKeywordTypes[typeArgs[0]]
		}
		v, ok := c.m[k]
		if !ok {
			if len(args) == 2 {
				return csCast(typ, args[1].v, true)
			}
			switch typ {
			case "int":
				return int64(0), nil
			case "double":
				return float64(0), nil
			case "bool":
				return false, nil
			}
			return nil, nil
		}
		return csCast(typ, v, false)
	}
	return csDictionaryCall(c, c.csTypeName(), name, args)
}
