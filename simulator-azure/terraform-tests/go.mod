module github.com/e6qu/sockerless-cloud/simulator-azure/terraform-tests

go 1.26.0

require (
	github.com/redis/go-redis/v9 v9.24.1
	github.com/stretchr/testify v1.12.1
	software.sslmate.com/src/go-pkcs12 v0.8.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

require (
	github.com/e6qu/sockerless-cloud/testutil v0.1.0
	go.yaml.in/yaml/v3 v3.0.5 // indirect
)

replace github.com/e6qu/sockerless-cloud/testutil => ../../testutil
