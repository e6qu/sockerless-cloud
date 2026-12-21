package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/autoscaling"
	astypes "github.com/aws/aws-sdk-go-v2/service/autoscaling/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// asxVPCRanges counts the group fixtures built, each on its own /20.
var asxVPCRanges atomic.Uint32

func asxSetupGroup(t *testing.T, asg *autoscaling.Client, lcName, groupName string, desired int32) string {
	t.Helper()
	ec2c := ec2Client()

	// Each group's VPC takes its own range: two live networks over one range
	// do not coexist on one engine, and the groups' instances boot in parallel.
	vpcRange := countedRange(netip.MustParsePrefix("10.32.0.0/13"), 20, asxVPCRanges.Add(1))
	vpcOut, err := ec2c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String(vpcRange.String())})
	require.NoError(t, err)
	subnetOut, err := ec2c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId:            vpcOut.Vpc.VpcId,
		CidrBlock:        aws.String(countedRange(vpcRange, 24, 1).String()),
		AvailabilityZone: aws.String("us-east-1a"),
	})
	require.NoError(t, err)

	_, err = asg.CreateLaunchConfiguration(ctx, &autoscaling.CreateLaunchConfigurationInput{
		LaunchConfigurationName: aws.String(lcName),
		ImageId:                 aws.String(ec2AmazonLinuxAMI(t)),
		InstanceType:            aws.String("t3.micro"),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = asg.DeleteLaunchConfiguration(ctx, &autoscaling.DeleteLaunchConfigurationInput{
			LaunchConfigurationName: aws.String(lcName),
		})
	})

	_, err = asg.CreateAutoScalingGroup(ctx, &autoscaling.CreateAutoScalingGroupInput{
		AutoScalingGroupName:    aws.String(groupName),
		LaunchConfigurationName: aws.String(lcName),
		MinSize:                 aws.Int32(0),
		MaxSize:                 aws.Int32(desired + 2),
		DesiredCapacity:         aws.Int32(desired),
		VPCZoneIdentifier:       subnetOut.Subnet.SubnetId,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = asg.DeleteAutoScalingGroup(ctx, &autoscaling.DeleteAutoScalingGroupInput{
			AutoScalingGroupName: aws.String(groupName),
			ForceDelete:          aws.Bool(true),
		})
	})

	if desired == 0 {
		return ""
	}
	groupsOut, err := asg.DescribeAutoScalingGroups(ctx, &autoscaling.DescribeAutoScalingGroupsInput{
		AutoScalingGroupNames: []string{groupName},
	})
	require.NoError(t, err)
	require.Len(t, groupsOut.AutoScalingGroups, 1)
	require.NotEmpty(t, groupsOut.AutoScalingGroups[0].Instances)
	memberIDs := make([]string, 0, len(groupsOut.AutoScalingGroups[0].Instances))
	for _, member := range groupsOut.AutoScalingGroups[0].Instances {
		memberIDs = append(memberIDs, aws.ToString(member.InstanceId))
	}
	if err := ec2.NewInstanceRunningWaiter(ec2c, func(o *ec2.InstanceRunningWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).Wait(ctx, &ec2.DescribeInstancesInput{InstanceIds: memberIDs}, 5*time.Minute); err != nil {
		activities, describeErr := asg.DescribeScalingActivities(ctx, &autoscaling.DescribeScalingActivitiesInput{AutoScalingGroupName: aws.String(groupName)})
		require.NoError(t, describeErr)
		var outcomes []string
		for _, a := range activities.Activities {
			outcomes = append(outcomes, fmt.Sprintf("%s %s: %s", a.StatusCode, aws.ToString(a.Description), aws.ToString(a.StatusMessage)))
		}
		require.NoError(t, err, "the group's activities: %v", outcomes)
	}
	return memberIDs[0]
}

func TestAutoScaling_LoadBalancersAndTargetGroups(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-lb-grp"
	asxSetupGroup(t, c, "asx-lb-lc", group, 0)

	_, err := c.AttachLoadBalancers(ctx, &autoscaling.AttachLoadBalancersInput{
		AutoScalingGroupName: aws.String(group),
		LoadBalancerNames:    []string{"asx-clb"},
	})
	require.NoError(t, err)

	lbOut, err := c.DescribeLoadBalancers(ctx, &autoscaling.DescribeLoadBalancersInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	require.Len(t, lbOut.LoadBalancers, 1)
	assert.Equal(t, "asx-clb", aws.ToString(lbOut.LoadBalancers[0].LoadBalancerName))
	assert.Equal(t, "InService", aws.ToString(lbOut.LoadBalancers[0].State))

	_, err = c.DetachLoadBalancers(ctx, &autoscaling.DetachLoadBalancersInput{
		AutoScalingGroupName: aws.String(group),
		LoadBalancerNames:    []string{"asx-clb"},
	})
	require.NoError(t, err)
	lbOut, err = c.DescribeLoadBalancers(ctx, &autoscaling.DescribeLoadBalancersInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	assert.Empty(t, lbOut.LoadBalancers)

	const tgARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/asx-tg/abcdef0123456789"
	_, err = c.AttachLoadBalancerTargetGroups(ctx, &autoscaling.AttachLoadBalancerTargetGroupsInput{
		AutoScalingGroupName: aws.String(group),
		TargetGroupARNs:      []string{tgARN},
	})
	require.NoError(t, err)
	tgOut, err := c.DescribeLoadBalancerTargetGroups(ctx, &autoscaling.DescribeLoadBalancerTargetGroupsInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	require.Len(t, tgOut.LoadBalancerTargetGroups, 1)
	assert.Equal(t, tgARN, aws.ToString(tgOut.LoadBalancerTargetGroups[0].LoadBalancerTargetGroupARN))

	_, err = c.DetachLoadBalancerTargetGroups(ctx, &autoscaling.DetachLoadBalancerTargetGroupsInput{
		AutoScalingGroupName: aws.String(group),
		TargetGroupARNs:      []string{tgARN},
	})
	require.NoError(t, err)
}

func TestAutoScaling_TrafficSources(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-ts-grp"
	asxSetupGroup(t, c, "asx-ts-lc", group, 0)

	const tgARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/asx-ts/0011223344556677"
	_, err := c.AttachTrafficSources(ctx, &autoscaling.AttachTrafficSourcesInput{
		AutoScalingGroupName: aws.String(group),
		TrafficSources: []astypes.TrafficSourceIdentifier{
			{Identifier: aws.String(tgARN), Type: aws.String("elbv2")},
		},
	})
	require.NoError(t, err)

	tsOut, err := c.DescribeTrafficSources(ctx, &autoscaling.DescribeTrafficSourcesInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	require.Len(t, tsOut.TrafficSources, 1)
	assert.Equal(t, tgARN, aws.ToString(tsOut.TrafficSources[0].Identifier))
	assert.Equal(t, "InService", aws.ToString(tsOut.TrafficSources[0].State))

	_, err = c.DetachTrafficSources(ctx, &autoscaling.DetachTrafficSourcesInput{
		AutoScalingGroupName: aws.String(group),
		TrafficSources: []astypes.TrafficSourceIdentifier{
			{Identifier: aws.String(tgARN), Type: aws.String("elbv2")},
		},
	})
	require.NoError(t, err)
	tsOut, err = c.DescribeTrafficSources(ctx, &autoscaling.DescribeTrafficSourcesInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	assert.Empty(t, tsOut.TrafficSources)
}

// asxRefreshTemplate creates a launch template whose version 1 launches image,
// the desired configuration an instance refresh moves a group to.
func asxRefreshTemplate(t *testing.T, name, image string) string {
	t.Helper()
	ec2c := ec2Client()
	out, err := ec2c.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String(name),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			ImageId:      aws.String(image),
			InstanceType: ec2types.InstanceTypeT3Micro,
		},
	})
	require.NoError(t, err)
	id := aws.ToString(out.LaunchTemplate.LaunchTemplateId)
	t.Cleanup(func() {
		_, _ = ec2c.DeleteLaunchTemplate(ctx, &ec2.DeleteLaunchTemplateInput{LaunchTemplateId: aws.String(id)})
	})
	return id
}

// awaitInstanceRefresh polls DescribeInstanceRefreshes, the only view Amazon
// EC2 Auto Scaling gives of a refresh's progress, until done accepts it.
func awaitInstanceRefresh(t *testing.T, c *autoscaling.Client, group, id string, done func(astypes.InstanceRefresh) bool) astypes.InstanceRefresh {
	t.Helper()
	var ref astypes.InstanceRefresh
	reached := assert.Eventually(t, func() bool {
		out, err := c.DescribeInstanceRefreshes(ctx, &autoscaling.DescribeInstanceRefreshesInput{
			AutoScalingGroupName: aws.String(group),
			InstanceRefreshIds:   []string{id},
		})
		require.NoError(t, err)
		require.Len(t, out.InstanceRefreshes, 1)
		ref = out.InstanceRefreshes[0]
		return done(ref)
	}, 5*time.Minute, 100*time.Millisecond)
	require.True(t, reached, "instance refresh %s never reached the awaited state; last seen status=%s reason=%q percentage=%d",
		id, ref.Status, aws.ToString(ref.StatusReason), aws.ToInt32(ref.PercentageComplete))
	return ref
}

func asxDescribeGroup(t *testing.T, c *autoscaling.Client, group string) astypes.AutoScalingGroup {
	t.Helper()
	out, err := c.DescribeAutoScalingGroups(ctx, &autoscaling.DescribeAutoScalingGroupsInput{AutoScalingGroupNames: []string{group}})
	require.NoError(t, err)
	require.Len(t, out.AutoScalingGroups, 1)
	return out.AutoScalingGroups[0]
}

func asxWarmingUp(r astypes.InstanceRefresh) bool {
	return strings.HasPrefix(aws.ToString(r.StatusReason), "Waiting for instances to warm up before continuing.")
}

// TestAutoScaling_InstanceRefresh refreshes a two-member group onto a launch
// template one member at a time and checks both members were replaced by
// instances launched from the template, which the group then launches from.
func TestAutoScaling_InstanceRefresh(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-ir-grp"
	asxSetupGroup(t, c, "asx-ir-lc", group, 2)
	before := asxDescribeGroup(t, c, group)
	templateID := asxRefreshTemplate(t, "asx-ir-lt", ec2AmazonLinuxAMI(t))

	startOut, err := c.StartInstanceRefresh(ctx, &autoscaling.StartInstanceRefreshInput{
		AutoScalingGroupName: aws.String(group),
		DesiredConfiguration: &astypes.DesiredConfiguration{LaunchTemplate: &astypes.LaunchTemplateSpecification{
			LaunchTemplateId: aws.String(templateID),
			Version:          aws.String("1"),
		}},
		Preferences: &astypes.RefreshPreferences{
			MinHealthyPercentage: aws.Int32(50),
			InstanceWarmup:       aws.Int32(0),
		},
	})
	require.NoError(t, err)
	refreshID := aws.ToString(startOut.InstanceRefreshId)
	require.NotEmpty(t, refreshID)

	ref := awaitInstanceRefresh(t, c, group, refreshID, func(r astypes.InstanceRefresh) bool {
		return r.Status != astypes.InstanceRefreshStatusPending && r.Status != astypes.InstanceRefreshStatusInProgress
	})
	require.Equal(t, astypes.InstanceRefreshStatusSuccessful, ref.Status, aws.ToString(ref.StatusReason))
	assert.EqualValues(t, 100, aws.ToInt32(ref.PercentageComplete))
	assert.EqualValues(t, 0, aws.ToInt32(ref.InstancesToUpdate))
	assert.NotNil(t, ref.EndTime)
	require.NotNil(t, ref.Preferences)
	assert.EqualValues(t, 50, aws.ToInt32(ref.Preferences.MinHealthyPercentage))
	require.NotNil(t, ref.DesiredConfiguration)
	assert.Equal(t, templateID, aws.ToString(ref.DesiredConfiguration.LaunchTemplate.LaunchTemplateId))

	after := asxDescribeGroup(t, c, group)
	require.NotNil(t, after.LaunchTemplate)
	assert.Equal(t, templateID, aws.ToString(after.LaunchTemplate.LaunchTemplateId))
	assert.Empty(t, aws.ToString(after.LaunchConfigurationName))
	require.Len(t, after.Instances, 2)
	var replaced []string
	for _, member := range after.Instances {
		for _, old := range before.Instances {
			assert.NotEqual(t, aws.ToString(old.InstanceId), aws.ToString(member.InstanceId), "the refresh kept an original member")
		}
		require.NotNil(t, member.LaunchTemplate)
		assert.Equal(t, templateID, aws.ToString(member.LaunchTemplate.LaunchTemplateId))
		replaced = append(replaced, aws.ToString(member.InstanceId))
	}
	instances, err := ec2Client().DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: replaced})
	require.NoError(t, err)
	for _, res := range instances.Reservations {
		for _, inst := range res.Instances {
			assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(inst.ImageId))
		}
	}

	_, err = c.RollbackInstanceRefresh(ctx, &autoscaling.RollbackInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	requireAWSErrorCode(t, err, "ActiveInstanceRefreshNotFound")
}

// TestAutoScaling_InstanceRefreshRollback rolls back a refresh paused at its
// 50 percent checkpoint for an hour: the rollback replaces the instance the
// refresh launched from the group's launch configuration, which the group
// keeps.
func TestAutoScaling_InstanceRefreshRollback(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-irb-grp"
	asxSetupGroup(t, c, "asx-irb-lc", group, 2)
	templateID := asxRefreshTemplate(t, "asx-irb-lt", ec2AmazonLinuxAMI(t))

	_, err := c.RollbackInstanceRefresh(ctx, &autoscaling.RollbackInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	requireAWSErrorCode(t, err, "ActiveInstanceRefreshNotFound")

	startOut, err := c.StartInstanceRefresh(ctx, &autoscaling.StartInstanceRefreshInput{
		AutoScalingGroupName: aws.String(group),
		DesiredConfiguration: &astypes.DesiredConfiguration{LaunchTemplate: &astypes.LaunchTemplateSpecification{
			LaunchTemplateId: aws.String(templateID),
			Version:          aws.String("1"),
		}},
		Preferences: &astypes.RefreshPreferences{
			MinHealthyPercentage:  aws.Int32(50),
			InstanceWarmup:        aws.Int32(0),
			CheckpointPercentages: []int32{50, 100},
			CheckpointDelay:       aws.Int32(3600),
		},
	})
	require.NoError(t, err)
	refreshID := aws.ToString(startOut.InstanceRefreshId)
	paused := awaitInstanceRefresh(t, c, group, refreshID, func(r astypes.InstanceRefresh) bool {
		return aws.ToInt32(r.PercentageComplete) == 50
	})
	assert.Equal(t, astypes.InstanceRefreshStatusInProgress, paused.Status)
	assert.EqualValues(t, 1, aws.ToInt32(paused.InstancesToUpdate))
	assert.Equal(t, []int32{50, 100}, paused.Preferences.CheckpointPercentages)

	_, err = c.StartInstanceRefresh(ctx, &autoscaling.StartInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	requireAWSErrorCode(t, err, "InstanceRefreshInProgress")

	rbOut, err := c.RollbackInstanceRefresh(ctx, &autoscaling.RollbackInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	require.NoError(t, err)
	assert.Equal(t, refreshID, aws.ToString(rbOut.InstanceRefreshId))

	ref := awaitInstanceRefresh(t, c, group, refreshID, func(r astypes.InstanceRefresh) bool {
		return r.Status != astypes.InstanceRefreshStatusRollbackInProgress
	})
	require.Equal(t, astypes.InstanceRefreshStatusRollbackSuccessful, ref.Status, aws.ToString(ref.StatusReason))
	require.NotNil(t, ref.RollbackDetails)
	assert.EqualValues(t, 1, aws.ToInt32(ref.RollbackDetails.InstancesToUpdateOnRollback))
	assert.EqualValues(t, 50, aws.ToInt32(ref.RollbackDetails.PercentageCompleteOnRollback))
	assert.EqualValues(t, 0, aws.ToInt32(ref.PercentageComplete))

	after := asxDescribeGroup(t, c, group)
	assert.Equal(t, "asx-irb-lc", aws.ToString(after.LaunchConfigurationName))
	assert.Nil(t, after.LaunchTemplate)
	for _, member := range after.Instances {
		assert.Equal(t, "asx-irb-lc", aws.ToString(member.LaunchConfigurationName))
	}
}

// TestAutoScaling_CancelInstanceRefresh cancels a refresh held in its instance
// warmup; without a desired configuration it cannot be rolled back.
func TestAutoScaling_CancelInstanceRefresh(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-irc-grp"
	asxSetupGroup(t, c, "asx-irc-lc", group, 2)

	startOut, err := c.StartInstanceRefresh(ctx, &autoscaling.StartInstanceRefreshInput{
		AutoScalingGroupName: aws.String(group),
		Preferences: &astypes.RefreshPreferences{
			MinHealthyPercentage: aws.Int32(50),
			InstanceWarmup:       aws.Int32(3600),
		},
	})
	require.NoError(t, err)
	refreshID := aws.ToString(startOut.InstanceRefreshId)
	awaitInstanceRefresh(t, c, group, refreshID, asxWarmingUp)

	_, err = c.RollbackInstanceRefresh(ctx, &autoscaling.RollbackInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	requireAWSErrorCode(t, err, "IrreversibleInstanceRefresh")

	cancelOut, err := c.CancelInstanceRefresh(ctx, &autoscaling.CancelInstanceRefreshInput{AutoScalingGroupName: aws.String(group)})
	require.NoError(t, err)
	assert.Equal(t, refreshID, aws.ToString(cancelOut.InstanceRefreshId))
	ref := awaitInstanceRefresh(t, c, group, refreshID, func(r astypes.InstanceRefresh) bool {
		return r.Status != astypes.InstanceRefreshStatusCancelling
	})
	assert.Equal(t, astypes.InstanceRefreshStatusCancelled, ref.Status)
	assert.EqualValues(t, 2, aws.ToInt32(ref.InstancesToUpdate))
}

func TestAutoScaling_WarmPool(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-wp-grp"
	asxSetupGroup(t, c, "asx-wp-lc", group, 0)

	_, err := c.PutWarmPool(ctx, &autoscaling.PutWarmPoolInput{
		AutoScalingGroupName: aws.String(group),
		MinSize:              aws.Int32(2),
		PoolState:            astypes.WarmPoolStateStopped,
	})
	require.NoError(t, err)

	wpOut, err := c.DescribeWarmPool(ctx, &autoscaling.DescribeWarmPoolInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	require.NotNil(t, wpOut.WarmPoolConfiguration)
	assert.EqualValues(t, 2, aws.ToInt32(wpOut.WarmPoolConfiguration.MinSize))
	assert.Equal(t, astypes.WarmPoolStateStopped, wpOut.WarmPoolConfiguration.PoolState)

	_, err = c.DeleteWarmPool(ctx, &autoscaling.DeleteWarmPoolInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	wpOut, err = c.DescribeWarmPool(ctx, &autoscaling.DescribeWarmPoolInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	assert.Nil(t, wpOut.WarmPoolConfiguration)
}

func TestAutoScaling_NotificationsMetricsAndProcesses(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-nmp-grp"
	asxSetupGroup(t, c, "asx-nmp-lc", group, 0)

	const topic = "arn:aws:sns:us-east-1:123456789012:asx-topic"
	_, err := c.PutNotificationConfiguration(ctx, &autoscaling.PutNotificationConfigurationInput{
		AutoScalingGroupName: aws.String(group),
		TopicARN:             aws.String(topic),
		NotificationTypes:    []string{"autoscaling:EC2_INSTANCE_LAUNCH", "autoscaling:EC2_INSTANCE_TERMINATE"},
	})
	require.NoError(t, err)

	ncOut, err := c.DescribeNotificationConfigurations(ctx, &autoscaling.DescribeNotificationConfigurationsInput{
		AutoScalingGroupNames: []string{group},
	})
	require.NoError(t, err)
	require.Len(t, ncOut.NotificationConfigurations, 2)
	assert.Equal(t, topic, aws.ToString(ncOut.NotificationConfigurations[0].TopicARN))

	_, err = c.DeleteNotificationConfiguration(ctx, &autoscaling.DeleteNotificationConfigurationInput{
		AutoScalingGroupName: aws.String(group),
		TopicARN:             aws.String(topic),
	})
	require.NoError(t, err)

	_, err = c.EnableMetricsCollection(ctx, &autoscaling.EnableMetricsCollectionInput{
		AutoScalingGroupName: aws.String(group),
		Granularity:          aws.String("1Minute"),
		Metrics:              []string{"GroupTotalInstances"},
	})
	require.NoError(t, err)
	_, err = c.DisableMetricsCollection(ctx, &autoscaling.DisableMetricsCollectionInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)

	_, err = c.SuspendProcesses(ctx, &autoscaling.SuspendProcessesInput{
		AutoScalingGroupName: aws.String(group),
		ScalingProcesses:     []string{"Terminate"},
	})
	require.NoError(t, err)
	_, err = c.ResumeProcesses(ctx, &autoscaling.ResumeProcessesInput{
		AutoScalingGroupName: aws.String(group),
		ScalingProcesses:     []string{"Terminate"},
	})
	require.NoError(t, err)
}

func TestAutoScaling_InstancesStandbyProtection(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-inst-grp"
	instanceID := asxSetupGroup(t, c, "asx-inst-lc", group, 1)
	require.NotEmpty(t, instanceID)

	_, err := c.SetInstanceProtection(ctx, &autoscaling.SetInstanceProtectionInput{
		AutoScalingGroupName: aws.String(group),
		InstanceIds:          []string{instanceID},
		ProtectedFromScaleIn: aws.Bool(true),
	})
	require.NoError(t, err)

	standbyOut, err := c.EnterStandby(ctx, &autoscaling.EnterStandbyInput{
		AutoScalingGroupName:           aws.String(group),
		InstanceIds:                    []string{instanceID},
		ShouldDecrementDesiredCapacity: aws.Bool(true),
	})
	require.NoError(t, err)
	require.NotEmpty(t, standbyOut.Activities)

	exitOut, err := c.ExitStandby(ctx, &autoscaling.ExitStandbyInput{
		AutoScalingGroupName: aws.String(group),
		InstanceIds:          []string{instanceID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, exitOut.Activities)

	detachOut, err := c.DetachInstances(ctx, &autoscaling.DetachInstancesInput{
		AutoScalingGroupName:           aws.String(group),
		InstanceIds:                    []string{instanceID},
		ShouldDecrementDesiredCapacity: aws.Bool(true),
	})
	require.NoError(t, err)
	require.NotEmpty(t, detachOut.Activities)
	groupTag := func() (string, bool) {
		t.Helper()
		out, err := ec2Client().DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instanceID}})
		require.NoError(t, err)
		for _, tag := range out.Reservations[0].Instances[0].Tags {
			if aws.ToString(tag.Key) == "aws:autoscaling:groupName" {
				return aws.ToString(tag.Value), true
			}
		}
		return "", false
	}
	_, tagged := groupTag()
	assert.False(t, tagged, "DetachInstances removes the aws:autoscaling:groupName tag")

	_, err = c.AttachInstances(ctx, &autoscaling.AttachInstancesInput{
		AutoScalingGroupName: aws.String(group),
		InstanceIds:          []string{instanceID},
	})
	require.NoError(t, err)
	name, tagged := groupTag()
	assert.True(t, tagged, "AttachInstances adds the aws:autoscaling:groupName tag")
	assert.Equal(t, group, name)
}

func TestAutoScaling_LifecycleActionAndBatch(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-life-grp"
	asxSetupGroup(t, c, "asx-life-lc", group, 0)

	suffix := fmt.Sprint(time.Now().UnixNano())
	roleName := "asx-life-hook-role-" + suffix
	sqsc := sqsClient()
	queue, err := sqsc.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("asx-life-hook-q-" + suffix)})
	require.NoError(t, err)
	queueAttrs, err := sqsc.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	queueARN := queueAttrs.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]
	// A launch notification follows the instance's boot, which a loaded engine
	// stretches past one long poll; keep polling until it arrives.
	receive := func() map[string]string {
		t.Helper()
		var out *sqs.ReceiveMessageOutput
		for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); {
			out, err = sqsc.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, WaitTimeSeconds: 20})
			require.NoError(t, err)
			if len(out.Messages) > 0 {
				break
			}
		}
		require.Len(t, out.Messages, 1, "Amazon EC2 Auto Scaling must notify the hook's target")
		_, err = sqsc.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: queue.QueueUrl, ReceiptHandle: out.Messages[0].ReceiptHandle})
		require.NoError(t, err)
		message := map[string]string{}
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(out.Messages[0].Body)), &message))
		return message
	}

	iamc := iamClient()
	role, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(roleName),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Principal":{"Service":"autoscaling.amazonaws.com"},"Action":"sts:AssumeRole"}]}`),
	})
	require.NoError(t, err)
	_, err = iamc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName:   aws.String(roleName),
		PolicyName: aws.String("notify"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Action":"sqs:SendMessage","Resource":"` + queueARN + `"}]}`),
	})
	require.NoError(t, err)

	// PutLifecycleHook proves the role can publish to the target by sending it
	// a test notification, and refuses a role that cannot.
	_, err = c.PutLifecycleHook(ctx, &autoscaling.PutLifecycleHookInput{
		AutoScalingGroupName:  aws.String(group),
		LifecycleHookName:     aws.String("asx-hook"),
		LifecycleTransition:   aws.String("autoscaling:EC2_INSTANCE_LAUNCHING"),
		NotificationTargetARN: aws.String(queueARN),
		RoleARN:               aws.String("arn:aws:iam::123456789012:role/asx-no-such-role"),
	})
	requireAWSErrorCode(t, err, "ValidationError")
	_, err = c.PutLifecycleHook(ctx, &autoscaling.PutLifecycleHookInput{
		AutoScalingGroupName:  aws.String(group),
		LifecycleHookName:     aws.String("asx-hook"),
		LifecycleTransition:   aws.String("autoscaling:EC2_INSTANCE_LAUNCHING"),
		NotificationTargetARN: aws.String(queueARN),
		RoleARN:               role.Role.Arn,
		NotificationMetadata:  aws.String("asx-metadata"),
		HeartbeatTimeout:      aws.Int32(300),
		DefaultResult:         aws.String("ABANDON"),
	})
	require.NoError(t, err)
	assert.Equal(t, "autoscaling:TEST_NOTIFICATION", receive()["Event"])

	_, err = c.CompleteLifecycleAction(ctx, &autoscaling.CompleteLifecycleActionInput{
		AutoScalingGroupName:  aws.String(group),
		LifecycleHookName:     aws.String("asx-hook"),
		LifecycleActionToken:  aws.String("00000000-0000-0000-0000-000000000abc"),
		LifecycleActionResult: aws.String("CONTINUE"),
	})
	requireAWSErrorCode(t, err, "ValidationError")

	// A launch waits in Pending:Wait until the hook's action completes.
	_, err = c.UpdateAutoScalingGroup(ctx, &autoscaling.UpdateAutoScalingGroupInput{
		AutoScalingGroupName: aws.String(group), MinSize: aws.Int32(1), DesiredCapacity: aws.Int32(1),
	})
	require.NoError(t, err)
	launching := receive()
	assert.Equal(t, "autoscaling:EC2_INSTANCE_LAUNCHING", launching["LifecycleTransition"])
	assert.Equal(t, "asx-hook", launching["LifecycleHookName"])
	assert.Equal(t, group, launching["AutoScalingGroupName"])
	assert.Equal(t, "asx-metadata", launching["NotificationMetadata"])
	token, instanceID := launching["LifecycleActionToken"], launching["EC2InstanceId"]
	require.NotEmpty(t, token)
	require.NotEmpty(t, instanceID)

	waiting, err := c.DescribeAutoScalingInstances(ctx, &autoscaling.DescribeAutoScalingInstancesInput{InstanceIds: []string{instanceID}})
	require.NoError(t, err)
	require.Len(t, waiting.AutoScalingInstances, 1)
	assert.Equal(t, "Pending:Wait", aws.ToString(waiting.AutoScalingInstances[0].LifecycleState))

	_, err = c.RecordLifecycleActionHeartbeat(ctx, &autoscaling.RecordLifecycleActionHeartbeatInput{
		AutoScalingGroupName: aws.String(group),
		LifecycleHookName:    aws.String("asx-hook"),
		LifecycleActionToken: aws.String(token),
	})
	require.NoError(t, err)
	_, err = c.CompleteLifecycleAction(ctx, &autoscaling.CompleteLifecycleActionInput{
		AutoScalingGroupName:  aws.String(group),
		LifecycleHookName:     aws.String("asx-hook"),
		InstanceId:            aws.String(instanceID),
		LifecycleActionResult: aws.String("CONTINUE"),
	})
	require.NoError(t, err)
	require.NoError(t, autoscaling.NewGroupInServiceWaiter(c, func(o *autoscaling.GroupInServiceWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).Wait(ctx, &autoscaling.DescribeAutoScalingGroupsInput{AutoScalingGroupNames: []string{group}}, time.Minute))
	_, err = c.CompleteLifecycleAction(ctx, &autoscaling.CompleteLifecycleActionInput{
		AutoScalingGroupName:  aws.String(group),
		LifecycleHookName:     aws.String("asx-hook"),
		LifecycleActionToken:  aws.String(token),
		LifecycleActionResult: aws.String("CONTINUE"),
	})
	requireAWSErrorCode(t, err, "ValidationError")

	bpOut, err := c.BatchPutScheduledUpdateGroupAction(ctx, &autoscaling.BatchPutScheduledUpdateGroupActionInput{
		AutoScalingGroupName: aws.String(group),
		ScheduledUpdateGroupActions: []astypes.ScheduledUpdateGroupActionRequest{
			{ScheduledActionName: aws.String("asx-sched"), MinSize: aws.Int32(0), MaxSize: aws.Int32(3), DesiredCapacity: aws.Int32(1), Recurrence: aws.String("0 12 * * *")},
		},
	})
	require.NoError(t, err)
	assert.Empty(t, bpOut.FailedScheduledUpdateGroupActions)

	schedOut, err := c.DescribeScheduledActions(ctx, &autoscaling.DescribeScheduledActionsInput{
		AutoScalingGroupName: aws.String(group),
	})
	require.NoError(t, err)
	require.Len(t, schedOut.ScheduledUpdateGroupActions, 1)

	bdOut, err := c.BatchDeleteScheduledAction(ctx, &autoscaling.BatchDeleteScheduledActionInput{
		AutoScalingGroupName: aws.String(group),
		ScheduledActionNames: []string{"asx-sched"},
	})
	require.NoError(t, err)
	assert.Empty(t, bdOut.FailedScheduledActions)
}

func TestAutoScaling_PredictiveForecastAndLaunch(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-fl-grp"
	asxSetupGroup(t, c, "asx-fl-lc", group, 0)

	fcOut, err := c.GetPredictiveScalingForecast(ctx, &autoscaling.GetPredictiveScalingForecastInput{
		AutoScalingGroupName: aws.String(group),
		PolicyName:           aws.String("asx-pred"),
		StartTime:            aws.Time(time.Now()),
		EndTime:              aws.Time(time.Now().Add(24 * time.Hour)),
	})
	require.NoError(t, err)
	require.NotNil(t, fcOut.LoadForecast)
	require.NotNil(t, fcOut.CapacityForecast)

	launchOut, err := c.LaunchInstances(ctx, &autoscaling.LaunchInstancesInput{
		AutoScalingGroupName: aws.String(group),
		RequestedCapacity:    aws.Int32(1),
	})
	require.NoError(t, err)
	assert.Equal(t, group, aws.ToString(launchOut.AutoScalingGroupName))
	require.Len(t, launchOut.Instances, 1)
	require.Len(t, launchOut.Instances[0].InstanceIds, 1)
}

func TestAutoScaling_StaticDescribes(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()

	limOut, err := c.DescribeAccountLimits(ctx, &autoscaling.DescribeAccountLimitsInput{})
	require.NoError(t, err)
	assert.EqualValues(t, 500, aws.ToInt32(limOut.MaxNumberOfAutoScalingGroups))
	assert.EqualValues(t, 200, aws.ToInt32(limOut.MaxNumberOfLaunchConfigurations))

	adjOut, err := c.DescribeAdjustmentTypes(ctx, &autoscaling.DescribeAdjustmentTypesInput{})
	require.NoError(t, err)
	adjs := make([]string, 0)
	for _, a := range adjOut.AdjustmentTypes {
		adjs = append(adjs, aws.ToString(a.AdjustmentType))
	}
	assert.ElementsMatch(t, []string{"ChangeInCapacity", "ExactCapacity", "PercentChangeInCapacity"}, adjs)

	notifOut, err := c.DescribeAutoScalingNotificationTypes(ctx, &autoscaling.DescribeAutoScalingNotificationTypesInput{})
	require.NoError(t, err)
	assert.Contains(t, notifOut.AutoScalingNotificationTypes, "autoscaling:EC2_INSTANCE_LAUNCH")

	hookOut, err := c.DescribeLifecycleHookTypes(ctx, &autoscaling.DescribeLifecycleHookTypesInput{})
	require.NoError(t, err)
	assert.Contains(t, hookOut.LifecycleHookTypes, "autoscaling:EC2_INSTANCE_LAUNCHING")

	metricOut, err := c.DescribeMetricCollectionTypes(ctx, &autoscaling.DescribeMetricCollectionTypesInput{})
	require.NoError(t, err)
	require.NotEmpty(t, metricOut.Metrics)
	require.NotEmpty(t, metricOut.Granularities)
	assert.Equal(t, "1Minute", aws.ToString(metricOut.Granularities[0].Granularity))

	procOut, err := c.DescribeScalingProcessTypes(ctx, &autoscaling.DescribeScalingProcessTypesInput{})
	require.NoError(t, err)
	procs := make([]string, 0)
	for _, p := range procOut.Processes {
		procs = append(procs, aws.ToString(p.ProcessName))
	}
	assert.Contains(t, procs, "Launch")
	assert.Contains(t, procs, "Terminate")

	termOut, err := c.DescribeTerminationPolicyTypes(ctx, &autoscaling.DescribeTerminationPolicyTypesInput{})
	require.NoError(t, err)
	assert.Contains(t, termOut.TerminationPolicyTypes, "Default")
	assert.Contains(t, termOut.TerminationPolicyTypes, "OldestInstance")
}

func TestAutoScaling_CancelInstanceRefreshNotFound(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	const group = "asx-cir-grp"
	asxSetupGroup(t, c, "asx-cir-lc", group, 0)

	_, err := c.CancelInstanceRefresh(ctx, &autoscaling.CancelInstanceRefreshInput{
		AutoScalingGroupName: aws.String(group),
	})
	requireAWSErrorCode(t, err, "ActiveInstanceRefreshNotFound")
}

// A group created from a launch template launches its members from the
// version the template's selector picks and reports the template back, and an
// update moves it to another template version.
func TestAutoScaling_GroupFromLaunchTemplate(t *testing.T) {
	t.Parallel()
	c := autoScalingClient()
	ec2c := ec2Client()
	templateID := asxRefreshTemplate(t, "asx-lt-grp-lt", ec2AmazonLinuxAMI(t))
	_, err := ec2c.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateId:   aws.String(templateID),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String(ec2UbuntuAMI(t)), InstanceType: ec2types.InstanceTypeT3Micro},
	})
	require.NoError(t, err)
	vpcOut, err := ec2c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.255.0.0/16")})
	require.NoError(t, err)
	subnetOut, err := ec2c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpcOut.Vpc.VpcId, CidrBlock: aws.String("10.255.1.0/24"), AvailabilityZone: aws.String("us-east-1a"),
	})
	require.NoError(t, err)

	const group = "asx-lt-grp"
	_, err = c.CreateAutoScalingGroup(ctx, &autoscaling.CreateAutoScalingGroupInput{
		AutoScalingGroupName: aws.String(group),
		LaunchTemplate:       &astypes.LaunchTemplateSpecification{LaunchTemplateId: aws.String(templateID), Version: aws.String("1")},
		MinSize:              aws.Int32(0),
		MaxSize:              aws.Int32(2),
		DesiredCapacity:      aws.Int32(1),
		VPCZoneIdentifier:    subnetOut.Subnet.SubnetId,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteAutoScalingGroup(ctx, &autoscaling.DeleteAutoScalingGroupInput{AutoScalingGroupName: aws.String(group), ForceDelete: aws.Bool(true)})
	})

	created := asxDescribeGroup(t, c, group)
	require.NotNil(t, created.LaunchTemplate)
	assert.Equal(t, templateID, aws.ToString(created.LaunchTemplate.LaunchTemplateId))
	assert.Equal(t, "1", aws.ToString(created.LaunchTemplate.Version))
	assert.Empty(t, aws.ToString(created.LaunchConfigurationName))
	require.Len(t, created.Instances, 1)
	require.NotNil(t, created.Instances[0].LaunchTemplate)
	assert.Equal(t, "1", aws.ToString(created.Instances[0].LaunchTemplate.Version))
	described, err := ec2c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{aws.ToString(created.Instances[0].InstanceId)}})
	require.NoError(t, err)
	require.Len(t, described.Reservations, 1)
	assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(described.Reservations[0].Instances[0].ImageId))

	_, err = c.UpdateAutoScalingGroup(ctx, &autoscaling.UpdateAutoScalingGroupInput{
		AutoScalingGroupName: aws.String(group),
		LaunchTemplate:       &astypes.LaunchTemplateSpecification{LaunchTemplateId: aws.String(templateID), Version: aws.String("$Latest")},
	})
	require.NoError(t, err)
	updated := asxDescribeGroup(t, c, group)
	require.NotNil(t, updated.LaunchTemplate)
	assert.Equal(t, "$Latest", aws.ToString(updated.LaunchTemplate.Version))

	_, err = c.CreateAutoScalingGroup(ctx, &autoscaling.CreateAutoScalingGroupInput{
		AutoScalingGroupName: aws.String("asx-lt-missing"),
		LaunchTemplate:       &astypes.LaunchTemplateSpecification{LaunchTemplateId: aws.String("lt-0000000000000dead")},
		MinSize:              aws.Int32(0),
		MaxSize:              aws.Int32(1),
	})
	require.Error(t, err, "a group from a template that does not exist")
}
