package main

import (
	"bytes"
	"compress/zlib"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
)

// EC2EndorsementKeys are the PKIX public halves of an instance's NitroTPM
// endorsement keys; the private halves never leave the TPM.
type EC2EndorsementKeys struct {
	InstanceId string
	RSA2048    []byte
	ECCP384    []byte
}

var ec2EndorsementKeys sim.Store[EC2EndorsementKeys]

const (
	ec2EkPubRSA2048 = "rsa-2048"
	ec2EkPubECCP384 = "ecc-sec-p384"
	ec2EkPubDER     = "der"
	ec2EkPubTPMT    = "tpmt"
)

func ec2CreateEndorsementKeys(instanceID string) error {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate the NitroTPM RSA endorsement key: %w", err)
	}
	eccKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate the NitroTPM ECC endorsement key: %w", err)
	}
	keys := EC2EndorsementKeys{InstanceId: instanceID}
	if keys.RSA2048, err = x509.MarshalPKIXPublicKey(&rsaKey.PublicKey); err != nil {
		return err
	}
	if keys.ECCP384, err = x509.MarshalPKIXPublicKey(&eccKey.PublicKey); err != nil {
		return err
	}
	ec2EndorsementKeys.Put(instanceID, keys)
	return nil
}

func ec2MustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// The RSA template is the one the documented tpmt example decodes to, TCG EK
// template L-1. The ECC P-384 template follows TCG template H-4.
var ec2EKPolicyASHA256 = ec2MustHex("837197674484B3F81A90CC8D46A5D724FD52D76E06520B64F2A1DA1B331469AA")

var ec2EKPolicyBSHA384 = ec2MustHex("B26E7D28D11A50BC53D882BCF5FD3A1A074148BB35D3B4E4CB1C0AD9BDE419CACB47BA09699646150F9FC000F3F80E12")

const (
	tpmAlgRSA      = 0x0001
	tpmAlgSHA256   = 0x000b
	tpmAlgSHA384   = 0x000c
	tpmAlgAES      = 0x0006
	tpmAlgCFB      = 0x0043
	tpmAlgNull     = 0x0010
	tpmAlgECC      = 0x0023
	tpmECCNISTP384 = 0x0004
)

func tpm2B(b []byte, data []byte) []byte {
	return append(binary.BigEndian.AppendUint16(b, uint16(len(data))), data...)
}

func tpmU16(b []byte, v ...uint16) []byte {
	for _, x := range v {
		b = binary.BigEndian.AppendUint16(b, x)
	}
	return b
}

// ec2TPMTPublic encodes the endorsement key as the TPM 2.0 TPMT_PUBLIC
// structure.
func ec2TPMTPublic(pub any) ([]byte, error) {
	var b []byte
	switch k := pub.(type) {
	case *rsa.PublicKey:
		if k.E != 65537 {
			return nil, fmt.Errorf("endorsement key exponent %d is not the TPM default", k.E)
		}
		b = tpmU16(b, tpmAlgRSA, tpmAlgSHA256)
		b = binary.BigEndian.AppendUint32(b, 0x000300b2)
		b = tpm2B(b, ec2EKPolicyASHA256)
		b = tpmU16(b, tpmAlgAES, 128, tpmAlgCFB, tpmAlgNull, 2048)
		b = binary.BigEndian.AppendUint32(b, 0)
		b = tpm2B(b, k.N.FillBytes(make([]byte, 256)))
	case *ecdsa.PublicKey:
		point, err := k.Bytes()
		if err != nil {
			return nil, err
		}
		size := (len(point) - 1) / 2
		b = tpmU16(b, tpmAlgECC, tpmAlgSHA384)
		b = binary.BigEndian.AppendUint32(b, 0x000300f2)
		b = tpm2B(b, ec2EKPolicyBSHA384)
		b = tpmU16(b, tpmAlgAES, 256, tpmAlgCFB, tpmAlgNull, tpmECCNISTP384, tpmAlgNull)
		b = tpm2B(b, point[1:1+size])
		b = tpm2B(b, point[1+size:])
	default:
		return nil, fmt.Errorf("unsupported endorsement key type %T", pub)
	}
	return b, nil
}

func handleGetInstanceTpmEkPub(w http.ResponseWriter, r *http.Request) {
	instanceID := r.FormValue("InstanceId")
	keyType := r.FormValue("KeyType")
	keyFormat := r.FormValue("KeyFormat")
	for _, p := range []struct{ name, value string }{{"InstanceId", instanceID}, {"KeyType", keyType}, {"KeyFormat", keyFormat}} {
		if p.value == "" {
			ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter "+p.name, http.StatusBadRequest)
			return
		}
	}
	if keyType != ec2EkPubRSA2048 && keyType != ec2EkPubECCP384 {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter KeyType is invalid. Valid values: rsa-2048, ecc-sec-p384", keyType), http.StatusBadRequest)
		return
	}
	if keyFormat != ec2EkPubDER && keyFormat != ec2EkPubTPMT {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter KeyFormat is invalid. Valid values: der, tpmt", keyFormat), http.StatusBadRequest)
		return
	}
	if _, ok := ec2RequireInstance(w, instanceID); !ok {
		return
	}
	keys, ok := ec2EndorsementKeys.Get(instanceID)
	if !ok {
		ec2ErrorXML(w, "InstanceTpmEkPubNotFound", "The public Trusted Platform Module (TPM) Endorsement Key (EK) cannot be found.", http.StatusBadRequest)
		return
	}
	der := keys.RSA2048
	if keyType == ec2EkPubECCP384 {
		der = keys.ECCP384
	}
	value := der
	if keyFormat == ec2EkPubTPMT {
		pub, err := x509.ParsePKIXPublicKey(der)
		if err == nil {
			value, err = ec2TPMTPublic(pub)
		}
		if err != nil {
			ec2ErrorXML(w, "InternalError", "An internal error has occurred", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetInstanceTpmEkPubResponse %s><requestId>%s</requestId><instanceId>%s</instanceId><keyType>%s</keyType><keyFormat>%s</keyFormat><keyValue>%s</keyValue></GetInstanceTpmEkPubResponse>`,
		ec2Xmlns(), sim.NewUUID(), instanceID, keyType, keyFormat, base64.StdEncoding.EncodeToString(value))
}

// ec2EmptyUEFIVariableStore is the store of an instance whose AMI carries no
// UEFI data: no variables, zlib-compressed and base64-encoded.
func ec2EmptyUEFIVariableStore() string {
	var b bytes.Buffer
	zw := zlib.NewWriter(&b)
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func handleGetInstanceUefiData(w http.ResponseWriter, r *http.Request) {
	instanceID := r.FormValue("InstanceId")
	if instanceID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter InstanceId", http.StatusBadRequest)
		return
	}
	inst, ok := ec2RequireInstance(w, instanceID)
	if !ok {
		return
	}
	if inst.CurrentInstanceBootMode != ec2BootModeUEFI {
		ec2ErrorXML(w, "UnsupportedOperation", fmt.Sprintf("The instance '%s' does not boot in UEFI mode and has no UEFI variable store.", instanceID), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetInstanceUefiDataResponse %s><requestId>%s</requestId><instanceId>%s</instanceId><uefiData>%s</uefiData></GetInstanceUefiDataResponse>`,
		ec2Xmlns(), sim.NewUUID(), instanceID, inst.UefiData)
}
