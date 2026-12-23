module github.com/e6qu/sockerless-cloud/simulator-aws/sdk-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.51.2
	github.com/aws/aws-sdk-go-v2/config v1.34.3
	github.com/aws/aws-sdk-go-v2/credentials v1.22.3
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.21
	github.com/aws/aws-sdk-go-v2/service/acm v1.56.2
	github.com/aws/aws-sdk-go-v2/service/acmpca v1.60.3
	github.com/aws/aws-sdk-go-v2/service/amplify v1.51.3
	github.com/aws/aws-sdk-go-v2/service/apigateway v1.55.3
	github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi v1.43.3
	github.com/aws/aws-sdk-go-v2/service/apigatewayv2 v1.48.3
	github.com/aws/aws-sdk-go-v2/service/appconfig v1.56.3
	github.com/aws/aws-sdk-go-v2/service/appconfigdata v1.34.3
	github.com/aws/aws-sdk-go-v2/service/applicationautoscaling v1.53.3
	github.com/aws/aws-sdk-go-v2/service/autoscaling v1.84.3
	github.com/aws/aws-sdk-go-v2/service/batch v1.81.3
	github.com/aws/aws-sdk-go-v2/service/budgets v1.56.3
	github.com/aws/aws-sdk-go-v2/service/cloudfront v1.81.1
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.67.3
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.79.3
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.96.1
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.82.2
	github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider v1.82.3
	github.com/aws/aws-sdk-go-v2/service/dynamodb v1.76.3
	github.com/aws/aws-sdk-go-v2/service/dynamodbstreams v1.50.3
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.357.0
	github.com/aws/aws-sdk-go-v2/service/ecr v1.72.3
	github.com/aws/aws-sdk-go-v2/service/ecs v1.109.2
	github.com/aws/aws-sdk-go-v2/service/efs v1.55.3
	github.com/aws/aws-sdk-go-v2/service/elasticache v1.68.3
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.68.3
	github.com/aws/aws-sdk-go-v2/service/eventbridge v1.57.3
	github.com/aws/aws-sdk-go-v2/service/firehose v1.54.3
	github.com/aws/aws-sdk-go-v2/service/glue v1.181.2
	github.com/aws/aws-sdk-go-v2/service/iam v1.72.3
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.60.3
	github.com/aws/aws-sdk-go-v2/service/kms v1.66.0
	github.com/aws/aws-sdk-go-v2/service/lambda v1.122.2
	github.com/aws/aws-sdk-go-v2/service/organizations v1.66.3
	github.com/aws/aws-sdk-go-v2/service/pi v1.48.3
	github.com/aws/aws-sdk-go-v2/service/rbin v1.38.3
	github.com/aws/aws-sdk-go-v2/service/rds v1.139.2
	github.com/aws/aws-sdk-go-v2/service/route53 v1.76.2
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.3
	github.com/aws/aws-sdk-go-v2/service/s3control v1.84.3
	github.com/aws/aws-sdk-go-v2/service/scheduler v1.29.3
	github.com/aws/aws-sdk-go-v2/service/secretsmanager v1.53.3
	github.com/aws/aws-sdk-go-v2/service/servicediscovery v1.52.3
	github.com/aws/aws-sdk-go-v2/service/servicequotas v1.45.3
	github.com/aws/aws-sdk-go-v2/service/sfn v1.55.3
	github.com/aws/aws-sdk-go-v2/service/sns v1.50.3
	github.com/aws/aws-sdk-go-v2/service/sqs v1.55.3
	github.com/aws/aws-sdk-go-v2/service/ssm v1.86.3
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.3
	github.com/aws/aws-sdk-go-v2/service/wafv2 v1.91.3
	github.com/aws/aws-sdk-go-v2/service/xray v1.48.2
	github.com/aws/smithy-go v1.32.0
	github.com/cespare/xxhash/v2 v2.3.0
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.4.1
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	github.com/emmansun/gmsm v0.45.6
	github.com/go-jose/go-jose/v4 v4.1.9
	github.com/go-sql-driver/mysql v1.11.0
	github.com/golang/snappy v1.0.0
	github.com/google/go-containerregistry v0.22.1
	github.com/google/uuid v1.6.0
	github.com/gorilla/websocket v1.5.3
	github.com/jackc/pgx/v5 v5.13.0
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
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.2 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.17 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.32 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.21 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/endpoint-discovery v1.13.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.2 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.16.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.41.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.46.3 // indirect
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
	github.com/russellhaering/goxmldsig v1.6.1 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	gotest.tools/v3 v3.5.2 // indirect
)
