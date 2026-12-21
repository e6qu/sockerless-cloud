package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// apigwCacheMaxCompressed is the largest response api-gateway-caching lets
// a stage cache hold, measured after compression.
const apigwCacheMaxCompressed = 1048576

type apigwCacheEntry struct {
	response gateway.Response
	expires  time.Time
}

// apigwStageCaches holds each stage's cache cluster contents, by stage key
// and then cache key.
var (
	apigwStageCachesMu sync.Mutex
	apigwStageCaches   = map[string]map[string]apigwCacheEntry{}
)

// apigwFlushStageCache empties a stage's cache cluster.
func apigwFlushStageCache(stageKey string) {
	apigwStageCachesMu.Lock()
	delete(apigwStageCaches, stageKey)
	apigwStageCachesMu.Unlock()
}

// apigwCacheSetting is the method setting that decides whether the stage's
// cache answers a method: the method's own entry, else the stage default,
// which api-gateway-caching enables for GET methods only.
func apigwCacheSetting(x *apigwExecution) (APIGWMethodSetting, bool) {
	if !x.cacheReady {
		return APIGWMethodSetting{}, false
	}
	own := strings.Trim(x.resourcePath, "/") + "/" + x.httpMethod
	for key, m := range x.settings {
		if apigwMethodSettingPath(key) == own {
			return m, m.CachingEnabled && m.CacheTtlInSeconds > 0
		}
	}
	m, ok := x.settings["*/*"]
	return m, ok && m.CachingEnabled && m.CacheTtlInSeconds > 0 && x.httpMethod == http.MethodGet
}

// apigwCacheKey indexes a response by its method and the values of the
// integration's cache key parameters, an absent value included.
func apigwCacheKey(x *apigwExecution) string {
	var b strings.Builder
	b.WriteString(x.httpMethod + " " + x.resourcePath)
	in := x.method.MethodIntegration
	for _, p := range in.CacheKeyParameters {
		var v string
		var ok bool
		if strings.HasPrefix(p, "integration.request.") {
			if source, mapped := in.RequestParameters[p]; mapped {
				v, ok = apigwMappingValue(x, source)
			}
		} else {
			v, ok = apigwMethodRequestValue(x, p)
		}
		b.WriteString("\n" + url.QueryEscape(p))
		if ok {
			b.WriteString("=" + url.QueryEscape(v))
		}
	}
	return b.String()
}

// apigwCacheLookup answers the method from the stage cache when the cache
// holds a live entry for the request, before the integration is called. A
// client's Cache-Control: max-age=0 reloads the entry instead, subject to the
// method's requireAuthorizationForCacheControl. A miss leaves x.cacheKey set
// for apigwCacheStore.
func apigwCacheLookup(r *http.Request, x *apigwExecution) error {
	setting, ok := apigwCacheSetting(x)
	if !ok {
		return nil
	}
	reload := apigwCacheControlMaxAgeZero(x.header)
	if reload && setting.RequireAuthorizationForCacheControl && !apigwMayInvalidateCache(r, x) {
		switch setting.UnauthorizedCacheControlHeaderStrategy {
		case "FAIL_WITH_403":
			return &gateway.Refusal{Kind: "DEFAULT_4XX", Status: http.StatusForbidden, Message: "Unauthorized"}
		case "SUCCEED_WITH_RESPONSE_HEADER":
			x.cacheControlIgnored = true
		}
		reload = false
	}
	key := apigwCacheKey(x)
	now := time.Now()
	if !reload {
		apigwStageCachesMu.Lock()
		entry, hit := apigwStageCaches[apigwStageKey(x.api.Id, x.stage)][key]
		apigwStageCachesMu.Unlock()
		if hit && now.Before(entry.expires) {
			x.response, x.cacheHit = entry.response, true
			x.logf("Method response served from the stage cache")
			return nil
		}
	}
	x.cacheKey, x.cacheExpires = key, now.Add(time.Duration(setting.CacheTtlInSeconds)*time.Second)
	return nil
}

// apigwCacheStore caches the method response a cache miss produced.
func apigwCacheStore(x *apigwExecution) {
	if x.cacheKey == "" || !apigwCacheable(x.response) {
		return
	}
	stageKey := apigwStageKey(x.api.Id, x.stage)
	apigwStageCachesMu.Lock()
	defer apigwStageCachesMu.Unlock()
	if apigwStageCaches[stageKey] == nil {
		apigwStageCaches[stageKey] = map[string]apigwCacheEntry{}
	}
	apigwStageCaches[stageKey][x.cacheKey] = apigwCacheEntry{response: x.response, expires: x.cacheExpires}
}

func apigwCacheControlMaxAgeZero(h http.Header) bool {
	for _, v := range h.Values("Cache-Control") {
		for _, directive := range strings.Split(v, ",") {
			if strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(directive), " ", ""), "max-age=0") {
				return true
			}
		}
	}
	return false
}

// apigwMayInvalidateCache reports whether the request's signer holds
// execute-api:InvalidateCache on the method.
func apigwMayInvalidateCache(r *http.Request, x *apigwExecution) bool {
	if x.caller.accessKeyID == "" {
		return false
	}
	if result, err := sigv4Verify(r, x.body); err != nil || result != sigv4Verified {
		return false
	}
	_, allowed, _ := iamAuthorizeDenial(r, "execute-api:InvalidateCache", x.methodARN(), nil)
	return allowed
}

// apigwCacheable reports whether a response fits the cache once compressed.
func apigwCacheable(resp gateway.Response) bool {
	if len(resp.Body) <= apigwCacheMaxCompressed {
		return true
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(resp.Body); err != nil {
		return false
	}
	if err := zw.Close(); err != nil {
		return false
	}
	return buf.Len() <= apigwCacheMaxCompressed
}

// apigwCacheControlWarning is the warning api-gateway-caching's
// SUCCEED_WITH_RESPONSE_HEADER adds, in RFC 9111's miscellaneous-warning form.
const apigwCacheControlWarning = `199 - "Cache-Control header ignored: the caller may not invalidate the cache"`
