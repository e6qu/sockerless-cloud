package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Launches do not bind to the reservation, so AvailableInstanceCount stays at
// TotalInstanceCount.
type EC2CapacityReservation struct {
	CapacityReservationId      string
	OwnerId                    string
	InstanceType               string
	InstancePlatform           string
	AvailabilityZone           string
	Tenancy                    string
	TotalInstanceCount         int
	AvailableInstanceCount     int
	EbsOptimized               bool
	EphemeralStorage           bool
	State                      string
	StartDate                  string
	EndDate                    string
	EndDateType                string
	InstanceMatchCriteria      string
	CreateDate                 string
	CapacityReservationFleetId string
	Tags                       []EC2Tag
	// Until StartDate a future-dated reservation is scheduled with no instances.
	RequestedInstanceCount int
	CommitmentDuration     int64
	OriginalStartDate      string
	AdjustmentStatus       string
}

type EC2CapacityReservationFleet struct {
	CapacityReservationFleetId string
	State                      string
	TotalTargetCapacity        int
	TotalFulfilledCapacity     float64
	InstanceMatchCriteria      string
	AllocationStrategy         string
	CreateTime                 string
	EndDate                    string
	Tenancy                    string
	Members                    []EC2FleetCapacityReservationMember
	Tags                       []EC2Tag
}

type EC2FleetCapacityReservationMember struct {
	CapacityReservationId string
	AvailabilityZone      string
	InstanceType          string
	InstancePlatform      string
	TotalInstanceCount    int
	FulfilledCapacity     float64
	EbsOptimized          bool
	CreateDate            string
	Weight                float64
	Priority              int
}

type EC2Fleet struct {
	FleetId                          string
	FleetState                       string
	ActivityStatus                   string
	CreateTime                       string
	ClientToken                      string
	ExcessCapacityTerminationPolicy  string
	TotalTargetCapacity              int
	OnDemandTargetCapacity           int
	SpotTargetCapacity               int
	DefaultTargetCapacityType        string
	TerminateInstancesWithExpiration bool
	Type                             string
	ValidFrom                        string
	ValidUntil                       string
	ReplaceUnhealthyInstances        bool
	SpotInterruptionBehavior         string
	SpotAllocationStrategy           string
	OnDemandAllocationStrategy       string
	InstanceTags                     []EC2Tag
	Candidates                       []EC2FleetCandidate
	Members                          []EC2FleetMember
	Errors                           []EC2FleetError
	Events                           []EC2FleetEvent
	Tags                             []EC2Tag
}

type EC2SpotInstanceRequest struct {
	SpotInstanceRequestId        string
	SpotPrice                    string
	Type                         string
	State                        string
	StatusCode                   string
	StatusMessage                string
	StatusUpdateTime             string
	InstanceId                   string
	ProductDescription           string
	LaunchedAvailabilityZone     string
	InstanceInterruptionBehavior string
	ValidFrom                    string
	ValidUntil                   string
	CreateTime                   string
	ImageId                      string
	LaunchInstanceType           string
	Tags                         []EC2Tag
}

type EC2SpotFleetRequest struct {
	SpotFleetRequestId              string
	SpotFleetRequestState           string
	ActivityStatus                  string
	CreateTime                      string
	IamFleetRole                    string
	AllocationStrategy              string
	OnDemandAllocationStrategy      string
	ExcessCapacityTerminationPolicy string
	TargetCapacity                  int
	OnDemandTargetCapacity          int
	SpotPrice                       string
	Type                            string
	ValidFrom                       string
	ValidUntil                      string
	TerminateInstancesWithExp       bool
	ReplaceUnhealthyInstances       bool
	InstanceInterruptionBehavior    string
	Candidates                      []EC2FleetCandidate
	Members                         []EC2FleetMember
	Errors                          []EC2FleetError
	Events                          []EC2FleetEvent
	Tags                            []EC2Tag
}

type EC2SpotDatafeedSubscription struct {
	Bucket  string
	Prefix  string
	OwnerId string
	State   string
}

type EC2ScheduledInstance struct {
	ScheduledInstanceId         string
	AvailabilityZone            string
	InstanceType                string
	Platform                    string
	NetworkPlatform             string
	InstanceCount               int
	SlotDurationInHours         int
	HourlyPrice                 string
	TotalScheduledInstanceHours int
	CreateDate                  string
	TermStartDate               string
	TermEndDate                 string
	NextSlotStartTime           string
	RecurrenceFrequency         string
	RecurrenceInterval          int
}

type EC2HostReservation struct {
	HostReservationId string
	OfferingId        string
	InstanceFamily    string
	HostIdSet         []string
	Count             int
	State             string
	PaymentOption     string
	HourlyPrice       string
	UpfrontPrice      string
	CurrencyCode      string
	Duration          int
	Start             string
	End               string
	Tags              []EC2Tag
}

var (
	ec2CapacityReservations      sim.Store[EC2CapacityReservation]
	ec2CapacityReservationFleets sim.Store[EC2CapacityReservationFleet]
	ec2Fleets                    sim.Store[EC2Fleet]
	ec2SpotInstanceRequests      sim.Store[EC2SpotInstanceRequest]
	ec2SpotFleetRequests         sim.Store[EC2SpotFleetRequest]
	ec2SpotDatafeed              sim.Store[EC2SpotDatafeedSubscription]
	ec2ScheduledInstances        sim.Store[EC2ScheduledInstance]
	ec2HostReservations          sim.Store[EC2HostReservation]
)

func registerEC2CapacityFleet(r *AWSQueryRouter, srv *sim.Server) {
	ec2CapacityReservations = sim.MakeStore[EC2CapacityReservation](srv.DB(), "ec2_capacity_reservations")
	ec2CapacityReservationFleets = sim.MakeStore[EC2CapacityReservationFleet](srv.DB(), "ec2_capacity_reservation_fleets")
	ec2Fleets = sim.MakeStore[EC2Fleet](srv.DB(), "ec2_fleets")
	ec2SpotInstanceRequests = sim.MakeStore[EC2SpotInstanceRequest](srv.DB(), "ec2_spot_instance_requests")
	ec2SpotFleetRequests = sim.MakeStore[EC2SpotFleetRequest](srv.DB(), "ec2_spot_fleet_requests")
	ec2SpotDatafeed = sim.MakeStore[EC2SpotDatafeedSubscription](srv.DB(), "ec2_spot_datafeed")
	ec2ScheduledInstances = sim.MakeStore[EC2ScheduledInstance](srv.DB(), "ec2_scheduled_instances")
	ec2HostReservations = sim.MakeStore[EC2HostReservation](srv.DB(), "ec2_host_reservations")

	r.Register("CreateCapacityReservation", handleCreateCapacityReservation)
	r.Register("DescribeCapacityReservations", handleDescribeCapacityReservations)
	r.Register("ModifyCapacityReservation", handleModifyCapacityReservation)
	r.Register("CancelCapacityReservation", handleCancelCapacityReservation)
	r.Register("GetCapacityReservationUsage", handleGetCapacityReservationUsage)
	r.Register("GetGroupsForCapacityReservation", handleGetGroupsForCapacityReservation)
	registerEC2CapacityReservationDateChange(r, srv)

	r.Register("CreateCapacityReservationFleet", handleCreateCapacityReservationFleet)
	r.Register("DescribeCapacityReservationFleets", handleDescribeCapacityReservationFleets)
	r.Register("ModifyCapacityReservationFleet", handleModifyCapacityReservationFleet)
	r.Register("CancelCapacityReservationFleets", handleCancelCapacityReservationFleets)

	r.Register("CreateFleet", handleCreateFleet)
	r.Register("DescribeFleets", handleDescribeFleets)
	r.Register("DescribeFleetInstances", handleDescribeFleetInstances)
	r.Register("DescribeFleetHistory", handleDescribeFleetHistory)
	r.Register("ModifyFleet", handleModifyFleet)
	r.Register("DeleteFleets", handleDeleteFleets)

	r.Register("RequestSpotInstances", handleRequestSpotInstances)
	r.Register("DescribeSpotInstanceRequests", handleDescribeSpotInstanceRequests)
	r.Register("CancelSpotInstanceRequests", handleCancelSpotInstanceRequests)

	r.Register("RequestSpotFleet", handleRequestSpotFleet)
	r.Register("DescribeSpotFleetRequests", handleDescribeSpotFleetRequests)
	r.Register("DescribeSpotFleetInstances", handleDescribeSpotFleetInstances)
	r.Register("DescribeSpotFleetRequestHistory", handleDescribeSpotFleetRequestHistory)
	r.Register("ModifySpotFleetRequest", handleModifySpotFleetRequest)
	r.Register("CancelSpotFleetRequests", handleCancelSpotFleetRequests)

	r.Register("CreateSpotDatafeedSubscription", handleCreateSpotDatafeedSubscription)
	r.Register("DescribeSpotDatafeedSubscription", handleDescribeSpotDatafeedSubscription)
	r.Register("DeleteSpotDatafeedSubscription", handleDeleteSpotDatafeedSubscription)

	r.Register("DescribeSpotPriceHistory", handleDescribeSpotPriceHistory)
	r.Register("GetSpotPlacementScores", handleGetSpotPlacementScores)
	r.Register("GetCapacityManagerSupportabilityScores", handleGetCapacityManagerSupportabilityScores)

	r.Register("DescribeScheduledInstances", handleDescribeScheduledInstances)
	r.Register("DescribeScheduledInstanceAvailability", handleDescribeScheduledInstanceAvailability)
	r.Register("PurchaseScheduledInstances", handlePurchaseScheduledInstances)
	r.Register("RunScheduledInstances", handleRunScheduledInstances)

	r.Register("DescribeHostReservations", handleDescribeHostReservations)
	r.Register("DescribeHostReservationOfferings", handleDescribeHostReservationOfferings)
	r.Register("GetHostReservationPurchasePreview", handleGetHostReservationPurchasePreview)
	r.Register("PurchaseHostReservation", handlePurchaseHostReservation)
}

func ec2NowMilli() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

func ec2FloatStr(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// The SDK serializes RunInstances tags as "TagSpecification.N…" and the
// Capacity Reservation, Fleet and Spot ones as "TagSpecifications.N…"; accept
// both and return the union.
func ec2ParseTagSpecs(r *http.Request) []EC2Tag {
	if tags := parseTags(r); len(tags) > 0 {
		return tags
	}
	var tags []EC2Tag
	for i := 1; ; i++ {
		// An entry exists iff it carries a ResourceType or a first tag key.
		base := fmt.Sprintf("TagSpecifications.%d", i)
		if r.FormValue(base+".ResourceType") == "" && r.FormValue(base+".Tag.1.Key") == "" {
			break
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

func ec2CapReservationArn(id string) string {
	return awsARNOf("ec2", awsRegion(), ec2Owner(), fmt.Sprintf("capacity-reservation/%s", id))
}

func ec2CapReservationFleetArn(id string) string {
	return awsARNOf("ec2", awsRegion(), ec2Owner(), fmt.Sprintf("capacity-reservation-fleet/%s", id))
}

func handleCreateCapacityReservation(w http.ResponseWriter, r *http.Request) {
	instanceType := r.FormValue("InstanceType")
	if instanceType == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter InstanceType", http.StatusBadRequest)
		return
	}
	platform := r.FormValue("InstancePlatform")
	if platform == "" {
		platform = "Linux/UNIX"
	}
	az := r.FormValue("AvailabilityZone")
	if az == "" {
		az = awsAvailabilityZone()
	}
	tenancy := r.FormValue("Tenancy")
	if tenancy == "" {
		tenancy = "default"
	}
	facts, ok := ec2LookupInstanceType(instanceType)
	if !ok {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Invalid value '%s' for InstanceType.", instanceType), http.StatusBadRequest)
		return
	}
	count := ec2AtoiOr(r.FormValue("InstanceCount"), 1)
	matchCriteria := r.FormValue("InstanceMatchCriteria")
	if matchCriteria == "" {
		matchCriteria = "open"
	}
	endDateType := r.FormValue("EndDateType")
	if endDateType == "" {
		endDateType = "unlimited"
	}
	future, problem := ec2FutureDatedRequest(r, facts, count, matchCriteria, endDateType, time.Now())
	if problem != nil {
		ec2ErrorXML(w, problem.code, problem.message, http.StatusBadRequest)
		return
	}
	cr := EC2CapacityReservation{
		CapacityReservationId:  ec2ID("cr"),
		OwnerId:                ec2Owner(),
		InstanceType:           instanceType,
		InstancePlatform:       platform,
		AvailabilityZone:       az,
		Tenancy:                tenancy,
		TotalInstanceCount:     count,
		AvailableInstanceCount: count,
		EbsOptimized:           r.FormValue("EbsOptimized") == "true",
		EphemeralStorage:       r.FormValue("EphemeralStorage") == "true",
		State:                  "active",
		StartDate:              ec2NowMilli(),
		EndDate:                r.FormValue("EndDate"),
		EndDateType:            endDateType,
		InstanceMatchCriteria:  matchCriteria,
		CreateDate:             ec2NowMilli(),
		Tags:                   ec2ParseTagSpecs(r),
	}
	if future.start != "" {
		cr.State = ec2CapacityScheduled
		cr.StartDate = future.start
		cr.OriginalStartDate = future.start
		cr.CommitmentDuration = future.commitment
		cr.RequestedInstanceCount = count
	}
	ec2CapacityReservations.Put(cr.CapacityReservationId, cr)
	cr = ec2CapacityReservationAsOf(cr, time.Now())
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateCapacityReservationResponse %s><requestId>%s</requestId><capacityReservation>%s</capacityReservation></CreateCapacityReservationResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2CapReservationFieldsXML(cr))
}

func ec2CapReservationFieldsXML(cr EC2CapacityReservation) string {
	endDate := ""
	if cr.EndDate != "" {
		endDate = fmt.Sprintf("<endDate>%s</endDate>", cr.EndDate)
	}
	fleet := ""
	if cr.CapacityReservationFleetId != "" {
		fleet = fmt.Sprintf("<capacityReservationFleetId>%s</capacityReservationFleetId>", cr.CapacityReservationFleetId)
	}
	return fmt.Sprintf("<capacityReservationId>%s</capacityReservationId><ownerId>%s</ownerId><capacityReservationArn>%s</capacityReservationArn><instanceType>%s</instanceType><instancePlatform>%s</instancePlatform><availabilityZone>%s</availabilityZone><tenancy>%s</tenancy><totalInstanceCount>%d</totalInstanceCount><availableInstanceCount>%d</availableInstanceCount><ebsOptimized>%t</ebsOptimized><ephemeralStorage>%t</ephemeralStorage><state>%s</state><startDate>%s</startDate>%s<endDateType>%s</endDateType><instanceMatchCriteria>%s</instanceMatchCriteria><createDate>%s</createDate>%s%s%s",
		cr.CapacityReservationId, cr.OwnerId, ec2CapReservationArn(cr.CapacityReservationId),
		cr.InstanceType, cr.InstancePlatform, cr.AvailabilityZone, cr.Tenancy,
		cr.TotalInstanceCount, ec2CapacityReservationAvailable(cr), cr.EbsOptimized, cr.EphemeralStorage,
		cr.State, cr.StartDate, endDate, cr.EndDateType, cr.InstanceMatchCriteria, cr.CreateDate,
		fleet, writeTagSetXML(cr.Tags), ec2CapacityCommitmentXML(cr))
}

func handleDescribeCapacityReservations(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "CapacityReservationId")
	filters := ec2Filters(r)
	results := make([]EC2CapacityReservation, 0)
	if len(ids) > 0 {
		for _, id := range ids {
			cr, ok := ec2GetCapacityReservation(id)
			if !ok {
				ec2ErrorXML(w, "InvalidCapacityReservationId.NotFound", fmt.Sprintf("The Capacity Reservation ID %q does not exist", id), http.StatusBadRequest)
				return
			}
			results = append(results, cr)
		}
	} else {
		now := time.Now()
		for _, stored := range ec2CapacityReservations.List() {
			cr := ec2CapacityReservationAsOf(stored, now)
			if !ec2CapReservationMatchesFilters(cr, filters) {
				continue
			}
			results = append(results, cr)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].CapacityReservationId < results[j].CapacityReservationId })
	page, next, problem := ec2CapacityReservationPage(results, r.FormValue("MaxResults"), r.FormValue("NextToken"))
	if problem != nil {
		ec2ErrorXML(w, problem.code, problem.message, http.StatusBadRequest)
		return
	}
	var items strings.Builder
	for _, cr := range page {
		items.WriteString("<item>")
		items.WriteString(ec2CapReservationFieldsXML(cr))
		items.WriteString("</item>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeCapacityReservationsResponse %s><requestId>%s</requestId><capacityReservationSet>%s</capacityReservationSet>%s</DescribeCapacityReservationsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String(), next)
}

func ec2CapReservationMatchesFilters(cr EC2CapacityReservation, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"instance-type":     cr.InstanceType,
		"state":             cr.State,
		"availability-zone": cr.AvailabilityZone,
		"tenancy":           cr.Tenancy,
		"instance-platform": cr.InstancePlatform,
	}, cr.Tags)
}

func handleModifyCapacityReservation(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CapacityReservationId")
	cr, ok := ec2GetCapacityReservation(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCapacityReservationId.NotFound", fmt.Sprintf("The Capacity Reservation ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	now := time.Now()
	if problem := ec2ModifyCapacityReservation(&cr, r, now); problem != nil {
		ec2ErrorXML(w, problem.code, problem.message, http.StatusBadRequest)
		return
	}
	if r.FormValue("DryRun") == "true" {
		ec2ErrorXML(w, "DryRunOperation", "Request would have succeeded, but DryRun flag is set.", http.StatusPreconditionFailed)
		return
	}
	ec2CapacityReservations.Put(id, cr)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifyCapacityReservationResponse %s><requestId>%s</requestId><return>true</return></ModifyCapacityReservationResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleCancelCapacityReservation(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CapacityReservationId")
	cr, ok := ec2GetCapacityReservation(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCapacityReservationId.NotFound", fmt.Sprintf("The Capacity Reservation ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	cr.State = "cancelled"
	cr.AvailableInstanceCount = 0
	ec2CapacityReservations.Put(id, cr)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CancelCapacityReservationResponse %s><requestId>%s</requestId><return>true</return></CancelCapacityReservationResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleGetCapacityReservationUsage(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CapacityReservationId")
	cr, ok := ec2GetCapacityReservation(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCapacityReservationId.NotFound", fmt.Sprintf("The Capacity Reservation ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	available := ec2CapacityReservationAvailable(cr)
	used := cr.TotalInstanceCount - available
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetCapacityReservationUsageResponse %s><requestId>%s</requestId><capacityReservationId>%s</capacityReservationId><instanceType>%s</instanceType><totalInstanceCount>%d</totalInstanceCount><availableInstanceCount>%d</availableInstanceCount><state>%s</state><instanceUsageSet><item><accountId>%s</accountId><usedInstanceCount>%d</usedInstanceCount></item></instanceUsageSet></GetCapacityReservationUsageResponse>`,
		ec2Xmlns(), sim.NewUUID(), cr.CapacityReservationId, cr.InstanceType, cr.TotalInstanceCount, available, cr.State, ec2Owner(), used)
}

func handleGetGroupsForCapacityReservation(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CapacityReservationId")
	if _, ok := ec2CapacityReservations.Get(id); !ok {
		ec2ErrorXML(w, "InvalidCapacityReservationId.NotFound", fmt.Sprintf("The Capacity Reservation ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	// The reservation is in no resource group.
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetGroupsForCapacityReservationResponse %s><requestId>%s</requestId><capacityReservationGroupSet/></GetGroupsForCapacityReservationResponse>`,
		ec2Xmlns(), sim.NewUUID())
}

func ec2ParseFleetCapacityReservations(r *http.Request) []EC2FleetCapacityReservationMember {
	var members []EC2FleetCapacityReservationMember
	for i := 1; ; i++ {
		it := r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.InstanceType", i))
		if it == "" {
			break
		}
		az := r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.AvailabilityZone", i))
		if az == "" {
			az = awsAvailabilityZone()
		}
		platform := r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.InstancePlatform", i))
		if platform == "" {
			platform = "Linux/UNIX"
		}
		weight := 1.0
		if v := r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.Weight", i)); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				weight = f
			}
		}
		members = append(members, EC2FleetCapacityReservationMember{
			CapacityReservationId: ec2ID("cr"),
			AvailabilityZone:      az,
			InstanceType:          it,
			InstancePlatform:      platform,
			TotalInstanceCount:    0,
			FulfilledCapacity:     0,
			EbsOptimized:          r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.EbsOptimized", i)) == "true",
			CreateDate:            ec2NowMilli(),
			Weight:                weight,
			Priority:              ec2AtoiOr(r.FormValue(fmt.Sprintf("InstanceTypeSpecification.%d.Priority", i)), 0),
		})
	}
	return members
}

func handleCreateCapacityReservationFleet(w http.ResponseWriter, r *http.Request) {
	target := ec2AtoiOr(r.FormValue("TotalTargetCapacity"), 0)
	if target <= 0 {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter TotalTargetCapacity", http.StatusBadRequest)
		return
	}
	matchCriteria := r.FormValue("InstanceMatchCriteria")
	if matchCriteria == "" {
		matchCriteria = "open"
	}
	allocStrategy := r.FormValue("AllocationStrategy")
	if allocStrategy == "" {
		allocStrategy = "prioritized"
	}
	tenancy := r.FormValue("Tenancy")
	if tenancy == "" {
		tenancy = "default"
	}
	members := ec2ParseFleetCapacityReservations(r)
	// Spread the target capacity across the members as backing reservations.
	fleetID := ec2ID("crf")
	var fulfilled float64
	for i := range members {
		members[i].TotalInstanceCount = target / max(len(members), 1)
		if i == 0 {
			members[i].TotalInstanceCount += target % max(len(members), 1)
		}
		members[i].FulfilledCapacity = float64(members[i].TotalInstanceCount) * members[i].Weight
		fulfilled += members[i].FulfilledCapacity
		ec2CapacityReservations.Put(members[i].CapacityReservationId, EC2CapacityReservation{
			CapacityReservationId:      members[i].CapacityReservationId,
			OwnerId:                    ec2Owner(),
			InstanceType:               members[i].InstanceType,
			InstancePlatform:           members[i].InstancePlatform,
			AvailabilityZone:           members[i].AvailabilityZone,
			Tenancy:                    tenancy,
			TotalInstanceCount:         members[i].TotalInstanceCount,
			AvailableInstanceCount:     members[i].TotalInstanceCount,
			EbsOptimized:               members[i].EbsOptimized,
			State:                      "active",
			StartDate:                  ec2NowMilli(),
			EndDateType:                "unlimited",
			InstanceMatchCriteria:      matchCriteria,
			CreateDate:                 ec2NowMilli(),
			CapacityReservationFleetId: fleetID,
		})
	}
	crf := EC2CapacityReservationFleet{
		CapacityReservationFleetId: fleetID,
		State:                      "active",
		TotalTargetCapacity:        target,
		TotalFulfilledCapacity:     fulfilled,
		InstanceMatchCriteria:      matchCriteria,
		AllocationStrategy:         allocStrategy,
		CreateTime:                 ec2NowMilli(),
		EndDate:                    r.FormValue("EndDate"),
		Tenancy:                    tenancy,
		Members:                    members,
		Tags:                       ec2ParseTagSpecs(r),
	}
	ec2CapacityReservationFleets.Put(fleetID, crf)
	var memberXML strings.Builder
	for _, m := range members {
		memberXML.WriteString(ec2FleetCapResMemberXML(m))
	}
	endDate := ""
	if crf.EndDate != "" {
		endDate = fmt.Sprintf("<endDate>%s</endDate>", crf.EndDate)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateCapacityReservationFleetResponse %s><requestId>%s</requestId><capacityReservationFleetId>%s</capacityReservationFleetId><state>%s</state><totalTargetCapacity>%d</totalTargetCapacity><totalFulfilledCapacity>%s</totalFulfilledCapacity><instanceMatchCriteria>%s</instanceMatchCriteria><allocationStrategy>%s</allocationStrategy><createTime>%s</createTime>%s<tenancy>%s</tenancy><fleetCapacityReservationSet>%s</fleetCapacityReservationSet>%s</CreateCapacityReservationFleetResponse>`,
		ec2Xmlns(), sim.NewUUID(), crf.CapacityReservationFleetId, crf.State, crf.TotalTargetCapacity,
		ec2FloatStr(crf.TotalFulfilledCapacity), crf.InstanceMatchCriteria, crf.AllocationStrategy,
		crf.CreateTime, endDate, crf.Tenancy, memberXML.String(), writeTagSetXML(crf.Tags))
}

func ec2FleetCapResMemberXML(m EC2FleetCapacityReservationMember) string {
	return fmt.Sprintf("<item><capacityReservationId>%s</capacityReservationId><availabilityZone>%s</availabilityZone><instanceType>%s</instanceType><instancePlatform>%s</instancePlatform><totalInstanceCount>%d</totalInstanceCount><fulfilledCapacity>%s</fulfilledCapacity><ebsOptimized>%t</ebsOptimized><createDate>%s</createDate><weight>%s</weight><priority>%d</priority></item>",
		m.CapacityReservationId, m.AvailabilityZone, m.InstanceType, m.InstancePlatform,
		m.TotalInstanceCount, ec2FloatStr(m.FulfilledCapacity), m.EbsOptimized, m.CreateDate,
		ec2FloatStr(m.Weight), m.Priority)
}

func ec2CapResFleetFieldsXML(crf EC2CapacityReservationFleet) string {
	var memberXML strings.Builder
	for _, m := range crf.Members {
		memberXML.WriteString(ec2FleetCapResMemberXML(m))
	}
	endDate := ""
	if crf.EndDate != "" {
		endDate = fmt.Sprintf("<endDate>%s</endDate>", crf.EndDate)
	}
	return fmt.Sprintf("<capacityReservationFleetId>%s</capacityReservationFleetId><capacityReservationFleetArn>%s</capacityReservationFleetArn><state>%s</state><totalTargetCapacity>%d</totalTargetCapacity><totalFulfilledCapacity>%s</totalFulfilledCapacity><tenancy>%s</tenancy>%s<createTime>%s</createTime><instanceMatchCriteria>%s</instanceMatchCriteria><allocationStrategy>%s</allocationStrategy><instanceTypeSpecificationSet>%s</instanceTypeSpecificationSet>%s",
		crf.CapacityReservationFleetId, ec2CapReservationFleetArn(crf.CapacityReservationFleetId), crf.State,
		crf.TotalTargetCapacity, ec2FloatStr(crf.TotalFulfilledCapacity), crf.Tenancy, endDate, crf.CreateTime,
		crf.InstanceMatchCriteria, crf.AllocationStrategy, memberXML.String(), writeTagSetXML(crf.Tags))
}

func handleDescribeCapacityReservationFleets(w http.ResponseWriter, r *http.Request) {
	ec2DescribeEach(w, r, ec2CapacityReservationFleets, "CapacityReservationFleetId", "InvalidCapacityReservationFleetId.NotFound", "The Capacity Reservation Fleet ID %q does not exist",
		func(it EC2CapacityReservationFleet) string { return it.CapacityReservationFleetId }, ec2CapResFleetFieldsXML, "DescribeCapacityReservationFleets", "capacityReservationFleetSet")
}

func handleModifyCapacityReservationFleet(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CapacityReservationFleetId")
	crf, ok := ec2CapacityReservationFleets.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCapacityReservationFleetId.NotFound", fmt.Sprintf("The Capacity Reservation Fleet ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	if v := r.FormValue("TotalTargetCapacity"); v != "" {
		crf.TotalTargetCapacity = ec2AtoiOr(v, crf.TotalTargetCapacity)
	}
	if v := r.FormValue("EndDate"); v != "" {
		crf.EndDate = v
	}
	ec2CapacityReservationFleets.Put(id, crf)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifyCapacityReservationFleetResponse %s><requestId>%s</requestId><return>true</return></ModifyCapacityReservationFleetResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleCancelCapacityReservationFleets(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "CapacityReservationFleetId")
	var success, failed strings.Builder
	for _, id := range ids {
		crf, ok := ec2CapacityReservationFleets.Get(id)
		if !ok {
			fmt.Fprintf(&failed, "<item><capacityReservationFleetId>%s</capacityReservationFleetId><cancelCapacityReservationFleetError><code>InvalidCapacityReservationFleetId.NotFound</code><message>The Capacity Reservation Fleet ID %s does not exist</message></cancelCapacityReservationFleetError></item>", id, id)
			continue
		}
		prev := crf.State
		crf.State = "cancelled"
		for i := range crf.Members {
			if cr, ok := ec2CapacityReservations.Get(crf.Members[i].CapacityReservationId); ok {
				cr.State = "cancelled"
				cr.AvailableInstanceCount = 0
				ec2CapacityReservations.Put(cr.CapacityReservationId, cr)
			}
		}
		ec2CapacityReservationFleets.Put(id, crf)
		fmt.Fprintf(&success, "<item><currentFleetState>cancelled</currentFleetState><previousFleetState>%s</previousFleetState><capacityReservationFleetId>%s</capacityReservationFleetId></item>", prev, id)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CancelCapacityReservationFleetsResponse %s><requestId>%s</requestId><successfulFleetCancellationSet>%s</successfulFleetCancellationSet><failedFleetCancellationSet>%s</failedFleetCancellationSet></CancelCapacityReservationFleetsResponse>`,
		ec2Xmlns(), sim.NewUUID(), success.String(), failed.String())
}

// The EC2 Fleet history names the Spot Fleet event types differently.
var ec2FleetEventTypes = map[string]string{
	ec2EventInstanceChange: "instance-change",
	ec2EventFleetChange:    "fleet-change",
	ec2EventError:          "service-error",
}

func handleCreateFleet(w http.ResponseWriter, r *http.Request) {
	totalRaw := r.FormValue("TargetCapacitySpecification.TotalTargetCapacity")
	if totalRaw == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter TargetCapacitySpecification.TotalTargetCapacity", http.StatusBadRequest)
		return
	}
	if !ec2HasFormPrefix(r, "LaunchTemplateConfigs.1") {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter LaunchTemplateConfigs", http.StatusBadRequest)
		return
	}
	fleetType := firstNonEmpty(r.FormValue("Type"), "maintain")
	if !slices.Contains([]string{"maintain", "request", "instant"}, fleetType) {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter Type is invalid.", fleetType), http.StatusBadRequest)
		return
	}
	candidates, problem := ec2FleetLaunchTemplateCandidates(r, "LaunchTemplateConfigs", "MaxPrice")
	if problem != nil {
		ec2ErrorXML(w, problem.Code, problem.Message, problem.Status)
		return
	}
	now := ec2NowMilli()
	fleet := EC2Fleet{
		FleetId:                          ec2ID("fleet"),
		FleetState:                       "submitted",
		Type:                             fleetType,
		CreateTime:                       now,
		ClientToken:                      r.FormValue("ClientToken"),
		ExcessCapacityTerminationPolicy:  r.FormValue("ExcessCapacityTerminationPolicy"),
		TotalTargetCapacity:              ec2AtoiOr(totalRaw, 0),
		OnDemandTargetCapacity:           ec2AtoiOr(r.FormValue("TargetCapacitySpecification.OnDemandTargetCapacity"), 0),
		SpotTargetCapacity:               ec2AtoiOr(r.FormValue("TargetCapacitySpecification.SpotTargetCapacity"), 0),
		DefaultTargetCapacityType:        firstNonEmpty(r.FormValue("TargetCapacitySpecification.DefaultTargetCapacityType"), ec2LifecycleOnDemand),
		TerminateInstancesWithExpiration: r.FormValue("TerminateInstancesWithExpiration") == "true",
		ReplaceUnhealthyInstances:        r.FormValue("ReplaceUnhealthyInstances") == "true",
		ValidFrom:                        r.FormValue("ValidFrom"),
		ValidUntil:                       r.FormValue("ValidUntil"),
		SpotInterruptionBehavior:         r.FormValue("SpotOptions.InstanceInterruptionBehavior"),
		SpotAllocationStrategy:           r.FormValue("SpotOptions.AllocationStrategy"),
		OnDemandAllocationStrategy:       r.FormValue("OnDemandOptions.AllocationStrategy"),
		InstanceTags:                     ec2TagSpecsFor(r, "TagSpecification", "instance"),
		Tags:                             ec2TagSpecsFor(r, "TagSpecification", "fleet"),
		Candidates:                       candidates,
		Events:                           []EC2FleetEvent{{Timestamp: now, Type: ec2EventFleetChange, SubType: "submitted"}},
	}
	ec2FleetMu.Lock()
	ec2FillFleet(r.Context(), &fleet, false)
	ec2Fleets.Put(fleet.FleetId, fleet)
	ec2FleetMu.Unlock()

	if fleetType == "instant" {
		ec2WriteResponse(w, "CreateFleet", "<fleetId>"+fleet.FleetId+"</fleetId>"+ec2InstantFleetSetsXML(fleet.Candidates, fleet.Members, fleet.Errors))
		return
	}
	ec2WriteResponse(w, "CreateFleet", "<fleetId>"+fleet.FleetId+"</fleetId>")
}

// ec2FillFleet launches toward an EC2 Fleet's targets and, when shrink is set
// and the fleet's policy allows, terminates what exceeds them.
func ec2FillFleet(ctx context.Context, fleet *EC2Fleet, shrink bool) {
	if fleet.FleetState == "submitted" {
		fleet.FleetState = "active"
		fleet.Events = append(fleet.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "active"})
	}
	fill := ec2FleetFill{
		ctx:        ctx,
		candidates: fleet.Candidates,
		tags:       fleet.InstanceTags,
		systemTags: []EC2Tag{{Key: "aws:ec2:fleet-id", Value: fleet.FleetId}},
		spot:       ec2SpotLaunch{InstanceInterruptionBehavior: firstNonEmpty(fleet.SpotInterruptionBehavior, "terminate")},
		members:    fleet.Members,
		events:     fleet.Events,
	}
	onDemandTarget, spotTarget := ec2FleetTargets(fleet.TotalTargetCapacity, fleet.OnDemandTargetCapacity, fleet.SpotTargetCapacity, fleet.DefaultTargetCapacityType)
	if shrink && fleet.ExcessCapacityTerminationPolicy != "no-termination" {
		fill.shrink(ec2LifecycleOnDemand, onDemandTarget)
		fill.shrink(ec2LifecycleSpot, spotTarget)
	}
	met := fill.run(ec2LifecycleOnDemand, onDemandTarget)
	met = fill.run(ec2LifecycleSpot, spotTarget) && met
	fleet.Members, fleet.Events = fill.members, fill.events
	fleet.Errors = append(fleet.Errors, fill.errors...)
	fleet.ActivityStatus = ec2FleetActivity(met, len(fill.errors))
}

func ec2FleetActivity(met bool, refusals int) string {
	switch {
	case met:
		return "fulfilled"
	case refusals > 0:
		return "error"
	default:
		return "pending_fulfillment"
	}
}

func ec2FleetFieldsXML(fleet EC2Fleet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<activityStatus>%s</activityStatus><createTime>%s</createTime><fleetId>%s</fleetId><fleetState>%s</fleetState>",
		fleet.ActivityStatus, fleet.CreateTime, fleet.FleetId, fleet.FleetState)
	if fleet.ClientToken != "" {
		fmt.Fprintf(&b, "<clientToken>%s</clientToken>", xmlEscape(fleet.ClientToken))
	}
	if fleet.ExcessCapacityTerminationPolicy != "" {
		fmt.Fprintf(&b, "<excessCapacityTerminationPolicy>%s</excessCapacityTerminationPolicy>", fleet.ExcessCapacityTerminationPolicy)
	}
	fmt.Fprintf(&b, "<fulfilledCapacity>%s</fulfilledCapacity><fulfilledOnDemandCapacity>%s</fulfilledOnDemandCapacity>%s",
		ec2FloatStr(ec2FleetFulfilled(fleet.Members, "")), ec2FloatStr(ec2FleetFulfilled(fleet.Members, ec2LifecycleOnDemand)),
		ec2FleetLaunchTemplateConfigsXML(fleet.Candidates, "maxPrice"))
	fmt.Fprintf(&b, "<targetCapacitySpecification><totalTargetCapacity>%d</totalTargetCapacity><onDemandTargetCapacity>%d</onDemandTargetCapacity><spotTargetCapacity>%d</spotTargetCapacity><defaultTargetCapacityType>%s</defaultTargetCapacityType></targetCapacitySpecification>",
		fleet.TotalTargetCapacity, fleet.OnDemandTargetCapacity, fleet.SpotTargetCapacity, fleet.DefaultTargetCapacityType)
	fmt.Fprintf(&b, "<terminateInstancesWithExpiration>%t</terminateInstancesWithExpiration><type>%s</type>", fleet.TerminateInstancesWithExpiration, fleet.Type)
	if fleet.ValidFrom != "" {
		fmt.Fprintf(&b, "<validFrom>%s</validFrom>", fleet.ValidFrom)
	}
	if fleet.ValidUntil != "" {
		fmt.Fprintf(&b, "<validUntil>%s</validUntil>", fleet.ValidUntil)
	}
	fmt.Fprintf(&b, "<replaceUnhealthyInstances>%t</replaceUnhealthyInstances>", fleet.ReplaceUnhealthyInstances)
	// The options echo only the members the request stated.
	if fleet.SpotAllocationStrategy != "" || fleet.SpotInterruptionBehavior != "" {
		b.WriteString("<spotOptions>")
		if fleet.SpotAllocationStrategy != "" {
			fmt.Fprintf(&b, "<allocationStrategy>%s</allocationStrategy>", fleet.SpotAllocationStrategy)
		}
		if fleet.SpotInterruptionBehavior != "" {
			fmt.Fprintf(&b, "<instanceInterruptionBehavior>%s</instanceInterruptionBehavior>", fleet.SpotInterruptionBehavior)
		}
		b.WriteString("</spotOptions>")
	}
	if fleet.OnDemandAllocationStrategy != "" {
		fmt.Fprintf(&b, "<onDemandOptions><allocationStrategy>%s</allocationStrategy></onDemandOptions>", fleet.OnDemandAllocationStrategy)
	}
	b.WriteString(writeTagSetXML(fleet.Tags))
	// Only an instant fleet reports its launches and errors.
	if fleet.Type == "instant" {
		b.WriteString(ec2InstantFleetSetsXML(fleet.Candidates, fleet.Members, fleet.Errors))
	}
	return b.String()
}

func handleDescribeFleets(w http.ResponseWriter, r *http.Request) {
	ec2DescribeEach(w, r, ec2Fleets, "FleetId", "InvalidFleetId.NotFound", "The fleet ID %q does not exist",
		func(it EC2Fleet) string { return it.FleetId }, ec2FleetFieldsXML, "DescribeFleets", "fleetSet")
}

func handleDescribeFleetInstances(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("FleetId")
	f, ok := ec2Find(w, ec2Fleets, id, "InvalidFleetId.NotFound", "The fleet ID %q does not exist")
	if !ok {
		return
	}
	ec2WriteResponse(w, "DescribeFleetInstances", "<fleetId>"+id+"</fleetId>"+ec2ActiveInstancesXML(f.Members))
}

func handleDescribeFleetHistory(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("FleetId")
	f, ok := ec2Find(w, ec2Fleets, id, "InvalidFleetId.NotFound", "The fleet ID %q does not exist")
	if !ok {
		return
	}
	since, ok := ec2HistoryStart(w, r)
	if !ok {
		return
	}
	ec2WriteFleetHistory(w, "DescribeFleetHistory", "fleetId", id, since, f.Events, ec2FleetEventTypes)
}

func handleModifyFleet(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("FleetId")
	ec2FleetMu.Lock()
	defer ec2FleetMu.Unlock()
	f, ok := ec2Find(w, ec2Fleets, id, "InvalidFleetId.NotFound", "The fleet ID %q does not exist")
	if !ok {
		return
	}
	if f.Type != "maintain" {
		ec2ErrorXML(w, "UnsupportedOperation", fmt.Sprintf("You can only modify an EC2 Fleet request of type maintain. The fleet %s is of type %s.", id, f.Type), http.StatusBadRequest)
		return
	}
	if f.FleetState != "active" {
		ec2ErrorXML(w, "IncorrectState", fmt.Sprintf("The fleet %s is in the %s state.", id, f.FleetState), http.StatusBadRequest)
		return
	}
	if ec2HasFormPrefix(r, "LaunchTemplateConfig.1") {
		candidates, problem := ec2FleetLaunchTemplateCandidates(r, "LaunchTemplateConfig", "MaxPrice")
		if problem != nil {
			ec2ErrorXML(w, problem.Code, problem.Message, problem.Status)
			return
		}
		f.Candidates = candidates
	}
	if v := r.FormValue("ExcessCapacityTerminationPolicy"); v != "" {
		f.ExcessCapacityTerminationPolicy = v
	}
	f.TotalTargetCapacity = ec2AtoiOr(r.FormValue("TargetCapacitySpecification.TotalTargetCapacity"), f.TotalTargetCapacity)
	f.OnDemandTargetCapacity = ec2AtoiOr(r.FormValue("TargetCapacitySpecification.OnDemandTargetCapacity"), f.OnDemandTargetCapacity)
	f.SpotTargetCapacity = ec2AtoiOr(r.FormValue("TargetCapacitySpecification.SpotTargetCapacity"), f.SpotTargetCapacity)
	f.Events = append(f.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "modify_in_progress"})
	ec2FillFleet(r.Context(), &f, true)
	f.Events = append(f.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "modify_succeeded"})
	ec2Fleets.Put(id, f)
	ec2WriteResponse(w, "ModifyFleet", "<return>true</return>")
}

func handleDeleteFleets(w http.ResponseWriter, r *http.Request) {
	ec2EndFleets(w, r, ec2FleetEnding{
		action: "DeleteFleets", idParam: "FleetId", idElem: "fleetId", stateElem: "FleetState",
		missingCode: "fleetIdDoesNotExist", missingMsg: "The fleet ID %s does not exist",
		successSet: "successfulFleetDeletionSet", failedSet: "unsuccessfulFleetDeletionSet",
		runningState: "deleted-running", terminatingState: "deleted-terminating", endedState: "deleted",
	}, ec2Fleets, func(f *EC2Fleet) (*string, []EC2FleetMember, *[]EC2FleetEvent) {
		return &f.FleetState, f.Members, &f.Events
	})
}

type ec2FleetEnding struct {
	action, idParam, idElem, stateElem, missingCode, missingMsg, successSet, failedSet, runningState, terminatingState, endedState string
}

// ec2EndFleets deletes EC2 Fleets or cancels Spot Fleet requests, which differ only in their wire names.
func ec2EndFleets[T any](w http.ResponseWriter, r *http.Request, e ec2FleetEnding, store sim.Store[T], fields func(*T) (state *string, members []EC2FleetMember, events *[]EC2FleetEvent)) {
	terminate := r.FormValue("TerminateInstances") == "true"
	var success, failed strings.Builder
	ec2FleetMu.Lock()
	defer ec2FleetMu.Unlock()
	for _, id := range ec2ParamList(r, e.idParam) {
		f, ok := store.Get(id)
		if !ok {
			fmt.Fprintf(&failed, "<item><%s>%s</%s><error><code>%s</code><message>"+e.missingMsg+"</message></error></item>", e.idElem, id, e.idElem, e.missingCode, id)
			continue
		}
		state, members, events := fields(&f)
		prev := *state
		*state = e.runningState
		if terminate {
			*state = e.terminatingState
			ec2TerminateFleetInstances(r.Context(), ec2FleetMemberIDs(members))
		}
		*events = append(*events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: *state})
		if terminate && ec2FleetInstancesGone(members) {
			*state = e.endedState
			*events = append(*events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: *state})
		}
		store.Put(id, f)
		fmt.Fprintf(&success, "<item><current%s>%s</current%s><previous%s>%s</previous%s><%s>%s</%s></item>", e.stateElem, *state, e.stateElem, e.stateElem, prev, e.stateElem, e.idElem, id, e.idElem)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<%sResponse %s><requestId>%s</requestId><%s>%s</%s><%s>%s</%s></%sResponse>`,
		e.action, ec2Xmlns(), sim.NewUUID(), e.successSet, success.String(), e.successSet, e.failedSet, failed.String(), e.failedSet, e.action)
}

// ec2SettleEndingFleets moves each fleet that is terminating its instances on
// deletion or cancellation to its final state once none is left.
func ec2SettleEndingFleets() {
	ec2FleetMu.Lock()
	defer ec2FleetMu.Unlock()
	for _, f := range ec2Fleets.List() {
		if f.FleetState == "deleted-terminating" && ec2FleetInstancesGone(f.Members) {
			ec2Fleets.Update(f.FleetId, func(held *EC2Fleet) {
				held.FleetState = "deleted"
				held.Events = append(held.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "deleted"})
			})
		}
	}
	for _, sfr := range ec2SpotFleetRequests.List() {
		if sfr.SpotFleetRequestState == "cancelled_terminating" && ec2FleetInstancesGone(sfr.Members) {
			ec2SpotFleetRequests.Update(sfr.SpotFleetRequestId, func(held *EC2SpotFleetRequest) {
				held.SpotFleetRequestState = "cancelled"
				held.Events = append(held.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "cancelled"})
			})
		}
	}
}

func ec2FleetInstancesGone(members []EC2FleetMember) bool {
	for _, m := range members {
		if inst, ok := ec2Instances.Get(m.InstanceId); ok && inst.State != "terminated" {
			return false
		}
	}
	return true
}

func handleRequestSpotInstances(w http.ResponseWriter, r *http.Request) {
	count := ec2AtoiOr(r.FormValue("InstanceCount"), 1)
	reqType := firstNonEmpty(r.FormValue("Type"), "one-time")
	spot := ec2SpotLaunch{
		MaxPrice:                     r.FormValue("SpotPrice"),
		SpotInstanceType:             reqType,
		InstanceInterruptionBehavior: firstNonEmpty(r.FormValue("InstanceInterruptionBehavior"), "terminate"),
	}
	const s = "LaunchSpecification."
	params := map[string]string{
		"ImageId":                 r.FormValue(s + "ImageId"),
		"InstanceType":            r.FormValue(s + "InstanceType"),
		"KeyName":                 r.FormValue(s + "KeyName"),
		"SubnetId":                r.FormValue(s + "SubnetId"),
		"UserData":                r.FormValue(s + "UserData"),
		"EbsOptimized":            r.FormValue(s + "EbsOptimized"),
		"Monitoring.Enabled":      r.FormValue(s + "Monitoring.Enabled"),
		"IamInstanceProfile.Arn":  r.FormValue(s + "IamInstanceProfile.Arn"),
		"IamInstanceProfile.Name": r.FormValue(s + "IamInstanceProfile.Name"),
	}
	for k := 1; ; k++ {
		group := r.FormValue(fmt.Sprintf("%sSecurityGroupId.%d", s, k))
		if group == "" {
			break
		}
		params[fmt.Sprintf("SecurityGroupId.%d", k)] = group
	}
	if zone := r.FormValue(s + "Placement.AvailabilityZone"); zone != "" && params["SubnetId"] == "" {
		if params["SubnetId"] = ec2DefaultSubnetInZone(zone); params["SubnetId"] == "" {
			ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Invalid availability zone: [%s]", zone), http.StatusBadRequest)
			return
		}
	}
	tags := ec2TagSpecsFor(r, "TagSpecification", "spot-instances-request")
	var items strings.Builder
	for i := 0; i < count; i++ {
		inst, refusal := ec2LaunchOne(r.Context(), params, nil, &spot)
		var sir EC2SpotInstanceRequest
		switch {
		case refusal == nil:
			sir, _ = ec2SpotInstanceRequests.Get(inst.SpotInstanceRequestId)
		case ec2IsCapacityError(refusal.Code):
			// The request stays open until capacity frees; nothing retries it.
			now := ec2NowMilli()
			sir = EC2SpotInstanceRequest{
				SpotInstanceRequestId: ec2ID("sir"), SpotPrice: spot.MaxPrice, Type: reqType,
				State: "open", StatusCode: "capacity-not-available", StatusMessage: "There is not enough capacity available for the instances that you requested.",
				StatusUpdateTime: now, ProductDescription: "Linux/UNIX", InstanceInterruptionBehavior: spot.InstanceInterruptionBehavior,
				CreateTime: now, ImageId: params["ImageId"], LaunchInstanceType: firstNonEmpty(params["InstanceType"], "t3.micro"),
			}
		default:
			ec2ErrorXML(w, refusal.Code, refusal.Message, refusal.Status)
			return
		}
		sir.ValidFrom = r.FormValue("ValidFrom")
		sir.ValidUntil = r.FormValue("ValidUntil")
		sir.Tags = tags
		ec2SpotInstanceRequests.Put(sir.SpotInstanceRequestId, sir)
		items.WriteString("<item>" + ec2SpotInstanceRequestXML(sir) + "</item>")
	}
	ec2WriteResponse(w, "RequestSpotInstances", "<spotInstanceRequestSet>"+items.String()+"</spotInstanceRequestSet>")
}

func ec2SpotInstanceRequestXML(sir EC2SpotInstanceRequest) string {
	validFrom := ""
	if sir.ValidFrom != "" {
		validFrom = fmt.Sprintf("<validFrom>%s</validFrom>", sir.ValidFrom)
	}
	validUntil := ""
	if sir.ValidUntil != "" {
		validUntil = fmt.Sprintf("<validUntil>%s</validUntil>", sir.ValidUntil)
	}
	instance := ""
	if sir.InstanceId != "" {
		instance = fmt.Sprintf("<instanceId>%s</instanceId>", sir.InstanceId)
	}
	launchSpec := fmt.Sprintf("<launchSpecification><imageId>%s</imageId><instanceType>%s</instanceType></launchSpecification>", sir.ImageId, sir.LaunchInstanceType)
	return fmt.Sprintf("<spotInstanceRequestId>%s</spotInstanceRequestId><spotPrice>%s</spotPrice><type>%s</type><state>%s</state><status><code>%s</code><message>%s</message><updateTime>%s</updateTime></status>%s<productDescription>%s</productDescription>%s<launchedAvailabilityZone>%s</launchedAvailabilityZone><instanceInterruptionBehavior>%s</instanceInterruptionBehavior>%s%s<createTime>%s</createTime>%s",
		sir.SpotInstanceRequestId, sir.SpotPrice, sir.Type, sir.State, sir.StatusCode,
		xmlEscape(sir.StatusMessage), sir.StatusUpdateTime, launchSpec, sir.ProductDescription, instance,
		sir.LaunchedAvailabilityZone, sir.InstanceInterruptionBehavior, validFrom, validUntil,
		sir.CreateTime, writeTagSetXML(sir.Tags))
}

func handleDescribeSpotInstanceRequests(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "SpotInstanceRequestId")
	filters := ec2Filters(r)
	results := make([]EC2SpotInstanceRequest, 0)
	if len(ids) > 0 {
		for _, id := range ids {
			sir, ok := ec2SpotInstanceRequests.Get(id)
			if !ok {
				ec2ErrorXML(w, "InvalidSpotInstanceRequestID.NotFound", fmt.Sprintf("The spot instance request ID %q does not exist", id), http.StatusBadRequest)
				return
			}
			results = append(results, sir)
		}
	} else {
		for _, sir := range ec2SpotInstanceRequests.List() {
			if !ec2SpotRequestMatchesFilters(sir, filters) {
				continue
			}
			results = append(results, sir)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].SpotInstanceRequestId < results[j].SpotInstanceRequestId })
	var items strings.Builder
	for _, sir := range results {
		items.WriteString("<item>")
		items.WriteString(ec2SpotInstanceRequestXML(sir))
		items.WriteString("</item>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeSpotInstanceRequestsResponse %s><requestId>%s</requestId><spotInstanceRequestSet>%s</spotInstanceRequestSet></DescribeSpotInstanceRequestsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func ec2SpotRequestMatchesFilters(sir EC2SpotInstanceRequest, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"state":                    sir.State,
		"spot-instance-request-id": sir.SpotInstanceRequestId,
		"instance-id":              sir.InstanceId,
		"launch.instance-type":     sir.LaunchInstanceType,
	}, sir.Tags)
}

func handleCancelSpotInstanceRequests(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "SpotInstanceRequestId")
	var items strings.Builder
	for _, id := range ids {
		sir, ok := ec2SpotInstanceRequests.Get(id)
		if !ok {
			ec2ErrorXML(w, "InvalidSpotInstanceRequestID.NotFound", fmt.Sprintf("The spot instance request ID %q does not exist", id), http.StatusBadRequest)
			return
		}
		sir.State = "cancelled"
		sir.StatusCode = "canceled-before-fulfillment"
		ec2SpotInstanceRequests.Put(id, sir)
		fmt.Fprintf(&items, "<item><spotInstanceRequestId>%s</spotInstanceRequestId><state>cancelled</state></item>", id)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CancelSpotInstanceRequestsResponse %s><requestId>%s</requestId><spotInstanceRequestSet>%s</spotInstanceRequestSet></CancelSpotInstanceRequestsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleRequestSpotFleet(w http.ResponseWriter, r *http.Request) {
	const p = "SpotFleetRequestConfig."
	role := r.FormValue(p + "IamFleetRole")
	if role == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SpotFleetRequestConfig.IamFleetRole", http.StatusBadRequest)
		return
	}
	targetRaw := r.FormValue(p + "TargetCapacity")
	if targetRaw == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SpotFleetRequestConfig.TargetCapacity", http.StatusBadRequest)
		return
	}
	var candidates []EC2FleetCandidate
	var problem *awsCallError
	switch {
	case ec2HasFormPrefix(r, p+"LaunchSpecifications.1"):
		candidates, problem = ec2SpotFleetSpecCandidates(r, p+"LaunchSpecifications")
	case ec2HasFormPrefix(r, p+"LaunchTemplateConfigs.1"):
		candidates, problem = ec2FleetLaunchTemplateCandidates(r, p+"LaunchTemplateConfigs", "SpotPrice")
	default:
		problem = &awsCallError{Status: http.StatusBadRequest, Code: "MissingParameter", Message: "The request must contain the parameter SpotFleetRequestConfig.LaunchSpecifications or SpotFleetRequestConfig.LaunchTemplateConfigs"}
	}
	if problem != nil {
		ec2ErrorXML(w, problem.Code, problem.Message, problem.Status)
		return
	}
	now := ec2NowMilli()
	sfr := EC2SpotFleetRequest{
		SpotFleetRequestId:              ec2ID("sfr"),
		SpotFleetRequestState:           "submitted",
		CreateTime:                      now,
		IamFleetRole:                    role,
		AllocationStrategy:              firstNonEmpty(r.FormValue(p+"AllocationStrategy"), "lowestPrice"),
		OnDemandAllocationStrategy:      firstNonEmpty(r.FormValue(p+"OnDemandAllocationStrategy"), "lowestPrice"),
		ExcessCapacityTerminationPolicy: r.FormValue(p + "ExcessCapacityTerminationPolicy"),
		TargetCapacity:                  ec2AtoiOr(targetRaw, 0),
		OnDemandTargetCapacity:          ec2AtoiOr(r.FormValue(p+"OnDemandTargetCapacity"), 0),
		SpotPrice:                       r.FormValue(p + "SpotPrice"),
		Type:                            firstNonEmpty(r.FormValue(p+"Type"), "maintain"),
		ValidFrom:                       r.FormValue(p + "ValidFrom"),
		ValidUntil:                      r.FormValue(p + "ValidUntil"),
		TerminateInstancesWithExp:       r.FormValue(p+"TerminateInstancesWithExpiration") == "true",
		ReplaceUnhealthyInstances:       r.FormValue(p+"ReplaceUnhealthyInstances") == "true",
		InstanceInterruptionBehavior:    firstNonEmpty(r.FormValue(p+"InstanceInterruptionBehavior"), "terminate"),
		Candidates:                      candidates,
		Events:                          []EC2FleetEvent{{Timestamp: now, Type: ec2EventFleetChange, SubType: "submitted"}},
		Tags:                            ec2TagSpecsFor(r, p+"TagSpecification", "spot-fleet-request"),
	}
	ec2FleetMu.Lock()
	ec2FillSpotFleet(r.Context(), &sfr, false)
	ec2SpotFleetRequests.Put(sfr.SpotFleetRequestId, sfr)
	ec2FleetMu.Unlock()
	ec2WriteResponse(w, "RequestSpotFleet", "<spotFleetRequestId>"+sfr.SpotFleetRequestId+"</spotFleetRequestId>")
}

// ec2FillSpotFleet launches toward a Spot Fleet's targets: the On-Demand
// target On-Demand and the rest as Spot Instances.
func ec2FillSpotFleet(ctx context.Context, sfr *EC2SpotFleetRequest, shrink bool) {
	if sfr.SpotFleetRequestState == "submitted" {
		sfr.SpotFleetRequestState = "active"
		sfr.Events = append(sfr.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "active"})
	}
	fill := ec2FleetFill{
		ctx:        ctx,
		candidates: sfr.Candidates,
		systemTags: []EC2Tag{{Key: "aws:ec2spot:fleet-request-id", Value: sfr.SpotFleetRequestId}},
		spot:       ec2SpotLaunch{MaxPrice: sfr.SpotPrice, InstanceInterruptionBehavior: sfr.InstanceInterruptionBehavior},
		members:    sfr.Members,
		events:     sfr.Events,
	}
	onDemandTarget := float64(min(sfr.OnDemandTargetCapacity, sfr.TargetCapacity))
	spotTarget := float64(sfr.TargetCapacity) - onDemandTarget
	if shrink && sfr.ExcessCapacityTerminationPolicy != "noTermination" {
		fill.shrink(ec2LifecycleOnDemand, onDemandTarget)
		fill.shrink(ec2LifecycleSpot, spotTarget)
	}
	met := fill.run(ec2LifecycleOnDemand, onDemandTarget)
	met = fill.run(ec2LifecycleSpot, spotTarget) && met
	sfr.Members, sfr.Events = fill.members, fill.events
	sfr.Errors = append(sfr.Errors, fill.errors...)
	sfr.ActivityStatus = ec2FleetActivity(met, len(fill.errors))
}

func ec2SpotFleetConfigXML(sfr EC2SpotFleetRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<allocationStrategy>%s</allocationStrategy><onDemandAllocationStrategy>%s</onDemandAllocationStrategy>", sfr.AllocationStrategy, sfr.OnDemandAllocationStrategy)
	if sfr.ExcessCapacityTerminationPolicy != "" {
		fmt.Fprintf(&b, "<excessCapacityTerminationPolicy>%s</excessCapacityTerminationPolicy>", sfr.ExcessCapacityTerminationPolicy)
	}
	fmt.Fprintf(&b, "<fulfilledCapacity>%s</fulfilledCapacity><onDemandFulfilledCapacity>%s</onDemandFulfilledCapacity><iamFleetRole>%s</iamFleetRole>",
		ec2FloatStr(ec2FleetFulfilled(sfr.Members, "")), ec2FloatStr(ec2FleetFulfilled(sfr.Members, ec2LifecycleOnDemand)), sfr.IamFleetRole)
	var specs strings.Builder
	for i, c := range sfr.Candidates {
		if c.LaunchTemplateId != "" || (i > 0 && sfr.Candidates[i-1].Config == c.Config) {
			continue
		}
		specs.WriteString("<item>")
		if c.ImageId != "" {
			fmt.Fprintf(&specs, "<imageId>%s</imageId>", c.ImageId)
		}
		if c.InstanceType != "" {
			fmt.Fprintf(&specs, "<instanceType>%s</instanceType>", c.InstanceType)
		}
		if c.AvailabilityZone != "" {
			fmt.Fprintf(&specs, "<placement><availabilityZone>%s</availabilityZone></placement>", c.AvailabilityZone)
		}
		var subnets []string
		for _, s := range sfr.Candidates {
			if s.Config == c.Config && s.SubnetId != "" && c.AvailabilityZone == "" {
				subnets = append(subnets, s.SubnetId)
			}
		}
		if len(subnets) > 0 {
			fmt.Fprintf(&specs, "<subnetId>%s</subnetId>", strings.Join(subnets, ","))
		}
		if price := firstNonEmpty(c.MaxPrice, sfr.SpotPrice); price != "" {
			fmt.Fprintf(&specs, "<spotPrice>%s</spotPrice>", price)
		}
		if c.WeightStated {
			fmt.Fprintf(&specs, "<weightedCapacity>%s</weightedCapacity>", ec2FloatStr(c.WeightedCapacity))
		}
		specs.WriteString("</item>")
	}
	if specs.Len() > 0 {
		b.WriteString("<launchSpecifications>" + specs.String() + "</launchSpecifications>")
	} else {
		b.WriteString(ec2FleetLaunchTemplateConfigsXML(sfr.Candidates, "spotPrice"))
	}
	if sfr.SpotPrice != "" {
		fmt.Fprintf(&b, "<spotPrice>%s</spotPrice>", sfr.SpotPrice)
	}
	fmt.Fprintf(&b, "<targetCapacity>%d</targetCapacity><onDemandTargetCapacity>%d</onDemandTargetCapacity><terminateInstancesWithExpiration>%t</terminateInstancesWithExpiration><type>%s</type>",
		sfr.TargetCapacity, sfr.OnDemandTargetCapacity, sfr.TerminateInstancesWithExp, sfr.Type)
	if sfr.ValidFrom != "" {
		fmt.Fprintf(&b, "<validFrom>%s</validFrom>", sfr.ValidFrom)
	}
	if sfr.ValidUntil != "" {
		fmt.Fprintf(&b, "<validUntil>%s</validUntil>", sfr.ValidUntil)
	}
	fmt.Fprintf(&b, "<replaceUnhealthyInstances>%t</replaceUnhealthyInstances><instanceInterruptionBehavior>%s</instanceInterruptionBehavior>",
		sfr.ReplaceUnhealthyInstances, sfr.InstanceInterruptionBehavior)
	return b.String()
}

func handleDescribeSpotFleetRequests(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "SpotFleetRequestId")
	results := make([]EC2SpotFleetRequest, 0)
	if len(ids) > 0 {
		for _, id := range ids {
			sfr, ok := ec2SpotFleetRequests.Get(id)
			if !ok {
				ec2ErrorXML(w, "InvalidSpotFleetRequestId.NotFound", fmt.Sprintf("The spot fleet request ID %q does not exist", id), http.StatusBadRequest)
				return
			}
			results = append(results, sfr)
		}
	} else {
		results = append(results, ec2SpotFleetRequests.List()...)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].SpotFleetRequestId < results[j].SpotFleetRequestId })
	var items strings.Builder
	for _, sfr := range results {
		fmt.Fprintf(&items, "<item><activityStatus>%s</activityStatus><createTime>%s</createTime><spotFleetRequestConfig>%s</spotFleetRequestConfig><spotFleetRequestId>%s</spotFleetRequestId><spotFleetRequestState>%s</spotFleetRequestState>%s</item>",
			sfr.ActivityStatus, sfr.CreateTime, ec2SpotFleetConfigXML(sfr), sfr.SpotFleetRequestId, sfr.SpotFleetRequestState, writeTagSetXML(sfr.Tags))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeSpotFleetRequestsResponse %s><requestId>%s</requestId><spotFleetRequestConfigSet>%s</spotFleetRequestConfigSet></DescribeSpotFleetRequestsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleDescribeSpotFleetInstances(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("SpotFleetRequestId")
	sfr, ok := ec2Find(w, ec2SpotFleetRequests, id, "InvalidSpotFleetRequestId.NotFound", "The spot fleet request ID %q does not exist")
	if !ok {
		return
	}
	ec2WriteResponse(w, "DescribeSpotFleetInstances", "<spotFleetRequestId>"+id+"</spotFleetRequestId>"+ec2ActiveInstancesXML(sfr.Members))
}

func handleDescribeSpotFleetRequestHistory(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("SpotFleetRequestId")
	sfr, ok := ec2Find(w, ec2SpotFleetRequests, id, "InvalidSpotFleetRequestId.NotFound", "The spot fleet request ID %q does not exist")
	if !ok {
		return
	}
	since, ok := ec2HistoryStart(w, r)
	if !ok {
		return
	}
	ec2WriteFleetHistory(w, "DescribeSpotFleetRequestHistory", "spotFleetRequestId", id, since, sfr.Events, nil)
}

func handleModifySpotFleetRequest(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("SpotFleetRequestId")
	ec2FleetMu.Lock()
	defer ec2FleetMu.Unlock()
	sfr, ok := ec2Find(w, ec2SpotFleetRequests, id, "InvalidSpotFleetRequestId.NotFound", "The spot fleet request ID %q does not exist")
	if !ok {
		return
	}
	if sfr.Type != "maintain" {
		ec2ErrorXML(w, "UnsupportedOperation", fmt.Sprintf("You can only modify a Spot Fleet request of type maintain. The Spot Fleet request %s is of type %s.", id, sfr.Type), http.StatusBadRequest)
		return
	}
	if sfr.SpotFleetRequestState != "active" {
		ec2ErrorXML(w, "IncorrectState", fmt.Sprintf("The Spot Fleet request %s is in the %s state.", id, sfr.SpotFleetRequestState), http.StatusBadRequest)
		return
	}
	if ec2HasFormPrefix(r, "LaunchTemplateConfig.1") {
		candidates, problem := ec2FleetLaunchTemplateCandidates(r, "LaunchTemplateConfig", "SpotPrice")
		if problem != nil {
			ec2ErrorXML(w, problem.Code, problem.Message, problem.Status)
			return
		}
		sfr.Candidates = candidates
	}
	if v := r.FormValue("ExcessCapacityTerminationPolicy"); v != "" {
		sfr.ExcessCapacityTerminationPolicy = v
	}
	sfr.TargetCapacity = ec2AtoiOr(r.FormValue("TargetCapacity"), sfr.TargetCapacity)
	sfr.OnDemandTargetCapacity = ec2AtoiOr(r.FormValue("OnDemandTargetCapacity"), sfr.OnDemandTargetCapacity)
	sfr.Events = append(sfr.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "modify_in_progress"})
	ec2FillSpotFleet(r.Context(), &sfr, true)
	sfr.Events = append(sfr.Events, EC2FleetEvent{Timestamp: ec2NowMilli(), Type: ec2EventFleetChange, SubType: "modify_succeeded"})
	ec2SpotFleetRequests.Put(id, sfr)
	ec2WriteResponse(w, "ModifySpotFleetRequest", "<return>true</return>")
}

func handleCancelSpotFleetRequests(w http.ResponseWriter, r *http.Request) {
	ec2EndFleets(w, r, ec2FleetEnding{
		action: "CancelSpotFleetRequests", idParam: "SpotFleetRequestId", idElem: "spotFleetRequestId", stateElem: "SpotFleetRequestState",
		missingCode: "InvalidSpotFleetRequestId.NotFound", missingMsg: "The spot fleet request ID %s does not exist",
		successSet: "successfulFleetRequestSet", failedSet: "unsuccessfulFleetRequestSet",
		runningState: "cancelled_running", terminatingState: "cancelled_terminating", endedState: "cancelled",
	}, ec2SpotFleetRequests, func(s *EC2SpotFleetRequest) (*string, []EC2FleetMember, *[]EC2FleetEvent) {
		return &s.SpotFleetRequestState, s.Members, &s.Events
	})
}

func handleCreateSpotDatafeedSubscription(w http.ResponseWriter, r *http.Request) {
	bucket := r.FormValue("Bucket")
	if bucket == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter Bucket", http.StatusBadRequest)
		return
	}
	sub := EC2SpotDatafeedSubscription{
		Bucket:  bucket,
		Prefix:  r.FormValue("Prefix"),
		OwnerId: ec2Owner(),
		State:   "Active",
	}
	ec2SpotDatafeed.Put("default", sub)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateSpotDatafeedSubscriptionResponse %s><requestId>%s</requestId><spotDatafeedSubscription>%s</spotDatafeedSubscription></CreateSpotDatafeedSubscriptionResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2SpotDatafeedXML(sub))
}

func ec2SpotDatafeedXML(sub EC2SpotDatafeedSubscription) string {
	prefix := ""
	if sub.Prefix != "" {
		prefix = fmt.Sprintf("<prefix>%s</prefix>", xmlEscape(sub.Prefix))
	}
	return fmt.Sprintf("<ownerId>%s</ownerId><bucket>%s</bucket>%s<state>%s</state>", sub.OwnerId, xmlEscape(sub.Bucket), prefix, sub.State)
}

func handleDescribeSpotDatafeedSubscription(w http.ResponseWriter, r *http.Request) {
	sub, ok := ec2SpotDatafeed.Get("default")
	if !ok {
		ec2ErrorXML(w, "InvalidSpotDatafeed.NotFound", "There is no data feed for the account.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeSpotDatafeedSubscriptionResponse %s><requestId>%s</requestId><spotDatafeedSubscription>%s</spotDatafeedSubscription></DescribeSpotDatafeedSubscriptionResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2SpotDatafeedXML(sub))
}

func handleDeleteSpotDatafeedSubscription(w http.ResponseWriter, r *http.Request) {
	ec2SpotDatafeed.Delete("default")
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteSpotDatafeedSubscriptionResponse %s><requestId>%s</requestId><return>true</return></DeleteSpotDatafeedSubscriptionResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleDescribeSpotPriceHistory(w http.ResponseWriter, r *http.Request) {
	instanceTypes := ec2ParamList(r, "InstanceType")
	if len(instanceTypes) == 0 {
		instanceTypes = []string{"t3.micro", "t3.small"}
	}
	products := ec2ParamList(r, "ProductDescription")
	if len(products) == 0 {
		products = []string{"Linux/UNIX"}
	}
	az := r.FormValue("AvailabilityZone")
	if az == "" {
		az = awsAvailabilityZone()
	}
	now := ec2NowMilli()
	var items strings.Builder
	prices := map[string]string{"t3.micro": "0.0035", "t3.small": "0.0069", "t3.medium": "0.0139"}
	for _, it := range instanceTypes {
		price := prices[it]
		if price == "" {
			price = "0.0100"
		}
		for _, pd := range products {
			fmt.Fprintf(&items, "<item><instanceType>%s</instanceType><productDescription>%s</productDescription><spotPrice>%s</spotPrice><timestamp>%s</timestamp><availabilityZone>%s</availabilityZone></item>",
				it, pd, price, now, az)
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeSpotPriceHistoryResponse %s><requestId>%s</requestId><spotPriceHistorySet>%s</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleDescribeScheduledInstanceAvailability(w http.ResponseWriter, r *http.Request) {
	az := awsAvailabilityZone()
	token := sim.NewUUID()
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeScheduledInstanceAvailabilityResponse %s><requestId>%s</requestId><scheduledInstanceAvailabilitySet><item><availabilityZone>%s</availabilityZone><availableInstanceCount>20</availableInstanceCount><firstSlotStartTime>%s</firstSlotStartTime><hourlyPrice>0.095</hourlyPrice><instanceType>c4.large</instanceType><maxTermDurationInDays>366</maxTermDurationInDays><minTermDurationInDays>31</minTermDurationInDays><networkPlatform>EC2-VPC</networkPlatform><platform>Linux/UNIX</platform><purchaseToken>%s</purchaseToken><recurrence><frequency>Weekly</frequency><interval>1</interval><occurrenceDaySet><item>1</item></occurrenceDaySet><occurrenceRelativeToEnd>false</occurrenceRelativeToEnd></recurrence><slotDurationInHours>23</slotDurationInHours><totalScheduledInstanceHours>1219</totalScheduledInstanceHours></item></scheduledInstanceAvailabilitySet></DescribeScheduledInstanceAvailabilityResponse>`,
		ec2Xmlns(), sim.NewUUID(), az, ec2NowMilli(), token)
}

func handlePurchaseScheduledInstances(w http.ResponseWriter, r *http.Request) {
	count := ec2AtoiOr(r.FormValue("PurchaseRequest.1.InstanceCount"), 1)
	now := ec2NowMilli()
	si := EC2ScheduledInstance{
		ScheduledInstanceId:         "sci-" + sim.NewUUID()[:17],
		AvailabilityZone:            awsAvailabilityZone(),
		InstanceType:                "c4.large",
		Platform:                    "Linux/UNIX",
		NetworkPlatform:             "EC2-VPC",
		InstanceCount:               count,
		SlotDurationInHours:         23,
		HourlyPrice:                 "0.095",
		TotalScheduledInstanceHours: 1219,
		CreateDate:                  now,
		TermStartDate:               now,
		NextSlotStartTime:           now,
		RecurrenceFrequency:         "Weekly",
		RecurrenceInterval:          1,
	}
	ec2ScheduledInstances.Put(si.ScheduledInstanceId, si)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<PurchaseScheduledInstancesResponse %s><requestId>%s</requestId><scheduledInstanceSet><item>%s</item></scheduledInstanceSet></PurchaseScheduledInstancesResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2ScheduledInstanceXML(si))
}

func ec2ScheduledInstanceXML(si EC2ScheduledInstance) string {
	return fmt.Sprintf("<scheduledInstanceId>%s</scheduledInstanceId><availabilityZone>%s</availabilityZone><instanceType>%s</instanceType><platform>%s</platform><networkPlatform>%s</networkPlatform><instanceCount>%d</instanceCount><slotDurationInHours>%d</slotDurationInHours><hourlyPrice>%s</hourlyPrice><totalScheduledInstanceHours>%d</totalScheduledInstanceHours><createDate>%s</createDate><termStartDate>%s</termStartDate><nextSlotStartTime>%s</nextSlotStartTime><recurrence><frequency>%s</frequency><interval>%d</interval></recurrence>",
		si.ScheduledInstanceId, si.AvailabilityZone, si.InstanceType, si.Platform, si.NetworkPlatform,
		si.InstanceCount, si.SlotDurationInHours, si.HourlyPrice, si.TotalScheduledInstanceHours,
		si.CreateDate, si.TermStartDate, si.NextSlotStartTime, si.RecurrenceFrequency, si.RecurrenceInterval)
}

func handleDescribeScheduledInstances(w http.ResponseWriter, r *http.Request) {
	ec2DescribeEach(w, r, ec2ScheduledInstances, "ScheduledInstanceId", "InvalidScheduledInstance", "The scheduled instance ID %q does not exist",
		func(it EC2ScheduledInstance) string { return it.ScheduledInstanceId }, ec2ScheduledInstanceXML, "DescribeScheduledInstances", "scheduledInstanceSet")
}

func handleRunScheduledInstances(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("ScheduledInstanceId")
	si, ok := ec2ScheduledInstances.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidScheduledInstance", fmt.Sprintf("The scheduled instance ID %q does not exist", id), http.StatusBadRequest)
		return
	}
	const s = "LaunchSpecification."
	if r.FormValue(s+"ImageId") == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter LaunchSpecification.ImageId", http.StatusBadRequest)
		return
	}
	count := ec2AtoiOr(r.FormValue("InstanceCount"), 1)
	if count < 1 || count > si.InstanceCount {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("The instance count %d is outside the %d instances the Scheduled Instance %s holds.", count, si.InstanceCount, id), http.StatusBadRequest)
		return
	}
	// The launch must match the schedule's instance type and Availability Zone.
	if t := r.FormValue(s + "InstanceType"); t != "" && t != si.InstanceType {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("The instance type %s does not match the instance type %s of the Scheduled Instance %s.", t, si.InstanceType, id), http.StatusBadRequest)
		return
	}
	params := map[string]string{
		"ImageId":                 r.FormValue(s + "ImageId"),
		"InstanceType":            si.InstanceType,
		"KeyName":                 r.FormValue(s + "KeyName"),
		"SubnetId":                r.FormValue(s + "SubnetId"),
		"UserData":                r.FormValue(s + "UserData"),
		"EbsOptimized":            r.FormValue(s + "EbsOptimized"),
		"Monitoring.Enabled":      r.FormValue(s + "Monitoring.Enabled"),
		"IamInstanceProfile.Arn":  r.FormValue(s + "IamInstanceProfile.Arn"),
		"IamInstanceProfile.Name": r.FormValue(s + "IamInstanceProfile.Name"),
	}
	for k := 1; ; k++ {
		group := r.FormValue(fmt.Sprintf("%sSecurityGroupId.%d", s, k))
		if group == "" {
			break
		}
		params[fmt.Sprintf("SecurityGroupId.%d", k)] = group
	}
	if params["SubnetId"] == "" {
		params["SubnetId"] = ec2DefaultSubnetInZone(si.AvailabilityZone)
	} else if subnet, ok := ec2Subnets.Get(params["SubnetId"]); ok && subnet.AvailabilityZone != si.AvailabilityZone {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("The subnet %s is not in the Availability Zone %s of the Scheduled Instance %s.", subnet.SubnetId, si.AvailabilityZone, id), http.StatusBadRequest)
		return
	}
	var items strings.Builder
	for i := 0; i < count; i++ {
		inst, refusal := ec2LaunchOne(r.Context(), params, nil, nil)
		if refusal != nil {
			ec2ErrorXML(w, refusal.Code, refusal.Message, refusal.Status)
			return
		}
		fmt.Fprintf(&items, "<item>%s</item>", inst.InstanceId)
	}
	ec2WriteResponse(w, "RunScheduledInstances", "<instanceIdSet>"+items.String()+"</instanceIdSet>")
}

// The simulator advertises a small catalog of offerings.
var ec2HostOfferings = []EC2HostReservation{
	{OfferingId: "hro-0123456789abcdef0", InstanceFamily: "m4", PaymentOption: "NoUpfront", HourlyPrice: "1.499", UpfrontPrice: "0.0", CurrencyCode: "USD", Duration: 31536000},
	{OfferingId: "hro-fedcba9876543210f", InstanceFamily: "c5", PaymentOption: "AllUpfront", HourlyPrice: "0.0", UpfrontPrice: "12000.0", CurrencyCode: "USD", Duration: 94608000},
}

func ec2HostOfferingByID(id string) (EC2HostReservation, bool) {
	for _, o := range ec2HostOfferings {
		if o.OfferingId == id {
			return o, true
		}
	}
	return EC2HostReservation{}, false
}

func handleDescribeHostReservationOfferings(w http.ResponseWriter, r *http.Request) {
	var items strings.Builder
	for _, o := range ec2HostOfferings {
		fmt.Fprintf(&items, "<item><offeringId>%s</offeringId><instanceFamily>%s</instanceFamily><paymentOption>%s</paymentOption><hourlyPrice>%s</hourlyPrice><upfrontPrice>%s</upfrontPrice><currencyCode>%s</currencyCode><duration>%d</duration></item>",
			o.OfferingId, o.InstanceFamily, o.PaymentOption, o.HourlyPrice, o.UpfrontPrice, o.CurrencyCode, o.Duration)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeHostReservationOfferingsResponse %s><requestId>%s</requestId><offeringSet>%s</offeringSet></DescribeHostReservationOfferingsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleGetHostReservationPurchasePreview(w http.ResponseWriter, r *http.Request) {
	offeringID := r.FormValue("OfferingId")
	o, ok := ec2HostOfferingByID(offeringID)
	if !ok {
		ec2ErrorXML(w, "InvalidHostReservationOfferingId.NotFound", fmt.Sprintf("The offering ID %q does not exist", offeringID), http.StatusBadRequest)
		return
	}
	hostIDs := ec2ParamList(r, "HostIdSet")
	var hostSet strings.Builder
	for _, h := range hostIDs {
		fmt.Fprintf(&hostSet, "<item>%s</item>", h)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetHostReservationPurchasePreviewResponse %s><requestId>%s</requestId><currencyCode>%s</currencyCode><totalHourlyPrice>%s</totalHourlyPrice><totalUpfrontPrice>%s</totalUpfrontPrice><purchase><item><instanceFamily>%s</instanceFamily><paymentOption>%s</paymentOption><hourlyPrice>%s</hourlyPrice><upfrontPrice>%s</upfrontPrice><currencyCode>%s</currencyCode><duration>%d</duration><hostIdSet>%s</hostIdSet></item></purchase></GetHostReservationPurchasePreviewResponse>`,
		ec2Xmlns(), sim.NewUUID(), o.CurrencyCode, o.HourlyPrice, o.UpfrontPrice,
		o.InstanceFamily, o.PaymentOption, o.HourlyPrice, o.UpfrontPrice, o.CurrencyCode, o.Duration, hostSet.String())
}

func handlePurchaseHostReservation(w http.ResponseWriter, r *http.Request) {
	offeringID := r.FormValue("OfferingId")
	o, ok := ec2HostOfferingByID(offeringID)
	if !ok {
		ec2ErrorXML(w, "InvalidHostReservationOfferingId.NotFound", fmt.Sprintf("The offering ID %q does not exist", offeringID), http.StatusBadRequest)
		return
	}
	hostIDs := ec2ParamList(r, "HostIdSet")
	now := ec2NowMilli()
	hr := EC2HostReservation{
		HostReservationId: "hr-" + sim.NewUUID()[:17],
		OfferingId:        offeringID,
		InstanceFamily:    o.InstanceFamily,
		HostIdSet:         hostIDs,
		Count:             max(len(hostIDs), 1),
		State:             "active",
		PaymentOption:     o.PaymentOption,
		HourlyPrice:       o.HourlyPrice,
		UpfrontPrice:      o.UpfrontPrice,
		CurrencyCode:      o.CurrencyCode,
		Duration:          o.Duration,
		Start:             now,
		Tags:              ec2ParseTagSpecs(r),
	}
	ec2HostReservations.Put(hr.HostReservationId, hr)
	var hostSet strings.Builder
	for _, h := range hostIDs {
		fmt.Fprintf(&hostSet, "<item>%s</item>", h)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<PurchaseHostReservationResponse %s><requestId>%s</requestId><clientToken>%s</clientToken><currencyCode>%s</currencyCode><totalHourlyPrice>%s</totalHourlyPrice><totalUpfrontPrice>%s</totalUpfrontPrice><purchase><item><hostReservationId>%s</hostReservationId><instanceFamily>%s</instanceFamily><paymentOption>%s</paymentOption><hourlyPrice>%s</hourlyPrice><upfrontPrice>%s</upfrontPrice><currencyCode>%s</currencyCode><duration>%d</duration><hostIdSet>%s</hostIdSet></item></purchase></PurchaseHostReservationResponse>`,
		ec2Xmlns(), sim.NewUUID(), r.FormValue("ClientToken"), o.CurrencyCode, o.HourlyPrice, o.UpfrontPrice,
		hr.HostReservationId, o.InstanceFamily, o.PaymentOption, o.HourlyPrice, o.UpfrontPrice, o.CurrencyCode, o.Duration, hostSet.String())
}

func handleDescribeHostReservations(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "HostReservationIdSet")
	results := make([]EC2HostReservation, 0)
	if len(ids) > 0 {
		for _, id := range ids {
			hr, ok := ec2HostReservations.Get(id)
			if !ok {
				ec2ErrorXML(w, "InvalidHostReservationId.NotFound", fmt.Sprintf("The host reservation ID %q does not exist", id), http.StatusBadRequest)
				return
			}
			results = append(results, hr)
		}
	} else {
		results = append(results, ec2HostReservations.List()...)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].HostReservationId < results[j].HostReservationId })
	var items strings.Builder
	for _, hr := range results {
		var hostSet strings.Builder
		for _, h := range hr.HostIdSet {
			fmt.Fprintf(&hostSet, "<item>%s</item>", h)
		}
		fmt.Fprintf(&items, "<item><hostReservationId>%s</hostReservationId><offeringId>%s</offeringId><instanceFamily>%s</instanceFamily><hostIdSet>%s</hostIdSet><count>%d</count><state>%s</state><paymentOption>%s</paymentOption><hourlyPrice>%s</hourlyPrice><upfrontPrice>%s</upfrontPrice><currencyCode>%s</currencyCode><duration>%d</duration><start>%s</start>%s</item>",
			hr.HostReservationId, hr.OfferingId, hr.InstanceFamily, hostSet.String(), hr.Count, hr.State,
			hr.PaymentOption, hr.HourlyPrice, hr.UpfrontPrice, hr.CurrencyCode, hr.Duration, hr.Start, writeTagSetXML(hr.Tags))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeHostReservationsResponse %s><requestId>%s</requestId><hostReservationSet>%s</hostReservationSet></DescribeHostReservationsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

// A one-time request unless the call names a persistent one; its price is the
// call's maximum.
func ec2FulfilSpotLaunch(inst EC2Instance, options EC2LTInstanceMarketOptions, tags []EC2Tag) EC2Instance {
	reqType := options.SpotInstanceType
	if reqType == "" {
		reqType = "one-time"
	}
	interruption := options.InstanceInterruptionBehavior
	if interruption == "" {
		interruption = "terminate"
	}
	now := ec2NowMilli()
	sir := EC2SpotInstanceRequest{
		SpotInstanceRequestId:        ec2ID("sir"),
		SpotPrice:                    options.MaxPrice,
		Type:                         reqType,
		State:                        "active",
		StatusCode:                   "fulfilled",
		StatusMessage:                "Your spot request is fulfilled.",
		StatusUpdateTime:             now,
		InstanceId:                   inst.InstanceId,
		ProductDescription:           "Linux/UNIX",
		LaunchedAvailabilityZone:     ec2InstanceAvailabilityZone(inst),
		InstanceInterruptionBehavior: interruption,
		CreateTime:                   now,
		ImageId:                      inst.ImageId,
		LaunchInstanceType:           inst.InstanceType,
		Tags:                         tags,
	}
	ec2SpotInstanceRequests.Put(sir.SpotInstanceRequestId, sir)
	ec2Instances.Update(inst.InstanceId, func(held *EC2Instance) {
		held.InstanceLifecycle = "spot"
		held.SpotInstanceRequestId = sir.SpotInstanceRequestId
	})
	inst.InstanceLifecycle = "spot"
	inst.SpotInstanceRequestId = sir.SpotInstanceRequestId
	return inst
}

func ec2LTMarketType(lt EC2LaunchTemplateData) string {
	if lt.InstanceMarketOptions == nil {
		return ""
	}
	return lt.InstanceMarketOptions.MarketType
}

func ec2TerminateFleetInstances(ctx context.Context, instanceIDs []string) {
	for _, id := range instanceIDs {
		inst, ok := ec2Instances.Get(id)
		if !ok || inst.State == "terminated" || inst.State == "shutting-down" {
			continue
		}
		if err := ec2HaltInstance(ctx, id, "terminated"); err != nil {
			fmt.Fprintf(os.Stderr, "[sim-ec2] terminate fleet instance %s: %v\n", id, err)
			continue
		}
		// As TerminateInstances does, release the primary network interface and
		// the volumes deleted on termination.
		if inst.NetworkInterfaceId != "" {
			ec2NetworkInterfaces.Delete(inst.NetworkInterfaceId)
		}
		ec2DeleteOnTerminationVolumes(id)
	}
}
