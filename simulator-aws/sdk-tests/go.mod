module github.com/e6qu/sockerless-cloud/simulator-aws/sdk-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.49.0
	github.com/aws/aws-sdk-go-v2/config v1.33.26
	github.com/aws/aws-sdk-go-v2/credentials v1.21.7
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.15
	github.com/aws/aws-sdk-go-v2/service/acm v1.53.1
	github.com/aws/aws-sdk-go-v2/service/acmpca v1.58.0
	github.com/aws/aws-sdk-go-v2/service/amplify v1.49.10
	github.com/aws/aws-sdk-go-v2/service/apigateway v1.53.3
	github.com/aws/aws-sdk-go-v2/service/apigatewayv2 v1.46.12
	github.com/aws/aws-sdk-go-v2/service/applicationautoscaling v1.51.15
	github.com/aws/aws-sdk-go-v2/service/autoscaling v1.82.3
	github.com/aws/aws-sdk-go-v2/service/batch v1.79.4
	github.com/aws/aws-sdk-go-v2/service/budgets v1.54.0
	github.com/aws/aws-sdk-go-v2/service/cloudfront v1.78.3
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.65.15
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.77.1
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.92.5
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.79.3
	github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider v1.80.3
	github.com/aws/aws-sdk-go-v2/service/dynamodb v1.74.4
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.352.0
	github.com/aws/aws-sdk-go-v2/service/ecr v1.70.1
	github.com/aws/aws-sdk-go-v2/service/ecs v1.106.3
	github.com/aws/aws-sdk-go-v2/service/efs v1.53.0
	github.com/aws/aws-sdk-go-v2/service/elasticache v1.66.3
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.65.3
	github.com/aws/aws-sdk-go-v2/service/eventbridge v1.55.14
	github.com/aws/aws-sdk-go-v2/service/firehose v1.52.15
	github.com/aws/aws-sdk-go-v2/service/glue v1.178.1
	github.com/aws/aws-sdk-go-v2/service/iam v1.69.0
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.58.3
	github.com/aws/aws-sdk-go-v2/service/kms v1.63.3
	github.com/aws/aws-sdk-go-v2/service/lambda v1.118.3
	github.com/aws/aws-sdk-go-v2/service/organizations v1.63.3
	github.com/aws/aws-sdk-go-v2/service/pi v1.46.12
	github.com/aws/aws-sdk-go-v2/service/rbin v1.36.8
	github.com/aws/aws-sdk-go-v2/service/rds v1.136.0
	github.com/aws/aws-sdk-go-v2/service/route53 v1.73.3
	github.com/aws/aws-sdk-go-v2/service/s3 v1.117.1
	github.com/aws/aws-sdk-go-v2/service/s3control v1.82.1
	github.com/aws/aws-sdk-go-v2/service/scheduler v1.27.3
	github.com/aws/aws-sdk-go-v2/service/secretsmanager v1.51.3
	github.com/aws/aws-sdk-go-v2/service/servicediscovery v1.50.3
	github.com/aws/aws-sdk-go-v2/service/servicequotas v1.43.15
	github.com/aws/aws-sdk-go-v2/service/sfn v1.53.3
	github.com/aws/aws-sdk-go-v2/service/sns v1.48.3
	github.com/aws/aws-sdk-go-v2/service/sqs v1.53.3
	github.com/aws/aws-sdk-go-v2/service/ssm v1.84.3
	github.com/aws/aws-sdk-go-v2/service/sts v1.54.0
	github.com/aws/aws-sdk-go-v2/service/wafv2 v1.89.0
	github.com/aws/smithy-go v1.28.13
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.4.1
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	github.com/emmansun/gmsm v0.45.5
	github.com/go-jose/go-jose/v4 v4.1.9
	github.com/go-sql-driver/mysql v1.11.0
	github.com/golang/snappy v1.0.0
	github.com/google/go-containerregistry v0.22.1
	github.com/google/uuid v1.6.0
	github.com/gorilla/websocket v1.5.3
	github.com/jackc/pgx/v5 v5.13.0
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
	golang.org/x/crypto v0.60.0
	golang.org/x/image v0.48.0
	golang.org/x/net v0.63.0
)

replace github.com/e6qu/sockerless-cloud/testutil => ../../testutil

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.7.29 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.12 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.15 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.15 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.15 // indirect
	github.com/aws/aws-sdk-go-v2/service/dynamodbstreams v1.48.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.27 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/endpoint-discovery v1.13.15 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.15 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.20.15 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.14.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.39.8 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.44.8 // indirect
	github.com/beevik/etree v1.8.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/docker/cli v29.7.2+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.8 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jonboulle/clockwork v0.5.0 // indirect
	github.com/klauspost/compress v1.20.1 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/russellhaering/goxmldsig v1.6.1 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	gotest.tools/v3 v3.5.2 // indirect
)
