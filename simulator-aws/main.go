// Command simulator-aws runs the AWS simulator: a local, wire-faithful
// reimplementation of a slice of the AWS public API, served on one port to the
// AWS SDKs, the AWS CLI and terraform-provider-aws. Every service slice
// registers in buildSimulator below.
//
// Configure with environment variables:
//
//	SIM_LISTEN_ADDR  — listen address (default ":4566")
//	SIM_AWS_PORT     — port to listen on, ahead of SIM_LISTEN_ADDR
//	SIM_TLS_CERT     — TLS certificate file (optional)
//	SIM_TLS_KEY      — TLS key file (optional)
//	SIM_CALLBACK_LISTEN_ADDR — plain-HTTP address the workloads' metadata requests reach beside a TLS listener (default: a free port on every interface)
//	SIM_RUNTIME      — "docker" by default; "process" starts API-only mode for runs that do not execute workloads
//	SIM_LOG_LEVEL    — log level: trace, debug, info, warn, error (default "info")
//
// SDK configuration:
//
//	export AWS_ENDPOINT_URL=http://localhost:4566
//	export AWS_ACCESS_KEY_ID=test
//	export AWS_SECRET_ACCESS_KEY=test
//	export AWS_DEFAULT_REGION=us-east-1
package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/audit"
	"github.com/e6qu/sockerless-cloud/sim/simca"
)

func main() {
	sim.Main(sim.Program{
		Provider:    "aws",
		DefaultPort: "4566",
		Configure: func(cfg *sim.Config) error {
			// Images at the simulator's own port are its registry's.
			simListenAddr = cfg.ListenAddr
			return awsConfigurePlacement(cfg)
		},
		Build: func(cfg sim.Config) (*sim.Server, error) {
			// Workloads reach the instance metadata and container metadata
			// endpoints at the plain-HTTP address the simulator serves them
			// on, the workloads the build resumes among them.
			simCallbackListenAddr = cfg.CallbackListenAddr
			srv, _, _, err := buildSimulator(cfg)
			return srv, err
		},
		Start: func(_ *sim.Server, cfg sim.Config) (func(context.Context) error, error) {
			ec2RestorePublicAddressLeases()
			stopAgent, err := awsStartPlacement(context.Background(), cfg.Persist)
			if err != nil {
				return nil, err
			}
			// The instances of a persistent simulator are adopted once the
			// backends their machines run on are registered.
			if err := recoverEC2Instances(); err != nil {
				return nil, fmt.Errorf("restore Amazon EC2 instances: %w", err)
			}
			return func(ctx context.Context) error {
				err := stopAgent(ctx)
				stopRoute53Sidecars()
				return err
			}, nil
		},
	})
}

// buildSimulator constructs the server and registers every service. The
// spec-conformance tests call it to validate the route and operation table
// against the vendored Smithy models.
func buildSimulator(cfg sim.Config) (*sim.Server, *AWSRouter, *AWSQueryRouter, error) {
	return buildSimulatorWithOptions(cfg, simulatorBuildOptions{startBackgroundEvaluators: true})
}

type simulatorBuildOptions struct {
	startBackgroundEvaluators bool
}

func buildSimulatorWithOptions(cfg sim.Config, options simulatorBuildOptions) (*sim.Server, *AWSRouter, *AWSQueryRouter, error) {
	// A directory bucket is addressed virtual-hosted style at its zonal
	// endpoint, and only that way, so the bucket arrives in the hostname and is
	// mapped onto the path the router works in.
	cfg.RewriteRequest = s3RewriteZonalRequest
	srv, err := sim.NewServer(cfg)
	if err != nil {
		return nil, nil, nil, err
	}

	// Innermost, so the writer it scopes is the one every handler receives.
	srv.WrapHandler(awsErrorModelMiddleware)

	// Runtime wire-shape validation, armed only when SOCKERLESS_SPEC_VALIDATE is set
	// (spec_validator.go). The host-addressed data planes wrap outside it: their
	// traffic (ELBv2 listeners) is no Smithy-modelled surface.
	if err := armSpecValidator(srv); err != nil {
		return nil, nil, nil, err
	}

	awsRouter := NewAWSRouter()
	// Secrets Manager replication restores replica resource policies while its
	// durable store is opened, so the shared IAM resource-policy store must
	// exist before any service slice performs recovery.
	registerIAMResourcePolicies(srv)
	// The sessions services hold of the roles they act as are read by every
	// slice that recovers work or polls on a role's behalf, so their stores
	// exist before any of them starts.
	registerRoleCredentials(srv)
	registerECS(awsRouter, srv)
	registerECR(awsRouter, srv)
	registerCloudWatchLogs(awsRouter, srv)
	registerCloudWatchMetricsJSON(awsRouter)
	registerCloudWatchMonitoringExtra(awsRouter, srv)
	registerCloudWatchAlarmsJSON(awsRouter)
	registerCloudWatchLogAlarmsJSON(awsRouter)
	registerCloudWatchAlarmOpsJSON(awsRouter)
	registerCloudWatchMetricStreamsJSON(awsRouter)
	registerCloudWatchAnomalyInsightJSON(awsRouter)
	registerCloudWatchMiscJSON(awsRouter)
	registerCloudWatchMetricQueryDefinitionsJSON(awsRouter)
	registerCloudWatchDashboardsJSON(awsRouter)
	registerCloudMap(awsRouter, srv)
	registerSecretsManager(awsRouter, srv)
	registerCognitoIdentityProvider(awsRouter, srv)
	registerSSMParameterStore(awsRouter, srv)
	registerSSMDocuments(awsRouter, srv)
	registerSSMMaintenanceWindows(awsRouter, srv)
	registerSSMPatchBaselines(awsRouter, srv)
	registerSSMServiceSettings(awsRouter, srv)
	registerSSMResourceDataSync(awsRouter, srv)
	registerSSMAssociations(awsRouter, srv)
	registerSSMOpsItems(awsRouter, srv)
	registerSSMInventory(awsRouter, srv)
	registerSSMPatchOps(awsRouter, srv)
	registerSSMCloudConnectors(awsRouter, srv)
	registerKMS(awsRouter, srv)
	registerDynamoDB(awsRouter, srv, options.startBackgroundEvaluators)
	registerACM(awsRouter, srv)
	// The managed certificate authority stands for the Amazon roots every
	// image's bundle carries, so every workload trusts what it signs.
	managedCA, err := acmManagedCertificateAuthority()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("AWS Certificate Manager's certificate authority: %w", err)
	}
	sim.SetWorkloadRoots([]byte(simca.CertificatePEM(managedCA.CertificateDER)))
	registerWAFv2(awsRouter, srv)
	registerEventBridge(awsRouter, srv)
	registerKinesis(awsRouter, srv)
	registerKinesisStreaming(awsRouter, srv)
	registerCloudTrail(awsRouter, srv)
	registerCloudTrailLake(awsRouter, srv)
	registerStepFunctions(awsRouter, srv)
	registerCodeBuild(awsRouter, srv)
	registerCodeBuildExtended(awsRouter, srv)
	if options.startBackgroundEvaluators {
		if err := cbRecoverBuilds(); err != nil {
			return nil, nil, nil, fmt.Errorf("restore AWS CodeBuild builds: %w", err)
		}
	}
	registerGlue(awsRouter, srv)
	registerApplicationAutoScaling(awsRouter, srv)
	registerBudgets(awsRouter, srv)
	registerServiceQuotas(awsRouter, srv)

	queryRouter := NewAWSQueryRouter()
	registerEC2(queryRouter, srv)
	registerRecycleBin(srv)
	registerIAM(queryRouter, srv)
	registerSTS(queryRouter, srv)
	registerSNS(queryRouter, srv)
	registerRDS(queryRouter, srv)
	registerRDSPerformanceInsights(srv, options.startBackgroundEvaluators)
	registerPerformanceInsights(awsRouter, srv)
	registerElastiCache(queryRouter, srv)
	registerELBv2(queryRouter, srv)
	registerAutoScaling(queryRouter, srv)
	registerCloudWatchMetricsQuery(queryRouter)
	registerCloudWatchAlarmsQuery(queryRouter)
	registerCloudWatchAlarmOpsQuery(queryRouter)
	registerCloudWatchMetricStreamsQuery(queryRouter)
	registerCloudWatchAnomalyInsightQuery(queryRouter)
	registerCloudWatchMiscQuery(queryRouter)
	registerCloudWatchMetricQueryDefinitionsQuery(queryRouter)
	registerCloudWatchDashboardsQuery(queryRouter)
	sfnAWSQueryRouter = queryRouter

	// Host-addressed service data planes are registered outside the
	// control-plane routers, AFTER armSpecValidator: a later WrapHandler
	// wraps outside an earlier one, so data-plane traffic is intercepted
	// before the validator (and the mux) ever see it.
	registerELBv2DataPlane(srv)
	registerELBv2Authentication(srv)
	registerAmplifyDataPlane(srv)
	registerLambdaFunctionURLDataPlane(srv)
	registerSTSOutboundIssuer(srv)

	// Amazon SQS speaks awsJson1_0 (X-Amz-Target: AmazonSQS.<Op>).
	registerSQS(awsRouter, srv)
	registerSQSMessageMove(awsRouter, srv)
	registerOrganizations(awsRouter, srv)
	registerOrganizationsExtra(awsRouter, srv)
	orgGateCallers(awsRouter)

	// Route POST / by X-Amz-Target (JSON protocols), else by the Action parameter (Query protocol).
	srv.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		// Buffer the request body so the CloudTrail recorder can extract the
		// resources[] the call acted on after the handler has consumed it.
		body, _ := audit.CaptureBody(r, 0)
		rec := &audit.Recorder{ResponseWriter: w, KeepBody: true}
		// Verify the SigV4 signature against the principal's stored secret before
		// authorization, so a forged Credential= never reaches the policy evaluator.
		// Web identity and SAML assume-role calls are unsigned by design.
		if !sigv4EnforceControlPlane(rec, r, body) {
			return
		}
		// Call-time IAM enforcement: deny before dispatch when the caller's
		// registered credential lacks the action. Runs after authentication,
		// so the resolved principal is one the caller proved possession of.
		if !iamEnforce(rec, r) {
			cloudTrailRecordAPICall(srv, r, false, body, rec.Status(), rec.Header(), rec.Body())
			return
		}
		r, afterRecord := cloudTrailRecording(r)
		defer afterRecord()
		if r.Header.Get("X-Amz-Target") != "" {
			awsRouter.ServeHTTP(rec, r)
			cloudTrailRecordAPICall(srv, r, true, body, rec.Status(), rec.Header(), rec.Body())
			return
		}
		queryRouter.ServeHTTP(rec, r)
		cloudTrailRecordAPICall(srv, r, true, body, rec.Status(), rec.Header(), rec.Body())
	})

	registerCloudWatchMetrics(srv, options.startBackgroundEvaluators)
	registerCloudWatchCBORBridge(srv, awsRouter)

	registerEFS(srv)
	registerLambda(srv)
	registerS3(srv)
	registerS3ObjectLambda(srv)
	registerS3Express(srv)
	registerS3ControlJobs(srv)
	registerS3ControlStorageLens(srv)
	registerS3ControlPublicAccessBlock(srv)
	registerS3ControlAccessGrants(srv)
	registerS3ControlMultiRegion(srv)
	registerS3ControlMisc(srv)
	registerS3ControlTagging(srv)
	registerFirehose(awsRouter, srv)
	registerACMPrivateCA(awsRouter, srv)
	registerAWSJSONCBORRoutes(srv, awsRouter)
	registerCloudFront(srv)
	registerRoute53(srv, options.startBackgroundEvaluators)
	registerAmplify(srv)
	registerAPIGateway(srv)
	registerAPIGatewayV2(srv)
	registerAppConfig(srv)
	registerXRay(srv)
	registerTagsRoutes(srv)
	registerHostMetadata(srv)

	registerBatch(srv)
	if err := recoverElastiCache(); err != nil {
		return nil, nil, nil, err
	}
	if options.startBackgroundEvaluators {
		if err := recoverECSTasks(); err != nil {
			return nil, nil, nil, fmt.Errorf("restore Amazon Elastic Container Service tasks: %w", err)
		}
		recoverECSServiceTasks()
	}

	registerScheduler(srv)

	if err := registerUI(srv, cfg.ConsoleDir); err != nil {
		return nil, nil, nil, err
	}
	// The migration reads Amazon S3's stores, which registerS3 makes after
	// registerLambda.
	lambdaMigrateS3Code()

	// These loops write and read Amazon CloudWatch's stores, which
	// registerCloudWatchMetrics makes after the slices that start them.
	startECSServiceMetricsPublisher(srv)
	startELBv2RequestMetricsPublisher(srv)
	if options.startBackgroundEvaluators {
		startAWSUsageMetrics(srv)
		startAppScalingEvalLoop(srv)
		if err := recoverLambdaInvocations(); err != nil {
			return nil, nil, nil, fmt.Errorf("restore AWS Lambda invocations: %w", err)
		}
		// Provisioned environments start only once the containers an earlier
		// process left are gone, or the sweep would take them too.
		startLambdaEnvironmentReconciler(srv)
		startELBv2GatewayNodes(srv)
		startEC2EndpointNodes(srv)
		// An event source mapping's poller calls Amazon SQS or Amazon Kinesis
		// under the function's execution role, so it starts once every slice
		// is registered: a mapping restored from an earlier process polls at
		// once.
		startLambdaEventSourcePollers(srv)
		startLambdaStreamEventSourcePollers(srv)
		recoverStepFunctionsExecutions()
		recoverSecretsManagerRotations()
		recoverSSMAutomationExecutions()
		recoverLambdaDurableExecutions()
		if err := recoverAmplifyComputeInstances(); err != nil {
			return nil, nil, nil, fmt.Errorf("restore AWS Amplify Hosting compute: %w", err)
		}
		recoverAmplifyJobs()
		recoverECSGatewayWork()
		s3RecoverBatchJobs()
		s3RecoverReplication()
		ddbRecoverJobs()
		if err := cbRecoverBuildBatches(); err != nil {
			return nil, nil, nil, fmt.Errorf("restore AWS CodeBuild build batches: %w", err)
		}
	}

	return srv, awsRouter, queryRouter, nil
}
