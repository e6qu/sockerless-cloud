package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// API Gateway's data plane. A gateway serves the API config it deploys at
// https://<defaultHostname>/, which the ESPv2 proxy the service runs routes
// by the config's OpenAPI paths: it authenticates the caller, calls the
// x-google-backend address with an ID token it mints for the config's
// service account, and answers its own refusals as JSON local replies
// (espv2-filtergen-http-connection-manager.go.gz).

const apigwGatewayDomain = ".gateway.dev"

// apigwRegionCodes are the REGION_CODE of a gateway's hostname for the
// regions api-gateway-deployment-model.md.gz lists. Only us-central1's `uc`
// appears on a vendored page.
var apigwRegionCodes = map[string]string{
	"asia-northeast1":      "an",
	"australia-southeast1": "ts",
	"europe-west1":         "ew",
	"europe-west2":         "nw",
	"us-east1":             "ue",
	"us-east4":             "uk",
	"us-central1":          "uc",
	"us-west2":             "wl",
	"us-west3":             "wm",
	"us-west4":             "wn",
}

// The payload limits of api-gateway-quotas.md.gz.
const (
	apigwMaxRequest  = 32 << 20
	apigwMaxResponse = 32 << 20
)

// apigwNewDefaultHostname is GATEWAY_ID-HASH.REGION_CODE.gateway.dev, the
// hash fixed when the gateway is created.
func apigwNewDefaultHostname(gatewayID, location string) (string, bool) {
	code, ok := apigwRegionCodes[location]
	if !ok {
		return "", false
	}
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	hash := make([]byte, 18)
	for i := range hash {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(fmt.Sprintf("crypto/rand failed: %v", err))
		}
		hash[i] = alphabet[n.Int64()]
	}
	return fmt.Sprintf("%s-%s.%s%s", gatewayID, hash, code, apigwGatewayDomain), true
}

var (
	apigwServices       sim.Store[apigwService]
	apigwGatewaysByHost sim.GenerationIndex[APIGWGateway]
	apigwHTTPClient     = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

func registerGCPAPIGatewayServing(srv *sim.Server) {
	apigwServices = sim.MakeStore[apigwService](srv.DB(), "gcp_apigw_services")
	srv.WrapHandler(lbplane.HostRouter{
		Domains: []string{apigwGatewayDomain},
		Route: func(_ *http.Request, hostname string) (http.Handler, bool) {
			gw, ok := apigwGatewayByHost(hostname)
			if !ok {
				return nil, false
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServe(w, r, gw) }), true
		},
		NotFound: cloudRunNotFound,
	}.Wrap)
}

func apigwGatewayByHost(hostname string) (APIGWGateway, bool) {
	if apigwGateways == nil {
		return APIGWGateway{}, false
	}
	return apigwGatewaysByHost.Lookup(apigwGateways, hostname, func(g APIGWGateway) []string {
		if g.DefaultHostname == "" {
			return nil
		}
		return []string{g.DefaultHostname}
	})
}

// apigwLocalReply writes a refusal the proxy makes itself.
func apigwLocalReply(w http.ResponseWriter, status int, message string, header http.Header) {
	for name, values := range header {
		w.Header()[name] = values
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body, _ := json.Marshal(struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{status, message})
	_, _ = w.Write(body)
}

func apigwRefuse(status int, message string) error {
	return &gateway.Refusal{Kind: "local reply", Status: status, Message: message}
}

// The local replies espv2-routegen-deny-all.go.gz,
// espv2-routegen-deny-invalid-method.go.gz, espv2-http1-deadline-test.go.gz
// and espv2-non-gcp-test.go.gz show.
const (
	apigwNotDefined      = "The current request is not defined by this API."
	apigwUpstreamTimeout = "upstream request timeout"
	apigwConnectFailure  = "upstream connect error or disconnect/reset before headers. retried and the latest reset reason: remote connection failure"
	apigwNoUpstream      = "no healthy upstream"
)

type apigwExchange struct {
	gateway   APIGWGateway
	config    APIGWApiConfig
	service   apigwService
	r         *http.Request
	body      []byte
	op        *apigwOperation
	backend   *apigwBackend
	rawParams map[string]string
	userInfo  string
	outbound  gateway.Request
	answer    gateway.Response
}

func apigwServe(w http.ResponseWriter, r *http.Request, gw APIGWGateway) {
	config, ok := apigwConfigs.Get(gw.ApiConfig)
	service, parsed := apigwServices.Get(gw.ApiConfig)
	if !ok || !parsed {
		apigwLocalReply(w, http.StatusNotFound, apigwNotDefined, nil)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, apigwMaxRequest+1))
	if err != nil {
		return
	}
	if len(body) > apigwMaxRequest {
		apigwLocalReply(w, http.StatusRequestEntityTooLarge, "Payload Too Large", nil)
		return
	}
	x := &apigwExchange{gateway: gw, config: config, service: service, r: r, body: body}
	if refusal := x.route(); refusal != nil {
		apigwLocalReply(w, refusal.Status, refusal.Message, refusal.Header)
		return
	}
	pipeline := gateway.Pipeline[*apigwExchange]{
		Authorize:        func(ctx context.Context, x *apigwExchange) error { return x.authenticate(ctx) },
		TransformRequest: func(_ context.Context, x *apigwExchange) error { return x.backendRequest() },
		CallBackend:      func(ctx context.Context, x *apigwExchange) error { return x.call(ctx) },
	}
	if err := pipeline.Run(r.Context(), gateway.NewTrace(), x); err != nil {
		if refusal, ok := gateway.AsRefusal(err); ok {
			apigwLocalReply(w, refusal.Status, refusal.Message, refusal.Header)
			return
		}
		if r.Context().Err() == nil {
			apigwLocalReply(w, http.StatusInternalServerError, err.Error(), nil)
		}
		return
	}
	for name, values := range x.answer.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(x.answer.Status)
	_, _ = w.Write(x.answer.Body)
}

// route finds the operation the request names. Under x-google-allow: all, a
// request no operation names passes to the top-level backend.
func (x *apigwExchange) route() *gateway.Refusal {
	table := gateway.Table[int]{KeepSlashes: true}
	templates := gateway.Table[string]{KeepSlashes: true}
	for i, op := range x.service.Operations {
		if err := table.Add(op.Method, op.Template, i); err != nil {
			return &gateway.Refusal{Status: http.StatusNotFound, Message: apigwNotDefined}
		}
		_ = templates.Add(gateway.AnyMethod, op.Template, op.Template)
	}
	match, ok, pathMatched := table.Match(x.r.Method, x.r.URL.EscapedPath())
	switch {
	case ok:
		x.op = &x.service.Operations[match.Route.Target]
		x.rawParams = match.RawParams
		x.backend = x.op.Backend
		if x.backend == nil {
			x.backend = x.service.TopBackend
		}
	case x.service.AllowAll:
		x.backend = x.service.TopBackend
	case pathMatched:
		found, _, _ := templates.Match(x.r.Method, x.r.URL.EscapedPath())
		return &gateway.Refusal{Status: http.StatusMethodNotAllowed, Message: fmt.Sprintf(
			"The current request is matched to the defined url template \"%s\" but its http method is not allowed", found.Route.Target)}
	default:
		return &gateway.Refusal{Status: http.StatusNotFound, Message: apigwNotDefined}
	}
	if x.backend == nil || x.backend.Address == "" {
		return &gateway.Refusal{Status: http.StatusServiceUnavailable, Message: apigwNoUpstream}
	}
	return nil
}

// authenticate applies the operation's security requirements: the JWT
// providers it names (jwt_authn), then its API key (Service Control).
func (x *apigwExchange) authenticate(ctx context.Context) error {
	if x.op == nil || len(x.op.Security) == 0 {
		return nil
	}
	var providers []string
	jwtEverywhere, keyEverywhere := true, true
	for _, alternative := range x.op.Security {
		hasJWT, hasKey := false, false
		for _, scheme := range alternative {
			if _, ok := x.service.Providers[scheme]; ok {
				providers = append(providers, scheme)
				hasJWT = true
			}
			if _, ok := x.service.APIKeys[scheme]; ok {
				hasKey = true
			}
		}
		jwtEverywhere = jwtEverywhere && hasJWT
		keyEverywhere = keyEverywhere && hasKey
	}
	if len(providers) > 0 {
		if err := x.verifyJWT(ctx, providers, jwtEverywhere); err != nil {
			return err
		}
	}
	_, presented := x.apiKey()
	switch {
	case presented:
		// Service Control checks a key against the API Keys API, which this
		// simulator does not serve, so no key it is given is valid.
		return apigwRefuse(http.StatusBadRequest, "INVALID_ARGUMENT: API key not valid. Please pass a valid API key.")
	case keyEverywhere:
		return apigwRefuse(http.StatusUnauthorized, "UNAUTHENTICATED: Method doesn't allow unregistered callers (callers without established identity). Please use API Key or other form of API consumer identity to call this API.")
	}
	return nil
}

// apiKey reads the key from the location of an API key scheme the operation
// names; a query parameter takes precedence over a header
// (espv2-apigw-service-control-apikey-test.go.gz).
func (x *apigwExchange) apiKey() (string, bool) {
	var header []string
	for _, alternative := range x.op.Security {
		for _, scheme := range alternative {
			location, ok := x.service.APIKeys[scheme]
			if !ok {
				continue
			}
			if location.In == "query" {
				if value := x.r.URL.Query().Get(location.Name); value != "" {
					return value, true
				}
			} else {
				header = append(header, location.Name)
			}
		}
	}
	for _, name := range header {
		if value := x.r.Header.Get(name); value != "" {
			return value, true
		}
	}
	return "", false
}

// verifyJWT authenticates the request's JWT against the providers, with the
// statuses jwt-verify-lib-status.cc.gz names. A requirement some alternative
// satisfies without a JWT admits a request that carries none.
func (x *apigwExchange) verifyJWT(ctx context.Context, providers []string, required bool) error {
	token, found := "", false
	for _, name := range providers {
		if token, found = x.findJWT(x.service.Providers[name]); found {
			break
		}
	}
	if !found {
		if required {
			return apigwRefuse(http.StatusUnauthorized, "Jwt is missing")
		}
		return nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return apigwRefuse(http.StatusUnauthorized, "Jwt is not in the form of Header.Payload.Signature with two dots and 3 sections")
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return apigwRefuse(http.StatusUnauthorized, "Jwt payload is an invalid Base64url encoded")
	}
	var claims struct {
		Iss string `json:"iss"`
		Aud any    `json:"aud"`
		Exp *int64 `json:"exp"`
		Nbf *int64 `json:"nbf"`
	}
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return apigwRefuse(http.StatusUnauthorized, "Jwt payload is an invalid JSON")
	}
	var provider apigwJWTProvider
	known := false
	for _, name := range providers {
		if p := x.service.Providers[name]; p.Issuer == claims.Iss {
			provider, known = p, true
			break
		}
	}
	if !known {
		return apigwRefuse(http.StatusUnauthorized, "Jwt issuer is not configured")
	}
	now := time.Now().Unix()
	if claims.Nbf != nil && now < *claims.Nbf {
		return apigwRefuse(http.StatusUnauthorized, "Jwt not yet valid")
	}
	if claims.Exp != nil && now >= *claims.Exp {
		return apigwRefuse(http.StatusUnauthorized, "Jwt is expired")
	}
	if !apigwAudienceAllowed(claims.Aud, x.allowedAudiences(provider)) {
		return apigwRefuse(http.StatusForbidden, "Audiences in Jwt are not allowed")
	}
	keys, err := x.fetchJWKS(ctx, provider.JWKSURI)
	if err != nil {
		return apigwRefuse(http.StatusUnauthorized, "Jwks remote fetch is failed")
	}
	signed, err := jose.ParseSigned(token, []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
		jose.ES256, jose.ES384, jose.ES512, jose.HS256, jose.HS384, jose.HS512, jose.EdDSA,
	})
	if err != nil {
		return apigwRefuse(http.StatusUnauthorized, "Jwt header [alg] is not supported")
	}
	kid := signed.Signatures[0].Header.KeyID
	for _, key := range keys {
		if kid != "" && key.KeyID != "" && key.KeyID != kid {
			continue
		}
		if _, err := signed.Verify(key.Key); err == nil {
			x.userInfo = base64.RawURLEncoding.EncodeToString(payloadJSON)
			return nil
		}
	}
	return apigwRefuse(http.StatusUnauthorized, "Jwt verification fails")
}

// findJWT reads the token from the provider's locations, or from the default
// ones: the Authorization header after "Bearer ", the
// X-Goog-Iap-Jwt-Assertion header and the access_token query parameter.
func (x *apigwExchange) findJWT(provider apigwJWTProvider) (string, bool) {
	locations := provider.Locations
	if len(locations) == 0 {
		locations = []apigwJWTLocation{
			{Header: "Authorization", ValuePrefix: "Bearer "},
			{Header: "X-Goog-Iap-Jwt-Assertion"},
			{Query: "access_token"},
		}
	}
	for _, location := range locations {
		if location.Query != "" {
			if value := x.r.URL.Query().Get(location.Query); value != "" {
				return value, true
			}
			continue
		}
		value := x.r.Header.Get(location.Header)
		if value == "" {
			continue
		}
		if location.ValuePrefix != "" {
			rest, ok := strings.CutPrefix(value, location.ValuePrefix)
			if !ok {
				continue
			}
			value = rest
		}
		return value, true
	}
	return "", false
}

// allowedAudiences are the provider's audiences or, when it names none, the
// document's host (api-gateway-oasv2-extensions.md.gz).
func (x *apigwExchange) allowedAudiences(provider apigwJWTProvider) []string {
	if len(provider.Audiences) > 0 {
		return provider.Audiences
	}
	if x.service.Host == "" {
		return nil
	}
	return []string{x.service.Host, "https://" + x.service.Host}
}

func apigwAudienceAllowed(aud any, allowed []string) bool {
	var audiences []string
	switch v := aud.(type) {
	case string:
		audiences = []string{v}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				audiences = append(audiences, s)
			}
		}
	}
	for _, a := range audiences {
		for _, want := range allowed {
			if a == want {
				return true
			}
		}
	}
	return false
}

// fetchJWKS reads a provider's keys in the formats
// api-gateway-oasv2-extensions.md.gz names: a JWK set, a map of key IDs to
// X.509 certificates, or a base64url-encoded symmetric key.
func (x *apigwExchange) fetchJWKS(ctx context.Context, uri string) ([]jose.JSONWebKey, error) {
	answer, err := apigwFetch(ctx, gateway.Request{
		Method: http.MethodGet, URL: uri, Header: http.Header{"X-Forwarded-Proto": {"https"}},
	}, time.Duration(apigwDefaultDeadln*float64(time.Second)), 1<<20)
	if err != nil {
		return nil, err
	}
	if answer.Status != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", uri, answer.Status)
	}
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(answer.Body, &set); err == nil && len(set.Keys) > 0 {
		return set.Keys, nil
	}
	var certificates map[string]string
	if err := json.Unmarshal(answer.Body, &certificates); err == nil && len(certificates) > 0 {
		var keys []jose.JSONWebKey
		for kid, text := range certificates {
			block, _ := pem.Decode([]byte(text))
			if block == nil {
				continue
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				continue
			}
			keys = append(keys, jose.JSONWebKey{KeyID: kid, Key: cert.PublicKey})
		}
		if len(keys) > 0 {
			return keys, nil
		}
	}
	secret, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(string(answer.Body)), "="))
	if err != nil || len(secret) == 0 {
		return nil, errors.New("the JWKS URI serves no key")
	}
	return []jose.JSONWebKey{{Key: secret}}, nil
}

// backendRequest builds the request to the backend: its path by the
// backend's path translation (espv2-path-rewrite-config-parser.cc.gz) and,
// unless authentication is disabled, an ID token for the gateway's service
// account in Authorization, the caller's moved to X-Forwarded-Authorization
// (espv2-backend-auth-filter.cc.gz).
func (x *apigwExchange) backendRequest() error {
	address, err := url.Parse(x.backend.Address)
	if err != nil {
		return err
	}
	prefix := strings.TrimSuffix(address.EscapedPath(), "/")
	path, query := x.r.URL.EscapedPath(), x.r.URL.RawQuery
	if x.op != nil && x.backend.PathTranslation == apigwConstantPath {
		path = address.EscapedPath()
		if len(path) > 1 {
			path = strings.TrimSuffix(path, "/")
		}
		if path == "" {
			path = "/"
		}
		var bindings []string
		for _, name := range apigwTemplateVariables(x.op.Template) {
			bindings = append(bindings, name+"="+x.rawParams[name])
		}
		if len(bindings) > 0 {
			if query != "" {
				query += "&"
			}
			query += strings.Join(bindings, "&")
		}
	} else {
		path = prefix + path
	}
	target := address.Scheme + "://" + address.Host + path
	if query != "" {
		target += "?" + query
	}

	header := x.r.Header.Clone()
	gateway.StripHopByHop(header)
	header.Del("X-Forwarded-Authorization")
	if x.userInfo != "" {
		header.Set("X-Apigateway-Api-Userinfo", x.userInfo)
	}
	if !x.backend.DisableAuth {
		account, err := x.serviceAccount()
		if err != nil {
			return apigwRefuse(http.StatusInternalServerError, "Token not found for audience: "+x.backend.JWTAudience)
		}
		if caller := header.Get("Authorization"); caller != "" {
			header.Set("X-Forwarded-Authorization", caller)
		}
		now := time.Now()
		header.Set("Authorization", "Bearer "+signServiceAccountIDToken(account, x.backend.JWTAudience, true, now, now.Add(time.Hour)))
	}
	header.Set("Host", address.Host)
	x.outbound = gateway.Request{Method: x.r.Method, URL: target, Header: header, Body: x.body}
	return nil
}

// serviceAccount is the account the config's gateways act as: the config's
// gatewayServiceAccount, v1beta's gatewayConfig.backendConfig
// googleServiceAccount, or the project's Compute Engine default service
// account (api-gateway-configure-dev-env.md.gz).
func (x *apigwExchange) serviceAccount() (string, error) {
	project := strings.Split(x.config.Name, "/")[1]
	account := x.config.GatewayServiceAccount
	if account == "" && x.config.GatewayConfig != nil && x.config.GatewayConfig.BackendConfig != nil {
		account = x.config.GatewayConfig.BackendConfig.GoogleServiceAccount
	}
	if account == "" {
		number, ok := crmProjectNumber(project)
		if !ok {
			return "", fmt.Errorf("project %s has no number", project)
		}
		return number + "-compute@" + computeDefaultServiceAccountDomain, nil
	}
	if strings.Contains(account, "@") {
		return account, nil
	}
	segments := strings.Split(account, "/")
	if len(segments) != 4 || segments[0] != "projects" || (segments[2] != "accounts" && segments[2] != "serviceAccounts") {
		return "", fmt.Errorf("gatewayServiceAccount %q names no service account", account)
	}
	_, email := iamServiceAccountRef(iamServiceAccounts, segments[1], segments[3])
	if !strings.Contains(email, "@") {
		return "", fmt.Errorf("gatewayServiceAccount %q names no service account", account)
	}
	return email, nil
}

func (x *apigwExchange) call(ctx context.Context) error {
	deadline := time.Duration(x.backend.Deadline * float64(time.Second))
	answer, err := apigwFetch(ctx, x.outbound, deadline, apigwMaxResponse)
	var failed *gateway.BackendError
	switch {
	case errors.As(err, &failed) && failed.Timeout:
		return apigwRefuse(http.StatusGatewayTimeout, apigwUpstreamTimeout)
	case err != nil:
		return apigwRefuse(http.StatusServiceUnavailable, apigwConnectFailure)
	}
	x.answer = answer
	return nil
}

// apigwFetch sends a request a gateway makes. A host Google serves its
// workloads on is reached inside Google's network, where it resolves to
// Google's front end; any other goes out over the internet.
func apigwFetch(ctx context.Context, req gateway.Request, timeout time.Duration, maxBody int64) (gateway.Response, error) {
	parsed, err := url.Parse(req.URL)
	if err != nil {
		return gateway.Response{}, &gateway.BackendError{Err: err}
	}
	if !isGoogleWorkloadHost(parsed.Host) {
		return gateway.CallHTTP(ctx, apigwHTTPClient, req, timeout, maxBody)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	inbound, err := http.NewRequestWithContext(ctx, req.Method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return gateway.Response{}, &gateway.BackendError{Err: err}
	}
	inbound.Header = req.Header.Clone()
	inbound.Header.Del("Host")
	inbound.Host = parsed.Host
	inbound.RequestURI = inbound.URL.RequestURI()
	recorder := httptest.NewRecorder()
	googleNetwork.ServeHTTP(recorder, inbound)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return gateway.Response{}, &gateway.BackendError{Timeout: true, Err: ctx.Err()}
	}
	result := recorder.Result()
	body, _ := io.ReadAll(result.Body)
	if int64(len(body)) > maxBody {
		return gateway.Response{}, &gateway.BackendError{Err: fmt.Errorf("response body exceeds %d bytes", maxBody)}
	}
	header := result.Header.Clone()
	gateway.StripHopByHop(header)
	return gateway.Response{Status: result.StatusCode, Header: header, Body: body}, nil
}
