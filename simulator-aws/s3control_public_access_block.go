package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
)

// S3AccountPublicAccessBlock is the Block Public Access configuration an
// account set through S3 Control's PutPublicAccessBlock, which applies to
// every bucket and access point the account owns.
type S3AccountPublicAccessBlock struct {
	AccountID string              `json:"accountId"`
	Block     s3PublicAccessBlock `json:"block"`
}

var s3AccountPublicAccessBlocks sim.Store[S3AccountPublicAccessBlock]

func registerS3ControlPublicAccessBlock(srv *sim.Server) {
	s3AccountPublicAccessBlocks = sim.MakeStore[S3AccountPublicAccessBlock](srv.DB(), "s3_account_public_access_blocks")
	s3ControlRegister(srv, s3ControlPublicAccessBlockRoutes)
}

// s3ControlPublicAccessBlockRoutes authorizes the account-level settings as
// the account actions the Service Reference declares, without a resource;
// DeletePublicAccessBlock needs s3:PutAccountPublicAccessBlock.
var s3ControlPublicAccessBlockRoutes = []s3ControlRoute{
	{"PUT /v20180820/configuration/publicAccessBlock", "PutAccountPublicAccessBlock", nil, handleS3PutAccountPublicAccessBlock},
	{"GET /v20180820/configuration/publicAccessBlock", "GetAccountPublicAccessBlock", nil, handleS3GetAccountPublicAccessBlock},
	{"DELETE /v20180820/configuration/publicAccessBlock", "PutAccountPublicAccessBlock", nil, handleS3DeleteAccountPublicAccessBlock},
}

// s3AccountPublicAccessBlockOf is the account's own Block Public Access
// configuration, all settings off when it set none.
func s3AccountPublicAccessBlockOf(account string) s3PublicAccessBlock {
	stored, _ := s3AccountPublicAccessBlocks.Get(account)
	return stored.Block
}

// mostRestrictive combines two Block Public Access configurations the way S3
// combines the account's, the bucket's and an access point's: a setting any
// of them turns on is on (s3-access-control-block-public-access).
func (b s3PublicAccessBlock) mostRestrictive(other s3PublicAccessBlock) s3PublicAccessBlock {
	return s3PublicAccessBlock{
		BlockPublicAcls:       b.BlockPublicAcls || other.BlockPublicAcls,
		IgnorePublicAcls:      b.IgnorePublicAcls || other.IgnorePublicAcls,
		BlockPublicPolicy:     b.BlockPublicPolicy || other.BlockPublicPolicy,
		RestrictPublicBuckets: b.RestrictPublicBuckets || other.RestrictPublicBuckets,
	}
}

func handleS3PutAccountPublicAccessBlock(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s3ControlError(w, "IncompleteBody", err.Error(), http.StatusBadRequest)
		return
	}
	var doc struct {
		XMLName xml.Name `xml:"PublicAccessBlockConfiguration"`
		s3PublicAccessBlock
	}
	if xml.Unmarshal(body, &doc) != nil {
		s3ControlError(w, "MalformedXML",
			"The XML you provided was not well-formed or did not validate against our published schema", http.StatusBadRequest)
		return
	}
	account := s3ControlAccountID(r)
	s3AccountPublicAccessBlocks.Put(account, S3AccountPublicAccessBlock{AccountID: account, Block: doc.s3PublicAccessBlock})
	w.WriteHeader(http.StatusOK)
}

func handleS3GetAccountPublicAccessBlock(w http.ResponseWriter, r *http.Request) {
	stored, ok := s3AccountPublicAccessBlocks.Get(s3ControlAccountID(r))
	if !ok {
		s3ControlError(w, "NoSuchPublicAccessBlockConfiguration",
			"The public access block configuration was not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><PublicAccessBlockConfiguration xmlns="http://awss3control.amazonaws.com/doc/2018-08-20/">`+
		`<BlockPublicAcls>%t</BlockPublicAcls><IgnorePublicAcls>%t</IgnorePublicAcls><BlockPublicPolicy>%t</BlockPublicPolicy>`+
		`<RestrictPublicBuckets>%t</RestrictPublicBuckets></PublicAccessBlockConfiguration>`,
		stored.Block.BlockPublicAcls, stored.Block.IgnorePublicAcls, stored.Block.BlockPublicPolicy, stored.Block.RestrictPublicBuckets)
}

func handleS3DeleteAccountPublicAccessBlock(w http.ResponseWriter, r *http.Request) {
	s3AccountPublicAccessBlocks.Delete(s3ControlAccountID(r))
	w.WriteHeader(http.StatusOK)
}
