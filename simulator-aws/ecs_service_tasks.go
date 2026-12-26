package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// Reconciliation launches through runECSTasks, so service tasks get the same
// validation, networking, volumes, runtime, logs and durable state as RunTask.

var (
	ecsServiceReconcileLocks  sync.Map // map[service store key]*sync.Mutex
	ecsServiceStabilityTimers sync.Map // map[service store key]*bg.Timer
)

// "The service scheduler also replaces tasks determined to be unhealthy after
// a container health check or a load balancer target group health check
// fails."
const ecsUnhealthyTaskReplacedReason = "Task failed ELB health checks"

const ecsUnhealthyContainerTaskReplacedReason = "Task failed container health checks"

type ecsServiceLoadBalancer struct {
	TargetGroupArn string `json:"targetGroupArn"`
	ContainerName  string `json:"containerName"`
	ContainerPort  int    `json:"containerPort"`
}

type ecsServiceRegistry struct {
	RegistryArn   string `json:"registryArn"`
	ContainerName string `json:"containerName"`
	ContainerPort *int   `json:"containerPort"`
	Port          *int   `json:"port"`
}

func ecsServiceRegistries(raw json.RawMessage) ([]ecsServiceRegistry, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var registries []ecsServiceRegistry
	if err := json.Unmarshal(raw, &registries); err != nil {
		return nil, fmt.Errorf("serviceRegistries must be an array: %w", err)
	}
	return registries, nil
}

// "service:<service-name>".
func ecsServiceTaskGroup(serviceName string) string {
	return "service:" + serviceName
}

// A stopped task reads as running for up to its stop timeout; counting it
// would stop it again or spend the minimum healthy count on a leaving task. It
// still holds host capacity, so deployment capacity counts it.
func ecsTasksNotStopping(tasks []ECSTask) []ECSTask {
	out := make([]ECSTask, 0, len(tasks))
	for _, task := range tasks {
		if task.DesiredStatus != ECSTaskStatusStopped {
			out = append(out, task)
		}
	}
	return out
}

func ecsServiceRunningTasks(clusterArn, group string) []ECSTask {
	tasks := ecsServiceTasksForGroup(clusterArn, group)
	out := tasks[:0]
	for _, task := range tasks {
		if task.LastStatus != ECSTaskStatusStopped {
			out = append(out, task)
		}
	}
	return out
}

// Includes STOPPED tasks.
func ecsServiceTasksForGroup(clusterArn, group string) []ECSTask {
	if group == "" {
		return nil
	}
	return ecsTasks.Filter(func(task ECSTask) bool {
		return task.ClusterArn == clusterArn && task.Group == group
	})
}

// The per-service lock collapses concurrent transitions and updates onto the
// newest service state without duplicate launches.
func ecsRequestServiceReconcile(key string) {
	if key == "" {
		return
	}
	bg.Go(func() { ecsReconcileService(key) })
}

func ecsServiceLock(key string) *sync.Mutex {
	lock, _ := ecsServiceReconcileLocks.LoadOrStore(key, &sync.Mutex{})
	mutex, ok := lock.(*sync.Mutex)
	if !ok {
		panic("Amazon ECS service lock contained a non-mutex value")
	}
	return mutex
}

// Target health changes without a task transition, so task events alone cannot
// complete a deployment.
func ecsContinueServiceStabilization(key string) {
	service, ok := ecsServices.Get(key)
	if !ok || service.Status != "ACTIVE" || !ecsServiceUsesECSScheduler(service) ||
		len(service.Deployments) == 0 ||
		service.Deployments[0].RolloutState != "IN_PROGRESS" {
		ecsCancelServiceStabilization(key)
		return
	}
	timer := bg.AfterFunc(ecsServiceSteadyStateWindow, func() {
		ecsServiceStabilityTimers.Delete(key)
		ecsRequestServiceReconcile(key)
	})
	if _, loaded := ecsServiceStabilityTimers.LoadOrStore(key, timer); loaded {
		timer.Stop()
	}
}

func ecsCancelServiceStabilization(key string) {
	value, ok := ecsServiceStabilityTimers.LoadAndDelete(key)
	if !ok {
		return
	}
	if timer, timerOK := value.(*bg.Timer); timerOK {
		timer.Stop()
	}
}

// Runs after persisted tasks are adopted; the stores stay the source of truth.
func recoverECSServiceTasks() {
	for _, service := range ecsServices.List() {
		if service.Status != "ACTIVE" && service.Status != "DRAINING" {
			continue
		}
		ecsRequestServiceReconcile(ecsServiceStoreKey(service))
	}
}

func ecsServiceStoreKey(service ECSService) string {
	return ecsServiceKey(ecsClusterNameFromRef(service.ClusterArn), service.ServiceName)
}

func ecsRequestServiceReconcileForTask(task ECSTask) {
	const prefix = "service:"
	if !strings.HasPrefix(task.Group, prefix) {
		return
	}
	ecsRecordServiceTaskFailure(task)
	serviceName := strings.TrimPrefix(task.Group, prefix)
	key := ecsServiceKey(
		ecsClusterNameFromRef(task.ClusterArn),
		serviceName,
	)
	ecsRequestServiceReconcile(key)
	if task.LastStatus == ECSTaskStatusRunning && task.StartedAt != nil {
		delay := time.Until(ecsTaskSteadyStateAt(*task.StartedAt))
		if delay > 0 {
			bg.AfterFunc(delay, func() { ecsRequestServiceReconcile(key) })
		}
	}
}

// ecsRequestServiceReconcileForHealth wakes the scheduler of the task's
// service when the task's health changes, and again when the service's health
// check grace period ends, since the scheduler ignores an unhealthy task until
// then.
func ecsRequestServiceReconcileForHealth(task ECSTask) {
	serviceName, ok := strings.CutPrefix(task.Group, "service:")
	if !ok {
		return
	}
	key := ecsServiceKey(ecsClusterNameFromRef(task.ClusterArn), serviceName)
	ecsRequestServiceReconcile(key)
	service, ok := ecsServices.Get(key)
	if !ok || task.HealthStatus != ecsHealthUnhealthy || task.StartedAt == nil {
		return
	}
	if delay := time.Until(ecsServiceHealthGraceEnd(service, task)); delay > 0 {
		bg.AfterFunc(delay, func() { ecsRequestServiceReconcile(key) })
	}
}

func ecsServiceTaskDefinition(ref string) (ECSTaskDefinition, bool) {
	key := ref
	if strings.HasPrefix(key, "arn:") {
		if slash := strings.LastIndexByte(key, '/'); slash >= 0 {
			key = key[slash+1:]
		}
	}
	if !strings.Contains(key, ":") {
		ecsRevisionMu.RLock()
		revision, ok := ecsRevisions[key]
		ecsRevisionMu.RUnlock()
		if !ok {
			return ECSTaskDefinition{}, false
		}
		key = fmt.Sprintf("%s:%d", key, revision)
	}
	definition, ok := ecsTaskDefinitions.Get(key)
	return definition, ok
}

func ecsServiceTaskTargetCount(service ECSService) int {
	if !strings.EqualFold(service.SchedulingStrategy, "DAEMON") {
		return service.DesiredCount
	}
	count := 0
	for _, instance := range ecsContainerInstances.List() {
		if instance.ClusterName == ecsClusterNameFromRef(service.ClusterArn) &&
			instance.Status == "ACTIVE" && instance.AgentConnected {
			count++
		}
	}
	return count
}

type ecsServiceDeploymentConfiguration struct {
	MaximumPercent        *int `json:"maximumPercent"`
	MinimumHealthyPercent *int `json:"minimumHealthyPercent"`
}

func ecsServiceDeploymentBounds(service ECSService, desired int) (minimumHealthy, maximumActive int) {
	maximumPercent, minimumHealthyPercent := 200, 100
	if strings.EqualFold(service.SchedulingStrategy, "DAEMON") {
		maximumPercent, minimumHealthyPercent = 100, 0
	}
	if len(service.DeploymentConfiguration) > 0 &&
		string(service.DeploymentConfiguration) != "null" {
		var requested ecsServiceDeploymentConfiguration
		if json.Unmarshal(service.DeploymentConfiguration, &requested) == nil {
			if requested.MaximumPercent != nil {
				maximumPercent = *requested.MaximumPercent
			}
			if requested.MinimumHealthyPercent != nil {
				minimumHealthyPercent = *requested.MinimumHealthyPercent
			}
		}
	}
	minimumHealthy = (desired*minimumHealthyPercent + 99) / 100
	maximumActive = desired * maximumPercent / 100
	if desired > 0 && maximumActive < 1 {
		maximumActive = 1
	}
	return minimumHealthy, maximumActive
}

func ecsServiceUsesECSScheduler(service ECSService) bool {
	if len(service.DeploymentController) == 0 ||
		string(service.DeploymentController) == "null" {
		return true
	}
	var controller struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(service.DeploymentController, &controller); err != nil {
		return false
	}
	return controller.Type == "" || strings.EqualFold(controller.Type, "ECS")
}

func ecsServiceTaskProtected(task ECSTask) bool {
	protection, ok := ecsTaskProtections.Get(task.TaskID())
	if !ok || !protection.ProtectionEnabled {
		return false
	}
	if protection.ExpirationDate != nil &&
		time.Now().Unix() >= int64(*protection.ExpirationDate) {
		ecsTaskProtections.Delete(task.TaskID())
		return false
	}
	return true
}

func ecsServiceTaskTags(service ECSService) []ECSTag {
	var tags []ECSTag
	if strings.EqualFold(service.PropagateTags, "SERVICE") {
		tags = append(tags, service.Tags...)
	}
	if service.EnableECSManagedTags {
		tags = append(tags,
			ECSTag{Key: "aws:ecs:clusterName", Value: ecsClusterNameFromRef(service.ClusterArn)},
			ECSTag{Key: "aws:ecs:serviceName", Value: service.ServiceName},
		)
	}
	return tags
}

func ecsServiceRunInput(service ECSService, count int) (ecsRunTaskInput, error) {
	var network *ECSTaskNetworkConfig
	if len(service.NetworkConfiguration) > 0 &&
		string(service.NetworkConfiguration) != "null" {
		network = &ECSTaskNetworkConfig{}
		if err := json.Unmarshal(service.NetworkConfiguration, network); err != nil {
			return ecsRunTaskInput{}, fmt.Errorf("decode service network configuration: %w", err)
		}
	}
	var volumes []ECSTaskVolumeConfiguration
	if len(service.VolumeConfigurations) > 0 &&
		string(service.VolumeConfigurations) != "null" {
		if err := json.Unmarshal(service.VolumeConfigurations, &volumes); err != nil {
			return ecsRunTaskInput{}, fmt.Errorf("decode service volume configurations: %w", err)
		}
	}
	return ecsRunTaskInput{
		Cluster:              service.ClusterArn,
		TaskDefinition:       service.TaskDefinition,
		Count:                count,
		Group:                ecsServiceTaskGroup(service.ServiceName),
		LaunchType:           service.LaunchType,
		Tags:                 ecsServiceTaskTags(service),
		PropagateTags:        service.PropagateTags,
		EnableExecuteCommand: service.EnableExecuteCommand,
		VolumeConfigurations: volumes,
		NetworkConfiguration: network,
		StartedBy:            ecsServicePrimaryStartedBy(service),
		Principal:            service.CreatedBy,
	}, nil
}

// The deployment's ID.
func ecsServicePrimaryStartedBy(service ECSService) string {
	if len(service.Deployments) > 0 && service.Deployments[0].Id != "" {
		return service.Deployments[0].Id
	}
	return "ecs-svc/" + service.ServiceName
}

// A task belongs to the deployment that started it, so a new deployment of
// the same task definition still replaces every task.
func ecsServiceTaskIsPrimary(service ECSService, task ECSTask) bool {
	return task.StartedBy == ecsServicePrimaryStartedBy(service)
}

// The default rolling policy launches the whole new revision before draining
// the previous one: minimumHealthyPercent=100, maximumPercent=200.
func ecsReconcileService(key string) {
	lock := ecsServiceLock(key)
	lock.Lock()
	defer func() {
		lock.Unlock()
		ecsContinueServiceStabilization(key)
	}()

	service, ok := ecsServices.Get(key)
	if ok && service.Status == "DRAINING" {
		ecsFinishServiceDrain(key, service)
		return
	}
	if !ok || service.Status != "ACTIVE" {
		return
	}
	if ecsCheckServiceDeploymentAlarms(key, service) {
		return
	}
	if !ecsServiceRetryReady(key) {
		return
	}
	if !ecsServiceUsesECSScheduler(service) {
		ecsRefreshServiceState(key)
		return
	}
	// A deployment waiting on a hook has not reached SCALE_UP; counts and health
	// still refresh.
	if _, waiting := ecsServiceDeploymentGate(service.ServiceArn); waiting {
		ecsRefreshServiceState(key)
		return
	}
	if _, ok := ecsServiceTaskDefinition(service.TaskDefinition); !ok {
		ecsRecordServiceLaunchFailure(key, "Task definition not found: "+service.TaskDefinition)
		return
	}
	targetCount := ecsServiceTaskTargetCount(service)
	minimumHealthy, maximumActive := ecsServiceDeploymentBounds(service, targetCount)
	group := ecsServiceTaskGroup(service.ServiceName)
	active := ecsServiceRunningTasks(service.ClusterArn, group)
	var current, previous []ECSTask
	for _, task := range ecsTasksNotStopping(active) {
		if ecsServiceTaskIsPrimary(service, task) {
			current = append(current, task)
		} else {
			previous = append(previous, task)
		}
	}

	// "…replace unhealthy tasks by starting replacement tasks first and then
	// stopping the unhealthy tasks, as long as cluster resources for starting
	// replacement tasks are available."
	unhealthy := ecsUnhealthyServiceTasks(service, current)

	// Without room for a replacement, stop only as many old tasks as the minimum
	// healthy count allows.
	if len(current)-len(unhealthy) < targetCount {
		launchCount := targetCount - (len(current) - len(unhealthy))
		available := maximumActive - len(active)
		if available < launchCount {
			launchCount = available
		}
		if launchCount <= 0 && len(previous) > 0 {
			stoppable := ecsCountServiceTasks(ecsTasksNotStopping(active), ECSTaskStatusRunning) - minimumHealthy
			if stoppable > len(previous) {
				stoppable = len(previous)
			}
			if stoppable > 0 {
				ecsStopServiceTaskSlice(previous, stoppable, "Service deployment replaced task")
				active = ecsServiceRunningTasks(service.ClusterArn, group)
				available = maximumActive - len(active)
				launchCount = targetCount - (len(current) - len(unhealthy))
				if available < launchCount {
					launchCount = available
				}
			}
		}
		// "If any tasks are unhealthy and if maximumPercent doesn't allow the Amazon
		// ECS scheduler to start replacement tasks, the scheduler stops the unhealthy
		// tasks one-by-one — using the minimumHealthyPercent as a constraint."
		if launchCount <= 0 && len(unhealthy) > 0 {
			stoppable := ecsCountServiceTasks(ecsTasksNotStopping(active), ECSTaskStatusRunning) - minimumHealthy
			if stoppable > len(unhealthy) {
				stoppable = len(unhealthy)
			}
			if stoppable > 0 {
				// Oldest first: a replacement that fails as well then gives way to the next
				// one rather than keeping the first unhealthy task alive, and the service
				// returns to its desired count either way, as "the scheduler will stop
				// either the unhealthy replacement task or the existing unhealthy task".
				ecsStopOldestServiceTasks(unhealthy, stoppable, ecsUnhealthyTaskStopReason)
				active = ecsServiceRunningTasks(service.ClusterArn, group)
				available = maximumActive - len(active)
				launchCount = targetCount - (len(current) - len(unhealthy))
				if available < launchCount {
					launchCount = available
				}
			}
		}
		if launchCount > 0 {
			input, err := ecsServiceRunInput(service, launchCount)
			if err != nil {
				ecsRecordServiceLaunchFailure(key, err.Error())
				return
			}
			for input.Count > 0 {
				count := input.Count
				if count > 10 {
					count = 10
				}
				next := input
				next.Count = count
				_, failures, requestErr := runECSTasks(context.Background(), next)
				if requestErr != nil {
					ecsRecordServiceLaunchFailure(key, requestErr.message)
					fmt.Fprintf(os.Stderr, "[sim-ecs] service %s reconciliation failed: %s\n",
						service.ServiceArn, requestErr.message)
					return
				}
				// Launch what fit; the rest waits for the retry, with the service event and
				// backoff Amazon ECS records.
				if len(failures) > 0 {
					ecsRecordServiceLaunchFailure(key, failures[0].Reason)
					fmt.Fprintf(os.Stderr, "[sim-ecs] service %s: %d of %d tasks not placed: %s\n",
						service.ServiceArn, len(failures), count, failures[0].Detail)
					return
				}
				input.Count -= count
			}
		}
		active = ecsServiceRunningTasks(service.ClusterArn, group)
		current = nil
		previous = nil
		for _, task := range ecsTasksNotStopping(active) {
			if ecsServiceTaskIsPrimary(service, task) {
				current = append(current, task)
			} else {
				previous = append(previous, task)
			}
		}
		unhealthy = ecsUnhealthyServiceTasks(service, current)
	}

	if err := ecsSyncServiceRegistryInstances(service); err != nil {
		ecsRecordServiceLaunchFailure(key, err.Error())
		return
	}
	ecsSyncServiceLoadBalancerTargets(service)
	currentHealthy := ecsCountHealthyServiceTasks(service, current)
	if currentHealthy >= targetCount {
		ecsStopServiceTaskSlice(previous, len(previous), "Service deployment replaced task")
		// The replacements are in service, so the replaced tasks go.
		ecsStopServiceTasksBy(unhealthy, len(unhealthy), ecsUnhealthyTaskStopReason)
	}
	if surplus := len(current) - len(unhealthy) - targetCount; surplus > 0 {
		ecsStopServiceTaskSlice(ecsTasksExcluding(current, unhealthy), surplus,
			"Service scheduler reduced desired count")
	}

	ecsRefreshServiceState(key)
}

func ecsCountServiceTasks(tasks []ECSTask, status ECSTaskStatus) int {
	count := 0
	for _, task := range tasks {
		if task.LastStatus == status {
			count++
		}
	}
	return count
}

func ecsCountHealthyServiceTasks(service ECSService, tasks []ECSTask) int {
	count := 0
	for _, task := range tasks {
		if task.LastStatus == ECSTaskStatusRunning && ecsServiceTaskHealthy(service, task) {
			count++
		}
	}
	return count
}

// "" when none, so state recorded for an earlier deployment is not read as
// this one's.
func ecsPrimaryDeploymentID(service ECSService) string {
	if len(service.Deployments) == 0 {
		return ""
	}
	return service.Deployments[0].Id
}

// startedAt is whole Unix seconds, so it proves the window W elapsed only once
// W plus one second has.
func ecsTaskHeldSteadyState(startedAt float64) bool {
	return !time.Now().Before(ecsTaskSteadyStateAt(startedAt))
}

// When ecsTaskHeldSteadyState turns true, so a wake-up lands then.
func ecsTaskSteadyStateAt(startedAt float64) time.Time {
	return ecsEpochTime(startedAt).Add(ecsServiceSteadyStateWindow + time.Second)
}

// The scheduler reads the health Elastic Load Balancing maintains rather than
// checking the target.
func ecsServiceTaskHealthy(service ECSService, task ECSTask) bool {
	if task.StartedAt == nil || !ecsTaskHeldSteadyState(*task.StartedAt) {
		return false
	}
	// "A task is considered healthy when all essential containers within the
	// task have passed their health checks."
	if task.HealthStatus != "" && task.HealthStatus != ecsHealthHealthy {
		return false
	}
	states, ok := ecsServiceTaskTargetHealth(service, task)
	if !ok {
		return false
	}
	for _, state := range states {
		if state != elbv2TargetStateHealthy && state != elbv2TargetStateUnavailable {
			return false
		}
	}
	return true
}

// ecsServiceHealthGraceEnd is when the scheduler starts acting on the task's
// health checks, container and load balancer alike.
func ecsServiceHealthGraceEnd(service ECSService, task ECSTask) time.Time {
	grace := ecsServiceSteadyStateWindow
	if service.HealthCheckGracePeriodSeconds != nil {
		grace = time.Duration(*service.HealthCheckGracePeriodSeconds) * time.Second
	}
	return ecsEpochTime(*task.StartedAt).Add(grace)
}

// ecsUnhealthyTaskStopReason is the stopped reason of an unhealthy task the
// scheduler replaces: the failed container health check when there is one.
func ecsUnhealthyTaskStopReason(task ECSTask) string {
	if task.HealthStatus == ecsHealthUnhealthy {
		return ecsUnhealthyContainerTaskReplacedReason
	}
	return ecsUnhealthyTaskReplacedReason
}

// Not the negation of ecsServiceTaskHealthy: `initial` is neither. The
// scheduler ignores verdicts for healthCheckGracePeriodSeconds after the task
// first started.
func ecsServiceTaskUnhealthy(service ECSService, task ECSTask) bool {
	if task.LastStatus != ECSTaskStatusRunning || task.StartedAt == nil {
		return false
	}
	if time.Now().Before(ecsServiceHealthGraceEnd(service, task)) {
		return false
	}
	if task.HealthStatus == ecsHealthUnhealthy {
		return true
	}
	states, ok := ecsServiceTaskTargetHealth(service, task)
	if !ok {
		return false
	}
	for _, state := range states {
		if state == elbv2TargetStateUnhealthy {
			return true
		}
	}
	return false
}

// A service without a load balancer reports none. ok is false when its
// configuration does not resolve to a target, which is not unhealthy.
func ecsServiceTaskTargetHealth(service ECSService, task ECSTask) (states []string, ok bool) {
	bindings, err := ecsServiceTargetBindings(service)
	if err != nil {
		return nil, false
	}
	for _, binding := range bindings {
		targetGroup, found := elbv2TargetGroups.Get(binding.TargetGroupArn)
		if !found {
			return nil, false
		}
		target, found := ecsServiceLoadBalancerTarget(task, binding, targetGroup)
		if !found {
			return nil, false
		}
		states = append(states, elbv2TargetHealthFor(targetGroup, target).State)
	}
	return states, true
}

func ecsUnhealthyServiceTasks(service ECSService, tasks []ECSTask) []ECSTask {
	var unhealthy []ECSTask
	for _, task := range tasks {
		if ecsServiceTaskUnhealthy(service, task) {
			unhealthy = append(unhealthy, task)
		}
	}
	return unhealthy
}

func ecsTasksExcluding(tasks, excluded []ECSTask) []ECSTask {
	if len(excluded) == 0 {
		return tasks
	}
	skip := make(map[string]bool, len(excluded))
	for _, task := range excluded {
		skip[task.TaskArn] = true
	}
	remaining := make([]ECSTask, 0, len(tasks))
	for _, task := range tasks {
		if !skip[task.TaskArn] {
			remaining = append(remaining, task)
		}
	}
	return remaining
}

// Target health moves without a task transition, and decides both in-service
// and replacement.
func ecsRequestServiceReconcileForTargetGroup(targetGroupArn string) {
	for _, service := range ecsServices.List() {
		if service.Status != "ACTIVE" {
			continue
		}
		bindings, err := ecsServiceTargetBindings(service)
		if err != nil {
			continue
		}
		for _, binding := range bindings {
			if binding.TargetGroupArn == targetGroupArn {
				ecsRequestServiceReconcile(ecsServiceStoreKey(service))
				break
			}
		}
	}
}

func ecsStopServiceTaskSlice(tasks []ECSTask, count int, reason string) {
	ecsStopServiceTasksBy(tasks, count, func(ECSTask) string { return reason })
}

func ecsStopOldestServiceTasks(tasks []ECSTask, count int, reason func(ECSTask) string) {
	oldest := slices.Clone(tasks)
	slices.SortFunc(oldest, func(a, b ECSTask) int {
		return cmp.Compare(ecsTaskCreatedAt(a), ecsTaskCreatedAt(b))
	})
	for _, task := range oldest {
		if count == 0 {
			return
		}
		if ecsServiceTaskProtected(task) {
			continue
		}
		if _, ok := stopECSTask(task.TaskID(), reason(task), "ServiceSchedulerInitiated"); ok {
			count--
		}
	}
}

func ecsTaskCreatedAt(task ECSTask) float64 {
	if task.CreatedAt == nil {
		return 0
	}
	return *task.CreatedAt
}

func ecsStopServiceTasksBy(tasks []ECSTask, count int, reason func(ECSTask) string) {
	sort.Slice(tasks, func(i, j int) bool { return ecsTaskCreatedAt(tasks[i]) > ecsTaskCreatedAt(tasks[j]) })
	for _, task := range tasks {
		if count == 0 {
			return
		}
		if ecsServiceTaskProtected(task) {
			continue
		}
		if _, ok := stopECSTask(task.TaskID(), reason(task), "ServiceSchedulerInitiated"); ok {
			count--
		}
	}
}

// Derive counts and deployment state from real tasks, then sync target
// registration.
func ecsRefreshServiceState(key string) {
	service, ok := ecsServices.Get(key)
	if !ok {
		return
	}
	if err := ecsSyncServiceRegistryInstances(service); err != nil {
		ecsRecordServiceLaunchFailure(key, err.Error())
		return
	}
	ecsSyncServiceLoadBalancerTargets(service)
	tasks := ecsServiceRunningTasks(service.ClusterArn, ecsServiceTaskGroup(service.ServiceName))
	running, pending, currentRunning, currentHealthy := 0, 0, 0, 0
	oldActive := false
	for _, task := range tasks {
		switch task.LastStatus {
		case ECSTaskStatusRunning:
			running++
		default:
			pending++
		}
		if ecsServiceTaskIsPrimary(service, task) {
			if task.LastStatus == ECSTaskStatusRunning {
				currentRunning++
				if ecsServiceTaskHealthy(service, task) {
					currentHealthy++
				}
			}
		} else {
			oldActive = true
		}
	}
	targetCount := ecsServiceTaskTargetCount(service)
	now := ecsEpochSeconds()
	if currentHealthy > 0 {
		ecsResetServiceFailureCountAfterHealthyTask(key, service)
	}
	// Write a rollback's completion event in the same write as COMPLETED, so a
	// client never sees one without the other. Read the scheduler state here so
	// this write takes no second store lock.
	rollingBack := false
	// While a circuit breaker still counts launch failures, the deployment has not
	// reached steady state: an exited container reads RUNNING until the watcher
	// sees it, and latching COMPLETED would stop the breaker for good. Without a
	// breaker the count never clears, so it must not gate completion.
	launchFailures := 0
	if state, ok := ecsServiceSchedulerStates.Get(key); ok {
		rollingBack = state.RollbackInProgress
		breaker := ecsServiceRuntimeDeploymentConfiguration(service).DeploymentCircuitBreaker
		if breaker != nil && breaker.Enable &&
			state.DeploymentID == ecsPrimaryDeploymentID(service) {
			launchFailures = state.FailureCount
		}
	}
	ecsServices.Update(key, func(current *ECSService) {
		current.RunningCount = running
		current.PendingCount = pending
		if len(current.Deployments) == 0 {
			current.Deployments = []ECSDeployment{ecsServiceDeployment(*current, now)}
		}
		deployment := &current.Deployments[0]
		deployment.DesiredCount = targetCount
		deployment.RunningCount = currentRunning
		deployment.PendingCount = pending
		deployment.UpdatedAt = now
		switch {
		case deployment.RolloutState == "COMPLETED":
			// Completion is sticky: losing a task or failing a health check replaces the
			// task under the same deployment; only a new deployment starts a rollout.
		case currentRunning == targetCount && currentHealthy == targetCount &&
			pending == 0 && !oldActive && launchFailures == 0:
			deployment.RolloutState = "COMPLETED"
			deployment.RolloutStateReason = ""
			ecsCompleteServiceDeployments(current.ServiceArn, now)
			if rollingBack {
				ecsAppendServiceEvent(current, fmt.Sprintf(
					"(service %s) deployment rollback completed.", current.ServiceName,
				))
			}
		case deployment.RolloutState != "FAILED":
			deployment.RolloutState = "IN_PROGRESS"
			deployment.RolloutStateReason = ""
		}
		current.Deployments = ecsDrainedDeploymentsRemoved(current.Deployments, tasks, now)
	})
	if completed, ok := ecsServices.Get(key); ok && ecsServiceDeploymentCompleted(completed) {
		ecsMarkServiceDeploymentCompleted(key, completed)
	}
}

func ecsStopServiceTasks(service ECSService) {
	group := ecsServiceTaskGroup(service.ServiceName)
	for _, task := range ecsServiceRunningTasks(service.ClusterArn, group) {
		stopECSTask(task.TaskID(), "Service deleted", "ServiceSchedulerInitiated")
	}
	ecsSyncServiceLoadBalancerTargets(service)
	_ = ecsSyncServiceRegistryInstances(service)
}

func ecsServiceRegistryID(arn string) string {
	if slash := strings.LastIndexByte(arn, '/'); slash >= 0 {
		return arn[slash+1:]
	}
	return arn
}

func ecsServiceRegistryTaskAttributes(
	service ECSService,
	task ECSTask,
	registry ecsServiceRegistry,
) (map[string]string, bool) {
	var privateIPv4 string
	for _, container := range task.Containers {
		if registry.ContainerName != "" && container.Name != registry.ContainerName {
			continue
		}
		if len(container.NetworkInterfaces) > 0 {
			privateIPv4 = container.NetworkInterfaces[0].PrivateIpv4Address
			break
		}
	}
	if privateIPv4 == "" {
		for _, container := range task.Containers {
			if len(container.NetworkInterfaces) > 0 {
				privateIPv4 = container.NetworkInterfaces[0].PrivateIpv4Address
				break
			}
		}
	}
	if privateIPv4 == "" {
		return nil, false
	}
	availabilityZone := awsAvailabilityZone()
	for _, attachment := range task.Attachments {
		for _, detail := range attachment.Details {
			if detail.Name != "subnetId" {
				continue
			}
			if subnet, ok := ec2Subnets.Get(detail.Value); ok && subnet.AvailabilityZone != "" {
				availabilityZone = subnet.AvailabilityZone
			}
		}
	}
	family, revision := ecsTaskDefinitionFamilyRevision(task.TaskDefinitionArn)
	attributes := map[string]string{
		"AWS_INSTANCE_IPV4":            privateIPv4,
		"AVAILABILITY_ZONE":            availabilityZone,
		"REGION":                       awsRegion(),
		"ECS_SERVICE_NAME":             service.ServiceName,
		"ECS_CLUSTER_NAME":             ecsClusterNameFromRef(service.ClusterArn),
		"ECS_TASK_DEFINITION_FAMILY":   family,
		"ECS_TASK_DEFINITION_REVISION": revision,
	}
	port := registry.Port
	if port == nil {
		port = registry.ContainerPort
	}
	if port != nil {
		attributes["AWS_INSTANCE_PORT"] = strconv.Itoa(*port)
	}
	return attributes, true
}

func ecsCloudMapJSONCall(handler http.HandlerFunc, input any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/x-amz-json-1.1")
	response := httptest.NewRecorder()
	handler(response, request)
	if response.Code >= http.StatusBadRequest {
		code, message := awsJSONError(response.Header(), response.Body.Bytes())
		if code == "" {
			code = http.StatusText(response.Code)
		}
		return fmt.Errorf("AWS Cloud Map %s: %s", code, message)
	}
	return nil
}

func ecsStringMapEqual(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

// The public RegisterInstance and DeregisterInstance handlers do the durable
// work.
func ecsSyncServiceRegistryInstances(service ECSService) error {
	registries, err := ecsServiceRegistries(service.ServiceRegistries)
	if err != nil {
		return err
	}
	if len(registries) == 0 {
		return nil
	}
	tasks := ecsServiceTasksForGroup(service.ClusterArn, ecsServiceTaskGroup(service.ServiceName))
	clusterName := ecsClusterNameFromRef(service.ClusterArn)
	for _, registry := range registries {
		serviceID := ecsServiceRegistryID(registry.RegistryArn)
		desired := map[string]map[string]string{}
		for _, task := range tasks {
			// Amazon ECS deregisters a task when it is asked to stop.
			if task.LastStatus != ECSTaskStatusRunning || task.DesiredStatus == ECSTaskStatusStopped {
				continue
			}
			attributes, ok := ecsServiceRegistryTaskAttributes(service, task, registry)
			if ok {
				desired[task.TaskID()] = attributes
			}
		}
		for _, instance := range cmServiceInstances(serviceID) {
			if desired[instance.Id] != nil ||
				instance.Attributes["ECS_SERVICE_NAME"] != service.ServiceName ||
				instance.Attributes["ECS_CLUSTER_NAME"] != clusterName {
				continue
			}
			if err := ecsCloudMapJSONCall(handleCMDeregisterInstance, map[string]any{
				"ServiceId": serviceID, "InstanceId": instance.Id,
			}); err != nil {
				return err
			}
		}
		for instanceID, attributes := range desired {
			existing, exists := cmInstances.Get(cmInstanceKey(serviceID, instanceID))
			if exists && ecsStringMapEqual(existing.Attributes, attributes) {
				continue
			}
			if err := ecsCloudMapJSONCall(handleCMRegisterInstance, map[string]any{
				"ServiceId":  serviceID,
				"InstanceId": instanceID,
				"Attributes": attributes,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func ecsDeregisterServiceRegistryTasks(service ECSService) {
	registries, err := ecsServiceRegistries(service.ServiceRegistries)
	if err != nil {
		return
	}
	clusterName := ecsClusterNameFromRef(service.ClusterArn)
	for _, registry := range registries {
		serviceID := ecsServiceRegistryID(registry.RegistryArn)
		for _, instance := range cmServiceInstances(serviceID) {
			if instance.Attributes["ECS_SERVICE_NAME"] != service.ServiceName ||
				instance.Attributes["ECS_CLUSTER_NAME"] != clusterName {
				continue
			}
			_ = ecsCloudMapJSONCall(handleCMDeregisterInstance, map[string]any{
				"ServiceId": serviceID, "InstanceId": instance.Id,
			})
		}
	}
}

func ecsServiceLoadBalancers(raw json.RawMessage) ([]ecsServiceLoadBalancer, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var bindings []ecsServiceLoadBalancer
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return nil, fmt.Errorf("loadBalancers must be an array: %w", err)
	}
	return bindings, nil
}

func validateECSServiceLoadBalancers(raw json.RawMessage, taskDefinition string) (string, string) {
	bindings, err := ecsServiceLoadBalancers(raw)
	if err != nil {
		return "InvalidParameterException", err.Error()
	}
	definition, ok := ecsServiceTaskDefinition(taskDefinition)
	if len(bindings) > 0 && !ok {
		return "ClientException", "Unable to describe task definition: " + taskDefinition
	}
	for _, binding := range bindings {
		targetGroup, ok := elbv2TargetGroups.Get(binding.TargetGroupArn)
		if !ok {
			return "InvalidParameterException", "Target group not found: " + binding.TargetGroupArn
		}
		if ecsEffectiveNetworkMode(definition) == ecsNetworkModeAwsvpc &&
			!strings.EqualFold(targetGroup.TargetType, "ip") {
			return "InvalidParameterException",
				"Services with tasks that use the awsvpc network mode require a target group with target type ip."
		}
		found := false
		for _, container := range definition.ContainerDefinitions {
			if container.Name != binding.ContainerName {
				continue
			}
			for _, mapping := range container.PortMappings {
				if mapping.ContainerPort == binding.ContainerPort {
					found = true
					break
				}
			}
		}
		if !found {
			return "InvalidParameterException", fmt.Sprintf(
				"The container %s does not have a container port %d defined.",
				binding.ContainerName, binding.ContainerPort,
			)
		}
	}
	return "", ""
}

func ecsSyncServiceLoadBalancerTargets(service ECSService) {
	bindings, err := ecsServiceTargetBindings(service)
	if err != nil {
		return
	}
	allTasks := ecsServiceTasksForGroup(
		service.ClusterArn,
		ecsServiceTaskGroup(service.ServiceName),
	)
	for _, binding := range bindings {
		targetGroup, ok := elbv2TargetGroups.Get(binding.TargetGroupArn)
		if !ok {
			continue
		}
		managed := map[string]bool{}
		desired := map[string]ELBv2TargetDescription{}
		for _, task := range allTasks {
			target, ok := ecsServiceLoadBalancerTarget(task, binding, targetGroup)
			if !ok {
				continue
			}
			key := ecsServiceTargetKey(target)
			managed[key] = true
			// A stopping task starts draining when asked to stop; its containers serve the
			// drain.
			if task.LastStatus == ECSTaskStatusRunning && task.DesiredStatus != ECSTaskStatusStopped {
				desired[key] = target
			}
		}
		if service.RoleArn != "" {
			ecsSyncServiceTargetsAsRole(service, targetGroup, managed, desired)
			continue
		}
		// Deregister rather than drop, so the target drains for the deregistration
		// delay as DeregisterTargets would.
		deregisteringAt := time.Now()
		var draining []ELBv2TargetDescription
		elbv2TargetGroups.Update(binding.TargetGroupArn, func(group *ELBv2TargetGroup) {
			draining = nil
			held := map[string]bool{}
			next := make([]ELBv2TargetDescription, 0, len(group.Targets)+len(desired))
			for _, target := range group.Targets {
				key := ecsServiceTargetKey(target)
				if !managed[key] {
					next = append(next, target)
					continue
				}
				if replacement, ok := desired[key]; ok {
					// Running again at a draining address cancels the drain.
					next = append(next, replacement)
					held[key] = true
					continue
				}
				if target.DeregisteringAt.IsZero() {
					target.DeregisteringAt = deregisteringAt
					draining = append(draining, target)
				}
				next = append(next, target)
				held[key] = true
			}
			for key, target := range desired {
				if !held[key] {
					next = append(next, target)
				}
			}
			sort.Slice(next, func(i, j int) bool {
				return ecsServiceTargetKey(next[i]) < ecsServiceTargetKey(next[j])
			})
			group.Targets = next
		})
		// A draining target loses its verdict at once; a zero delay finishes the
		// deregistration now.
		for _, target := range draining {
			elbv2ForgetTargetHealth(binding.TargetGroupArn, target)
		}
		if len(draining) > 0 {
			elbv2CompleteDueDeregistrations(deregisteringAt)
		}
	}
}

func ecsServiceTargetKey(target ELBv2TargetDescription) string {
	return fmt.Sprintf("%s:%d", target.ID, target.Port)
}

// As the role the service was created with. A service without a role uses
// Amazon ECS's service-linked role, whose managed policy the simulator lacks,
// so it updates the target group directly. A refused call is a service event.
func ecsSyncServiceTargetsAsRole(service ECSService, targetGroup ELBv2TargetGroup, managed map[string]bool, desired map[string]ELBv2TargetDescription) {
	var register, deregister []ELBv2TargetDescription
	held := map[string]bool{}
	for _, target := range targetGroup.Targets {
		key := ecsServiceTargetKey(target)
		if !managed[key] {
			continue
		}
		held[key] = true
		if replacement, ok := desired[key]; ok {
			// Registering a draining target again cancels its drain.
			if !target.DeregisteringAt.IsZero() {
				register = append(register, replacement)
			}
			continue
		}
		if target.DeregisteringAt.IsZero() {
			deregister = append(deregister, target)
		}
	}
	for key, target := range desired {
		if !held[key] {
			register = append(register, target)
		}
	}
	byKey := func(targets []ELBv2TargetDescription) {
		sort.Slice(targets, func(i, j int) bool {
			return ecsServiceTargetKey(targets[i]) < ecsServiceTargetKey(targets[j])
		})
	}
	byKey(register)
	byKey(deregister)
	actor := awsActor{Service: "ecs.amazonaws.com", Source: service.ServiceArn, Role: service.RoleArn}
	for _, call := range []struct {
		action  string
		targets []ELBv2TargetDescription
	}{{"RegisterTargets", register}, {"DeregisterTargets", deregister}} {
		if len(call.targets) == 0 {
			continue
		}
		form := url.Values{"TargetGroupArn": {targetGroup.Arn}}
		for i, target := range call.targets {
			form.Set(fmt.Sprintf("Targets.member.%d.Id", i+1), target.ID)
			form.Set(fmt.Sprintf("Targets.member.%d.Port", i+1), strconv.Itoa(target.Port))
		}
		status, _, body, err := awsCallQuery(context.Background(), actor, "elasticloadbalancing", call.action, elbv2APIVersion, form)
		code, message := "", ""
		switch {
		case err != nil:
			code, message = "InternalFailure", err.Error()
			var refused *awsCallError
			if errors.As(err, &refused) {
				code, message = refused.Code, refused.Message
			}
		case status >= 400:
			code, message = awsXMLError(body)
		default:
			continue
		}
		key := ecsServiceKey(ecsClusterNameFromRef(service.ClusterArn), service.ServiceName)
		ecsServices.Update(key, func(current *ECSService) {
			ecsAppendServiceEvent(current, fmt.Sprintf("(service %s) failed to %s in (target-group %s) with (error %s: %s)",
				service.ServiceName, call.action, targetGroup.Arn, code, message))
		})
	}
}

func ecsServiceLoadBalancerTarget(
	task ECSTask,
	binding ecsServiceLoadBalancer,
	targetGroup ELBv2TargetGroup,
) (ELBv2TargetDescription, bool) {
	port := binding.ContainerPort
	if strings.EqualFold(targetGroup.TargetType, "instance") {
		key := ecsContainerInstanceKeyFromARN(task.ContainerInstanceArn)
		instance, ok := ecsContainerInstances.Get(key)
		if !ok || instance.Ec2InstanceId == "" {
			return ELBv2TargetDescription{}, false
		}
		if definition, ok := ecsTaskDefinitionForARN(task.TaskDefinitionArn); ok {
			for _, container := range definition.ContainerDefinitions {
				if container.Name != binding.ContainerName {
					continue
				}
				for _, mapping := range container.PortMappings {
					if mapping.ContainerPort == binding.ContainerPort && mapping.HostPort != 0 {
						port = mapping.HostPort
					}
				}
			}
		}
		return ELBv2TargetDescription{ID: instance.Ec2InstanceId, Port: port}, true
	}
	for _, container := range task.Containers {
		if container.Name != binding.ContainerName ||
			len(container.NetworkInterfaces) == 0 {
			continue
		}
		return ELBv2TargetDescription{
			ID:   container.NetworkInterfaces[0].PrivateIpv4Address,
			Port: port,
		}, true
	}
	return ELBv2TargetDescription{}, false
}

func (task ECSTask) TaskID() string {
	arn := task.TaskArn
	if index := strings.LastIndex(arn, "/"); index >= 0 {
		return arn[index+1:]
	}
	return arn
}

// Drop a non-primary deployment, failed ones included, once none of its tasks
// remain.
func ecsDrainedDeploymentsRemoved(deployments []ECSDeployment, tasks []ECSTask, now float64) []ECSDeployment {
	if len(deployments) <= 1 {
		return deployments
	}
	kept := deployments[:1]
	for _, d := range deployments[1:] {
		running, pending := 0, 0
		for _, task := range tasks {
			if task.StartedBy != d.Id {
				continue
			}
			if task.LastStatus == ECSTaskStatusRunning {
				running++
			} else {
				pending++
			}
		}
		if running == 0 && pending == 0 {
			continue
		}
		d.RunningCount, d.PendingCount, d.UpdatedAt = running, pending, now
		kept = append(kept, d)
	}
	return kept
}

// DRAINING until the last task stops.
func ecsFinishServiceDrain(key string, service ECSService) {
	if len(ecsServiceRunningTasks(service.ClusterArn, ecsServiceTaskGroup(service.ServiceName))) > 0 {
		return
	}
	ecsServices.Update(key, func(current *ECSService) {
		if current.Status == "DRAINING" {
			current.Status = "INACTIVE"
		}
	})
}
