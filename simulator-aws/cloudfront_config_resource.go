package main

import (
	"net/http"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

// cfStoredConfig is the stored form of a CloudFront resource that wraps one …Config document under an ETag.
type cfStoredConfig[S, C any] interface {
	*S
	etagRef() *string
	resourceValue() any
	configRef() *C
	modifiedRef() *string
}

type cfConfigDocument[C any] interface {
	*C
	xmlnsRef() *string
}

// cfConfigResource serves the Create, Get, Get…Config, Update and Delete operations of one such resource.
type cfConfigResource[S any, PS cfStoredConfig[S, C], C any, PC cfConfigDocument[C]] struct {
	store       *sim.Store[S]
	pathParam   string
	missingCode string
	missingMsg  string
	configElem  string
	location    string
	idPrefix    string
	validate    func(*C) string
	// resolve names the error for a resource the configuration references that does not exist.
	resolve func(*C) (code, msg string)
	inUse   cfInUse
	build   func(id string, cfg C) S
}

// cfManagedResource is a stored resource AWS may own, which no account may
// update or delete.
type cfManagedResource interface{ isManaged() bool }

func cfIsManaged(stored any) bool {
	m, ok := stored.(cfManagedResource)
	return ok && m.isManaged()
}

func (d cfConfigResource[S, PS, C, PC]) accepts(w http.ResponseWriter, cfg *C) bool {
	if d.validate != nil {
		if msg := d.validate(cfg); msg != "" {
			cfWriteError(w, http.StatusBadRequest, "InvalidArgument", msg)
			return false
		}
	}
	if d.resolve != nil {
		if code, msg := d.resolve(cfg); code != "" {
			cfWriteError(w, http.StatusNotFound, code, msg)
			return false
		}
	}
	return true
}

func (d cfConfigResource[S, PS, C, PC]) lookup(w http.ResponseWriter, r *http.Request) (string, S, bool) {
	id := r.PathValue(d.pathParam)
	stored, ok := (*d.store).Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, d.missingCode, d.missingMsg)
	}
	return id, stored, ok
}

func (d cfConfigResource[S, PS, C, PC]) create(w http.ResponseWriter, r *http.Request) {
	var cfg C
	if !cfDecodeXML(w, r, d.configElem, &cfg) || !d.accepts(w, &cfg) {
		return
	}
	*PC(&cfg).xmlnsRef() = ""
	id := cfRandomID(d.idPrefix)
	stored := d.build(id, cfg)
	etag := PS(&stored).etagRef()
	*etag = cfETag()
	(*d.store).Put(id, stored)
	w.Header().Set("ETag", *etag)
	w.Header().Set("Location", "https://cloudfront.amazonaws.com/"+cfAPIVersion+"/"+d.location+id)
	cfWriteXML(w, http.StatusCreated, PS(&stored).resourceValue())
}

func (d cfConfigResource[S, PS, C, PC]) get(w http.ResponseWriter, r *http.Request) {
	_, stored, ok := d.lookup(w, r)
	if !ok {
		return
	}
	w.Header().Set("ETag", *PS(&stored).etagRef())
	cfWriteXML(w, http.StatusOK, PS(&stored).resourceValue())
}

func (d cfConfigResource[S, PS, C, PC]) getConfig(w http.ResponseWriter, r *http.Request) {
	_, stored, ok := d.lookup(w, r)
	if !ok {
		return
	}
	cfg := *PS(&stored).configRef()
	*PC(&cfg).xmlnsRef() = cfNamespace
	w.Header().Set("ETag", *PS(&stored).etagRef())
	cfWriteXML(w, http.StatusOK, cfg)
}

func (d cfConfigResource[S, PS, C, PC]) update(w http.ResponseWriter, r *http.Request) {
	id, stored, ok := d.lookup(w, r)
	ps := PS(&stored)
	if !ok {
		return
	}
	if cfIsManaged(ps) {
		cfWriteError(w, http.StatusBadRequest, "IllegalUpdate", "The update contains modifications that are not allowed.")
		return
	}
	if !cfIfMatches(w, r, *ps.etagRef()) {
		return
	}
	var cfg C
	if !cfDecodeXML(w, r, d.configElem, &cfg) || !d.accepts(w, &cfg) {
		return
	}
	*PC(&cfg).xmlnsRef() = ""
	*ps.configRef() = cfg
	if modified := ps.modifiedRef(); modified != nil {
		*modified = cfNowISO()
	}
	*ps.etagRef() = cfETag()
	(*d.store).Put(id, stored)
	w.Header().Set("ETag", *ps.etagRef())
	cfWriteXML(w, http.StatusOK, ps.resourceValue())
}

func (d cfConfigResource[S, PS, C, PC]) delete(w http.ResponseWriter, r *http.Request) {
	id, stored, ok := d.lookup(w, r)
	if !ok {
		return
	}
	if cfIsManaged(PS(&stored)) {
		cfWriteError(w, http.StatusBadRequest, "IllegalDelete", "Deletion is not allowed for this entity.")
		return
	}
	if !cfIfMatches(w, r, *PS(&stored).etagRef()) {
		return
	}
	if d.inUse.check != nil && d.inUse.check(id) {
		cfWriteError(w, http.StatusConflict, d.inUse.code, d.inUse.msg)
		return
	}
	(*d.store).Delete(id)
	w.WriteHeader(http.StatusNoContent)
}

func cfRequire(checks ...[2]string) string {
	for _, c := range checks {
		if c[0] == "" {
			return c[1] + " is required"
		}
	}
	return ""
}

var (
	cfOAIResource = cfConfigResource[cfStoredOAI, *cfStoredOAI, CFOriginAccessIdentityConfig, *CFOriginAccessIdentityConfig]{
		store: &cfOAIs, pathParam: "Id", configElem: "CloudFrontOriginAccessIdentityConfig",
		missingCode: "NoSuchCloudFrontOriginAccessIdentity", missingMsg: "The specified origin access identity does not exist.",
		location: "origin-access-identity/cloudfront/", idPrefix: "E",
		validate: func(c *CFOriginAccessIdentityConfig) string {
			return cfRequire([2]string{c.CallerReference, "CallerReference"})
		},
		inUse: cfCloudFrontOriginAccessIdentityInUse,
		build: func(id string, cfg CFOriginAccessIdentityConfig) cfStoredOAI {
			return cfStoredOAI{Identity: CFOriginAccessIdentity{Xmlns: cfNamespace, Id: id, S3CanonicalUserId: cfCanonicalUserID(), CloudFrontOriginAccessIdentityConfig: cfg}}
		},
	}
	cfOACResource = cfConfigResource[cfStoredOAC, *cfStoredOAC, CFOriginAccessControlConfig, *CFOriginAccessControlConfig]{
		store: &cfOriginAccessControls, pathParam: "id", configElem: "OriginAccessControlConfig",
		missingCode: "NoSuchOriginAccessControl", missingMsg: "The specified origin access control does not exist.",
		location: "origin-access-control/", idPrefix: "E",
		validate: func(c *CFOriginAccessControlConfig) string {
			return cfRequire([2]string{c.Name, "Name"}, [2]string{c.SigningProtocol, "SigningProtocol"}, [2]string{c.SigningBehavior, "SigningBehavior"}, [2]string{c.OriginAccessControlOriginType, "OriginAccessControlOriginType"})
		},
		inUse: cfOriginAccessControlInUse,
		build: func(id string, cfg CFOriginAccessControlConfig) cfStoredOAC {
			return cfStoredOAC{OAC: CFOriginAccessControl{Xmlns: cfNamespace, Id: id, OriginAccessControlConfig: cfg}}
		},
	}
	cfCDPResource = cfConfigResource[cfStoredCDP, *cfStoredCDP, CFContinuousDeploymentPolicyConfig, *CFContinuousDeploymentPolicyConfig]{
		store: &cfContinuousDeploymentPolicy, pathParam: "Id", configElem: "ContinuousDeploymentPolicyConfig",
		missingCode: "NoSuchContinuousDeploymentPolicy", missingMsg: "The specified continuous deployment policy does not exist.",
		location: "continuous-deployment-policy/", idPrefix: "CDP",
		inUse: cfContinuousDeploymentPolicyInUse,
		build: func(id string, cfg CFContinuousDeploymentPolicyConfig) cfStoredCDP {
			return cfStoredCDP{Policy: CFContinuousDeploymentPolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), ContinuousDeploymentPolicyConfig: cfg}}
		},
	}
	cfFLEResource = cfConfigResource[cfStoredFLE, *cfStoredFLE, CFFieldLevelEncryptionConfig, *CFFieldLevelEncryptionConfig]{
		store: &cfFLEConfigs, pathParam: "Id", configElem: "FieldLevelEncryptionConfig",
		missingCode: "NoSuchFieldLevelEncryptionConfig", missingMsg: "The specified configuration for field-level encryption doesn't exist.",
		location: "field-level-encryption/", idPrefix: "FLE",
		validate: func(c *CFFieldLevelEncryptionConfig) string {
			return cfRequire([2]string{c.CallerReference, "CallerReference"})
		},
		resolve: cfFieldLevelEncryptionProfilesExist,
		inUse:   cfFieldLevelEncryptionConfigInUse,
		build: func(id string, cfg CFFieldLevelEncryptionConfig) cfStoredFLE {
			return cfStoredFLE{FLE: CFFieldLevelEncryption{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), FieldLevelEncryptionConfig: cfg}}
		},
	}
	cfFLEProfileResource = cfConfigResource[cfStoredFLEProfile, *cfStoredFLEProfile, CFFieldLevelEncryptionProfileConfig, *CFFieldLevelEncryptionProfileConfig]{
		store: &cfFLEProfiles, pathParam: "Id", configElem: "FieldLevelEncryptionProfileConfig",
		missingCode: "NoSuchFieldLevelEncryptionProfile", missingMsg: "The specified profile for field-level encryption doesn't exist.",
		location: "field-level-encryption-profile/", idPrefix: "FLEP",
		validate: func(c *CFFieldLevelEncryptionProfileConfig) string {
			return cfRequire([2]string{c.CallerReference, "CallerReference"})
		},
		resolve: cfEncryptionEntityKeysExist,
		inUse:   cfFieldLevelEncryptionProfileInUse,
		build: func(id string, cfg CFFieldLevelEncryptionProfileConfig) cfStoredFLEProfile {
			return cfStoredFLEProfile{Profile: CFFieldLevelEncryptionProfile{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), FieldLevelEncryptionProfileConfig: cfg}}
		},
	}
	cfPublicKeyResource = cfConfigResource[cfStoredPublicKey, *cfStoredPublicKey, CFPublicKeyConfig, *CFPublicKeyConfig]{
		store: &cfPublicKeys, pathParam: "id", configElem: "PublicKeyConfig",
		missingCode: "NoSuchPublicKey", missingMsg: "The specified public key does not exist.",
		location: "public-key/", idPrefix: "K",
		validate: func(c *CFPublicKeyConfig) string {
			return cfRequire([2]string{c.Name, "Name"}, [2]string{c.CallerReference, "CallerReference"}, [2]string{c.EncodedKey, "EncodedKey"})
		},
		inUse: cfPublicKeyInUse,
		build: func(id string, cfg CFPublicKeyConfig) cfStoredPublicKey {
			return cfStoredPublicKey{PublicKey: CFPublicKey{Xmlns: cfNamespace, Id: id, CreatedTime: cfNowISO(), PublicKeyConfig: cfg}}
		},
	}
	cfKeyGroupResource = cfConfigResource[cfStoredKeyGroup, *cfStoredKeyGroup, CFKeyGroupConfig, *CFKeyGroupConfig]{
		store: &cfKeyGroups, pathParam: "id", configElem: "KeyGroupConfig",
		missingCode: "NoSuchResource", missingMsg: "The specified key group does not exist.",
		location: "key-group/", idPrefix: "KG",
		validate: func(c *CFKeyGroupConfig) string {
			if msg := cfRequire([2]string{c.Name, "Name"}); msg != "" {
				return msg
			}
			if len(c.Items) == 0 {
				return "KeyGroupConfig.Items must contain at least one PublicKey ID"
			}
			return ""
		},
		inUse: cfKeyGroupInUse,
		build: func(id string, cfg CFKeyGroupConfig) cfStoredKeyGroup {
			return cfStoredKeyGroup{KeyGroup: CFKeyGroup{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), KeyGroupConfig: cfg}}
		},
	}
	cfCachePolicyResource = cfConfigResource[cfStoredCachePolicy, *cfStoredCachePolicy, CFCachePolicyConfig, *CFCachePolicyConfig]{
		store: &cfCachePolicies, pathParam: "id", configElem: "CachePolicyConfig",
		missingCode: "NoSuchCachePolicy", missingMsg: "The specified cache policy does not exist.",
		location: "cache-policy/", idPrefix: "CP",
		validate: func(c *CFCachePolicyConfig) string { return cfRequire([2]string{c.Name, "Name"}) },
		inUse:    cfCachePolicyInUse,
		build: func(id string, cfg CFCachePolicyConfig) cfStoredCachePolicy {
			return cfStoredCachePolicy{Policy: CFCachePolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), CachePolicyConfig: cfg}}
		},
	}
	cfORPResource = cfConfigResource[cfStoredOriginRequestPolicy, *cfStoredOriginRequestPolicy, CFOriginRequestPolicyConfig, *CFOriginRequestPolicyConfig]{
		store: &cfOriginRequestPolicies, pathParam: "id", configElem: "OriginRequestPolicyConfig",
		missingCode: "NoSuchOriginRequestPolicy", missingMsg: "The specified origin request policy does not exist.",
		location: "origin-request-policy/", idPrefix: "ORP",
		validate: func(c *CFOriginRequestPolicyConfig) string { return cfRequire([2]string{c.Name, "Name"}) },
		inUse:    cfOriginRequestPolicyInUse,
		build: func(id string, cfg CFOriginRequestPolicyConfig) cfStoredOriginRequestPolicy {
			return cfStoredOriginRequestPolicy{Policy: CFOriginRequestPolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), OriginRequestPolicyConfig: cfg}}
		},
	}
	cfRHPResource = cfConfigResource[cfStoredResponseHeadersPolicy, *cfStoredResponseHeadersPolicy, CFResponseHeadersPolicyConfig, *CFResponseHeadersPolicyConfig]{
		store: &cfResponseHeadersPolicies, pathParam: "id", configElem: "ResponseHeadersPolicyConfig",
		missingCode: "NoSuchResponseHeadersPolicy", missingMsg: "The specified response headers policy does not exist.",
		location: "response-headers-policy/", idPrefix: "RHP",
		validate: func(c *CFResponseHeadersPolicyConfig) string { return cfRequire([2]string{c.Name, "Name"}) },
		inUse:    cfResponseHeadersPolicyInUse,
		build: func(id string, cfg CFResponseHeadersPolicyConfig) cfStoredResponseHeadersPolicy {
			return cfStoredResponseHeadersPolicy{Policy: CFResponseHeadersPolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), ResponseHeadersPolicyConfig: cfg}}
		},
	}
)

func (s *cfStoredOAI) etagRef() *string { return &s.ETag }

func (s *cfStoredOAI) resourceValue() any { return s.Identity }

func (s *cfStoredOAI) configRef() *CFOriginAccessIdentityConfig {
	return &s.Identity.CloudFrontOriginAccessIdentityConfig
}

func (s *cfStoredOAI) modifiedRef() *string { return nil }

func (c *CFOriginAccessIdentityConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredOAC) etagRef() *string { return &s.ETag }

func (s *cfStoredOAC) resourceValue() any { return s.OAC }

func (s *cfStoredOAC) configRef() *CFOriginAccessControlConfig {
	return &s.OAC.OriginAccessControlConfig
}

func (s *cfStoredOAC) modifiedRef() *string { return nil }

func (c *CFOriginAccessControlConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredCDP) etagRef() *string { return &s.ETag }

func (s *cfStoredCDP) resourceValue() any { return s.Policy }

func (s *cfStoredCDP) configRef() *CFContinuousDeploymentPolicyConfig {
	return &s.Policy.ContinuousDeploymentPolicyConfig
}

func (s *cfStoredCDP) modifiedRef() *string { return &s.Policy.LastModifiedTime }

func (c *CFContinuousDeploymentPolicyConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredFLE) etagRef() *string { return &s.ETag }

func (s *cfStoredFLE) resourceValue() any { return s.FLE }

func (s *cfStoredFLE) configRef() *CFFieldLevelEncryptionConfig {
	return &s.FLE.FieldLevelEncryptionConfig
}

func (s *cfStoredFLE) modifiedRef() *string { return &s.FLE.LastModifiedTime }

func (c *CFFieldLevelEncryptionConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredFLEProfile) etagRef() *string { return &s.ETag }

func (s *cfStoredFLEProfile) resourceValue() any { return s.Profile }

func (s *cfStoredFLEProfile) configRef() *CFFieldLevelEncryptionProfileConfig {
	return &s.Profile.FieldLevelEncryptionProfileConfig
}

func (s *cfStoredFLEProfile) modifiedRef() *string { return &s.Profile.LastModifiedTime }

func (c *CFFieldLevelEncryptionProfileConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredPublicKey) etagRef() *string { return &s.ETag }

func (s *cfStoredPublicKey) resourceValue() any { return s.PublicKey }

func (s *cfStoredPublicKey) configRef() *CFPublicKeyConfig { return &s.PublicKey.PublicKeyConfig }

func (s *cfStoredPublicKey) modifiedRef() *string { return nil }

func (c *CFPublicKeyConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredKeyGroup) etagRef() *string { return &s.ETag }

func (s *cfStoredKeyGroup) resourceValue() any { return s.KeyGroup }

func (s *cfStoredKeyGroup) configRef() *CFKeyGroupConfig { return &s.KeyGroup.KeyGroupConfig }

func (s *cfStoredKeyGroup) modifiedRef() *string { return &s.KeyGroup.LastModifiedTime }

func (c *CFKeyGroupConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredCachePolicy) etagRef() *string { return &s.ETag }

func (s *cfStoredCachePolicy) resourceValue() any { return s.Policy }

func (s *cfStoredCachePolicy) configRef() *CFCachePolicyConfig { return &s.Policy.CachePolicyConfig }

func (s *cfStoredCachePolicy) modifiedRef() *string { return &s.Policy.LastModifiedTime }

func (c *CFCachePolicyConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredOriginRequestPolicy) etagRef() *string { return &s.ETag }

func (s *cfStoredOriginRequestPolicy) resourceValue() any { return s.Policy }

func (s *cfStoredOriginRequestPolicy) configRef() *CFOriginRequestPolicyConfig {
	return &s.Policy.OriginRequestPolicyConfig
}

func (s *cfStoredOriginRequestPolicy) modifiedRef() *string { return &s.Policy.LastModifiedTime }

func (c *CFOriginRequestPolicyConfig) xmlnsRef() *string { return &c.Xmlns }

func (s *cfStoredResponseHeadersPolicy) etagRef() *string { return &s.ETag }

func (s *cfStoredResponseHeadersPolicy) resourceValue() any { return s.Policy }

func (s *cfStoredResponseHeadersPolicy) configRef() *CFResponseHeadersPolicyConfig {
	return &s.Policy.ResponseHeadersPolicyConfig
}

func (s *cfStoredResponseHeadersPolicy) modifiedRef() *string { return &s.Policy.LastModifiedTime }

func (c *CFResponseHeadersPolicyConfig) xmlnsRef() *string { return &c.Xmlns }
