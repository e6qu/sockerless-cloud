package simkms

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/emmansun/gmsm/sm2"
	"github.com/emmansun/gmsm/smx509"
)

// Curve names an elliptic curve a cloud key service offers.
type Curve string

const (
	P256      Curve = "P-256"
	P384      Curve = "P-384"
	P521      Curve = "P-521"
	Secp256k1 Curve = "secp256k1"
	// SM2 is the OSCCA curve sm2p256v1 (GM/T 0003).
	SM2 Curve = "SM2"
)

// Elliptic returns the curve's arithmetic, or nil for an unknown curve.
func (c Curve) Elliptic() elliptic.Curve {
	switch c {
	case P256:
		return elliptic.P256()
	case P384:
		return elliptic.P384()
	case P521:
		return elliptic.P521()
	case Secp256k1:
		return secp256k1.S256()
	case SM2:
		return sm2.P256()
	}
	return nil
}

// CoordinateSize is the length in bytes of one coordinate or scalar on c.
func (c Curve) CoordinateSize() int {
	curve := c.Elliptic()
	if curve == nil {
		return 0
	}
	return (curve.Params().BitSize + 7) / 8
}

// CurveOf names the curve a public key lies on.
func CurveOf(pub *ecdsa.PublicKey) (Curve, bool) {
	if pub == nil || pub.Curve == nil {
		return "", false
	}
	switch pub.Curve.Params().Name {
	case "P-256":
		return P256, true
	case "P-384":
		return P384, true
	case "P-521":
		return P521, true
	case secp256k1.S256().Params().Name:
		return Secp256k1, true
	case sm2.P256().Params().Name:
		return SM2, true
	}
	return "", false
}

// GenerateECKey returns a fresh key pair on c.
func GenerateECKey(c Curve) (*ecdsa.PrivateKey, error) {
	switch c {
	case SM2:
		key, err := sm2.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("generate SM2 key: %w", err)
		}
		return &key.PrivateKey, nil
	case Secp256k1:
		key, err := secp256k1.GeneratePrivateKey()
		if err != nil {
			return nil, fmt.Errorf("generate secp256k1 key: %w", err)
		}
		return key.ToECDSA(), nil
	}
	curve := c.Elliptic()
	if curve == nil {
		return nil, fmt.Errorf("unknown curve %q", c)
	}
	return ecdsa.GenerateKey(curve, rand.Reader)
}

// UncompressedPoint encodes pub as 0x04 || X || Y with fixed-width coordinates.
func UncompressedPoint(pub *ecdsa.PublicKey) ([]byte, error) {
	c, ok := CurveOf(pub)
	if !ok {
		return nil, errors.New("public key on an unknown curve")
	}
	size := c.CoordinateSize()
	out := make([]byte, 1+2*size)
	out[0] = 4
	pub.X.FillBytes(out[1 : 1+size])
	pub.Y.FillBytes(out[1+size:])
	return out, nil
}

var (
	oidPublicKeyECDSA = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
	oidSecp256k1      = asn1.ObjectIdentifier{1, 3, 132, 0, 10}
)

type pkcs8Info struct {
	Version    int
	Algorithm  algorithmIdentifier
	PrivateKey []byte
}

type algorithmIdentifier struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

// ecPrivateKey is RFC 5915's ECPrivateKey without the curve, which the
// enclosing PKCS #8 algorithm identifier names.
type ecPrivateKey struct {
	Version    int
	PrivateKey []byte
	PublicKey  asn1.BitString `asn1:"optional,explicit,tag:1"`
}

type subjectPublicKeyInfo struct {
	Algorithm algorithmIdentifier
	PublicKey asn1.BitString
}

func secp256k1Algorithm() (algorithmIdentifier, error) {
	params, err := asn1.Marshal(oidSecp256k1)
	if err != nil {
		return algorithmIdentifier{}, err
	}
	return algorithmIdentifier{Algorithm: oidPublicKeyECDSA, Parameters: asn1.RawValue{FullBytes: params}}, nil
}

// MarshalPrivateKey encodes key as PKCS #8 PrivateKeyInfo. It takes what
// crypto/x509 does, plus EC keys on secp256k1 and SM2.
func MarshalPrivateKey(key any) ([]byte, error) {
	k, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return smx509.MarshalPKCS8PrivateKey(key)
	}
	c, known := CurveOf(&k.PublicKey)
	switch {
	case !known:
		return nil, errors.New("private key on an unknown curve")
	case c == SM2:
		sm2Key, err := new(sm2.PrivateKey).FromECPrivateKey(k)
		if err != nil {
			return nil, err
		}
		return smx509.MarshalPKCS8PrivateKey(sm2Key)
	case c != Secp256k1:
		return x509.MarshalPKCS8PrivateKey(k)
	}
	point, err := UncompressedPoint(&k.PublicKey)
	if err != nil {
		return nil, err
	}
	scalar := make([]byte, Secp256k1.CoordinateSize())
	k.D.FillBytes(scalar)
	inner, err := asn1.Marshal(ecPrivateKey{
		Version:    1,
		PrivateKey: scalar,
		PublicKey:  asn1.BitString{Bytes: point, BitLength: 8 * len(point)},
	})
	if err != nil {
		return nil, err
	}
	alg, err := secp256k1Algorithm()
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(pkcs8Info{Algorithm: alg, PrivateKey: inner})
}

// ParsePrivateKey decodes a PKCS #8 PrivateKeyInfo MarshalPrivateKey wrote. An
// EC key comes back as *ecdsa.PrivateKey whatever its curve.
func ParsePrivateKey(der []byte) (any, error) {
	if curve, ok := ecNamedCurve(der, true); ok && curve == Secp256k1 {
		var info pkcs8Info
		if _, err := asn1.Unmarshal(der, &info); err != nil {
			return nil, err
		}
		var inner ecPrivateKey
		if _, err := asn1.Unmarshal(info.PrivateKey, &inner); err != nil {
			return nil, fmt.Errorf("parse secp256k1 private key: %w", err)
		}
		priv := secp256k1.PrivKeyFromBytes(inner.PrivateKey)
		return priv.ToECDSA(), nil
	}
	key, err := smx509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	if k, ok := key.(*sm2.PrivateKey); ok {
		return &k.PrivateKey, nil
	}
	return key, nil
}

// MarshalPublicKey encodes pub as an X.509 SubjectPublicKeyInfo. It takes what
// crypto/x509 does, plus EC keys on secp256k1 and SM2.
func MarshalPublicKey(pub any) ([]byte, error) {
	k, ok := pub.(*ecdsa.PublicKey)
	if !ok {
		return smx509.MarshalPKIXPublicKey(pub)
	}
	c, known := CurveOf(k)
	switch {
	case !known:
		return nil, errors.New("public key on an unknown curve")
	case c != Secp256k1:
		return smx509.MarshalPKIXPublicKey(k)
	}
	point, err := UncompressedPoint(k)
	if err != nil {
		return nil, err
	}
	alg, err := secp256k1Algorithm()
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(subjectPublicKeyInfo{
		Algorithm: alg,
		PublicKey: asn1.BitString{Bytes: point, BitLength: 8 * len(point)},
	})
}

// ParsePublicKey decodes an X.509 SubjectPublicKeyInfo.
func ParsePublicKey(der []byte) (any, error) {
	if curve, ok := ecNamedCurve(der, false); ok && curve == Secp256k1 {
		var info subjectPublicKeyInfo
		if _, err := asn1.Unmarshal(der, &info); err != nil {
			return nil, err
		}
		pub, err := secp256k1.ParsePubKey(info.PublicKey.RightAlign())
		if err != nil {
			return nil, fmt.Errorf("parse secp256k1 public key: %w", err)
		}
		return pub.ToECDSA(), nil
	}
	return smx509.ParsePKIXPublicKey(der)
}

// ecNamedCurve reads the named curve of an id-ecPublicKey key in a PKCS #8 or
// SubjectPublicKeyInfo structure.
func ecNamedCurve(der []byte, private bool) (Curve, bool) {
	var alg algorithmIdentifier
	if private {
		var info pkcs8Info
		if _, err := asn1.Unmarshal(der, &info); err != nil {
			return "", false
		}
		alg = info.Algorithm
	} else {
		var info subjectPublicKeyInfo
		if _, err := asn1.Unmarshal(der, &info); err != nil {
			return "", false
		}
		alg = info.Algorithm
	}
	if !alg.Algorithm.Equal(oidPublicKeyECDSA) {
		return "", false
	}
	var named asn1.ObjectIdentifier
	if _, err := asn1.Unmarshal(alg.Parameters.FullBytes, &named); err != nil {
		return "", false
	}
	if named.Equal(oidSecp256k1) {
		return Secp256k1, true
	}
	return "", false
}

// ECPublicKeyFromCoordinates rebuilds a public key from its affine
// coordinates, refusing a point that is not on c.
func ECPublicKeyFromCoordinates(c Curve, x, y []byte) (*ecdsa.PublicKey, error) {
	size := c.CoordinateSize()
	if size == 0 {
		return nil, fmt.Errorf("unknown curve %q", c)
	}
	if len(x) > size || len(y) > size {
		return nil, fmt.Errorf("coordinate is longer than %s's %d bytes", c, size)
	}
	point := make([]byte, 1+2*size)
	point[0] = 4
	copy(point[1+size-len(x):1+size], x)
	copy(point[1+2*size-len(y):], y)
	switch c {
	case Secp256k1:
		pub, err := secp256k1.ParsePubKey(point)
		if err != nil {
			return nil, fmt.Errorf("point is not on %s: %w", c, err)
		}
		return pub.ToECDSA(), nil
	case SM2:
		return sm2.NewPublicKey(point)
	}
	return ecdsa.ParseUncompressedPublicKey(c.Elliptic(), point)
}

// ECPrivateKeyFromScalar rebuilds a private key from its scalar on c.
func ECPrivateKeyFromScalar(c Curve, d []byte) (*ecdsa.PrivateKey, error) {
	size := c.CoordinateSize()
	if size == 0 {
		return nil, fmt.Errorf("unknown curve %q", c)
	}
	if len(d) > size {
		return nil, fmt.Errorf("scalar is longer than %s's %d bytes", c, size)
	}
	scalar := make([]byte, size)
	copy(scalar[size-len(d):], d)
	switch c {
	case Secp256k1:
		var k secp256k1.ModNScalar
		if overflow := k.SetByteSlice(scalar); overflow || k.IsZero() {
			return nil, fmt.Errorf("scalar is out of range for %s", c)
		}
		return secp256k1.NewPrivateKey(&k).ToECDSA(), nil
	case SM2:
		key, err := sm2.NewPrivateKey(scalar)
		if err != nil {
			return nil, err
		}
		return &key.PrivateKey, nil
	}
	return ecdsa.ParseRawPrivateKey(c.Elliptic(), scalar)
}

func secp256k1ECDH(key *ecdsa.PrivateKey, peer *ecdsa.PublicKey) ([]byte, error) {
	point, err := UncompressedPoint(peer)
	if err != nil {
		return nil, err
	}
	pub, err := secp256k1.ParsePubKey(point)
	if err != nil {
		return nil, fmt.Errorf("peer public key is not on secp256k1: %w", err)
	}
	scalar := make([]byte, Secp256k1.CoordinateSize())
	key.D.FillBytes(scalar)
	return secp256k1.GenerateSharedSecret(secp256k1.PrivKeyFromBytes(scalar), pub), nil
}
