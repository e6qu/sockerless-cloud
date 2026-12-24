module github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.51.2
	github.com/aws/aws-sdk-go-v2/credentials v1.22.3
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.21
	github.com/aws/aws-sdk-go-v2/service/appconfigdata v1.34.3
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.67.3
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.79.3
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.96.1
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.82.2
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.357.0
	github.com/aws/aws-sdk-go-v2/service/ecr v1.72.3
	github.com/aws/aws-sdk-go-v2/service/ecs v1.109.2
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.68.3
	github.com/aws/aws-sdk-go-v2/service/iam v1.72.3
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.60.3
	github.com/aws/aws-sdk-go-v2/service/lambda v1.122.2
	github.com/aws/aws-sdk-go-v2/service/organizations v1.66.3
	github.com/aws/aws-sdk-go-v2/service/rbin v1.38.3
	github.com/aws/aws-sdk-go-v2/service/rds v1.139.2
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.3
	github.com/aws/aws-sdk-go-v2/service/sqs v1.55.3
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.3
	github.com/aws/aws-sdk-go-v2/service/xray v1.48.3
	github.com/aws/smithy-go v1.32.0
	github.com/go-sql-driver/mysql v1.11.0
	github.com/gorilla/websocket v1.5.3
	github.com/jackc/pgx/v5 v5.13.0
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.2 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.32 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.21 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.2 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

require (
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	go.yaml.in/yaml/v3 v3.0.5 // indirect
)

replace github.com/e6qu/sockerless-cloud/testutil => ../../testutil
