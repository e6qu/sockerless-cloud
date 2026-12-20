package main

import (
	"fmt"
	"slices"
)

// "When you create a VPC link, API Gateway creates and manages elastic network
// interfaces for the VPC link V2 in your account ... When a VPC link V2 is
// ready to use, its state transitions from PENDING to AVAILABLE." A link whose
// subnets or security groups do not exist, or span VPCs, turns FAILED instead.
// The interfaces carry the VpcLinkId tag APIGatewayServiceRolePolicy lets the
// service-linked role set.
func apigwv2ProvisionVpcLink(id string) {
	apigwServiceLinkedRole()
	link, ok := apigwv2VpcLinks.Get(id)
	if !ok {
		return
	}
	interfaces, err := apigwv2CreateVpcLinkInterfaces(link)
	if err != nil {
		apigwv2VpcLinks.Update(id, func(v *APIGWv2VpcLink) {
			if v.VpcLinkStatus == "PENDING" {
				v.VpcLinkStatus, v.VpcLinkStatusMessage = "FAILED", err.Error()
			}
		})
		return
	}
	kept := false
	apigwv2VpcLinks.Update(id, func(v *APIGWv2VpcLink) {
		if v.VpcLinkStatus == "PENDING" {
			v.VpcLinkStatus = "AVAILABLE"
			v.NetworkInterfaceIds = interfaces
			kept = true
		}
	})
	if !kept {
		apigwv2DeleteInterfaces(interfaces)
	}
}

func apigwv2CreateVpcLinkInterfaces(link APIGWv2VpcLink) ([]string, error) {
	if len(link.SubnetIds) == 0 {
		return nil, fmt.Errorf("a VPC link needs at least one subnet")
	}
	vpcID := ""
	for _, subnetID := range link.SubnetIds {
		subnet, ok := ec2Subnets.Get(subnetID)
		if !ok {
			return nil, fmt.Errorf("subnet %s does not exist", subnetID)
		}
		if vpcID != "" && subnet.VpcId != vpcID {
			return nil, fmt.Errorf("subnets %s span more than one VPC", link.SubnetIds)
		}
		vpcID = subnet.VpcId
	}
	for _, groupID := range link.SecurityGroupIds {
		group, ok := ec2SecurityGroups.Get(groupID)
		if !ok {
			return nil, fmt.Errorf("security group %s does not exist", groupID)
		}
		if group.VpcId != vpcID {
			return nil, fmt.Errorf("security group %s is not in VPC %s", groupID, vpcID)
		}
	}
	var interfaces []string
	for _, subnetID := range link.SubnetIds {
		ip, err := AllocateSubnetIP(subnetID)
		if err != nil {
			apigwv2DeleteInterfaces(interfaces)
			return nil, err
		}
		eni := EC2NetworkInterface{
			NetworkInterfaceId: ec2ID("eni"),
			SubnetId:           subnetID,
			VpcId:              vpcID,
			PrivateIpAddress:   ip,
			Status:             "in-use",
			SecurityGroupIds:   slices.Clone(link.SecurityGroupIds),
			InterfaceType:      "interface",
			RequesterManaged:   true,
			Tags:               []EC2Tag{{Key: "VpcLinkId", Value: link.VpcLinkId}},
			OwnerId:            ec2Owner(),
		}
		ec2NetworkInterfaces.Put(eni.NetworkInterfaceId, eni)
		interfaces = append(interfaces, eni.NetworkInterfaceId)
	}
	return interfaces, nil
}

func apigwv2DeleteInterfaces(ids []string) {
	for _, id := range ids {
		ec2NetworkInterfaces.Delete(id)
	}
}

func apigwv2ReleaseVpcLink(link APIGWv2VpcLink) {
	apigwv2VpcLinks.Delete(link.VpcLinkId)
	apigwv2DeleteInterfaces(link.NetworkInterfaceIds)
}

// The address a private integration's connection leaves the VPC link from.
func apigwv2VpcLinkSource(link APIGWv2VpcLink) (string, bool) {
	for _, id := range link.NetworkInterfaceIds {
		if eni, ok := ec2NetworkInterfaces.Get(id); ok {
			return eni.PrivateIpAddress, true
		}
	}
	return "", false
}
