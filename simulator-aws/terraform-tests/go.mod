module github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests

go 1.26.0

require (
	github.com/aws/aws-sdk-go-v2 v1.49.1
	github.com/aws/aws-sdk-go-v2/credentials v1.21.10
	github.com/aws/aws-sdk-go-v2/feature/rds/auth v1.7.16
	github.com/aws/aws-sdk-go-v2/service/cloudtrail v1.66.0
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.78.0
	github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs v1.93.0
	github.com/aws/aws-sdk-go-v2/service/codebuild v1.80.0
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.353.0
	github.com/aws/aws-sdk-go-v2/service/ecr v1.71.0
	github.com/aws/aws-sdk-go-v2/service/ecs v1.107.0
	github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 v1.66.0
	github.com/aws/aws-sdk-go-v2/service/iam v1.71.0
	github.com/aws/aws-sdk-go-v2/service/kinesis v1.59.0
	github.com/aws/aws-sdk-go-v2/service/lambda v1.120.0
	github.com/aws/aws-sdk-go-v2/service/organizations v1.65.0
	github.com/aws/aws-sdk-go-v2/service/rbin v1.37.0
	github.com/aws/aws-sdk-go-v2/service/rds v1.137.0
	github.com/aws/aws-sdk-go-v2/service/s3 v1.118.0
	github.com/aws/aws-sdk-go-v2/service/sqs v1.54.0
	github.com/aws/aws-sdk-go-v2/service/sts v1.56.0
	github.com/aws/smithy-go v1.29.0
	github.com/go-sql-driver/mysql v1.11.0
	github.com/jackc/pgx/v5 v5.13.0
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.7.30 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.16 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.16 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.28 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.17 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.20.16 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

require (
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	go.yaml.in/yaml/v3 v3.0.5 // indirect
)

replace github.com/e6qu/sockerless-cloud/testutil => ../../testutil
