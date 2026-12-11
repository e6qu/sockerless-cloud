package main

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
)

// Parameter Store keeps a SecureString value only as ciphertext under its AWS
// KMS key, bound to the encryption context PARAMETER_ARN
// (ssm-securestring-kms.md.gz). A standard parameter's value is an AWS KMS
// Encrypt ciphertext blob; an advanced parameter's is an AWS Encryption SDK
// message over a data key AWS KMS generated. A read answers the ciphertext,
// base64-encoded, unless it asks WithDecryption.

const ssmDefaultKeyAlias = "alias/aws/ssm"

func ssmEncryptionContext(p SSMParameter) map[string]string {
	return map[string]string{"PARAMETER_ARN": p.ARN}
}

// ssmSecureStringKey resolves a SecureString's key: the AWS managed key
// aws/ssm when the request names none, else the symmetric encryption key it
// names.
func ssmSecureStringKey(ref string) (keyId string, key KMSKey, code, message string) {
	if ref == "" || ref == ssmDefaultKeyAlias || strings.HasSuffix(ref, ":"+ssmDefaultKeyAlias) {
		managed, err := kmsAWSManagedKey("ssm")
		if err != nil {
			return "", KMSKey{}, "InternalServerError", err.Error()
		}
		ref = managed.KeyId
	}
	keyId, key, reqErr := kmsEncryptionKey(ref, kmsSymmetricAlgorithm)
	if reqErr != nil {
		return "", KMSKey{}, "InvalidKeyId", reqErr.Message
	}
	return keyId, key, "", ""
}

// ssmSealSecureString replaces a SecureString's plaintext value with its
// ciphertext under the parameter's key, in the form its tier takes.
func ssmSealSecureString(p *SSMParameter) (code, message string) {
	if p.Type != "SecureString" {
		return "", ""
	}
	keyId, key, code, message := ssmSecureStringKey(p.KeyId)
	if code != "" {
		return code, message
	}
	context := ssmEncryptionContext(*p)
	var sealed []byte
	if p.Tier == ssmTierAdvanced {
		dataKey := make([]byte, esdkDataKeyBytes)
		if _, err := rand.Read(dataKey); err != nil {
			return "InternalServerError", err.Error()
		}
		wrapped, reqErr := kmsEncryptUnder(keyId, key, kmsSymmetricAlgorithm, dataKey, context)
		if reqErr != nil {
			return "InvalidKeyId", reqErr.Message
		}
		var err error
		sealed, err = esdkEncrypt([]byte(p.Value), context, dataKey,
			esdkDataKey{ProviderID: esdkKMSProvider, ProviderInfo: kmsKeyArn(keyId), Ciphertext: wrapped})
		if err != nil {
			return "InternalServerError", err.Error()
		}
	} else {
		blob, reqErr := kmsEncryptUnder(keyId, key, kmsSymmetricAlgorithm, []byte(p.Value), context)
		if reqErr != nil {
			return "InvalidKeyId", reqErr.Message
		}
		sealed = blob
	}
	p.Value = base64.StdEncoding.EncodeToString(sealed)
	return "", ""
}

// ssmOpenSecureString answers a SecureString's plaintext value, decrypted
// through AWS KMS under the encryption context it was sealed with.
func ssmOpenSecureString(p SSMParameter) (value, code, message string) {
	sealed, err := base64.StdEncoding.DecodeString(p.Value)
	if err != nil {
		return "", "InternalServerError", "The parameter's ciphertext is not base64."
	}
	context := ssmEncryptionContext(p)
	if p.Tier != ssmTierAdvanced {
		opened, reqErr := kmsDecryptCiphertext("", kmsSymmetricAlgorithm, sealed, context)
		if reqErr != nil {
			return "", "InvalidKeyId", reqErr.Message
		}
		return string(opened.Plaintext), "", ""
	}
	m, err := esdkParse(sealed)
	if err != nil || len(m.DataKeys) == 0 || m.Context["PARAMETER_ARN"] != p.ARN {
		return "", "InternalServerError", "The parameter's ciphertext is not an encrypted message for this parameter."
	}
	edk := m.DataKeys[0]
	opened, reqErr := kmsDecryptCiphertext(edk.ProviderInfo, kmsSymmetricAlgorithm, edk.Ciphertext, m.Context)
	if reqErr != nil {
		return "", "InvalidKeyId", reqErr.Message
	}
	plaintext, err := esdkDecrypt(m, opened.Plaintext)
	if err != nil {
		return "", "InternalServerError", err.Error()
	}
	return string(plaintext), "", ""
}

// ssmReadValue answers the value a read reports: a SecureString's ciphertext,
// or its plaintext when the read asks WithDecryption.
func ssmReadValue(p SSMParameter, withDecryption bool) (SSMParameter, string, string) {
	if p.Type != "SecureString" || !withDecryption {
		return p, "", ""
	}
	value, code, message := ssmOpenSecureString(p)
	p.Value = value
	return p, code, message
}
