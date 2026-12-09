package main

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"sync"
)

// aws_partitions_vendored.json is the partitions model of the AWS SDK for Go
// the SDK tests require; scripts/gen-aws-partitions.go copies it.
//
//go:embed aws_partitions_vendored.json
var awsPartitionsJSON []byte

type awsPartitionModel struct {
	ID          string `json:"id"`
	RegionRegex string `json:"regionRegex"`
	Outputs     struct {
		Name string `json:"name"`
	} `json:"outputs"`
	Regions map[string]json.RawMessage `json:"regions"`
	regex   *regexp.Regexp
}

var awsPartitions = sync.OnceValue(func() []awsPartitionModel {
	var doc struct {
		Partitions []awsPartitionModel `json:"partitions"`
	}
	if err := json.Unmarshal(awsPartitionsJSON, &doc); err != nil {
		panic("aws_partitions_vendored.json: " + err.Error())
	}
	for i := range doc.Partitions {
		doc.Partitions[i].regex = regexp.MustCompile(doc.Partitions[i].RegionRegex)
	}
	return doc.Partitions
})

// awsPartitionOf names the partition of region as the SDKs' aws.partition
// function resolves it: the partition that lists the Region, else the first
// whose regionRegex matches it, else aws.
func awsPartitionOf(region string) string {
	partitions := awsPartitions()
	for _, p := range partitions {
		if _, ok := p.Regions[region]; ok {
			return p.Outputs.Name
		}
	}
	for _, p := range partitions {
		if p.regex.MatchString(region) {
			return p.Outputs.Name
		}
	}
	for _, p := range partitions {
		if p.ID == "aws" {
			return p.Outputs.Name
		}
	}
	panic("aws_partitions_vendored.json has no aws partition")
}

func awsPartition() string { return awsPartitionOf(awsRegion()) }

// awsARNOf builds an ARN in the partition of region, or of the simulator's
// Region for a resource of a global service, which names none.
func awsARNOf(service, region, accountID, resource string) string {
	partition := awsPartition()
	if region != "" {
		partition = awsPartitionOf(region)
	}
	return awsARN{Partition: partition, Service: service, Region: region, AccountID: accountID, Resource: resource}.String()
}

// awsRegionalARN is the ARN of a resource in the simulator's Region and account.
func awsRegionalARN(service, resource string) string {
	return awsARNOf(service, awsRegion(), awsAccountID(), resource)
}

// awsGlobalARN is the ARN of a resource a global service (IAM, CloudFront)
// keeps in the simulator's account.
func awsGlobalARN(service, resource string) string {
	return awsARNOf(service, "", awsAccountID(), resource)
}
