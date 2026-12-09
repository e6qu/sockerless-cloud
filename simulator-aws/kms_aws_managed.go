package main

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

var kmsAWSManagedKeyMu sync.Mutex

// kmsAWSManagedKey returns the AWS managed key that a service names
// alias/aws/<service>. AWS KMS creates it in the account the first time the
// service encrypts with its default key.
func kmsAWSManagedKey(service string) (KMSKey, error) {
	kmsAWSManagedKeyMu.Lock()
	defer kmsAWSManagedKeyMu.Unlock()
	alias := "alias/aws/" + service
	policy, err := kmsAWSManagedKeyPolicyJSON(service)
	if err != nil {
		return KMSKey{}, err
	}
	if keyId, ok := kmsAliases.Get(alias); ok {
		if key, ok := kmsKeys.Get(keyId); ok {
			if key.PolicyJSON != policy {
				key.PolicyJSON = policy
				kmsKeys.Put(keyId, key)
				kmsPutKeyPolicy(keyId, policy)
			}
			return key, nil
		}
	}
	keyId := sim.NewUUID()
	key := KMSKey{
		KeyId:        keyId,
		Arn:          kmsKeyArn(keyId),
		KeyState:     "Enabled",
		KeyUsage:     "ENCRYPT_DECRYPT",
		KeyManager:   "AWS",
		Origin:       "AWS_KMS",
		Spec:         "SYMMETRIC_DEFAULT",
		CreationDate: float64(time.Now().Unix()),
		PolicyJSON:   policy,
	}
	kmsKeys.Put(keyId, key)
	if _, err := kmsGenerateKeyMaterial(keyId); err != nil {
		kmsKeys.Delete(keyId)
		return KMSKey{}, fmt.Errorf("generate material for %s: %w", alias, err)
	}
	kmsPutKeyPolicy(keyId, policy)
	kmsAliases.Put(alias, keyId)
	kmsAliasNames.Put(alias, alias)
	return key, nil
}

// kmsAWSManagedKeyServiceNames are the names an AWS managed key's policy
// gives its service.
var kmsAWSManagedKeyServiceNames = map[string]string{
	"elasticfilesystem": "EFS",
	"rds":               "RDS",
	"s3":                "S3",
	"ssm":               "SSM",
}

// kmsAWSManagedKeyPolicyJSON is the key policy of the AWS managed key for
// service: every principal of the account may use the key through the service
// (kms:CallerAccount and kms:ViaService, the statement kms-conditions.md.gz
// quotes from aws/ebs), and the account may view the key and its policy but
// neither use it directly nor manage it (kms-concepts.md.gz).
func kmsAWSManagedKeyPolicyJSON(service string) (string, error) {
	name, ok := kmsAWSManagedKeyServiceNames[service]
	if !ok {
		return "", fmt.Errorf("no AWS managed key policy for service %q", service)
	}
	viaService, ok := kmsViaServiceEndpoint(service + ".amazonaws.com")
	if !ok {
		return "", fmt.Errorf("service %q has no kms:ViaService endpoint", service)
	}
	account := awsAccountID()
	policy := map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			{
				"Sid":       "Allow access through " + name + " for all principals in the account that are authorized to use " + name,
				"Effect":    "Allow",
				"Principal": map[string]any{"AWS": "*"},
				"Condition": map[string]any{"StringEquals": map[string]string{
					"kms:CallerAccount": account,
					"kms:ViaService":    viaService,
				}},
				"Action": []string{"kms:Encrypt", "kms:Decrypt", "kms:ReEncrypt*", "kms:GenerateDataKey*",
					"kms:CreateGrant", "kms:DescribeKey"},
				"Resource": "*",
			},
			{
				"Sid":       "Allow direct access to key metadata to the account",
				"Effect":    "Allow",
				"Principal": map[string]any{"AWS": awsARNOf("iam", "", account, "root")},
				"Action":    []string{"kms:Describe*", "kms:Get*", "kms:List*"},
				"Resource":  "*",
			},
		},
	}
	b, err := json.Marshal(policy)
	return string(b), err
}
