package main

import (
	"fmt"
	"net/http"
)

// region is the Region the instance lives in: the Region its creating request
// was signed for, or the simulator's own for a row that names none.
func (i RDSInstance) region() string {
	return firstNonEmpty(i.Region, awsRegion())
}

func rdsInstanceARNIn(region, id string) string {
	return awsARNOf("rds", region, awsAccountID(), fmt.Sprintf("db:%s", id))
}

func rdsInstanceEndpointIn(region, id string) string {
	return fmt.Sprintf("%s.%s.rds.amazonaws.com", id, region)
}

// rdsInstanceIn is the DB instance id names in the Region r is signed for.
func rdsInstanceIn(r *http.Request, id string) (RDSInstance, bool) {
	instance, ok := rdsInstances.Get(id)
	if !ok || instance.region() != rdsRequestRegion(r) {
		return RDSInstance{}, false
	}
	return instance, true
}

// rdsPlaceInstance sets where an instance a request creates lives: the
// Region the request is signed for, and the ARN and endpoint that Region
// names.
func rdsPlaceInstance(r *http.Request, instance *RDSInstance) {
	region := rdsRequestRegion(r)
	instance.Region = region
	instance.ARN = rdsInstanceARNIn(region, instance.DBInstanceIdentifier)
	instance.Endpoint = rdsInstanceEndpointIn(region, instance.DBInstanceIdentifier)
}

func (c RDSCluster) region() string {
	return firstNonEmpty(c.Region, awsRegion())
}

func rdsClusterARNIn(region, id string) string {
	return awsARNOf("rds", region, awsAccountID(), fmt.Sprintf("cluster:%s", id))
}

// rdsClusterIn is the DB cluster id names in the Region r is signed for; id
// may also be the cluster's ARN.
func rdsClusterIn(r *http.Request, id string) (RDSCluster, bool) {
	cluster, ok := rdsClusters.Get(id)
	if !ok {
		cluster, ok = findRDSClusterByARN(id)
	}
	if !ok || cluster.region() != rdsRequestRegion(r) {
		return RDSCluster{}, false
	}
	return cluster, true
}
