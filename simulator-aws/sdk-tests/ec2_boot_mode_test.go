package aws_sdk_test

import (
	"bytes"
	"compress/zlib"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// registerBootAMI registers an AMI over the Amazon Linux 2023 root filesystem
// with the given boot mode, TPM support and UEFI data.
func registerBootAMI(t *testing.T, c *ec2.Client, name string, mode types.BootModeValues, tpm types.TpmSupportValues, uefiData string) string {
	t.Helper()
	base, err := c.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{ec2AmazonLinuxAMI(t)}})
	require.NoError(t, err)
	require.Len(t, base.Images, 1)
	in := &ec2.RegisterImageInput{
		Name:               aws.String(name),
		Architecture:       types.ArchitectureValuesX8664,
		RootDeviceName:     aws.String("/dev/xvda"),
		VirtualizationType: aws.String("hvm"),
		ImageLocation:      base.Images[0].ImageLocation,
		BootMode:           mode,
		TpmSupport:         tpm,
	}
	if uefiData != "" {
		in.UefiData = aws.String(uefiData)
	}
	out, err := c.RegisterImage(ctx, in)
	require.NoError(t, err)
	return aws.ToString(out.ImageId)
}

func launchBootInstance(t *testing.T, c *ec2.Client, subnet *string, imageID string, instanceType types.InstanceType) (types.Instance, error) {
	t.Helper()
	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(imageID), InstanceType: instanceType,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnet,
	})
	if err != nil {
		return types.Instance{}, err
	}
	terminateEC2InstancesOnCleanup(t, c, run)
	require.Len(t, run.Instances, 1)
	return run.Instances[0], nil
}

// The boot mode an instance launches in follows the AMI's boot mode parameter
// and what the instance type supports: an instance built on the Nitro System
// boots uefi-preferred AMIs in UEFI, a Xen instance in Legacy BIOS, and a Xen
// instance cannot boot a UEFI-only AMI.
func TestEC2_BootModeFollowsAMIAndInstanceType(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.88.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.88.1.0/24")

	nitro, err := launchBootInstance(t, c, subnet, ec2AmazonLinuxAMI(t), types.InstanceTypeT3Micro)
	require.NoError(t, err)
	got := describeOneInstance(t, c, aws.ToString(nitro.InstanceId))
	assert.Equal(t, types.BootModeValuesUefiPreferred, got.BootMode, "the AMI's boot mode parameter")
	assert.Equal(t, types.InstanceBootModeValuesUefi, got.CurrentInstanceBootMode)
	assert.Empty(t, aws.ToString(got.TpmSupport), "an AMI without TPM support launches no NitroTPM")

	xen, err := launchBootInstance(t, c, subnet, ec2AmazonLinuxAMI(t), types.InstanceTypeT2Micro)
	require.NoError(t, err)
	assert.Equal(t, types.InstanceBootModeValuesLegacyBios,
		describeOneInstance(t, c, aws.ToString(xen.InstanceId)).CurrentInstanceBootMode)

	uefiOnly := registerBootAMI(t, c, "uefi-only-ami", types.BootModeValuesUefi, "", "")
	attr, err := c.DescribeImageAttribute(ctx, &ec2.DescribeImageAttributeInput{
		ImageId: aws.String(uefiOnly), Attribute: types.ImageAttributeNameBootMode,
	})
	require.NoError(t, err)
	require.NotNil(t, attr.BootMode)
	assert.Equal(t, "uefi", aws.ToString(attr.BootMode.Value))
	_, err = launchBootInstance(t, c, subnet, uefiOnly, types.InstanceTypeT2Micro)
	requireAWSErrorCode(t, err, "UnsupportedOperation")

	// The instance has no UEFI variable store to read.
	_, err = c.GetInstanceUefiData(ctx, &ec2.GetInstanceUefiDataInput{InstanceId: xen.InstanceId})
	requireAWSErrorCode(t, err, "UnsupportedOperation")
	_, err = c.GetInstanceTpmEkPub(ctx, &ec2.GetInstanceTpmEkPubInput{
		InstanceId: nitro.InstanceId, KeyType: types.EkPubKeyTypeRsa2048, KeyFormat: types.EkPubKeyFormatDer,
	})
	requireAWSErrorCode(t, err, "InstanceTpmEkPubNotFound")
}

// tpmtReader reads the fields of a TPMT_PUBLIC in order.
type tpmtReader struct {
	t *testing.T
	b []byte
}

func (r *tpmtReader) u16() uint16 {
	require.GreaterOrEqual(r.t, len(r.b), 2)
	v := binary.BigEndian.Uint16(r.b)
	r.b = r.b[2:]
	return v
}

func (r *tpmtReader) u32() uint32 {
	require.GreaterOrEqual(r.t, len(r.b), 4)
	v := binary.BigEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *tpmtReader) sized() []byte {
	n := int(r.u16())
	require.GreaterOrEqual(r.t, len(r.b), n)
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

// An AMI with TPM support v2.0 and UEFI boot gives each instance a NitroTPM
// whose endorsement keys GetInstanceTpmEkPub returns as a PKIX key or a TPM 2.0
// TPMT_PUBLIC, and a UEFI variable store that starts as the AMI's UEFI data.
func TestEC2_NitroTPMEndorsementKeyAndUEFIData(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, err := zw.Write([]byte("sockerless uefi variable store"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	uefiData := base64.StdEncoding.EncodeToString(z.Bytes())
	imageID := registerBootAMI(t, c, "nitrotpm-ami", types.BootModeValuesUefi, types.TpmSupportValuesV20, uefiData)

	img, err := c.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{imageID}})
	require.NoError(t, err)
	require.Len(t, img.Images, 1)
	assert.Equal(t, types.TpmSupportValuesV20, img.Images[0].TpmSupport)
	assert.Equal(t, types.BootModeValuesUefi, img.Images[0].BootMode)
	stored, err := c.DescribeImageAttribute(ctx, &ec2.DescribeImageAttributeInput{
		ImageId: aws.String(imageID), Attribute: types.ImageAttributeNameUefiData,
	})
	require.NoError(t, err)
	require.NotNil(t, stored.UefiData)
	assert.Equal(t, uefiData, aws.ToString(stored.UefiData.Value))

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.242.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.242.1.0/24")

	// A Xen instance type has no NitroTPM.
	_, err = launchBootInstance(t, c, subnet, imageID, types.InstanceTypeT2Micro)
	requireAWSErrorCode(t, err, "UnsupportedOperation")

	inst, err := launchBootInstance(t, c, subnet, imageID, types.InstanceTypeT3Micro)
	require.NoError(t, err)
	got := describeOneInstance(t, c, aws.ToString(inst.InstanceId))
	assert.Equal(t, "v2.0", aws.ToString(got.TpmSupport))
	assert.Equal(t, types.InstanceBootModeValuesUefi, got.CurrentInstanceBootMode)

	ekPub := func(keyType types.EkPubKeyType, format types.EkPubKeyFormat) []byte {
		out, err := c.GetInstanceTpmEkPub(ctx, &ec2.GetInstanceTpmEkPubInput{
			InstanceId: inst.InstanceId, KeyType: keyType, KeyFormat: format,
		})
		require.NoError(t, err)
		assert.Equal(t, keyType, out.KeyType)
		assert.Equal(t, format, out.KeyFormat)
		value, err := base64.StdEncoding.DecodeString(aws.ToString(out.KeyValue))
		require.NoError(t, err)
		return value
	}

	rsaDER := ekPub(types.EkPubKeyTypeRsa2048, types.EkPubKeyFormatDer)
	parsed, err := x509.ParsePKIXPublicKey(rsaDER)
	require.NoError(t, err)
	rsaKey, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "rsa-2048 is an RSA key, got %T", parsed)
	assert.Equal(t, 2048, rsaKey.N.BitLen())
	assert.Equal(t, rsaDER, ekPub(types.EkPubKeyTypeRsa2048, types.EkPubKeyFormatDer), "the endorsement key does not change")

	// The documented tpmt example: TPM_ALG_RSA, SHA-256, the EK attributes and
	// policy, AES-128-CFB, no scheme, 2048 bits, the default exponent.
	r := &tpmtReader{t: t, b: ekPub(types.EkPubKeyTypeRsa2048, types.EkPubKeyFormatTpmt)}
	assert.Equal(t, uint16(0x0001), r.u16())
	assert.Equal(t, uint16(0x000b), r.u16())
	assert.Equal(t, uint32(0x000300b2), r.u32())
	assert.Equal(t, "837197674484b3f81a90cc8d46a5d724fd52d76e06520b64f2a1da1b331469aa", hex.EncodeToString(r.sized()))
	assert.Equal(t, []uint16{0x0006, 128, 0x0043, 0x0010, 2048}, []uint16{r.u16(), r.u16(), r.u16(), r.u16(), r.u16()})
	assert.Equal(t, uint32(0), r.u32())
	assert.Equal(t, rsaKey.N.FillBytes(make([]byte, 256)), r.sized(), "the modulus of the same key")
	assert.Empty(t, r.b)

	eccDER := ekPub(types.EkPubKeyTypeEccSecP384, types.EkPubKeyFormatDer)
	parsed, err = x509.ParsePKIXPublicKey(eccDER)
	require.NoError(t, err)
	eccKey, ok := parsed.(*ecdsa.PublicKey)
	require.True(t, ok, "ecc-sec-p384 is an ECDSA key, got %T", parsed)
	assert.Equal(t, elliptic.P384(), eccKey.Curve)
	point, err := eccKey.Bytes()
	require.NoError(t, err)
	r = &tpmtReader{t: t, b: ekPub(types.EkPubKeyTypeEccSecP384, types.EkPubKeyFormatTpmt)}
	assert.Equal(t, uint16(0x0023), r.u16(), "TPM_ALG_ECC")
	r.u16()
	r.u32()
	r.sized()
	assert.Equal(t, []uint16{0x0006, 256, 0x0043, 0x0010, 0x0004, 0x0010}, []uint16{r.u16(), r.u16(), r.u16(), r.u16(), r.u16(), r.u16()})
	assert.Equal(t, point[1:49], r.sized(), "x of the same key")
	assert.Equal(t, point[49:], r.sized(), "y of the same key")
	assert.Empty(t, r.b)

	uefi, err := c.GetInstanceUefiData(ctx, &ec2.GetInstanceUefiDataInput{InstanceId: inst.InstanceId})
	require.NoError(t, err)
	assert.Equal(t, uefiData, aws.ToString(uefi.UefiData), "the store starts as the AMI's UEFI data")

	// The instance boots on the Nitro System; a Xen type cannot take over.
	waitForEC2InstanceRunning(t, c, aws.ToString(inst.InstanceId))
	_, err = c.StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: []string{aws.ToString(inst.InstanceId)}})
	require.NoError(t, err)
	waitForEC2InstanceStopped(t, c, aws.ToString(inst.InstanceId))
	_, err = c.ModifyInstanceAttribute(ctx, &ec2.ModifyInstanceAttributeInput{
		InstanceId: inst.InstanceId, InstanceType: &types.AttributeValue{Value: aws.String("t2.micro")},
	})
	requireAWSErrorCode(t, err, "UnsupportedOperation")

	// The store persists across stop/start, and an AMI captured from the
	// instance carries its boot mode, TPM support and store.
	uefi, err = c.GetInstanceUefiData(ctx, &ec2.GetInstanceUefiDataInput{InstanceId: inst.InstanceId})
	require.NoError(t, err)
	assert.Equal(t, uefiData, aws.ToString(uefi.UefiData))
	captured, err := c.CreateImage(ctx, &ec2.CreateImageInput{InstanceId: inst.InstanceId, Name: aws.String("nitrotpm-capture")})
	require.NoError(t, err)
	capturedImg, err := c.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(captured.ImageId)}})
	require.NoError(t, err)
	require.Len(t, capturedImg.Images, 1)
	assert.Equal(t, types.TpmSupportValuesV20, capturedImg.Images[0].TpmSupport)
	assert.Equal(t, types.BootModeValuesUefi, capturedImg.Images[0].BootMode)
	capturedData, err := c.DescribeImageAttribute(ctx, &ec2.DescribeImageAttributeInput{
		ImageId: captured.ImageId, Attribute: types.ImageAttributeNameUefiData,
	})
	require.NoError(t, err)
	require.NotNil(t, capturedData.UefiData)
	assert.Equal(t, uefiData, aws.ToString(capturedData.UefiData.Value))
}
