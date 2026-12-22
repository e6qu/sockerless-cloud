package main

import (
	"crypto/tls"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
)

// apigwPolicyHandshakes are the TLS versions and TLS 1.2 and earlier cipher
// suites of each security policy the Supported security policies page lists
// for Regional and private APIs and custom domain names, by OpenSSL name.
var apigwPolicyHandshakes = map[string]struct {
	min, max uint16
	ciphers  []string
}{
	"SecurityPolicy_TLS13_1_3_2025_09":      {tls.VersionTLS13, tls.VersionTLS13, nil},
	"SecurityPolicy_TLS13_1_3_FIPS_2025_09": {tls.VersionTLS13, tls.VersionTLS13, nil},
	"SecurityPolicy_TLS13_1_2_FIPS_PFS_PQ_2025_09": {tls.VersionTLS12, tls.VersionTLS13, []string{
		"ECDHE-ECDSA-AES128-GCM-SHA256", "ECDHE-RSA-AES128-GCM-SHA256", "ECDHE-ECDSA-AES256-GCM-SHA384", "ECDHE-RSA-AES256-GCM-SHA384"}},
	"SecurityPolicy_TLS13_1_2_PFS_PQ_2025_09": {tls.VersionTLS12, tls.VersionTLS13, []string{
		"ECDHE-ECDSA-AES128-GCM-SHA256", "ECDHE-RSA-AES128-GCM-SHA256", "ECDHE-ECDSA-AES256-GCM-SHA384", "ECDHE-RSA-AES256-GCM-SHA384"}},
	"SecurityPolicy_TLS13_1_2_PQ_2025_09": {tls.VersionTLS12, tls.VersionTLS13, apigwTLS12Ciphers},
	"SecurityPolicy_TLS13_1_2_2021_06":    {tls.VersionTLS12, tls.VersionTLS13, apigwTLS12Ciphers},
	"TLS_1_2":                             {tls.VersionTLS12, tls.VersionTLS13, apigwTLS12Ciphers},
	"TLS_1_0": {tls.VersionTLS10, tls.VersionTLS13, []string{
		"ECDHE-ECDSA-AES128-GCM-SHA256", "ECDHE-RSA-AES128-GCM-SHA256", "ECDHE-ECDSA-AES128-SHA256", "ECDHE-RSA-AES128-SHA256",
		"ECDHE-ECDSA-AES128-SHA", "ECDHE-RSA-AES128-SHA", "ECDHE-ECDSA-AES256-GCM-SHA384", "ECDHE-RSA-AES256-GCM-SHA384",
		"ECDHE-ECDSA-AES256-SHA384", "ECDHE-RSA-AES256-SHA384", "ECDHE-ECDSA-AES256-SHA", "ECDHE-RSA-AES256-SHA",
		"AES128-GCM-SHA256", "AES128-SHA256", "AES128-SHA", "AES256-GCM-SHA384", "AES256-SHA256", "AES256-SHA"}},
}

var apigwTLS12Ciphers = []string{
	"ECDHE-ECDSA-AES128-GCM-SHA256", "ECDHE-RSA-AES128-GCM-SHA256", "ECDHE-ECDSA-AES128-SHA256", "ECDHE-RSA-AES128-SHA256",
	"ECDHE-ECDSA-AES256-GCM-SHA384", "ECDHE-RSA-AES256-GCM-SHA384", "ECDHE-ECDSA-AES256-SHA384", "ECDHE-RSA-AES256-SHA384",
	"AES128-GCM-SHA256", "AES128-SHA256", "AES256-GCM-SHA384", "AES256-SHA256",
}

// apigwOpenSSLCiphers are the suites of those names crypto/tls implements,
// by the RFC names the page maps them to.
var apigwOpenSSLCiphers = map[string]uint16{
	"ECDHE-ECDSA-AES128-GCM-SHA256": tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	"ECDHE-RSA-AES128-GCM-SHA256":   tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	"ECDHE-ECDSA-AES128-SHA256":     tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256,
	"ECDHE-RSA-AES128-SHA256":       tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256,
	"ECDHE-ECDSA-AES128-SHA":        tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
	"ECDHE-RSA-AES128-SHA":          tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
	"ECDHE-ECDSA-AES256-GCM-SHA384": tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	"ECDHE-RSA-AES256-GCM-SHA384":   tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	"ECDHE-ECDSA-AES256-SHA":        tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
	"ECDHE-RSA-AES256-SHA":          tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
	"AES128-GCM-SHA256":             tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	"AES128-SHA256":                 tls.TLS_RSA_WITH_AES_128_CBC_SHA256,
	"AES128-SHA":                    tls.TLS_RSA_WITH_AES_128_CBC_SHA,
	"AES256-GCM-SHA384":             tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	"AES256-SHA":                    tls.TLS_RSA_WITH_AES_256_CBC_SHA,
}

// apigwPrivateHandshake is the handshake a private API or private custom
// domain name accepts under policy, "" being the TLS_1_2 both default to. A
// private API answers HTTP/2 as HTTP/1.1, so ALPN offers only HTTP/1.1.
func apigwPrivateHandshake(policy string) vpce.TLSPolicy {
	if policy == "" {
		policy = "TLS_1_2"
	}
	out := vpce.TLSPolicy{NextProtos: []string{"http/1.1"}}
	listed, ok := apigwPolicyHandshakes[policy]
	if !ok {
		// A policy the page does not list keeps the versions its name spells.
		out.MinVersion, out.MaxVersion = tls.VersionTLS12, tls.VersionTLS13
		if strings.HasPrefix(policy, "SecurityPolicy_TLS13_1_3") {
			out.MinVersion = tls.VersionTLS13
		}
		return out
	}
	out.MinVersion, out.MaxVersion = listed.min, listed.max
	for _, name := range listed.ciphers {
		if id, ok := apigwOpenSSLCiphers[name]; ok {
			out.CipherSuites = append(out.CipherSuites, id)
		}
	}
	return out
}
