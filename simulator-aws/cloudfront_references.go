package main

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

const cfOAIOriginPrefix = "origin-access-identity/cloudfront/"

// cfInUse names what refuses a delete with 409 while something references the resource.
type cfInUse struct {
	check func(id string) bool
	code  string
	msg   string
}

var (
	cfCloudFrontOriginAccessIdentityInUse = cfInUse{cfOriginAccessIdentityReferenced, "CloudFrontOriginAccessIdentityInUse", "The Origin Access Identity specified is already in use."}
	cfOriginAccessControlInUse            = cfInUse{cfDistributionUses(cfDistMatchesOriginAccessControl), "OriginAccessControlInUse", "Cannot delete the origin access control because it's in use by one or more distributions."}
	cfContinuousDeploymentPolicyInUse     = cfInUse{cfDistributionUses(cfDistMatchesContinuousDeploymentPolicy), "ContinuousDeploymentPolicyInUse", "You cannot delete a continuous deployment policy that is associated with a primary distribution."}
	cfFieldLevelEncryptionConfigInUse     = cfInUse{cfDistributionUses(cfDistMatchesFieldLevelEncryption), "FieldLevelEncryptionConfigInUse", "The specified configuration for field-level encryption is in use."}
	cfFieldLevelEncryptionProfileInUse    = cfInUse{cfFieldLevelEncryptionProfileReferenced, "FieldLevelEncryptionProfileInUse", "The specified profile for field-level encryption is in use."}
	cfPublicKeyInUse                      = cfInUse{cfPublicKeyReferenced, "PublicKeyInUse", "The specified public key is in use."}
	cfKeyGroupInUse                       = cfInUse{cfDistributionUses(cfDistMatchesKeyGroup), "ResourceInUse", "Cannot delete this resource because it is in use."}
	cfCachePolicyInUse                    = cfInUse{cfDistributionUses(cfDistMatchesCachePolicy), "CachePolicyInUse", "Cannot delete the cache policy because it is attached to one or more cache behaviors."}
	cfOriginRequestPolicyInUse            = cfInUse{cfDistributionUses(cfDistMatchesOriginRequestPolicy), "OriginRequestPolicyInUse", "Cannot delete the origin request policy because it is attached to one or more cache behaviors."}
	cfResponseHeadersPolicyInUse          = cfInUse{cfDistributionUses(cfDistMatchesResponseHeadersPolicy), "ResponseHeadersPolicyInUse", "Cannot delete the response headers policy because it is attached to one or more cache behaviors in a CloudFront distribution."}
)

func cfDistributionUses(match cfDistMatcher) func(string) bool {
	return func(id string) bool {
		return slices.ContainsFunc(cfDistributions.List(), func(s cfStoredDistribution) bool { return match(id, s.Distribution) })
	}
}

func cfDistMatchesFieldLevelEncryption(id string, d CFDistribution) bool {
	return slices.ContainsFunc(cfBehaviors(d), func(b CFCacheBehavior) bool { return b.FieldLevelEncryptionId == id })
}

func cfDistMatchesOriginAccessControl(id string, d CFDistribution) bool {
	return slices.ContainsFunc(d.DistributionConfig.Origins.Items, func(o CFOrigin) bool { return o.OriginAccessControlId == id })
}

func cfDistMatchesOriginAccessIdentity(id string, d CFDistribution) bool {
	return slices.ContainsFunc(d.DistributionConfig.Origins.Items, func(o CFOrigin) bool {
		return o.S3OriginConfig != nil && o.S3OriginConfig.OriginAccessIdentity == cfOAIOriginPrefix+id
	})
}

func cfDistMatchesContinuousDeploymentPolicy(id string, d CFDistribution) bool {
	return d.DistributionConfig.ContinuousDeploymentPolicyId == id
}

func cfOriginAccessIdentityReferenced(id string) bool {
	return cfDistributionUses(cfDistMatchesOriginAccessIdentity)(id) ||
		slices.ContainsFunc(cfStreamingDistributions.List(), func(s cfStoredStreamingDist) bool {
			return s.Dist.StreamingDistributionConfig.S3Origin.OriginAccessIdentity == cfOAIOriginPrefix+id
		})
}

func cfPublicKeyReferenced(id string) bool {
	return slices.ContainsFunc(cfKeyGroups.List(), func(s cfStoredKeyGroup) bool {
		return slices.Contains(s.KeyGroup.KeyGroupConfig.Items, id)
	}) || slices.ContainsFunc(cfFLEProfiles.List(), func(s cfStoredFLEProfile) bool {
		return slices.ContainsFunc(s.Profile.FieldLevelEncryptionProfileConfig.EncryptionEntities.Items, func(e CFEncryptionEntity) bool { return e.PublicKeyId == id })
	})
}

func cfFieldLevelEncryptionProfileIDs(c *CFFieldLevelEncryptionConfig) []string {
	var ids []string
	if q := c.QueryArgProfileConfig; q != nil && q.QueryArgProfiles != nil {
		for _, p := range q.QueryArgProfiles.Items {
			ids = append(ids, p.ProfileId)
		}
	}
	if ct := c.ContentTypeProfileConfig; ct != nil && ct.ContentTypeProfiles != nil {
		for _, p := range ct.ContentTypeProfiles.Items {
			if p.ProfileId != "" {
				ids = append(ids, p.ProfileId)
			}
		}
	}
	return ids
}

func cfFieldLevelEncryptionProfileReferenced(id string) bool {
	return slices.ContainsFunc(cfFLEConfigs.List(), func(s cfStoredFLE) bool {
		return slices.Contains(cfFieldLevelEncryptionProfileIDs(&s.FLE.FieldLevelEncryptionConfig), id)
	})
}

func cfFieldLevelEncryptionProfilesExist(c *CFFieldLevelEncryptionConfig) (string, string) {
	for _, id := range cfFieldLevelEncryptionProfileIDs(c) {
		if _, ok := cfFLEProfiles.Get(id); !ok {
			return "NoSuchFieldLevelEncryptionProfile", "The specified profile for field-level encryption doesn't exist."
		}
	}
	return "", ""
}

func cfEncryptionEntityKeysExist(c *CFFieldLevelEncryptionProfileConfig) (string, string) {
	for _, e := range c.EncryptionEntities.Items {
		if _, ok := cfPublicKeys.Get(e.PublicKeyId); !ok {
			return "NoSuchPublicKey", "The specified public key does not exist."
		}
	}
	return "", ""
}

type cfPageRequest struct {
	Marker   string
	MaxItems int
}

func cfReadPage(w http.ResponseWriter, r *http.Request) (cfPageRequest, bool) {
	q := r.URL.Query()
	return cfParsePage(w, q.Get("Marker"), q.Get("MaxItems"))
}

func cfParsePage(w http.ResponseWriter, marker, maxItems string) (cfPageRequest, bool) {
	page := cfPageRequest{Marker: marker, MaxItems: 100}
	if maxItems != "" {
		n, err := strconv.Atoi(maxItems)
		if err != nil || n < 1 {
			cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "MaxItems must be a positive integer.")
			return page, false
		}
		page.MaxItems = n
	}
	return page, true
}

// cfBodyPage holds the Marker and MaxItems a POST list operation carries in
// its XML body.
type cfBodyPage struct {
	Marker   string `xml:"Marker"`
	MaxItems string `xml:"MaxItems"`
}

// cfDecodeListRequest reads a POST list operation's body, which a client
// sends empty when it sets none of the request's members, and the page it
// asks for.
func cfDecodeListRequest(w http.ResponseWriter, r *http.Request, element string, v any, body *cfBodyPage) (cfPageRequest, bool) {
	if err := xml.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		cfWriteError(w, http.StatusBadRequest, "MalformedXML", "Could not decode "+element+": "+err.Error())
		return cfPageRequest{}, false
	}
	return cfParsePage(w, body.Marker, body.MaxItems)
}

// cfPaged keeps the rows whose IDs sort after the marker, at most MaxItems of
// them; CloudFront's NextMarker is the ID of the last row on a page that more
// rows follow.
func cfPaged[S, T any](rows []S, id func(S) string, page cfPageRequest, summary func(S) T) (items []T, next string) {
	sort.Slice(rows, func(i, j int) bool { return id(rows[i]) < id(rows[j]) })
	items = []T{}
	for _, row := range rows {
		k := id(row)
		if page.Marker != "" && k <= page.Marker {
			continue
		}
		if len(items) == page.MaxItems {
			return items, next
		}
		items = append(items, summary(row))
		next = k
	}
	return items, ""
}

type cfListPage[T any] struct {
	Items    []T
	Marker   string
	Next     string
	MaxItems int
}

// cfListHandler serves a list operation over a store one page at a time;
// admit, when set, reads the request's filter and answers which of the
// store's rows it keeps.
func cfListHandler[S, T any](store *sim.Store[S], admit func(http.ResponseWriter, *http.Request) (func(S) bool, bool), id func(S) string, summary func(S) T, list func(cfListPage[T]) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows := (*store).List()
		if admit != nil {
			keep, ok := admit(w, r)
			if !ok {
				return
			}
			rows = slices.DeleteFunc(rows, func(s S) bool { return !keep(s) })
		}
		page, ok := cfReadPage(w, r)
		if !ok {
			return
		}
		items, next := cfPaged(rows, id, page, summary)
		cfWriteXML(w, http.StatusOK, list(cfListPage[T]{Items: items, Marker: page.Marker, Next: next, MaxItems: page.MaxItems}))
	}
}

type cfRefusal struct {
	status    int
	code, msg string
}

// The default cache behavior first, then the ordered ones.
func cfConfigBehaviors(c *CFDistributionConfig) []CFCacheBehavior {
	out := []CFCacheBehavior{c.DefaultCacheBehavior}
	if c.CacheBehaviors != nil {
		out = append(out, c.CacheBehaviors.Items...)
	}
	return out
}

func cfMissing[S any](store sim.Store[S], id string) bool {
	_, ok := store.Get(id)
	return id != "" && !ok
}

// cfDanglingReference names the first resource a distribution configuration
// references that does not exist; CloudFront refuses such a configuration
// instead of storing it.
func cfDanglingReference(c *CFDistributionConfig) *cfRefusal {
	targets := map[string]bool{}
	for _, o := range c.Origins.Items {
		targets[o.Id] = true
		if cfMissing(cfOriginAccessControls, o.OriginAccessControlId) {
			return &cfRefusal{http.StatusBadRequest, "InvalidOriginAccessControl", "The origin access control is not valid."}
		}
		if o.S3OriginConfig != nil && o.S3OriginConfig.OriginAccessIdentity != "" {
			oai, ok := strings.CutPrefix(o.S3OriginConfig.OriginAccessIdentity, cfOAIOriginPrefix)
			if _, exists := cfOAIs.Get(oai); !ok || !exists {
				return &cfRefusal{http.StatusBadRequest, "InvalidOriginAccessIdentity", "The origin access identity is not valid or doesn't exist."}
			}
		}
	}
	if c.OriginGroups != nil {
		for _, g := range c.OriginGroups.Items {
			targets[g.Id] = true
			if g.Members == nil {
				continue
			}
			for _, m := range g.Members.Items {
				if !slices.ContainsFunc(c.Origins.Items, func(o CFOrigin) bool { return o.Id == m.OriginId }) {
					return &cfRefusal{http.StatusNotFound, "NoSuchOrigin", "No origin exists with the specified Origin Id."}
				}
			}
		}
	}
	for _, b := range cfConfigBehaviors(c) {
		switch {
		case !targets[b.TargetOriginId]:
			return &cfRefusal{http.StatusNotFound, "NoSuchOrigin", "No origin exists with the specified Origin Id."}
		case cfMissing(cfCachePolicies, b.CachePolicyId):
			return &cfRefusal{http.StatusNotFound, "NoSuchCachePolicy", "The cache policy does not exist."}
		case cfMissing(cfOriginRequestPolicies, b.OriginRequestPolicyId):
			return &cfRefusal{http.StatusNotFound, "NoSuchOriginRequestPolicy", "The origin request policy does not exist."}
		case cfMissing(cfResponseHeadersPolicies, b.ResponseHeadersPolicyId):
			return &cfRefusal{http.StatusNotFound, "NoSuchResponseHeadersPolicy", "The response headers policy does not exist."}
		case cfMissing(cfFLEConfigs, b.FieldLevelEncryptionId):
			return &cfRefusal{http.StatusNotFound, "NoSuchFieldLevelEncryptionConfig", "The specified configuration for field-level encryption doesn't exist."}
		case b.RealtimeLogConfigArn != "" && !slices.ContainsFunc(cfRealtimeLogConfigs.List(), func(r CFRealtimeLogConfig) bool { return r.ARN == b.RealtimeLogConfigArn }):
			return &cfRefusal{http.StatusNotFound, "NoSuchRealtimeLogConfig", "The real-time log configuration does not exist."}
		}
		if b.TrustedKeyGroups != nil && slices.ContainsFunc(b.TrustedKeyGroups.Items, func(id string) bool { return cfMissing(cfKeyGroups, id) }) {
			return &cfRefusal{http.StatusBadRequest, "TrustedKeyGroupDoesNotExist", "The specified key group does not exist."}
		}
	}
	if cfMissing(cfContinuousDeploymentPolicy, c.ContinuousDeploymentPolicyId) {
		return &cfRefusal{http.StatusNotFound, "NoSuchContinuousDeploymentPolicy", "The continuous deployment policy doesn't exist."}
	}
	return nil
}
