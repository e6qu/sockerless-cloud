package ec2ipv6pool_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2Ipv6PoolTerraform associates IPv6 CIDR blocks from a BYOIP IPv6 pool
// with aws_vpc_ipv6_cidr_block_association: Amazon chooses the pool's first
// free /56 for one and takes the named block for the other, and destroy hands
// both back. The Terraform provider has no resource that provisions a BYOIP
// range, so ProvisionByoipCidr runs through the SDK.
func TestEC2Ipv6PoolTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	compute := ec2.New(ec2.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})

	const cidr = "2001:db8:4121::/48"
	prov, err := compute.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{Cidr: aws.String(cidr)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = compute.DeprovisionByoipCidr(ctx, &ec2.DeprovisionByoipCidrInput{Cidr: aws.String(cidr)})
	})
	pool := aws.ToString(prov.ByoipCidr.StatusMessage)
	t.Setenv("TF_VAR_ipv6_pool", pool)

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "2001:db8:4121::/56", outputs["chosen_block"].Value)
	assert.Equal(t, "2001:db8:4121:ff00::/56", outputs["named_block"].Value)
	// -detailed-exitcode exits 2 on a diff: both associations read back as applied.
	env.Terraform(t, "plan", "-detailed-exitcode")

	held, err := compute.GetAssociatedIpv6PoolCidrs(ctx, &ec2.GetAssociatedIpv6PoolCidrsInput{PoolId: aws.String(pool)})
	require.NoError(t, err)
	assert.Len(t, held.Ipv6CidrAssociations, 2)

	env.Terraform(t, "destroy", "-auto-approve")
	held, err = compute.GetAssociatedIpv6PoolCidrs(ctx, &ec2.GetAssociatedIpv6PoolCidrsInput{PoolId: aws.String(pool)})
	require.NoError(t, err)
	assert.Empty(t, held.Ipv6CidrAssociations)
}
