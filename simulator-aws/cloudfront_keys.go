package main

import (
	"encoding/xml"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A KeyGroup lists PublicKey IDs that verify signed URLs and cookies.

type CFPublicKeyConfig struct {
	XMLName         xml.Name `xml:"PublicKeyConfig"`
	Xmlns           string   `xml:"xmlns,attr,omitempty"`
	CallerReference string   `xml:"CallerReference"`
	Name            string   `xml:"Name"`
	EncodedKey      string   `xml:"EncodedKey"`
	Comment         string   `xml:"Comment,omitempty"`
}

type CFPublicKey struct {
	XMLName         xml.Name          `xml:"PublicKey"`
	Xmlns           string            `xml:"xmlns,attr,omitempty"`
	Id              string            `xml:"Id"`
	CreatedTime     string            `xml:"CreatedTime"`
	PublicKeyConfig CFPublicKeyConfig `xml:"PublicKeyConfig"`
}

type CFPublicKeySummary struct {
	Id          string `xml:"Id"`
	Name        string `xml:"Name"`
	CreatedTime string `xml:"CreatedTime"`
	EncodedKey  string `xml:"EncodedKey"`
	Comment     string `xml:"Comment,omitempty"`
}

type CFPublicKeyList struct {
	XMLName    xml.Name             `xml:"PublicKeyList"`
	Xmlns      string               `xml:"xmlns,attr,omitempty"`
	MaxItems   int                  `xml:"MaxItems"`
	Quantity   int                  `xml:"Quantity"`
	NextMarker string               `xml:"NextMarker,omitempty"`
	Items      []CFPublicKeySummary `xml:"Items>PublicKeySummary,omitempty"`
}

type cfStoredPublicKey struct {
	PublicKey CFPublicKey
	ETag      string
}

type CFKeyGroupConfig struct {
	XMLName xml.Name `xml:"KeyGroupConfig"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Name    string   `xml:"Name"`
	Items   []string `xml:"Items>PublicKey"`
	Comment string   `xml:"Comment,omitempty"`
}

type CFKeyGroup struct {
	XMLName          xml.Name         `xml:"KeyGroup"`
	Xmlns            string           `xml:"xmlns,attr,omitempty"`
	Id               string           `xml:"Id"`
	LastModifiedTime string           `xml:"LastModifiedTime"`
	KeyGroupConfig   CFKeyGroupConfig `xml:"KeyGroupConfig"`
}

type CFKeyGroupSummary struct {
	KeyGroup CFKeyGroup `xml:"KeyGroup"`
}

type CFKeyGroupList struct {
	XMLName    xml.Name            `xml:"KeyGroupList"`
	Xmlns      string              `xml:"xmlns,attr,omitempty"`
	MaxItems   int                 `xml:"MaxItems"`
	Quantity   int                 `xml:"Quantity"`
	NextMarker string              `xml:"NextMarker,omitempty"`
	Items      []CFKeyGroupSummary `xml:"Items>KeyGroupSummary,omitempty"`
}

type cfStoredKeyGroup struct {
	KeyGroup CFKeyGroup
	ETag     string
}

var (
	cfPublicKeys sim.Store[cfStoredPublicKey]
	cfKeyGroups  sim.Store[cfStoredKeyGroup]
)

func registerCloudFrontKeys(srv *sim.Server) {
	cfPublicKeys = sim.MakeStore[cfStoredPublicKey](srv.DB(), "cloudfront_public_keys")
	cfKeyGroups = sim.MakeStore[cfStoredKeyGroup](srv.DB(), "cloudfront_key_groups")

	mux := srv

	publicKeyResource := cloudTrailRESTResource("AWS::CloudFront::PublicKey", "id")
	keyGroupResource := cloudTrailRESTResource("AWS::CloudFront::KeyGroup", "id")
	mux.HandleFunc("POST /"+cfAPIVersion+"/public-key", cloudTrailRecordedREST("CreatePublicKey", "cloudfront.amazonaws.com", nil, handleCFCreatePublicKey))
	mux.HandleFunc("GET /"+cfAPIVersion+"/public-key", cloudTrailRecordedREST("ListPublicKeys", "cloudfront.amazonaws.com", nil, handleCFListPublicKeys))
	mux.HandleFunc("GET /"+cfAPIVersion+"/public-key/{id}", cloudTrailRecordedREST("GetPublicKey", "cloudfront.amazonaws.com", publicKeyResource, handleCFGetPublicKey))
	mux.HandleFunc("GET /"+cfAPIVersion+"/public-key/{id}/config", cloudTrailRecordedREST("GetPublicKeyConfig", "cloudfront.amazonaws.com", publicKeyResource, handleCFGetPublicKeyConfig))
	mux.HandleFunc("PUT /"+cfAPIVersion+"/public-key/{id}/config", cloudTrailRecordedREST("UpdatePublicKey", "cloudfront.amazonaws.com", publicKeyResource, handleCFUpdatePublicKey))
	mux.HandleFunc("DELETE /"+cfAPIVersion+"/public-key/{id}", cloudTrailRecordedREST("DeletePublicKey", "cloudfront.amazonaws.com", publicKeyResource, handleCFDeletePublicKey))

	mux.HandleFunc("POST /"+cfAPIVersion+"/key-group", cloudTrailRecordedREST("CreateKeyGroup", "cloudfront.amazonaws.com", nil, handleCFCreateKeyGroup))
	mux.HandleFunc("GET /"+cfAPIVersion+"/key-group", cloudTrailRecordedREST("ListKeyGroups", "cloudfront.amazonaws.com", nil, handleCFListKeyGroups))
	mux.HandleFunc("GET /"+cfAPIVersion+"/key-group/{id}", cloudTrailRecordedREST("GetKeyGroup", "cloudfront.amazonaws.com", keyGroupResource, handleCFGetKeyGroup))
	mux.HandleFunc("GET /"+cfAPIVersion+"/key-group/{id}/config", cloudTrailRecordedREST("GetKeyGroupConfig", "cloudfront.amazonaws.com", keyGroupResource, handleCFGetKeyGroupConfig))
	mux.HandleFunc("PUT /"+cfAPIVersion+"/key-group/{id}", cloudTrailRecordedREST("UpdateKeyGroup", "cloudfront.amazonaws.com", keyGroupResource, handleCFUpdateKeyGroup))
	mux.HandleFunc("DELETE /"+cfAPIVersion+"/key-group/{id}", cloudTrailRecordedREST("DeleteKeyGroup", "cloudfront.amazonaws.com", keyGroupResource, handleCFDeleteKeyGroup))
}

var handleCFCreatePublicKey = cfPublicKeyResource.create

var handleCFGetPublicKey = cfPublicKeyResource.get

var handleCFGetPublicKeyConfig = cfPublicKeyResource.getConfig

var handleCFUpdatePublicKey = cfPublicKeyResource.update

var handleCFDeletePublicKey = cfPublicKeyResource.delete

var handleCFListPublicKeys = cfListHandler(&cfPublicKeys, nil, func(s cfStoredPublicKey) string { return s.PublicKey.Id },
	func(stored cfStoredPublicKey) CFPublicKeySummary {
		return CFPublicKeySummary{
			Id:          stored.PublicKey.Id,
			Name:        stored.PublicKey.PublicKeyConfig.Name,
			CreatedTime: stored.PublicKey.CreatedTime,
			EncodedKey:  stored.PublicKey.PublicKeyConfig.EncodedKey,
			Comment:     stored.PublicKey.PublicKeyConfig.Comment,
		}
	},
	func(p cfListPage[CFPublicKeySummary]) any {
		return CFPublicKeyList{Xmlns: cfNamespace, NextMarker: p.Next, MaxItems: p.MaxItems, Quantity: len(p.Items), Items: p.Items}
	})

var handleCFCreateKeyGroup = cfKeyGroupResource.create

var handleCFGetKeyGroup = cfKeyGroupResource.get

var handleCFGetKeyGroupConfig = cfKeyGroupResource.getConfig

var handleCFUpdateKeyGroup = cfKeyGroupResource.update

var handleCFDeleteKeyGroup = cfKeyGroupResource.delete

var handleCFListKeyGroups = cfListHandler(&cfKeyGroups, nil, func(s cfStoredKeyGroup) string { return s.KeyGroup.Id },
	func(stored cfStoredKeyGroup) CFKeyGroupSummary { return CFKeyGroupSummary{KeyGroup: stored.KeyGroup} },
	func(p cfListPage[CFKeyGroupSummary]) any {
		return CFKeyGroupList{Xmlns: cfNamespace, NextMarker: p.Next, MaxItems: p.MaxItems, Quantity: len(p.Items), Items: p.Items}
	})
