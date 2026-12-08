package ec2snapshotimport_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2SnapshotImportTerraform imports a RAW disk image with
// aws_ebs_snapshot_import under a service role whose trust policy admits VM
// Import/Export only with the external ID vmimport; VM Import/Export reads the
// image through GetObject as that role and the snapshot takes the image's
// size.
func TestEC2SnapshotImportTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	compute := ec2.New(ec2.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "1", outputs["volume_size"].Value)
	// -detailed-exitcode exits 2 on a diff: the snapshot reads back as imported.
	env.Terraform(t, "plan", "-detailed-exitcode")

	snapshots, err := compute.DescribeSnapshots(context.Background(), &ec2.DescribeSnapshotsInput{SnapshotIds: []string{outputs["snapshot_id"].Value}})
	require.NoError(t, err)
	require.Len(t, snapshots.Snapshots, 1)
	assert.Equal(t, ec2types.SnapshotStateCompleted, snapshots.Snapshots[0].State)

	env.Terraform(t, "destroy", "-auto-approve")
}
