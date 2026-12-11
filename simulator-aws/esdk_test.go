package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestESDKMessageRoundTrip(t *testing.T) {
	dataKey := bytes.Repeat([]byte{7}, esdkDataKeyBytes)
	context := map[string]string{"PARAMETER_ARN": "arn:aws:ssm:us-east-1:123456789012:parameter/p", "a": "b"}
	edk := esdkDataKey{ProviderID: esdkKMSProvider, ProviderInfo: "arn:aws:kms:us-east-1:123456789012:key/k", Ciphertext: []byte("wrapped")}
	for _, size := range []int{0, 9, esdkFrameLength, esdkFrameLength + 1, 2*esdkFrameLength + 17} {
		plaintext := []byte(strings.Repeat("p", size))
		message, err := esdkEncrypt(plaintext, context, dataKey, edk)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(message, []byte{0x01, 0x80, 0x01, 0x78}) {
			t.Fatalf("message starts % x, want version 1, type 80, algorithm 01 78", message[:4])
		}
		m, err := esdkParse(message)
		if err != nil {
			t.Fatalf("%d bytes: parse: %v", size, err)
		}
		if len(m.DataKeys) != 1 || m.DataKeys[0].ProviderInfo != edk.ProviderInfo || m.Context["PARAMETER_ARN"] != context["PARAMETER_ARN"] {
			t.Fatalf("%d bytes: header %+v", size, m)
		}
		opened, err := esdkDecrypt(m, dataKey)
		if err != nil || !bytes.Equal(opened, plaintext) {
			t.Fatalf("%d bytes: decrypt = %d bytes, %v", size, len(opened), err)
		}

		tampered := bytes.Clone(message)
		tampered[len(tampered)-1] ^= 1
		if m, err := esdkParse(tampered); err == nil {
			if _, err := esdkDecrypt(m, dataKey); err == nil {
				t.Fatalf("%d bytes: a tampered body decrypted", size)
			}
		}
	}
	m, _ := esdkParse(mustESDK(t, []byte("x"), context, dataKey, edk))
	if _, err := esdkDecrypt(m, bytes.Repeat([]byte{8}, esdkDataKeyBytes)); err == nil {
		t.Fatal("another data key authenticated the header")
	}
}

func mustESDK(t *testing.T, plaintext []byte, context map[string]string, dataKey []byte, edk esdkDataKey) []byte {
	t.Helper()
	message, err := esdkEncrypt(plaintext, context, dataKey, edk)
	if err != nil {
		t.Fatal(err)
	}
	return message
}
