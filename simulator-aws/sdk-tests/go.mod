module github.com/e6qu/sockerless-cloud/simulator-aws/sdk-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.51.5
	github.com/aws/aws-sdk-go-v2/config v1.34.6
	github.com/aws/aws-sdk-go-v2/credentials v1.22.6
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.24
	github.com/aws/aws-sdk-go-v2/service/acm v1.56.5
	github.com/aws/aws-sdk-go-v2/service/acmpca v1.60.6
	github.com/aws/aws-sdk-go-v2/service/amplify v1.51.6
	github.com/aws/aws-sdk-go-v2/service/apigateway v1.55.6
	github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi v1.43.6
	github.com/aws/aws-sdk-go-v2/service/apigatewayv2 v1.48.6
	github.com/aws/aws-sdk-go-v2/service/appconfig v1.56.6
	github.com/aws/aws-sdk-go-v2/service/appconfigdata v1.34.6
	github.com/aws/aws-sdk-go-v2/service/applicationautoscaling v1.53.6
	github.com/aws/aws-sdk-go-v2/service/autoscaling v1.84.6
	github.com/aws/aws-sdk-go-v2/service/batch v1.81.6
	github.com/aws/aws-sdk-go-v2/service/budgets v1.56.6
	github.com/aws/aws-sdk-go-v2/service/cloudfront v1.81.4
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.67.6
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.79.6
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.96.4
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.82.5
	github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider v1.83.3
	github.com/aws/aws-sdk-go-v2/service/dynamodb v1.76.6
	github.com/aws/aws-sdk-go-v2/service/dynamodbstreams v1.50.6
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.358.3
	github.com/aws/aws-sdk-go-v2/service/ecr v1.72.6
	github.com/aws/aws-sdk-go-v2/service/ecs v1.109.5
	github.com/aws/aws-sdk-go-v2/service/efs v1.55.6
	github.com/aws/aws-sdk-go-v2/service/elasticache v1.68.6
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.68.6
	github.com/aws/aws-sdk-go-v2/service/eventbridge v1.57.6
	github.com/aws/aws-sdk-go-v2/service/firehose v1.54.6
	github.com/aws/aws-sdk-go-v2/service/glue v1.181.5
	github.com/aws/aws-sdk-go-v2/service/iam v1.72.6
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.60.6
	github.com/aws/aws-sdk-go-v2/service/kms v1.66.3
	github.com/aws/aws-sdk-go-v2/service/lambda v1.122.5
	github.com/aws/aws-sdk-go-v2/service/organizations v1.66.6
	github.com/aws/aws-sdk-go-v2/service/pi v1.48.6
	github.com/aws/aws-sdk-go-v2/service/rbin v1.38.6
	github.com/aws/aws-sdk-go-v2/service/rds v1.139.5
	github.com/aws/aws-sdk-go-v2/service/route53 v1.76.5
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.6
	github.com/aws/aws-sdk-go-v2/service/s3control v1.84.6
	github.com/aws/aws-sdk-go-v2/service/scheduler v1.29.6
	github.com/aws/aws-sdk-go-v2/service/secretsmanager v1.53.6
	github.com/aws/aws-sdk-go-v2/service/servicediscovery v1.52.6
	github.com/aws/aws-sdk-go-v2/service/servicequotas v1.45.6
	github.com/aws/aws-sdk-go-v2/service/sfn v1.55.6
	github.com/aws/aws-sdk-go-v2/service/sns v1.50.6
	github.com/aws/aws-sdk-go-v2/service/sqs v1.55.6
	github.com/aws/aws-sdk-go-v2/service/ssm v1.86.6
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.6
	github.com/aws/aws-sdk-go-v2/service/wafv2 v1.91.6
	github.com/aws/aws-sdk-go-v2/service/xray v1.48.6
	github.com/aws/smithy-go v1.33.1
	github.com/cespare/xxhash/v2 v2.3.0
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.4.1
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	github.com/emmansun/gmsm v0.45.7
	github.com/go-jose/go-jose/v4 v4.1.9
	github.com/go-sql-driver/mysql v1.11.0
	github.com/golang/snappy v1.0.0
	github.com/google/go-containerregistry v0.22.1
	github.com/google/uuid v1.6.0
	github.com/gorilla/websocket v1.5.3
	github.com/jackc/pgx/v5 v5.14.1
	github.com/klauspost/compress v1.21.0
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
	github.com/zeebo/xxh3 v1.2.1
	golang.org/x/crypto v0.62.0
	golang.org/x/image v0.49.0
	golang.org/x/net v0.65.0
	gopkg.in/yaml.v3 v3.0.1
)

replace github.com/e6qu/sockerless-cloud/testutil => ../../testutil

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.4 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.34 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.24 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/endpoint-discovery v1.13.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.5 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.16.6 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.41.6 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.46.6 // indirect
	github.com/beevik/etree v1.8.1 // indirect
	github.com/docker/cli v29.7.2+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.8 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jonboulle/clockwork v0.5.0 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/rogpeppe/go-internal v1.16.0 // indirect
	github.com/russellhaering/goxmldsig v1.6.2 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	gotest.tools/v3 v3.5.2 // indirect
)
