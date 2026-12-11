package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// Parameter Store holds a parameter's value to its tier and runs the policies
// of an advanced parameter (ssm-parameter-tiers.md.gz,
// ssm-parameter-policies.md.gz): Expiration deletes the parameter at its
// timestamp, ExpirationNotification announces the expiration ahead of it, and
// NoChangeNotification announces a parameter left unmodified for a period.
// Each announcement is a "Parameter Store Policy Action" event on the default
// event bus (ssm-parameter-events.md.gz).

const (
	ssmTierStandard     = "Standard"
	ssmTierAdvanced     = "Advanced"
	ssmTierIntelligent  = "Intelligent-Tiering"
	ssmStandardMaxBytes = 4 * 1024
	ssmAdvancedMaxBytes = 8 * 1024
	ssmMaxPolicies      = 10

	ssmPolicyExpiration             = "Expiration"
	ssmPolicyExpirationNotification = "ExpirationNotification"
	ssmPolicyNoChangeNotification   = "NoChangeNotification"

	ssmPolicyPending  = "Pending"
	ssmPolicyFinished = "Finished"
)

// SSMParameterPolicy is one policy of a parameter as DescribeParameters and
// GetParameterHistory report it: its JSON text, its type and its status.
type SSMParameterPolicy struct {
	PolicyText   string `json:"PolicyText"`
	PolicyType   string `json:"PolicyType"`
	PolicyStatus string `json:"PolicyStatus"`
}

type ssmPolicyDocument struct {
	Type       string            `json:"Type"`
	Version    string            `json:"Version"`
	Attributes map[string]string `json:"Attributes"`
}

func (p SSMParameterPolicy) document() ssmPolicyDocument {
	var doc ssmPolicyDocument
	_ = json.Unmarshal([]byte(p.PolicyText), &doc)
	return doc
}

// ssmPolicyTimestampLayouts are ISO_INSTANT and ISO_OFFSET_DATE_TIME, whose
// offset may carry seconds (2019-11-01T22:13:48.87+10:30:00).
var ssmPolicyTimestampLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999-07:00:00"}

func ssmParsePolicyTimestamp(s string) (time.Time, bool) {
	for _, layout := range ssmPolicyTimestampLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ssmPolicyPeriod reads a notification's count of Days or Hours.
func ssmPolicyPeriod(attrs map[string]string, countKey string) (time.Duration, bool) {
	n, err := strconv.Atoi(attrs[countKey])
	if err != nil || n < 1 {
		return 0, false
	}
	switch attrs["Unit"] {
	case "Days":
		return time.Duration(n) * 24 * time.Hour, true
	case "Hours":
		return time.Duration(n) * time.Hour, true
	}
	return 0, false
}

// ssmParsePolicies reads PutParameter's Policies: a JSON array of policies, or
// [{}], which removes every policy. It answers the policies, each Pending,
// or the refusal.
func ssmParsePolicies(raw string) (policies []SSMParameterPolicy, code, message string) {
	var elems []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &elems); err != nil {
		return nil, "InvalidPolicyAttributeException", "The policies aren't a JSON array of parameter policies."
	}
	if len(elems) == 1 && bytes.Equal(bytes.Join(bytes.Fields(elems[0]), nil), []byte("{}")) {
		return []SSMParameterPolicy{}, "", ""
	}
	if len(elems) > ssmMaxPolicies {
		return nil, "PoliciesLimitExceededException", "You specified more than the maximum number of allowed policies for the parameter. The maximum is 10."
	}
	policies = make([]SSMParameterPolicy, 0, len(elems))
	for _, elem := range elems {
		var doc ssmPolicyDocument
		if err := json.Unmarshal(elem, &doc); err != nil {
			return nil, "InvalidPolicyAttributeException", "A policy attribute or its value is invalid."
		}
		switch doc.Type {
		case ssmPolicyExpiration:
			if _, ok := ssmParsePolicyTimestamp(doc.Attributes["Timestamp"]); !ok {
				return nil, "InvalidPolicyAttributeException", "A policy attribute or its value is invalid: Timestamp."
			}
		case ssmPolicyExpirationNotification:
			if _, ok := ssmPolicyPeriod(doc.Attributes, "Before"); !ok {
				return nil, "InvalidPolicyAttributeException", "A policy attribute or its value is invalid: Before, Unit."
			}
		case ssmPolicyNoChangeNotification:
			if _, ok := ssmPolicyPeriod(doc.Attributes, "After"); !ok {
				return nil, "InvalidPolicyAttributeException", "A policy attribute or its value is invalid: After, Unit."
			}
		default:
			return nil, "InvalidPolicyTypeException", "The policy type isn't supported. Parameter Store supports the following policy types: " +
				"Expiration, ExpirationNotification, and NoChangeNotification."
		}
		if doc.Type == ssmPolicyExpiration && slices.ContainsFunc(policies, func(p SSMParameterPolicy) bool { return p.PolicyType == ssmPolicyExpiration }) {
			return nil, "IncompatiblePolicyException", "There is a conflict in the policies specified for this parameter. " +
				"You can't, for example, specify two Expiration policies for a parameter. Review your policies, and try again."
		}
		var compact bytes.Buffer
		_ = json.Compact(&compact, elem)
		policies = append(policies, SSMParameterPolicy{PolicyText: compact.String(), PolicyType: doc.Type, PolicyStatus: ssmPolicyPending})
	}
	return policies, "", ""
}

// ssmPolicyDue answers when a pending policy of p acts.
func ssmPolicyDue(p SSMParameter, policy SSMParameterPolicy) (time.Time, bool) {
	if policy.PolicyStatus != ssmPolicyPending {
		return time.Time{}, false
	}
	doc := policy.document()
	switch doc.Type {
	case ssmPolicyExpiration:
		return ssmParsePolicyTimestamp(doc.Attributes["Timestamp"])
	case ssmPolicyExpirationNotification:
		expires, ok := ssmParameterExpiration(p)
		before, _ := ssmPolicyPeriod(doc.Attributes, "Before")
		return expires.Add(-before), ok
	case ssmPolicyNoChangeNotification:
		after, _ := ssmPolicyPeriod(doc.Attributes, "After")
		return time.Unix(0, int64(p.LastModifiedDate*float64(time.Second))).Add(after), true
	}
	return time.Time{}, false
}

func ssmParameterExpiration(p SSMParameter) (time.Time, bool) {
	for _, policy := range p.Policies {
		if policy.PolicyType == ssmPolicyExpiration {
			return ssmParsePolicyTimestamp(policy.document().Attributes["Timestamp"])
		}
	}
	return time.Time{}, false
}

// ssmPolicyActions holds, per parameter, the time its next pending policy acts.
var ssmPolicyActions *deadline.Queue

func registerSSMParameterPolicies(srv *sim.Server) {
	ssmPolicyActions = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "ssm_parameter_policy_actions"), ssmSettlePolicies)
	ssmPolicyActions.Start()
}

// ssmSchedulePolicies arms p's earliest pending policy, or drops its deadline
// when none is pending.
func ssmSchedulePolicies(p SSMParameter) {
	var next time.Time
	for _, policy := range p.Policies {
		if due, ok := ssmPolicyDue(p, policy); ok && (next.IsZero() || due.Before(next)) {
			next = due
		}
	}
	if next.IsZero() {
		ssmPolicyActions.Cancel(p.Name)
		return
	}
	ssmPolicyActions.Schedule(p.Name, next)
}

// ssmSettlePolicies acts on every policy of a parameter that has come due: an
// expiration deletes the parameter, and a notification marks itself Finished.
func ssmSettlePolicies(name string, _ time.Time) {
	now := time.Now()
	var acted []string
	expired := false
	var settled SSMParameter
	ok := ssmParams.Update(name, func(p *SSMParameter) {
		for i, policy := range p.Policies {
			due, pending := ssmPolicyDue(*p, policy)
			if !pending || due.After(now) {
				continue
			}
			acted = append(acted, policy.PolicyType)
			if policy.PolicyType == ssmPolicyExpiration {
				expired = true
			}
			p.Policies[i].PolicyStatus = ssmPolicyFinished
		}
		settled = *p
	})
	if !ok {
		return
	}
	ssmParamVersions.Update(name, func(rows *[]SSMParameterVersionRow) {
		if n := len(*rows); n > 0 && (*rows)[n-1].Version == settled.Version {
			(*rows)[n-1].Policies = slices.Clone(settled.Policies)
		}
	})
	if expired {
		ssmRemoveParameter(name)
	}
	for _, policyType := range acted {
		ssmPutPolicyActionEvent(settled, policyType)
	}
	if !expired {
		ssmSchedulePolicies(settled)
	}
}

// ssmRemoveParameter deletes a parameter with its versions, tags and pending
// policies.
func ssmRemoveParameter(name string) {
	ssmParams.Delete(name)
	ssmParamVersions.Delete(name)
	ssmResourceTags.Delete(ssmTagKey("Parameter", name))
	ssmPolicyActions.Cancel(name)
}

// ssmSettleTier sets the tier p takes and holds its value and policies to it.
// A request without a tier creates a parameter in the account's default tier
// and leaves an existing parameter in its own; Intelligent-Tiering takes the
// advanced tier only for a value over 4 KB or a policy. No parameter returns
// from the advanced tier to the standard.
func ssmSettleTier(p *SSMParameter, existing SSMParameter, exists bool) (code, message string) {
	tier := p.Tier
	defaultTier := ssmEffectiveServiceSetting("/ssm/parameter-store/default-parameter-tier").SettingValue
	if tier == "" {
		tier = defaultTier
		if exists && defaultTier != ssmTierIntelligent {
			tier = existing.Tier
		}
	}
	switch tier {
	case ssmTierStandard, ssmTierAdvanced:
	case ssmTierIntelligent:
		tier = ssmTierStandard
		if len(p.Value) > ssmStandardMaxBytes || len(p.Policies) > 0 || (exists && existing.Tier == ssmTierAdvanced) {
			tier = ssmTierAdvanced
		}
	default:
		return "ValidationException", fmt.Sprintf("1 validation error detected: Value '%s' at 'tier' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [Standard, Advanced, Intelligent-Tiering]", p.Tier)
	}
	if exists && existing.Tier == ssmTierAdvanced && tier == ssmTierStandard {
		return "ValidationException", "This parameter uses the advanced-parameter tier. You can't downgrade a parameter from the " +
			"advanced-parameter tier to the standard-parameter tier. If necessary, you can delete the advanced parameter and recreate it as a standard parameter."
	}
	limit := ssmAdvancedMaxBytes
	if tier == ssmTierStandard {
		limit = ssmStandardMaxBytes
		if len(p.Policies) > 0 {
			return "ValidationException", "Parameter policies are available for parameters that use the advanced parameters tier. " +
				"To assign policies, use the advanced-parameter tier."
		}
	}
	if len(p.Value) > limit {
		return "ValidationException", fmt.Sprintf("%s tier parameters support a maximum parameter value of %d characters. "+
			"To create a larger parameter value, upgrade the parameter to use the advanced-parameter tier.", tier, limit)
	}
	p.Tier = tier
	return "", ""
}

// ssmValueRefusal holds a value to the PutParameter reference: no parameter
// referenced or nested in another's value, so no {{…}} or {{ssm:…}}.
func ssmValueRefusal(value string) (code, message string) {
	if open := strings.Index(value, "{{"); open >= 0 && strings.Contains(value[open+2:], "}}") {
		return "ValidationException", "Parameters can't be referenced or nested in the values of other parameters. " +
			"You can't include values wrapped in double brackets {{}} or {{ssm:parameter-name}} in a parameter value."
	}
	return "", ""
}

// ssmPutParameterChangeEvent announces a parameter's creation, update,
// deletion or labelling in the shape of ssm-event-examples.md.gz.
func ssmPutParameterChangeEvent(operation string, p SSMParameter) {
	detail := map[string]any{"operation": operation, "name": p.Name, "type": p.Type}
	if p.Description != "" {
		detail["description"] = p.Description
	}
	if body, err := json.Marshal(detail); err == nil {
		ebPutServiceEvent("aws.ssm", "Parameter Store Change", string(body), []string{p.ARN})
	}
}

func ssmPutPolicyActionEvent(p SSMParameter, policyType string) {
	detail := map[string]any{"parameter-name": p.Name, "policy-type": policyType}
	if body, err := json.Marshal(detail); err == nil {
		ebPutServiceEvent("aws.ssm", "Parameter Store Policy Action", string(body), []string{p.ARN})
	}
}

// ssmRearmPolicies carries a parameter's policies onto its next version. The
// update resets LastModifiedDate, so each NoChangeNotification waits its
// period again.
func ssmRearmPolicies(policies []SSMParameterPolicy) []SSMParameterPolicy {
	out := slices.Clone(policies)
	for i := range out {
		if out[i].PolicyType == ssmPolicyNoChangeNotification {
			out[i].PolicyStatus = ssmPolicyPending
		}
	}
	return out
}

func ssmPoliciesWire(policies []SSMParameterPolicy) []SSMParameterPolicy {
	if policies == nil {
		return []SSMParameterPolicy{}
	}
	return policies
}
