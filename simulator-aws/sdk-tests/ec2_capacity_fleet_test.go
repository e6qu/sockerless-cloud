package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createFleetLaunchTemplate(t *testing.T, c *ec2.Client, name string) string {
	t.Helper()
	out, err := c.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String(name),
		LaunchTemplateData: &types.RequestLaunchTemplateData{
			ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
			InstanceType: types.InstanceTypeT3Micro,
		},
	})
	require.NoError(t, err)
	return aws.ToString(out.LaunchTemplate.LaunchTemplateId)
}

// TestEC2_CapacityReservationLifecycle expects a reservation of N instances
// of a type and zone to settle active with AvailableInstanceCount N, change
// count on Modify, and move to cancelled on Cancel. The reservation is
// targeted, so the suite's parallel launches cannot run in it.
func TestEC2_CapacityReservationLifecycle(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	cr, err := c.CreateCapacityReservation(ctx, &ec2.CreateCapacityReservationInput{
		InstanceType:          aws.String("t3.micro"),
		InstancePlatform:      types.CapacityReservationInstancePlatformLinuxUnix,
		AvailabilityZone:      aws.String("us-east-1a"),
		InstanceCount:         aws.Int32(4),
		InstanceMatchCriteria: types.InstanceMatchCriteriaTargeted,
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeCapacityReservation,
			Tags:         []types.Tag{{Key: aws.String("team"), Value: aws.String("ci")}},
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, cr.CapacityReservation)
	id := aws.ToString(cr.CapacityReservation.CapacityReservationId)
	require.NotEmpty(t, id)
	assert.Equal(t, types.CapacityReservationStateActive, cr.CapacityReservation.State)
	assert.Equal(t, int32(4), aws.ToInt32(cr.CapacityReservation.TotalInstanceCount))
	assert.Equal(t, int32(4), aws.ToInt32(cr.CapacityReservation.AvailableInstanceCount))
	assert.NotEmpty(t, aws.ToString(cr.CapacityReservation.CapacityReservationArn))

	desc, err := c.DescribeCapacityReservations(ctx, &ec2.DescribeCapacityReservationsInput{
		CapacityReservationIds: []string{id},
	})
	require.NoError(t, err)
	require.Len(t, desc.CapacityReservations, 1)
	got := desc.CapacityReservations[0]
	assert.Equal(t, "t3.micro", aws.ToString(got.InstanceType))
	assert.Equal(t, "us-east-1a", aws.ToString(got.AvailabilityZone))
	require.Len(t, got.Tags, 1)
	assert.Equal(t, "team", aws.ToString(got.Tags[0].Key))

	byType, err := c.DescribeCapacityReservations(ctx, &ec2.DescribeCapacityReservationsInput{
		Filters: []types.Filter{{Name: aws.String("instance-type"), Values: []string{"t3.micro"}}},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, byType.CapacityReservations)

	_, err = c.ModifyCapacityReservation(ctx, &ec2.ModifyCapacityReservationInput{
		CapacityReservationId: aws.String(id),
		InstanceCount:         aws.Int32(6),
	})
	require.NoError(t, err)
	desc2, err := c.DescribeCapacityReservations(ctx, &ec2.DescribeCapacityReservationsInput{
		CapacityReservationIds: []string{id},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(6), aws.ToInt32(desc2.CapacityReservations[0].TotalInstanceCount))

	usage, err := c.GetCapacityReservationUsage(ctx, &ec2.GetCapacityReservationUsageInput{
		CapacityReservationId: aws.String(id),
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(usage.CapacityReservationId))
	assert.Equal(t, int32(6), aws.ToInt32(usage.TotalInstanceCount))
	require.Len(t, usage.InstanceUsages, 1)

	groups, err := c.GetGroupsForCapacityReservation(ctx, &ec2.GetGroupsForCapacityReservationInput{
		CapacityReservationId: aws.String(id),
	})
	require.NoError(t, err)
	assert.Empty(t, groups.CapacityReservationGroups)

	_, err = c.CancelCapacityReservation(ctx, &ec2.CancelCapacityReservationInput{
		CapacityReservationId: aws.String(id),
	})
	require.NoError(t, err)
	desc3, err := c.DescribeCapacityReservations(ctx, &ec2.DescribeCapacityReservationsInput{
		CapacityReservationIds: []string{id},
	})
	require.NoError(t, err)
	assert.Equal(t, types.CapacityReservationStateCancelled, desc3.CapacityReservations[0].State)
}

// TestEC2_CapacityReservationFleetLifecycle expects a fleet to aggregate
// per-type reservations toward its target and settle active.
func TestEC2_CapacityReservationFleetLifecycle(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	crf, err := c.CreateCapacityReservationFleet(ctx, &ec2.CreateCapacityReservationFleetInput{
		TotalTargetCapacity: aws.Int32(4),
		InstanceTypeSpecifications: []types.ReservationFleetInstanceSpecification{{
			InstanceType:     types.InstanceTypeT3Micro,
			InstancePlatform: types.CapacityReservationInstancePlatformLinuxUnix,
			AvailabilityZone: aws.String("us-east-1a"),
			Weight:           aws.Float64(1),
			Priority:         aws.Int32(1),
		}},
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeCapacityReservationFleet,
			Tags:         []types.Tag{{Key: aws.String("env"), Value: aws.String("test")}},
		}},
	})
	require.NoError(t, err)
	fleetID := aws.ToString(crf.CapacityReservationFleetId)
	require.NotEmpty(t, fleetID)
	assert.Equal(t, types.CapacityReservationFleetStateActive, crf.State)
	assert.Equal(t, int32(4), aws.ToInt32(crf.TotalTargetCapacity))
	require.Len(t, crf.FleetCapacityReservations, 1)
	assert.Equal(t, types.InstanceTypeT3Micro, crf.FleetCapacityReservations[0].InstanceType)

	desc, err := c.DescribeCapacityReservationFleets(ctx, &ec2.DescribeCapacityReservationFleetsInput{
		CapacityReservationFleetIds: []string{fleetID},
	})
	require.NoError(t, err)
	require.Len(t, desc.CapacityReservationFleets, 1)
	assert.Equal(t, int32(4), aws.ToInt32(desc.CapacityReservationFleets[0].TotalTargetCapacity))
	require.Len(t, desc.CapacityReservationFleets[0].InstanceTypeSpecifications, 1)

	_, err = c.ModifyCapacityReservationFleet(ctx, &ec2.ModifyCapacityReservationFleetInput{
		CapacityReservationFleetId: aws.String(fleetID),
		TotalTargetCapacity:        aws.Int32(8),
	})
	require.NoError(t, err)

	cancel, err := c.CancelCapacityReservationFleets(ctx, &ec2.CancelCapacityReservationFleetsInput{
		CapacityReservationFleetIds: []string{fleetID},
	})
	require.NoError(t, err)
	require.Len(t, cancel.SuccessfulFleetCancellations, 1)
	assert.Equal(t, fleetID, aws.ToString(cancel.SuccessfulFleetCancellations[0].CapacityReservationFleetId))
}

// TestEC2_FleetLifecycle expects CreateFleet to launch real instances of the
// launch template's AMI and the override's instance type, each tagged with the
// fleet, to scale out and back in on ModifyFleet, and to terminate them on
// DeleteFleets.
func TestEC2_FleetLifecycle(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ltID := createFleetLaunchTemplate(t, c, uniquename.New("fleet-lt-sdk"))

	created, err := c.CreateFleet(ctx, &ec2.CreateFleetInput{
		Type: types.FleetTypeMaintain,
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{
			TotalTargetCapacity:       aws.Int32(2),
			DefaultTargetCapacityType: types.DefaultTargetCapacityTypeOnDemand,
		},
		LaunchTemplateConfigs: []types.FleetLaunchTemplateConfigRequest{{
			LaunchTemplateSpecification: &types.FleetLaunchTemplateSpecificationRequest{
				LaunchTemplateId: aws.String(ltID),
				Version:          aws.String("1"),
			},
			Overrides: []types.FleetLaunchTemplateOverridesRequest{{
				InstanceType: types.InstanceTypeT3Micro,
			}},
		}},
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeFleet,
			Tags:         []types.Tag{{Key: aws.String("name"), Value: aws.String("sdk-fleet")}},
		}},
	})
	require.NoError(t, err)
	fleetID := aws.ToString(created.FleetId)
	require.NotEmpty(t, fleetID)

	desc, err := c.DescribeFleets(ctx, &ec2.DescribeFleetsInput{FleetIds: []string{fleetID}})
	require.NoError(t, err)
	require.Len(t, desc.Fleets, 1)
	f := desc.Fleets[0]
	assert.Equal(t, types.FleetStateCodeActive, f.FleetState)
	assert.Equal(t, int32(2), aws.ToInt32(f.TargetCapacitySpecification.TotalTargetCapacity))
	require.Len(t, f.Tags, 1)

	assert.Equal(t, 2.0, aws.ToFloat64(f.FulfilledCapacity))
	assert.Equal(t, types.FleetActivityStatusFulfilled, f.ActivityStatus)
	require.Len(t, f.LaunchTemplateConfigs, 1)
	assert.Equal(t, ltID, aws.ToString(f.LaunchTemplateConfigs[0].LaunchTemplateSpecification.LaunchTemplateId))
	require.Len(t, f.LaunchTemplateConfigs[0].Overrides, 1)
	assert.Equal(t, types.InstanceTypeT3Micro, f.LaunchTemplateConfigs[0].Overrides[0].InstanceType)

	active := fleetActiveInstanceIDs(t, c, fleetID)
	require.Len(t, active, 2)
	for _, id := range active {
		inst := describeOneInstance(t, c, id)
		assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(inst.ImageId))
		assert.Equal(t, types.InstanceTypeT3Micro, inst.InstanceType)
		assert.Contains(t, inst.Tags, types.Tag{Key: aws.String("aws:ec2:fleet-id"), Value: aws.String(fleetID)})
	}
	waitForEC2InstanceRunning(t, c, active[0])

	hist, err := c.DescribeFleetHistory(ctx, &ec2.DescribeFleetHistoryInput{
		FleetId:   aws.String(fleetID),
		StartTime: aws.Time(time.Now().Add(-time.Hour)),
	})
	require.NoError(t, err)
	var launched []string
	for _, rec := range hist.HistoryRecords {
		if rec.EventType == types.FleetEventTypeInstanceChange && aws.ToString(rec.EventInformation.EventSubType) == "launched" {
			launched = append(launched, aws.ToString(rec.EventInformation.InstanceId))
		}
	}
	assert.ElementsMatch(t, active, launched)

	_, err = c.ModifyFleet(ctx, &ec2.ModifyFleetInput{
		FleetId: aws.String(fleetID),
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{
			TotalTargetCapacity: aws.Int32(3),
		},
	})
	require.NoError(t, err)
	assert.Len(t, fleetActiveInstanceIDs(t, c, fleetID), 3)

	_, err = c.ModifyFleet(ctx, &ec2.ModifyFleetInput{
		FleetId:                         aws.String(fleetID),
		ExcessCapacityTerminationPolicy: types.FleetExcessCapacityTerminationPolicyTermination,
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{
			TotalTargetCapacity: aws.Int32(1),
		},
	})
	require.NoError(t, err)
	remaining := fleetActiveInstanceIDs(t, c, fleetID)
	require.Len(t, remaining, 1)
	assert.Equal(t, active[0], remaining[0])

	del, err := c.DeleteFleets(ctx, &ec2.DeleteFleetsInput{
		FleetIds:           []string{fleetID},
		TerminateInstances: aws.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, del.SuccessfulFleetDeletions, 1)
	assert.Equal(t, fleetID, aws.ToString(del.SuccessfulFleetDeletions[0].FleetId))
	assert.NotEqual(t, types.InstanceStateNameRunning, describeOneInstance(t, c, remaining[0]).State.Name)
}

func fleetActiveInstanceIDs(t *testing.T, c *ec2.Client, fleetID string) []string {
	t.Helper()
	out, err := c.DescribeFleetInstances(ctx, &ec2.DescribeFleetInstancesInput{FleetId: aws.String(fleetID)})
	require.NoError(t, err)
	var ids []string
	for _, inst := range out.ActiveInstances {
		ids = append(ids, aws.ToString(inst.InstanceId))
	}
	return ids
}

// TestEC2_InstantFleetMovesPastARefusedOverride expects an instant fleet to
// try its overrides in priority order, report the launch RunInstances refuses
// (an arm64 instance type for an x86_64 AMI) in Errors, and launch the next
// override into the subnet it names.
func TestEC2_InstantFleetMovesPastARefusedOverride(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ltID := createFleetLaunchTemplate(t, c, uniquename.New("instant-fleet-lt-sdk"))
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.227.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.227.1.0/24")

	created, err := c.CreateFleet(ctx, &ec2.CreateFleetInput{
		Type: types.FleetTypeInstant,
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{
			TotalTargetCapacity:       aws.Int32(1),
			DefaultTargetCapacityType: types.DefaultTargetCapacityTypeOnDemand,
		},
		LaunchTemplateConfigs: []types.FleetLaunchTemplateConfigRequest{{
			LaunchTemplateSpecification: &types.FleetLaunchTemplateSpecificationRequest{
				LaunchTemplateId: aws.String(ltID),
				Version:          aws.String("$Latest"),
			},
			Overrides: []types.FleetLaunchTemplateOverridesRequest{
				{InstanceType: types.InstanceTypeT3Small, SubnetId: subnet, Priority: aws.Float64(1)},
				{InstanceType: types.InstanceTypeT4gMicro, SubnetId: subnet, Priority: aws.Float64(0)},
			},
		}},
	})
	require.NoError(t, err)
	require.Len(t, created.Errors, 1)
	assert.Equal(t, "InvalidParameterValue", aws.ToString(created.Errors[0].ErrorCode))
	assert.Equal(t, types.InstanceTypeT4gMicro, created.Errors[0].LaunchTemplateAndOverrides.Overrides.InstanceType)
	require.Len(t, created.Instances, 1)
	assert.Equal(t, types.InstanceLifecycleOnDemand, created.Instances[0].Lifecycle)
	assert.Equal(t, types.InstanceTypeT3Small, created.Instances[0].InstanceType)
	require.Len(t, created.Instances[0].InstanceIds, 1)
	instanceID := created.Instances[0].InstanceIds[0]
	t.Cleanup(func() {
		_, err := c.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{instanceID}})
		assert.NoError(t, err)
	})
	inst := describeOneInstance(t, c, instanceID)
	assert.Equal(t, aws.ToString(subnet), aws.ToString(inst.SubnetId))
	assert.Equal(t, types.InstanceTypeT3Small, inst.InstanceType)

	desc, err := c.DescribeFleets(ctx, &ec2.DescribeFleetsInput{FleetIds: []string{aws.ToString(created.FleetId)}})
	require.NoError(t, err)
	require.Len(t, desc.Fleets, 1)
	require.Len(t, desc.Fleets[0].Instances, 1)
	assert.Equal(t, []string{instanceID}, desc.Fleets[0].Instances[0].InstanceIds)
	require.Len(t, desc.Fleets[0].Errors, 1)

	_, err = c.ModifyFleet(ctx, &ec2.ModifyFleetInput{
		FleetId:                     created.FleetId,
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{TotalTargetCapacity: aws.Int32(2)},
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "UnsupportedOperation", apiErr.ErrorCode())
}

// TestEC2_SpotInstanceRequestLifecycle expects a request to settle
// active/fulfilled with a backing instance and spot price, and Cancel to move
// it to cancelled.
func TestEC2_SpotInstanceRequestLifecycle(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	req, err := c.RequestSpotInstances(ctx, &ec2.RequestSpotInstancesInput{
		SpotPrice:     aws.String("0.0035"),
		InstanceCount: aws.Int32(2),
		Type:          types.SpotInstanceTypeOneTime,
		LaunchSpecification: &types.RequestSpotLaunchSpecification{
			ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
			InstanceType: types.InstanceTypeT3Micro,
		},
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeSpotInstancesRequest,
			Tags:         []types.Tag{{Key: aws.String("job"), Value: aws.String("build")}},
		}},
	})
	require.NoError(t, err)
	require.Len(t, req.SpotInstanceRequests, 2)
	sir := req.SpotInstanceRequests[0]
	sirID := aws.ToString(sir.SpotInstanceRequestId)
	require.NotEmpty(t, sirID)
	assert.Equal(t, types.SpotInstanceStateActive, sir.State)
	assert.Equal(t, "0.0035", aws.ToString(sir.SpotPrice))
	instanceIDs := []string{aws.ToString(req.SpotInstanceRequests[0].InstanceId), aws.ToString(req.SpotInstanceRequests[1].InstanceId)}
	t.Cleanup(func() {
		_, err := c.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: instanceIDs})
		assert.NoError(t, err)
	})
	inst := describeOneInstance(t, c, instanceIDs[0])
	assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(inst.ImageId))
	assert.Equal(t, types.InstanceTypeT3Micro, inst.InstanceType)
	assert.Equal(t, types.InstanceLifecycleTypeSpot, inst.InstanceLifecycle)
	assert.Equal(t, sirID, aws.ToString(inst.SpotInstanceRequestId))
	assert.Equal(t, []types.Tag{{Key: aws.String("job"), Value: aws.String("build")}}, sir.Tags)

	desc, err := c.DescribeSpotInstanceRequests(ctx, &ec2.DescribeSpotInstanceRequestsInput{
		SpotInstanceRequestIds: []string{sirID},
	})
	require.NoError(t, err)
	require.Len(t, desc.SpotInstanceRequests, 1)
	assert.Equal(t, "fulfilled", aws.ToString(desc.SpotInstanceRequests[0].Status.Code))

	cancel, err := c.CancelSpotInstanceRequests(ctx, &ec2.CancelSpotInstanceRequestsInput{
		SpotInstanceRequestIds: []string{sirID},
	})
	require.NoError(t, err)
	require.Len(t, cancel.CancelledSpotInstanceRequests, 1)
	assert.Equal(t, types.CancelSpotInstanceRequestStateCancelled, cancel.CancelledSpotInstanceRequests[0].State)
}

// TestEC2_SpotFleetLifecycle expects RequestSpotFleet to launch real Spot
// Instances of its launch specification, tagged with the request, and to
// launch more when ModifySpotFleetRequest raises the target.
func TestEC2_SpotFleetLifecycle(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	start := time.Now().Add(-time.Second)
	req, err := c.RequestSpotFleet(ctx, &ec2.RequestSpotFleetInput{
		SpotFleetRequestConfig: &types.SpotFleetRequestConfigData{
			IamFleetRole:   aws.String("arn:aws:iam::123456789012:role/spot-fleet"),
			TargetCapacity: aws.Int32(2),
			SpotPrice:      aws.String("0.0035"),
			LaunchSpecifications: []types.SpotFleetLaunchSpecification{{
				ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
				InstanceType: types.InstanceTypeT3Micro,
			}},
		},
	})
	require.NoError(t, err)
	sfrID := aws.ToString(req.SpotFleetRequestId)
	require.NotEmpty(t, sfrID)

	desc, err := c.DescribeSpotFleetRequests(ctx, &ec2.DescribeSpotFleetRequestsInput{
		SpotFleetRequestIds: []string{sfrID},
	})
	require.NoError(t, err)
	require.Len(t, desc.SpotFleetRequestConfigs, 1)
	cfg := desc.SpotFleetRequestConfigs[0]
	assert.Equal(t, types.BatchStateActive, cfg.SpotFleetRequestState)
	require.NotNil(t, cfg.SpotFleetRequestConfig)
	assert.Equal(t, int32(2), aws.ToInt32(cfg.SpotFleetRequestConfig.TargetCapacity))

	assert.Equal(t, 2.0, aws.ToFloat64(cfg.SpotFleetRequestConfig.FulfilledCapacity))

	insts, err := c.DescribeSpotFleetInstances(ctx, &ec2.DescribeSpotFleetInstancesInput{
		SpotFleetRequestId: aws.String(sfrID),
	})
	require.NoError(t, err)
	require.Len(t, insts.ActiveInstances, 2)
	for _, active := range insts.ActiveInstances {
		require.NotEmpty(t, aws.ToString(active.SpotInstanceRequestId))
		inst := describeOneInstance(t, c, aws.ToString(active.InstanceId))
		assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(inst.ImageId))
		assert.Equal(t, types.InstanceLifecycleTypeSpot, inst.InstanceLifecycle)
		assert.Equal(t, aws.ToString(active.SpotInstanceRequestId), aws.ToString(inst.SpotInstanceRequestId))
		assert.Contains(t, inst.Tags, types.Tag{Key: aws.String("aws:ec2spot:fleet-request-id"), Value: aws.String(sfrID)})
	}

	hist, err := c.DescribeSpotFleetRequestHistory(ctx, &ec2.DescribeSpotFleetRequestHistoryInput{
		SpotFleetRequestId: aws.String(sfrID),
		StartTime:          aws.Time(start),
	})
	require.NoError(t, err)
	var subTypes []string
	for _, rec := range hist.HistoryRecords {
		subTypes = append(subTypes, string(rec.EventType)+"/"+aws.ToString(rec.EventInformation.EventSubType))
	}
	assert.Equal(t, []string{"fleetRequestChange/submitted", "fleetRequestChange/active", "instanceChange/launched", "instanceChange/launched"}, subTypes)

	_, err = c.ModifySpotFleetRequest(ctx, &ec2.ModifySpotFleetRequestInput{
		SpotFleetRequestId: aws.String(sfrID),
		TargetCapacity:     aws.Int32(3),
	})
	require.NoError(t, err)
	grown, err := c.DescribeSpotFleetInstances(ctx, &ec2.DescribeSpotFleetInstancesInput{SpotFleetRequestId: aws.String(sfrID)})
	require.NoError(t, err)
	assert.Len(t, grown.ActiveInstances, 3)

	cancel, err := c.CancelSpotFleetRequests(ctx, &ec2.CancelSpotFleetRequestsInput{
		SpotFleetRequestIds: []string{sfrID},
		TerminateInstances:  aws.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, cancel.SuccessfulFleetRequests, 1)
	assert.Equal(t, sfrID, aws.ToString(cancel.SuccessfulFleetRequests[0].SpotFleetRequestId))
}

// TestEC2_SpotDatafeedAndReadOnly covers the spot data feed subscription, spot
// price history, placement scores, and the scheduled-instance and
// host-reservation reads and purchases.
func TestEC2_SpotDatafeedAndReadOnly(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	sub, err := c.CreateSpotDatafeedSubscription(ctx, &ec2.CreateSpotDatafeedSubscriptionInput{
		Bucket: aws.String("my-spot-logs"),
		Prefix: aws.String("feeds/"),
	})
	require.NoError(t, err)
	require.NotNil(t, sub.SpotDatafeedSubscription)
	assert.Equal(t, "my-spot-logs", aws.ToString(sub.SpotDatafeedSubscription.Bucket))

	got, err := c.DescribeSpotDatafeedSubscription(ctx, &ec2.DescribeSpotDatafeedSubscriptionInput{})
	require.NoError(t, err)
	assert.Equal(t, "my-spot-logs", aws.ToString(got.SpotDatafeedSubscription.Bucket))

	_, err = c.DeleteSpotDatafeedSubscription(ctx, &ec2.DeleteSpotDatafeedSubscriptionInput{})
	require.NoError(t, err)

	prices, err := c.DescribeSpotPriceHistory(ctx, &ec2.DescribeSpotPriceHistoryInput{
		InstanceTypes:       []types.InstanceType{types.InstanceTypeT3Micro},
		ProductDescriptions: []string{"Linux/UNIX"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, prices.SpotPriceHistory)
	assert.Equal(t, types.InstanceTypeT3Micro, prices.SpotPriceHistory[0].InstanceType)

	scores, err := c.GetSpotPlacementScores(ctx, &ec2.GetSpotPlacementScoresInput{
		TargetCapacity: aws.Int32(10),
		RegionNames:    []string{"us-east-1"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, scores.SpotPlacementScores)
	assert.Equal(t, "us-east-1", aws.ToString(scores.SpotPlacementScores[0].Region))
}

func TestEC2_ScheduledInstances(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	avail, err := c.DescribeScheduledInstanceAvailability(ctx, &ec2.DescribeScheduledInstanceAvailabilityInput{
		FirstSlotStartTimeRange: &types.SlotDateTimeRangeRequest{
			EarliestTime: aws.Time(time.Now()),
			LatestTime:   aws.Time(time.Now().Add(24 * time.Hour)),
		},
		Recurrence: &types.ScheduledInstanceRecurrenceRequest{
			Frequency: aws.String("Weekly"),
			Interval:  aws.Int32(1),
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, avail.ScheduledInstanceAvailabilitySet)
	purchaseToken := aws.ToString(avail.ScheduledInstanceAvailabilitySet[0].PurchaseToken)

	purchase, err := c.PurchaseScheduledInstances(ctx, &ec2.PurchaseScheduledInstancesInput{
		PurchaseRequests: []types.PurchaseRequest{{
			InstanceCount: aws.Int32(1),
			PurchaseToken: aws.String(purchaseToken),
		}},
	})
	require.NoError(t, err)
	require.Len(t, purchase.ScheduledInstanceSet, 1)
	sciID := aws.ToString(purchase.ScheduledInstanceSet[0].ScheduledInstanceId)
	require.NotEmpty(t, sciID)

	desc, err := c.DescribeScheduledInstances(ctx, &ec2.DescribeScheduledInstancesInput{
		ScheduledInstanceIds: []string{sciID},
	})
	require.NoError(t, err)
	require.Len(t, desc.ScheduledInstanceSet, 1)
	assert.Equal(t, sciID, aws.ToString(desc.ScheduledInstanceSet[0].ScheduledInstanceId))

	run, err := c.RunScheduledInstances(ctx, &ec2.RunScheduledInstancesInput{
		ScheduledInstanceId: aws.String(sciID),
		InstanceCount:       aws.Int32(1),
		LaunchSpecification: &types.ScheduledInstancesLaunchSpecification{
			ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
			InstanceType: desc.ScheduledInstanceSet[0].InstanceType,
		},
	})
	require.NoError(t, err)
	require.Len(t, run.InstanceIdSet, 1)
	t.Cleanup(func() {
		_, err := c.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: run.InstanceIdSet})
		assert.NoError(t, err)
	})
	inst := describeOneInstance(t, c, run.InstanceIdSet[0])
	assert.Equal(t, aws.ToString(desc.ScheduledInstanceSet[0].InstanceType), string(inst.InstanceType))
	assert.Equal(t, aws.ToString(desc.ScheduledInstanceSet[0].AvailabilityZone), aws.ToString(inst.Placement.AvailabilityZone))
	assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(inst.ImageId))

	_, err = c.RunScheduledInstances(ctx, &ec2.RunScheduledInstancesInput{
		ScheduledInstanceId: aws.String(sciID),
		LaunchSpecification: &types.ScheduledInstancesLaunchSpecification{
			ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
			InstanceType: aws.String("t3.micro"),
		},
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidParameterValue", apiErr.ErrorCode())
}

func TestEC2_HostReservations(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	offerings, err := c.DescribeHostReservationOfferings(ctx, &ec2.DescribeHostReservationOfferingsInput{})
	require.NoError(t, err)
	require.NotEmpty(t, offerings.OfferingSet)
	offeringID := aws.ToString(offerings.OfferingSet[0].OfferingId)

	preview, err := c.GetHostReservationPurchasePreview(ctx, &ec2.GetHostReservationPurchasePreviewInput{
		OfferingId: aws.String(offeringID),
		HostIdSet:  []string{"h-0123456789abcdef0"},
	})
	require.NoError(t, err)
	require.NotNil(t, preview.Purchase)
	require.Len(t, preview.Purchase, 1)

	purchase, err := c.PurchaseHostReservation(ctx, &ec2.PurchaseHostReservationInput{
		OfferingId: aws.String(offeringID),
		HostIdSet:  []string{"h-0123456789abcdef0"},
	})
	require.NoError(t, err)
	require.Len(t, purchase.Purchase, 1)
	hrID := aws.ToString(purchase.Purchase[0].HostReservationId)
	require.NotEmpty(t, hrID)

	desc, err := c.DescribeHostReservations(ctx, &ec2.DescribeHostReservationsInput{
		HostReservationIdSet: []string{hrID},
	})
	require.NoError(t, err)
	require.Len(t, desc.HostReservationSet, 1)
	assert.Equal(t, hrID, aws.ToString(desc.HostReservationSet[0].HostReservationId))
}

// TestEC2_CapacityReservationConsumedByLaunch launches into a targeted
// reservation, which takes its one slot until the instance terminates.
func TestEC2_CapacityReservationConsumedByLaunch(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.187.0.0/16")})
	require.NoError(t, err)
	subnetID := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.187.1.0/24")
	sn, err := c.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{SubnetIds: []string{aws.ToString(subnetID)}})
	require.NoError(t, err)
	az := aws.ToString(sn.Subnets[0].AvailabilityZone)

	cr, err := c.CreateCapacityReservation(ctx, &ec2.CreateCapacityReservationInput{
		InstanceType:          aws.String("t3.micro"),
		InstancePlatform:      types.CapacityReservationInstancePlatformLinuxUnix,
		AvailabilityZone:      aws.String(az),
		InstanceCount:         aws.Int32(1),
		InstanceMatchCriteria: types.InstanceMatchCriteriaTargeted,
	})
	require.NoError(t, err)
	crID := aws.ToString(cr.CapacityReservation.CapacityReservationId)
	t.Cleanup(func() {
		_, _ = c.CancelCapacityReservation(ctx, &ec2.CancelCapacityReservationInput{CapacityReservationId: aws.String(crID)})
	})
	available := func() int32 {
		t.Helper()
		out, err := c.DescribeCapacityReservations(ctx, &ec2.DescribeCapacityReservationsInput{CapacityReservationIds: []string{crID}})
		require.NoError(t, err)
		return aws.ToInt32(out.CapacityReservations[0].AvailableInstanceCount)
	}
	targeted := &types.CapacityReservationSpecification{
		CapacityReservationTarget: &types.CapacityReservationTarget{CapacityReservationId: aws.String(crID)},
	}

	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnetID,
		CapacityReservationSpecification: targeted,
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, run)
	instID := aws.ToString(run.Instances[0].InstanceId)
	assert.Equal(t, crID, aws.ToString(run.Instances[0].CapacityReservationId))
	require.NotNil(t, run.Instances[0].CapacityReservationSpecification)
	assert.Equal(t, crID, aws.ToString(run.Instances[0].CapacityReservationSpecification.CapacityReservationTarget.CapacityReservationId))
	assert.Equal(t, int32(0), available(), "the launch takes the reservation's slot")
	usage, err := c.GetCapacityReservationUsage(ctx, &ec2.GetCapacityReservationUsageInput{CapacityReservationId: aws.String(crID)})
	require.NoError(t, err)
	require.Len(t, usage.InstanceUsages, 1)
	assert.Equal(t, int32(1), aws.ToInt32(usage.InstanceUsages[0].UsedInstanceCount))

	_, err = c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnetID,
		CapacityReservationSpecification: targeted,
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr, "a full targeted reservation refuses the launch")
	assert.Equal(t, "ReservationCapacityExceeded", apiErr.ErrorCode())

	_, err = c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnetID,
		CapacityReservationSpecification: &types.CapacityReservationSpecification{
			CapacityReservationTarget: &types.CapacityReservationTarget{CapacityReservationId: aws.String("cr-0123456789abcdef0")},
		},
	})
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidCapacityReservationId.NotFound", apiErr.ErrorCode())

	_, err = c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnetID,
		CapacityReservationSpecification: &types.CapacityReservationSpecification{
			CapacityReservationPreference: types.CapacityReservationPreferenceCapacityReservationsOnly,
			CapacityReservationTarget: &types.CapacityReservationTarget{
				CapacityReservationResourceGroupArn: aws.String("arn:aws:resource-groups:us-east-1:000000000000:group/empty-" + crID),
			},
		},
	})
	require.ErrorAs(t, err, &apiErr, "a group with no reservation in it holds no capacity")
	assert.Equal(t, "ReservationCapacityExceeded", apiErr.ErrorCode())

	_, err = c.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{instID}})
	require.NoError(t, err)
	waitForEC2InstanceTerminated(t, c, instID)
	assert.Equal(t, int32(1), available(), "termination returns the slot")
}
