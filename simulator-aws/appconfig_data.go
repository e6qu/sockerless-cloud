package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

const appconfigDataSource = "appconfigdata.amazonaws.com"

type appconfigSession struct {
	ID            string `json:"Id"`
	ApplicationID string `json:"ApplicationId"`
	EnvironmentID string `json:"EnvironmentId"`
	ProfileID     string `json:"ProfileId"`
	// MinPoll is RequiredMinimumPollIntervalInSeconds, zero when the session
	// named none.
	MinPoll int32
	// Served names the deployment whose data the session's client last
	// received, so an unchanged configuration answers with an empty body.
	Served   string
	LastPoll time.Time
}

type appconfigToken struct {
	SessionID string
	IssuedAt  time.Time
	Used      bool
}

const (
	appconfigTokenLifetime     = 24 * time.Hour
	appconfigDefaultPollPeriod = 60
)

func registerAppConfigData(srv *sim.Server) {
	srv.HandleFunc("POST /configurationsessions", cloudTrailRecordedREST("StartConfigurationSession", appconfigDataSource, nil, handleAppConfigStartSession))
	srv.HandleFunc("GET /configuration", cloudTrailRecordedREST("GetLatestConfiguration", appconfigDataSource, nil, handleAppConfigGetLatestConfiguration))
}

func appconfigDataError(w http.ResponseWriter, status int, code, msg string, members map[string]any) {
	appconfigErrorWith(w, "appconfigdata", status, code, msg, members)
}

func appconfigTokenRefusal(w http.ResponseWriter, problem, msg string) {
	appconfigDataError(w, http.StatusBadRequest, "BadRequestException", msg, map[string]any{
		"Reason":  "InvalidParameters",
		"Details": map[string]any{"InvalidParameters": map[string]any{"ConfigurationToken": map[string]any{"Problem": problem}}},
	})
}

func appconfigDataNotFound(w http.ResponseWriter, resourceType, msg string) {
	appconfigDataError(w, http.StatusNotFound, "ResourceNotFoundException", msg, map[string]any{"ResourceType": resourceType})
}

// appconfigResolve finds an application, environment and configuration
// profile by ID or by name, as the data plane and GetConfiguration accept
// either. It returns the resource type of the first one it cannot find.
func appconfigResolve(appIdent, envIdent, profileIdent string) (appconfigEnvironment, appconfigProfile, string) {
	app, ok := appconfigApps.Get(appIdent)
	if !ok {
		apps := appconfigApps.Filter(func(a appconfigApplication) bool { return a.Name == appIdent })
		if len(apps) == 0 {
			return appconfigEnvironment{}, appconfigProfile{}, "Application"
		}
		app = apps[0]
	}
	env, ok := appconfigEnvs.Get(appconfigKey(app.ID, envIdent))
	if !ok {
		i := slices.IndexFunc(appconfigEnvs.ListPrefix(app.ID+"/"), func(kv sim.Keyed[appconfigEnvironment]) bool { return kv.Item.Name == envIdent })
		if i < 0 {
			return appconfigEnvironment{}, appconfigProfile{}, "Environment"
		}
		env = appconfigEnvs.ListPrefix(app.ID + "/")[i].Item
	}
	profile, ok := appconfigProfiles.Get(appconfigKey(app.ID, profileIdent))
	if !ok {
		profiles := appconfigProfiles.ListPrefix(app.ID + "/")
		i := slices.IndexFunc(profiles, func(kv sim.Keyed[appconfigProfile]) bool { return kv.Item.Name == profileIdent })
		if i < 0 {
			return appconfigEnvironment{}, appconfigProfile{}, "ConfigurationProfile"
		}
		profile = profiles[i].Item
	}
	return env, profile, ""
}

// appconfigBucket places a client in [0, 100) so a gradual deployment reaches
// the same clients as its percentage grows.
func appconfigBucket(client string) float64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(client))
	return float64(h.Sum32()%10000) / 100
}

// appconfigServed is the deployment whose data client receives for profile in
// env: the newest one that has reached the client, passing over deployments
// that rolled back or reverted.
func appconfigServed(env appconfigEnvironment, profile appconfigProfile, client string, now time.Time) (appconfigDeployment, bool) {
	deployments := appconfigDeployments(env.ApplicationID, env.ID)
	bucket := appconfigBucket(client)
	for _, d := range slices.Backward(deployments) {
		if d.ConfigurationProfileID != profile.ID {
			continue
		}
		st := appconfigProgress(d, now)
		switch st.State {
		case "COMPLETE":
			return d, true
		case "DEPLOYING", "BAKING":
			if bucket < st.Percentage {
				return d, true
			}
		}
	}
	return appconfigDeployment{}, false
}

func appconfigTouch(env appconfigEnvironment, profile appconfigProfile, now time.Time) {
	appconfigEnvs.Update(appconfigKey(env.ApplicationID, env.ID), func(e *appconfigEnvironment) { e.AccessedAt = now })
	appconfigProfiles.Update(appconfigKey(profile.ApplicationID, profile.ID), func(p *appconfigProfile) { p.AccessedAt = now })
}

func appconfigServedKey(d appconfigDeployment) string {
	return strconv.Itoa(int(d.DeploymentNumber)) + "/" + d.ConfigurationVersion
}

func appconfigIssueToken(sessionID string, now time.Time) string {
	token := sim.RandomHex(96)
	appconfigTokens.Put(token, appconfigToken{SessionID: sessionID, IssuedAt: now})
	return token
}

func handleAppConfigStartSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ApplicationIdentifier                string
		EnvironmentIdentifier                string
		ConfigurationProfileIdentifier       string
		RequiredMinimumPollIntervalInSeconds *int32
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		appconfigDataError(w, http.StatusBadRequest, "BadRequestException", "Unable to parse request body: "+err.Error(), nil)
		return
	}
	for _, f := range []string{req.ApplicationIdentifier, req.EnvironmentIdentifier, req.ConfigurationProfileIdentifier} {
		if f == "" || len(f) > 128 {
			appconfigDataError(w, http.StatusBadRequest, "BadRequestException",
				"ApplicationIdentifier, EnvironmentIdentifier and ConfigurationProfileIdentifier must be between 1 and 128 characters.", nil)
			return
		}
	}
	var minPoll int32
	if p := req.RequiredMinimumPollIntervalInSeconds; p != nil {
		if *p < 15 || *p > 86400 {
			appconfigDataError(w, http.StatusBadRequest, "BadRequestException",
				"RequiredMinimumPollIntervalInSeconds must be between 15 and 86400.", nil)
			return
		}
		minPoll = *p
	}
	env, profile, missing := appconfigResolve(req.ApplicationIdentifier, req.EnvironmentIdentifier, req.ConfigurationProfileIdentifier)
	if missing != "" {
		appconfigDataNotFound(w, missing, missing+" not found")
		return
	}
	now := time.Now().UTC()
	session := appconfigSession{ID: sim.NewUUID(), ApplicationID: env.ApplicationID, EnvironmentID: env.ID, ProfileID: profile.ID, MinPoll: minPoll}
	appconfigSessions.Put(session.ID, session)
	appconfigWriteJSON(w, http.StatusCreated, map[string]any{"InitialConfigurationToken": appconfigIssueToken(session.ID, now)})
}

func handleAppConfigGetLatestConfiguration(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("configuration_token")
	if raw == "" {
		appconfigDataError(w, http.StatusBadRequest, "BadRequestException", "ConfigurationToken is required.", nil)
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	now := time.Now().UTC()
	token, ok := appconfigTokens.Get(raw)
	if !ok {
		appconfigTokenRefusal(w, "Corrupted", "The configuration token is corrupted.")
		return
	}
	if token.Used || now.Sub(token.IssuedAt) > appconfigTokenLifetime {
		appconfigTokenRefusal(w, "Expired", "The configuration token has expired.")
		return
	}
	session, ok := appconfigSessions.Get(token.SessionID)
	if !ok {
		appconfigTokenRefusal(w, "Expired", "The configuration token has expired.")
		return
	}
	if session.MinPoll > 0 && !session.LastPoll.IsZero() && now.Sub(session.LastPoll) < time.Duration(session.MinPoll)*time.Second {
		appconfigTokenRefusal(w, "PollIntervalNotSatisfied", "The client called before the end of the poll interval.")
		return
	}
	env, okEnv := appconfigEnvs.Get(appconfigKey(session.ApplicationID, session.EnvironmentID))
	profile, okProfile := appconfigProfiles.Get(appconfigKey(session.ApplicationID, session.ProfileID))
	switch {
	case !okEnv:
		appconfigDataNotFound(w, "Environment", "Environment not found")
		return
	case !okProfile:
		appconfigDataNotFound(w, "ConfigurationProfile", "ConfigurationProfile not found")
		return
	}
	d, deployed := appconfigServed(env, profile, session.ID, now)
	if !deployed {
		appconfigDataNotFound(w, "Deployment", "No deployment of the configuration profile to the environment was found.")
		return
	}
	token.Used = true
	appconfigTokens.Put(raw, token)
	appconfigTouch(env, profile, now)
	next := appconfigIssueToken(session.ID, now)
	served := appconfigServedKey(d)
	changed := served != session.Served
	session.Served, session.LastPoll = served, now
	appconfigSessions.Put(session.ID, session)

	interval := int32(appconfigDefaultPollPeriod)
	if session.MinPoll > 0 {
		interval = session.MinPoll
	}
	h := w.Header()
	h.Set("Next-Poll-Configuration-Token", next)
	h.Set("Next-Poll-Interval-In-Seconds", strconv.Itoa(int(interval)))
	if !changed {
		w.WriteHeader(http.StatusOK)
		return
	}
	content, contentType := d.Content, d.ContentType
	if d.ProfileType == appconfigFeatureFlags {
		evaluated, err := appconfigEvaluateFlags(content)
		if err != nil {
			appconfigDataError(w, http.StatusInternalServerError, "InternalServerException", err.Error(), nil)
			return
		}
		content, contentType = evaluated, "application/json"
	}
	h.Set("Content-Type", contentType)
	if d.VersionLabel != "" {
		h.Set("Version-Label", d.VersionLabel)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func handleAppConfigGetConfiguration(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	client := q.Get("client_id")
	if client == "" || len(client) > 64 {
		appconfigBadRequest(w, "ClientId must be between 1 and 64 characters.")
		return
	}
	env, profile, missing := appconfigResolve(r.PathValue("Application"), r.PathValue("Environment"), r.PathValue("Configuration"))
	if missing != "" {
		appconfigNotFound(w, missing+" not found", missing)
		return
	}
	if profile.Type == appconfigFeatureFlags {
		appconfigBadRequest(w, fmt.Sprintf("Configuration profile %s holds feature flags, which only GetLatestConfiguration returns.", profile.ID))
		return
	}
	now := time.Now().UTC()
	d, deployed := appconfigServed(env, profile, client, now)
	if !deployed {
		appconfigNotFound(w, "No deployment of the configuration profile to the environment was found.", profile.ID)
		return
	}
	appconfigTouch(env, profile, now)
	w.Header().Set("Configuration-Version", d.ConfigurationVersion)
	if q.Get("client_configuration_version") == d.ConfigurationVersion {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", d.ContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(d.Content)
}

//go:embed appconfig_feature_flags.schema.json
var appconfigFeatureFlagsSchemaJSON string

var appconfigFeatureFlagsSchema = sync.OnceValue(func() *jsonschema.Schema {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(appconfigFeatureFlagsSchemaJSON))
	if err != nil {
		panic(fmt.Sprintf("appconfig feature flags schema: %v", err))
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("feature-flags.json", doc); err != nil {
		panic(fmt.Sprintf("appconfig feature flags schema: %v", err))
	}
	return c.MustCompile("feature-flags.json")
})

// appconfigEvaluateFlags reduces AWS.AppConfig.FeatureFlags data to what
// GetLatestConfiguration returns: each flag key maps to its enabled value,
// and an enabled flag also carries its attribute values.
func appconfigEvaluateFlags(content []byte) ([]byte, error) {
	var doc struct {
		Flags  map[string]json.RawMessage            `json:"flags"`
		Values map[string]map[string]json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("feature flag data is not valid JSON: %w", err)
	}
	out := map[string]map[string]json.RawMessage{}
	for key := range doc.Flags {
		value := doc.Values[key]
		enabled := false
		if raw, ok := value["enabled"]; ok {
			_ = json.Unmarshal(raw, &enabled)
		}
		entry := map[string]json.RawMessage{"enabled": json.RawMessage(strconv.FormatBool(enabled))}
		if enabled {
			for name, v := range value {
				if name != "enabled" && !strings.HasPrefix(name, "_") {
					entry[name] = v
				}
			}
		}
		out[key] = entry
	}
	return json.Marshal(out)
}
