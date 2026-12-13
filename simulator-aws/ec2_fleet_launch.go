package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim"
)

// An EC2 Fleet, a Spot Fleet, a Spot Instance request and a Scheduled Instance
// launch each instance as a RunInstances request built from the configuration
// they name, so the launch boots the same machine, refuses the same
// parameters and claims the same capacity as RunInstances.

// EC2FleetCandidate is one pool a fleet launches from: a launch template with
// one override and one subnet, or a Spot Fleet launch specification in one
// subnet.
type EC2FleetCandidate struct {
	Params           map[string]string
	Tags             []EC2Tag
	WeightedCapacity float64
	// WeightStated records whether the request named the weight, which only
	// then echoes back.
	WeightStated bool
	Priority     *float64
	// Config indexes the request's launch template configurations or launch
	// specifications; Override indexes the configuration's overrides, or is -1.
	Config   int
	Override int

	LaunchTemplateId   string
	LaunchTemplateName string
	// NamedByID records whether the request named the launch template by ID
	// rather than by name; the echo names it the same way.
	NamedByID        bool
	Version          string
	InstanceType     string
	SubnetId         string
	AvailabilityZone string
	ImageId          string
	MaxPrice         string
}

type EC2FleetMember struct {
	InstanceId            string
	Candidate             int
	Lifecycle             string
	SpotInstanceRequestId string
	InstanceType          string
	WeightedCapacity      float64
}

type EC2FleetError struct {
	Candidate int
	Lifecycle string
	Code      string
	Message   string
}

// EC2FleetEvent carries the Spot Fleet event type names (instanceChange,
// fleetRequestChange, error); EC2 Fleet history renames them.
type EC2FleetEvent struct {
	Timestamp   string
	Type        string
	SubType     string
	InstanceId  string
	Description string
}

const (
	ec2LifecycleOnDemand = "on-demand"
	ec2LifecycleSpot     = "spot"

	ec2EventInstanceChange = "instanceChange"
	ec2EventFleetChange    = "fleetRequestChange"
	ec2EventError          = "error"
)

// ec2FleetMu serializes fleet fills, so a ModifyFleet cannot launch against a
// capacity count another fill is changing.
var ec2FleetMu sync.Mutex

type ec2SpotLaunch struct {
	MaxPrice                     string
	SpotInstanceType             string
	InstanceInterruptionBehavior string
}

// ec2LaunchOne launches one instance through RunInstances and answers the EC2
// error a refused launch carries.
func ec2LaunchOne(ctx context.Context, params map[string]string, tags []EC2Tag, spot *ec2SpotLaunch) (EC2Instance, *awsCallError) {
	form := url.Values{}
	set := func(k, v string) {
		if v != "" {
			form.Set(k, v)
		}
	}
	for k, v := range params {
		set(k, v)
	}
	form.Set("MinCount", "1")
	form.Set("MaxCount", "1")
	if len(tags) > 0 {
		form.Set("TagSpecification.1.ResourceType", "instance")
		for i, t := range tags {
			form.Set(fmt.Sprintf("TagSpecification.1.Tag.%d.Key", i+1), t.Key)
			form.Set(fmt.Sprintf("TagSpecification.1.Tag.%d.Value", i+1), t.Value)
		}
	}
	if spot != nil {
		form.Set("InstanceMarketOptions.MarketType", "spot")
		set("InstanceMarketOptions.SpotOptions.MaxPrice", spot.MaxPrice)
		set("InstanceMarketOptions.SpotOptions.SpotInstanceType", spot.SpotInstanceType)
		set("InstanceMarketOptions.SpotOptions.InstanceInterruptionBehavior", spot.InstanceInterruptionBehavior)
	}
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, "/", nil)
	if err != nil {
		return EC2Instance{}, &awsCallError{Status: http.StatusInternalServerError, Code: "InternalError", Message: err.Error()}
	}
	req.Form = form
	answer := &sim.CallResponse{}
	tok, ok := runInstances(answer, req)
	if !ok {
		return EC2Instance{}, ec2ParseErrorResponse(answer)
	}
	return tok.LaunchInstances[0], nil
}

func ec2ParseErrorResponse(answer *sim.CallResponse) *awsCallError {
	var envelope struct {
		Errors []struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Errors>Error"`
	}
	if err := xml.Unmarshal(answer.Body.Bytes(), &envelope); err != nil || len(envelope.Errors) == 0 {
		return &awsCallError{Status: http.StatusInternalServerError, Code: "InternalError", Message: answer.Body.String()}
	}
	return &awsCallError{Status: answer.StatusCode, Code: envelope.Errors[0].Code, Message: envelope.Errors[0].Message}
}

// ec2IsCapacityError reports whether a refused launch lacked capacity rather
// than carrying a bad parameter.
func ec2IsCapacityError(code string) bool {
	switch code {
	case "InsufficientInstanceCapacity", "InsufficientHostCapacity", "InsufficientFreeAddressesInSubnet",
		"InsufficientCapacityOnHost", "InsufficientReservedInstanceCapacity":
		return true
	}
	return false
}

// ec2FleetOrder lists the candidates in the order a fleet tries them: by
// priority, lower first and unprioritized last, else as the request lists
// them.
func ec2FleetOrder(candidates []EC2FleetCandidate) []int {
	order := make([]int, len(candidates))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, pb := candidates[order[a]].Priority, candidates[order[b]].Priority
		switch {
		case pa == nil:
			return false
		case pb == nil:
			return true
		default:
			return *pa < *pb
		}
	})
	return order
}

// ec2FleetFill launches toward a fleet's targets.
type ec2FleetFill struct {
	ctx        context.Context
	candidates []EC2FleetCandidate
	tags       []EC2Tag
	systemTags []EC2Tag
	spot       ec2SpotLaunch
	members    []EC2FleetMember
	errors     []EC2FleetError
	events     []EC2FleetEvent
}

// run launches instances of lifecycle until their weighted capacity reaches
// target, moving past each candidate a launch refuses, and reports whether the
// target was met.
func (f *ec2FleetFill) run(lifecycle string, target float64) bool {
	refused := map[int]bool{}
	order := ec2FleetOrder(f.candidates)
	for held := ec2FleetFulfilled(f.members, lifecycle); held < target; {
		launched := false
		for _, ci := range order {
			if refused[ci] {
				continue
			}
			c := f.candidates[ci]
			var spot *ec2SpotLaunch
			if lifecycle == ec2LifecycleSpot {
				spot = &ec2SpotLaunch{
					MaxPrice:                     firstNonEmpty(c.MaxPrice, f.spot.MaxPrice),
					SpotInstanceType:             "one-time",
					InstanceInterruptionBehavior: f.spot.InstanceInterruptionBehavior,
				}
			}
			inst, refusal := ec2LaunchOne(f.ctx, c.Params, append(slices.Clone(f.tags), c.Tags...), spot)
			now := ec2NowMilli()
			if refusal != nil {
				refused[ci] = true
				f.errors = append(f.errors, EC2FleetError{Candidate: ci, Lifecycle: lifecycle, Code: refusal.Code, Message: refusal.Message})
				f.events = append(f.events, EC2FleetEvent{Timestamp: now, Type: ec2EventError, SubType: refusal.Code, Description: refusal.Message})
				continue
			}
			if len(f.systemTags) > 0 {
				ec2Instances.Update(inst.InstanceId, func(held *EC2Instance) { held.Tags = append(held.Tags, f.systemTags...) })
			}
			f.members = append(f.members, EC2FleetMember{
				InstanceId: inst.InstanceId, Candidate: ci, Lifecycle: lifecycle,
				SpotInstanceRequestId: inst.SpotInstanceRequestId, InstanceType: inst.InstanceType,
				WeightedCapacity: c.WeightedCapacity,
			})
			f.events = append(f.events, EC2FleetEvent{Timestamp: now, Type: ec2EventInstanceChange, SubType: "launched", InstanceId: inst.InstanceId})
			held += c.WeightedCapacity
			launched = true
			break
		}
		if !launched {
			return false
		}
	}
	return true
}

// shrink terminates the newest instances of lifecycle while the capacity
// without each still reaches target.
func (f *ec2FleetFill) shrink(lifecycle string, target float64) {
	var excess []string
	held := ec2FleetFulfilled(f.members, lifecycle)
	for i := len(f.members) - 1; i >= 0 && held > target; i-- {
		m := f.members[i]
		if m.Lifecycle != lifecycle || !ec2FleetMemberActive(m) || held-m.WeightedCapacity < target {
			continue
		}
		held -= m.WeightedCapacity
		excess = append(excess, m.InstanceId)
		f.events = append(f.events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventInstanceChange, SubType: "terminated", InstanceId: m.InstanceId})
	}
	ec2TerminateFleetInstances(f.ctx, excess)
}

// ec2FleetTargets splits a total target into On-Demand and Spot targets: the
// stated ones, and the remainder in the default capacity type.
func ec2FleetTargets(total, onDemand, spot int, defaultType string) (onDemandTarget, spotTarget float64) {
	rest := max(total-onDemand-spot, 0)
	if defaultType == ec2LifecycleSpot {
		return float64(onDemand), float64(spot + rest)
	}
	return float64(onDemand + rest), float64(spot)
}

func ec2FleetMemberActive(m EC2FleetMember) bool {
	inst, ok := ec2Instances.Get(m.InstanceId)
	return ok && (inst.State == "pending" || inst.State == "running")
}

func ec2FleetFulfilled(members []EC2FleetMember, lifecycle string) float64 {
	var total float64
	for _, m := range members {
		if (lifecycle == "" || m.Lifecycle == lifecycle) && ec2FleetMemberActive(m) {
			total += m.WeightedCapacity
		}
	}
	return total
}

func ec2FleetMemberIDs(members []EC2FleetMember) []string {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.InstanceId)
	}
	return ids
}

func ec2ActiveInstancesXML(members []EC2FleetMember) string {
	var items strings.Builder
	for _, m := range members {
		if !ec2FleetMemberActive(m) {
			continue
		}
		fmt.Fprintf(&items, "<item><instanceId>%s</instanceId><instanceType>%s</instanceType>", m.InstanceId, m.InstanceType)
		if m.SpotInstanceRequestId != "" {
			fmt.Fprintf(&items, "<spotInstanceRequestId>%s</spotInstanceRequestId>", m.SpotInstanceRequestId)
		}
		items.WriteString("<instanceHealth>healthy</instanceHealth></item>")
	}
	return "<activeInstanceSet>" + items.String() + "</activeInstanceSet>"
}

// ec2FleetHistoryXML lists the events stamped at or after since, renaming the
// event types through rename.
func ec2FleetHistoryXML(events []EC2FleetEvent, since string, rename map[string]string) string {
	var records strings.Builder
	for _, e := range events {
		if e.Timestamp < since {
			continue
		}
		eventType := e.Type
		if renamed, ok := rename[e.Type]; ok {
			eventType = renamed
		}
		fmt.Fprintf(&records, "<item><timestamp>%s</timestamp><eventType>%s</eventType><eventInformation>", e.Timestamp, eventType)
		if e.SubType != "" {
			fmt.Fprintf(&records, "<eventSubType>%s</eventSubType>", xmlEscape(e.SubType))
		}
		if e.InstanceId != "" {
			fmt.Fprintf(&records, "<instanceId>%s</instanceId>", e.InstanceId)
		}
		if e.Description != "" {
			fmt.Fprintf(&records, "<eventDescription>%s</eventDescription>", xmlEscape(e.Description))
		}
		records.WriteString("</eventInformation></item>")
	}
	return "<historyRecordSet>" + records.String() + "</historyRecordSet>"
}

// ec2HistoryStart reads the StartTime a history read requires, in the format
// the events carry.
func ec2HistoryStart(w http.ResponseWriter, r *http.Request) (string, bool) {
	v := r.FormValue("StartTime")
	if v == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter StartTime", http.StatusBadRequest)
		return "", false
	}
	t, ok := ec2ParseInstant(v)
	if !ok {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter StartTime is invalid.", v), http.StatusBadRequest)
		return "", false
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z"), true
}

func ec2WriteFleetHistory(w http.ResponseWriter, action, idElem, id, since string, events []EC2FleetEvent, rename map[string]string) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<%sResponse %s><requestId>%s</requestId><%s>%s</%s><startTime>%s</startTime><lastEvaluatedTime>%s</lastEvaluatedTime>%s</%sResponse>`,
		action, ec2Xmlns(), sim.NewUUID(), idElem, id, idElem, since, ec2NowMilli(), ec2FleetHistoryXML(events, since, rename), action)
}

// ec2FleetLaunchTemplateCandidates reads the launch template configurations
// under prefix, one candidate per override and subnet. priceKey names the
// override's maximum price member: MaxPrice for EC2 Fleet, SpotPrice for Spot
// Fleet.
func ec2FleetLaunchTemplateCandidates(r *http.Request, prefix, priceKey string) ([]EC2FleetCandidate, *awsCallError) {
	var candidates []EC2FleetCandidate
	for i := 1; ec2HasFormPrefix(r, fmt.Sprintf("%s.%d", prefix, i)); i++ {
		base := fmt.Sprintf("%s.%d", prefix, i)
		spec := base + ".LaunchTemplateSpecification"
		id, name, version := r.FormValue(spec+".LaunchTemplateId"), r.FormValue(spec+".LaunchTemplateName"), r.FormValue(spec+".Version")
		if id == "" && name == "" {
			return nil, &awsCallError{Status: http.StatusBadRequest, Code: "MissingParameter", Message: fmt.Sprintf("The request must contain the parameter %s.LaunchTemplateId or %s.LaunchTemplateName", spec, spec)}
		}
		if version == "" {
			return nil, &awsCallError{Status: http.StatusBadRequest, Code: "MissingParameter", Message: fmt.Sprintf("The request must contain the parameter %s.Version", spec)}
		}
		lt, _, problem := ec2ResolveLaunchTemplate(id, name, version)
		if problem != nil {
			return nil, problem
		}
		template := EC2FleetCandidate{
			Config: i - 1, Override: -1, WeightedCapacity: 1,
			LaunchTemplateId: lt.LaunchTemplateId, LaunchTemplateName: lt.LaunchTemplateName, NamedByID: id != "", Version: version,
		}
		if !ec2HasFormPrefix(r, base+".Overrides.1") {
			c, problem := ec2FleetCandidateParams(template, "")
			if problem != nil {
				return nil, problem
			}
			candidates = append(candidates, c)
			continue
		}
		for j := 1; ec2HasFormPrefix(r, fmt.Sprintf("%s.Overrides.%d", base, j)); j++ {
			o := fmt.Sprintf("%s.Overrides.%d.", base, j)
			c := template
			c.Override = j - 1
			c.InstanceType = r.FormValue(o + "InstanceType")
			c.ImageId = r.FormValue(o + "ImageId")
			c.AvailabilityZone = r.FormValue(o + "AvailabilityZone")
			c.MaxPrice = r.FormValue(o + priceKey)
			c.WeightedCapacity, c.WeightStated = ec2ParseWeight(r.FormValue(o + "WeightedCapacity"))
			if v := r.FormValue(o + "Priority"); v != "" {
				p, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return nil, &awsCallError{Status: http.StatusBadRequest, Code: "InvalidParameterValue", Message: fmt.Sprintf("Value (%s) for parameter %sPriority is invalid.", v, o)}
				}
				c.Priority = &p
			}
			for _, subnet := range ec2SubnetList(r.FormValue(o + "SubnetId")) {
				candidate, problem := ec2FleetCandidateParams(c, subnet)
				if problem != nil {
					return nil, problem
				}
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates, nil
}

// ec2SpotFleetSpecCandidates reads a Spot Fleet's launch specifications, one
// candidate per specification and subnet.
func ec2SpotFleetSpecCandidates(r *http.Request, prefix string) ([]EC2FleetCandidate, *awsCallError) {
	var candidates []EC2FleetCandidate
	for i := 1; ec2HasFormPrefix(r, fmt.Sprintf("%s.%d", prefix, i)); i++ {
		s := fmt.Sprintf("%s.%d.", prefix, i)
		weight, stated := ec2ParseWeight(r.FormValue(s + "WeightedCapacity"))
		c := EC2FleetCandidate{
			Config: i - 1, Override: -1, WeightedCapacity: weight, WeightStated: stated,
			InstanceType:     r.FormValue(s + "InstanceType"),
			ImageId:          r.FormValue(s + "ImageId"),
			AvailabilityZone: r.FormValue(s + "Placement.AvailabilityZone"),
			MaxPrice:         r.FormValue(s + "SpotPrice"),
			Params: map[string]string{
				"KeyName":                 r.FormValue(s + "KeyName"),
				"UserData":                r.FormValue(s + "UserData"),
				"EbsOptimized":            r.FormValue(s + "EbsOptimized"),
				"Monitoring.Enabled":      r.FormValue(s + "Monitoring.Enabled"),
				"IamInstanceProfile.Arn":  r.FormValue(s + "IamInstanceProfile.Arn"),
				"IamInstanceProfile.Name": r.FormValue(s + "IamInstanceProfile.Name"),
			},
		}
		for k := 1; ; k++ {
			group := r.FormValue(fmt.Sprintf("%sGroupSet.%d.GroupId", s, k))
			if group == "" {
				break
			}
			c.Params[fmt.Sprintf("SecurityGroupId.%d", k)] = group
		}
		c.Tags = ec2TagSpecsFor(r, s+"TagSpecificationSet", "instance")
		for _, subnet := range ec2SubnetList(r.FormValue(s + "SubnetId")) {
			candidate, problem := ec2FleetCandidateParams(c, subnet)
			if problem != nil {
				return nil, problem
			}
			candidates = append(candidates, candidate)
		}
	}
	return candidates, nil
}

// ec2FleetCandidateParams fills a candidate's RunInstances parameters for one
// subnet, or for the default subnet of its Availability Zone.
func ec2FleetCandidateParams(c EC2FleetCandidate, subnet string) (EC2FleetCandidate, *awsCallError) {
	params := map[string]string{}
	for k, v := range c.Params {
		params[k] = v
	}
	if subnet == "" && c.AvailabilityZone != "" {
		subnet = ec2DefaultSubnetInZone(c.AvailabilityZone)
		if subnet == "" {
			return c, &awsCallError{Status: http.StatusBadRequest, Code: "InvalidParameterValue", Message: fmt.Sprintf("Invalid availability zone: [%s]", c.AvailabilityZone)}
		}
	}
	c.SubnetId = subnet
	if c.LaunchTemplateId != "" {
		params["LaunchTemplate.LaunchTemplateId"] = c.LaunchTemplateId
		params["LaunchTemplate.Version"] = c.Version
	}
	params["InstanceType"] = c.InstanceType
	params["ImageId"] = c.ImageId
	params["SubnetId"] = subnet
	c.Params = params
	return c, nil
}

func ec2DefaultSubnetInZone(zone string) string {
	for _, s := range ec2Subnets.List() {
		if v, ok := ec2Vpcs.Get(s.VpcId); ok && v.IsDefault && s.AvailabilityZone == zone && s.DefaultForAz {
			return s.SubnetId
		}
	}
	return ""
}

// ec2SubnetList splits a comma-separated subnet list; an empty list is the
// one entry "".
func ec2SubnetList(v string) []string {
	var subnets []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			subnets = append(subnets, s)
		}
	}
	if len(subnets) == 0 {
		return []string{""}
	}
	return subnets
}

// ec2ParseWeight reads a weighted capacity, 1 unless the request states one.
func ec2ParseWeight(v string) (float64, bool) {
	if w, err := strconv.ParseFloat(v, 64); err == nil && w > 0 {
		return w, true
	}
	return 1, false
}

// ec2FleetLaunchTemplateConfigsXML echoes the launch template configurations,
// each with the overrides its candidates carry.
func ec2FleetLaunchTemplateConfigsXML(candidates []EC2FleetCandidate, priceElem string) string {
	var b strings.Builder
	config, override := -1, -2
	for _, c := range candidates {
		if c.LaunchTemplateId == "" {
			continue
		}
		if c.Config != config {
			if config >= 0 {
				b.WriteString("</overrides></item>")
			}
			config, override = c.Config, -2
			fmt.Fprintf(&b, "<item>%s<overrides>", ec2FleetLaunchTemplateSpecXML(c))
		}
		if c.Override < 0 || c.Override == override {
			continue
		}
		override = c.Override
		fmt.Fprintf(&b, "<item>%s</item>", ec2FleetOverridesXML(candidates, c, priceElem))
	}
	if config >= 0 {
		b.WriteString("</overrides></item>")
	}
	return "<launchTemplateConfigs>" + b.String() + "</launchTemplateConfigs>"
}

func ec2FleetLaunchTemplateSpecXML(c EC2FleetCandidate) string {
	named := fmt.Sprintf("<launchTemplateName>%s</launchTemplateName>", xmlEscape(c.LaunchTemplateName))
	if c.NamedByID {
		named = fmt.Sprintf("<launchTemplateId>%s</launchTemplateId>", c.LaunchTemplateId)
	}
	return fmt.Sprintf("<launchTemplateSpecification>%s<version>%s</version></launchTemplateSpecification>", named, xmlEscape(c.Version))
}

// ec2FleetOverridesXML renders an override, joining the subnets its sibling
// candidates split out of one comma-separated list.
func ec2FleetOverridesXML(candidates []EC2FleetCandidate, c EC2FleetCandidate, priceElem string) string {
	var b strings.Builder
	if c.InstanceType != "" {
		fmt.Fprintf(&b, "<instanceType>%s</instanceType>", c.InstanceType)
	}
	if c.MaxPrice != "" {
		fmt.Fprintf(&b, "<%s>%s</%s>", priceElem, c.MaxPrice, priceElem)
	}
	if c.AvailabilityZone != "" {
		fmt.Fprintf(&b, "<availabilityZone>%s</availabilityZone>", c.AvailabilityZone)
	} else {
		var subnets []string
		for _, s := range candidates {
			if s.Config == c.Config && s.Override == c.Override && s.SubnetId != "" {
				subnets = append(subnets, s.SubnetId)
			}
		}
		if len(subnets) > 0 {
			fmt.Fprintf(&b, "<subnetId>%s</subnetId>", strings.Join(subnets, ","))
		}
	}
	if c.WeightStated {
		fmt.Fprintf(&b, "<weightedCapacity>%s</weightedCapacity>", ec2FloatStr(c.WeightedCapacity))
	}
	if c.Priority != nil {
		fmt.Fprintf(&b, "<priority>%s</priority>", ec2FloatStr(*c.Priority))
	}
	if c.ImageId != "" {
		fmt.Fprintf(&b, "<imageId>%s</imageId>", c.ImageId)
	}
	return b.String()
}

// ec2LaunchTemplateAndOverridesXML names the pool a fleet launch or error
// came from.
func ec2LaunchTemplateAndOverridesXML(c EC2FleetCandidate) string {
	overrides := ""
	if c.Override >= 0 {
		overrides = "<overrides>" + ec2FleetOverridesXML([]EC2FleetCandidate{c}, c, "maxPrice") + "</overrides>"
	}
	return "<launchTemplateAndOverrides>" + ec2FleetLaunchTemplateSpecXML(c) + overrides + "</launchTemplateAndOverrides>"
}

// ec2InstantFleetSetsXML renders an instant fleet's errorSet and
// fleetInstanceSet, grouping launches by pool and lifecycle.
func ec2InstantFleetSetsXML(candidates []EC2FleetCandidate, members []EC2FleetMember, errs []EC2FleetError) string {
	var errSet strings.Builder
	for _, e := range errs {
		fmt.Fprintf(&errSet, "<item>%s<lifecycle>%s</lifecycle><errorCode>%s</errorCode><errorMessage>%s</errorMessage></item>",
			ec2LaunchTemplateAndOverridesXML(candidates[e.Candidate]), e.Lifecycle, xmlEscape(e.Code), xmlEscape(e.Message))
	}
	type pool struct {
		candidate int
		lifecycle string
	}
	var order []pool
	ids := map[pool][]string{}
	types := map[pool]string{}
	for _, m := range members {
		p := pool{m.Candidate, m.Lifecycle}
		if _, seen := ids[p]; !seen {
			order = append(order, p)
			types[p] = m.InstanceType
		}
		ids[p] = append(ids[p], m.InstanceId)
	}
	var instSet strings.Builder
	for _, p := range order {
		var idItems strings.Builder
		for _, id := range ids[p] {
			fmt.Fprintf(&idItems, "<item>%s</item>", id)
		}
		fmt.Fprintf(&instSet, "<item>%s<lifecycle>%s</lifecycle><instanceIds>%s</instanceIds><instanceType>%s</instanceType></item>",
			ec2LaunchTemplateAndOverridesXML(candidates[p.candidate]), p.lifecycle, idItems.String(), types[p])
	}
	return "<errorSet>" + errSet.String() + "</errorSet><fleetInstanceSet>" + instSet.String() + "</fleetInstanceSet>"
}

// ec2TagSpecsFor reads the tags that param's tag specifications give
// resourceType.
func ec2TagSpecsFor(r *http.Request, param, resourceType string) []EC2Tag {
	var tags []EC2Tag
	for i := 1; ec2HasFormPrefix(r, fmt.Sprintf("%s.%d", param, i)); i++ {
		base := fmt.Sprintf("%s.%d", param, i)
		if r.FormValue(base+".ResourceType") != resourceType {
			continue
		}
		for j := 1; ; j++ {
			key := r.FormValue(fmt.Sprintf("%s.Tag.%d.Key", base, j))
			if key == "" {
				break
			}
			tags = append(tags, EC2Tag{Key: key, Value: r.FormValue(fmt.Sprintf("%s.Tag.%d.Value", base, j))})
		}
	}
	return tags
}
