package iam_organizations_service_linked_role_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	orgtypes "github.com/aws/aws-sdk-go-v2/service/organizations/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIAMOrganizationsServiceLinkedRoleTerraform adopts the management
// account's AWSServiceRoleForOrganizations through aws_iam_service_linked_role.
// While the organization has all features the role is in use, so the deletion
// task Terraform starts fails and leaves the role; once the account runs no
// organization, the destroy deletes it.
func TestIAMOrganizationsServiceLinkedRoleTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	identities := iam.New(iam.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	org := organizations.New(organizations.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	role := &iam.GetRoleInput{RoleName: aws.String("AWSServiceRoleForOrganizations")}

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	described, err := org.DescribeOrganization(ctx, &organizations.DescribeOrganizationInput{})
	require.NoError(t, err)
	require.Equal(t, orgtypes.OrganizationFeatureSetAll, described.Organization.FeatureSet)
	env.Terraform(t, "plan", "-detailed-exitcode")

	out := env.TerraformFails(t, "destroy", "-auto-approve")
	assert.Contains(t, string(out), "has all features enabled and uses this role")
	_, err = identities.GetRole(ctx, role)
	require.NoError(t, err, "a failed deletion task leaves the role")

	_, err = org.DeleteOrganization(ctx, &organizations.DeleteOrganizationInput{})
	require.NoError(t, err)
	env.Terraform(t, "destroy", "-auto-approve")
	_, err = identities.GetRole(ctx, role)
	var missing *iamtypes.NoSuchEntityException
	assert.True(t, errors.As(err, &missing), "the destroy deleted the role: %v", err)
}
