package aws_sdk_test

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ipv6Responder listens on every IPv6 address before the command that starts
// it returns, then answers each request in the background.
const ipv6Responder = `python3 - <<'PY'
import os, socket
s = socket.socket(socket.AF_INET6, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("::", 8080))
s.listen(8)
if os.fork():
    os._exit(0)
os.setsid()
null = os.open(os.devnull, os.O_RDWR)
for fd in (0, 1, 2):
    os.dup2(null, fd)
while True:
    c, _ = s.accept()
    c.recv(4096)
    c.sendall(b"HTTP/1.0 200 OK\r\nContent-Length: 17\r\n\r\nserved-over-ipv6\n")
    c.close()
PY`

// TestEC2_DualStackInstancesHoldTheirIPv6Addresses launches two instances in
// a dual-stack subnet, one counted an address and one named its primary IPv6
// address, and has the first reach the second over IPv6: each holds the
// address its interface holds, the metadata service answers it, and the
// VPC's default security group admits its members' IPv6 addresses.
func TestEC2_DualStackInstancesHoldTheirIPv6Addresses(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	s := ssmClient()
	vpcID, block := dualStackVPC(t, c, "10.228.0.0/16")
	v6 := subnet64(block, 1)
	subnet := aws.String(dualStackSubnet(t, c, vpcID, "10.228.1.0/24", v6))
	image := aws.String(ec2AmazonLinuxAMI(t))

	serverIPv6 := addressIn(v6, 0x40)
	server, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: image, InstanceType: types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		SubnetId: subnet, IamInstanceProfile: ssmManagedProfileSpec(t),
		Ipv6Addresses:     []types.InstanceIpv6Address{{Ipv6Address: aws.String(serverIPv6)}},
		EnablePrimaryIpv6: aws.Bool(true),
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, server)
	client, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: image, InstanceType: types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		SubnetId: subnet, IamInstanceProfile: ssmManagedProfileSpec(t), Ipv6AddressCount: aws.Int32(1),
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, client)
	serverID, clientID := aws.ToString(server.Instances[0].InstanceId), aws.ToString(client.Instances[0].InstanceId)

	desc, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{serverID, clientID}})
	require.NoError(t, err)
	byID := map[string]types.Instance{}
	for _, r := range desc.Reservations {
		for _, inst := range r.Instances {
			byID[aws.ToString(inst.InstanceId)] = inst
		}
	}
	srv, cli := byID[serverID], byID[clientID]
	require.Len(t, srv.NetworkInterfaces, 1)
	require.Len(t, srv.NetworkInterfaces[0].Ipv6Addresses, 1)
	assert.Equal(t, serverIPv6, aws.ToString(srv.NetworkInterfaces[0].Ipv6Addresses[0].Ipv6Address))
	assert.True(t, aws.ToBool(srv.NetworkInterfaces[0].Ipv6Addresses[0].IsPrimaryIpv6), "EnablePrimaryIpv6 makes the first address primary")
	assert.Equal(t, serverIPv6, aws.ToString(srv.Ipv6Address), "the instance reports its primary IPv6 address")
	require.Len(t, cli.NetworkInterfaces, 1)
	require.Len(t, cli.NetworkInterfaces[0].Ipv6Addresses, 1)
	clientIPv6 := aws.ToString(cli.NetworkInterfaces[0].Ipv6Addresses[0].Ipv6Address)
	assert.True(t, v6.Contains(netip.MustParseAddr(clientIPv6)), "Amazon EC2 draws %s from the subnet's /64", clientIPv6)
	assert.False(t, aws.ToBool(cli.NetworkInterfaces[0].Ipv6Addresses[0].IsPrimaryIpv6))
	assert.Empty(t, aws.ToString(cli.Ipv6Address), "only a primary IPv6 address is the instance's own")

	eni, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{
		Filters: []types.Filter{{Name: aws.String("ipv6-addresses.ipv6-address"), Values: []string{clientIPv6}}},
	})
	require.NoError(t, err)
	require.Len(t, eni.NetworkInterfaces, 1)
	assert.Equal(t, clientID, aws.ToString(eni.NetworkInterfaces[0].Attachment.InstanceId))

	waitForEC2InstanceRunning(t, c, serverID)
	waitForEC2InstanceRunning(t, c, clientID)
	assert.Contains(t, ssmShell(t, s, clientID, "cat /proc/net/if_inet6"), strings.ReplaceAll(netip.MustParseAddr(clientIPv6).StringExpanded(), ":", ""),
		"the instance's interface holds its IPv6 address")
	metadata := "token=$(curl -sS -X PUT http://169.254.169.254/latest/api/token -H 'X-aws-ec2-metadata-token-ttl-seconds: 60'); " +
		"curl -sS -H \"X-aws-ec2-metadata-token: $token\" http://169.254.169.254/latest/meta-data/"
	assert.Equal(t, clientIPv6, ssmShell(t, s, clientID, metadata+"ipv6"))
	mac := ssmShell(t, s, clientID, metadata+"mac")
	assert.Equal(t, clientIPv6, ssmShell(t, s, clientID, metadata+"network/interfaces/macs/"+mac+"/ipv6s"))
	assert.Equal(t, v6.String(), ssmShell(t, s, clientID, metadata+"network/interfaces/macs/"+mac+"/subnet-ipv6-cidr-blocks"))
	assert.Equal(t, block.String(), ssmShell(t, s, clientID, metadata+"network/interfaces/macs/"+mac+"/vpc-ipv6-cidr-blocks"))

	ssmShell(t, s, serverID, ipv6Responder)
	fetch := fmt.Sprintf("curl -sS -6 -g --max-time 20 http://[%s]:8080/marker", serverIPv6)
	assert.Equal(t, "served-over-ipv6\n", ssmShell(t, s, clientID, fetch), "one instance reaches another at its IPv6 address")
}
