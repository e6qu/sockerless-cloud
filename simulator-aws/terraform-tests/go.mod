module github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.51.5
	github.com/aws/aws-sdk-go-v2/credentials v1.22.6
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.24
	github.com/aws/aws-sdk-go-v2/service/appconfigdata v1.34.6
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.67.6
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.79.6
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.96.4
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.82.5
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.358.3
	github.com/aws/aws-sdk-go-v2/service/ecr v1.72.6
	github.com/aws/aws-sdk-go-v2/service/ecs v1.109.5
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.68.6
	github.com/aws/aws-sdk-go-v2/service/iam v1.72.6
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.60.6
	github.com/aws/aws-sdk-go-v2/service/lambda v1.122.5
	github.com/aws/aws-sdk-go-v2/service/organizations v1.66.6
	github.com/aws/aws-sdk-go-v2/service/rbin v1.38.6
	github.com/aws/aws-sdk-go-v2/service/rds v1.139.5
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.6
	github.com/aws/aws-sdk-go-v2/service/sqs v1.55.6
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.6
	github.com/aws/aws-sdk-go-v2/service/xray v1.48.6
	github.com/aws/smithy-go v1.33.1
	github.com/go-sql-driver/mysql v1.11.0
	github.com/gorilla/websocket v1.5.3
	github.com/jackc/pgx/v5 v5.14.1
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.4 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.34 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.24 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.5 // indirect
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
