package azure_sdk_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"math/big"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kvKeysClient(t *testing.T, vault string) *azkeys.Client {
	t.Helper()
	client, err := azkeys.NewClient(kvVaultURL(vault), &clientCredential{},
		&azkeys.ClientOptions{ClientOptions: kvClientOptions(), DisableChallengeResourceVerification: true})
	require.NoError(t, err)
	return client
}

// TestKeyVault_SDK_ECKeysSignAndVerify signs with an EC key on each
// JsonWebKeyCurveName and checks the JWS signature r || s offline against the
// key's JWK, whose coordinates span the curve's full field size.
func TestKeyVault_SDK_ECKeysSignAndVerify(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-ec-keys"
	createKVViaARM(t, "kv-sdk-ec-keys-rg", vault)
	client := kvKeysClient(t, vault)

	for _, tc := range []struct {
		name  string
		curve azkeys.CurveName
		alg   azkeys.SignatureAlgorithm
		size  int
		hash  crypto.Hash
	}{
		{"p256", azkeys.CurveNameP256, azkeys.SignatureAlgorithmES256, 32, crypto.SHA256},
		{"p384", azkeys.CurveNameP384, azkeys.SignatureAlgorithmES384, 48, crypto.SHA384},
		{"p521", azkeys.CurveNameP521, azkeys.SignatureAlgorithmES512, 66, crypto.SHA512},
		{"p256k", azkeys.CurveNameP256K, azkeys.SignatureAlgorithmES256K, 32, crypto.SHA256},
	} {
		created, err := client.CreateKey(ctx, "ec-"+tc.name, azkeys.CreateKeyParameters{
			Kty: keyTypePtr(azkeys.KeyTypeEC), Curve: &tc.curve}, nil)
		require.NoError(t, err, tc.name)
		jwk := created.Key
		require.Equal(t, tc.curve, *jwk.Crv)
		require.Len(t, jwk.X, tc.size, "%s: x spans the field", tc.name)
		require.Len(t, jwk.Y, tc.size, "%s: y spans the field", tc.name)

		h := tc.hash.New()
		h.Write([]byte("signed by " + tc.name))
		digest := h.Sum(nil)
		signed, err := client.Sign(ctx, "ec-"+tc.name, jwk.KID.Version(),
			azkeys.SignParameters{Algorithm: &tc.alg, Value: digest}, nil)
		require.NoError(t, err, tc.name)
		require.Len(t, signed.Result, 2*tc.size, "%s: a JWS ECDSA signature is r || s", tc.name)
		r := new(big.Int).SetBytes(signed.Result[:tc.size])
		s := new(big.Int).SetBytes(signed.Result[tc.size:])
		if tc.curve == azkeys.CurveNameP256K {
			point, err := secp256k1.ParsePubKey(append(append([]byte{4}, jwk.X...), jwk.Y...))
			require.NoError(t, err)
			var rs, ss secp256k1.ModNScalar
			rs.SetByteSlice(signed.Result[:tc.size])
			ss.SetByteSlice(signed.Result[tc.size:])
			assert.True(t, secpecdsa.NewSignature(&rs, &ss).Verify(digest, point), tc.name)
		} else {
			curve := map[azkeys.CurveName]elliptic.Curve{azkeys.CurveNameP256: elliptic.P256(),
				azkeys.CurveNameP384: elliptic.P384(), azkeys.CurveNameP521: elliptic.P521()}[tc.curve]
			pub := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(jwk.X), Y: new(big.Int).SetBytes(jwk.Y)}
			assert.True(t, ecdsa.Verify(pub, digest, r, s), tc.name)
		}

		verified, err := client.Verify(ctx, "ec-"+tc.name, jwk.KID.Version(),
			azkeys.VerifyParameters{Algorithm: &tc.alg, Digest: digest, Signature: signed.Result}, nil)
		require.NoError(t, err)
		assert.True(t, *verified.Value, tc.name)
		tampered := append([]byte(nil), digest...)
		tampered[0] ^= 1
		verified, err = client.Verify(ctx, "ec-"+tc.name, jwk.KID.Version(),
			azkeys.VerifyParameters{Algorithm: &tc.alg, Digest: tampered, Signature: signed.Result}, nil)
		require.NoError(t, err)
		assert.False(t, *verified.Value, tc.name)
	}

	wrong := azkeys.SignatureAlgorithmES384
	sum := sha256.Sum256([]byte("wrong algorithm"))
	_, err := client.Sign(ctx, "ec-p256", "", azkeys.SignParameters{Algorithm: &wrong, Value: sum[:]}, nil)
	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, "BadParameter", respErr.ErrorCode)
}

// TestKeyVault_SDK_ImportECKeySigns imports an EC private key as a JWK and
// signs with it; the signature verifies under the importer's public key.
func TestKeyVault_SDK_ImportECKeySigns(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-ec-import"
	createKVViaARM(t, "kv-sdk-ec-import-rg", vault)
	client := kvKeysClient(t, vault)

	local, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	curve := azkeys.CurveNameP384
	field := func(v *big.Int) []byte { return v.FillBytes(make([]byte, 48)) }
	imported, err := client.ImportKey(ctx, "imported-ec", azkeys.ImportKeyParameters{Key: &azkeys.JSONWebKey{
		Kty: keyTypePtr(azkeys.KeyTypeEC), Crv: &curve,
		X: field(local.X), Y: field(local.Y), D: field(local.D),
	}}, nil)
	require.NoError(t, err)
	assert.Nil(t, imported.Key.D, "Key Vault never returns the private key")

	alg := azkeys.SignatureAlgorithmES384
	digest := sha512.Sum384([]byte("signed by an imported key"))
	signed, err := client.Sign(ctx, "imported-ec", imported.Key.KID.Version(),
		azkeys.SignParameters{Algorithm: &alg, Value: digest[:]}, nil)
	require.NoError(t, err)
	assert.True(t, ecdsa.Verify(&local.PublicKey, digest[:],
		new(big.Int).SetBytes(signed.Result[:48]), new(big.Int).SetBytes(signed.Result[48:])))

	other, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	_, err = client.ImportKey(ctx, "mismatched-ec", azkeys.ImportKeyParameters{Key: &azkeys.JSONWebKey{
		Kty: keyTypePtr(azkeys.KeyTypeEC), Crv: &curve,
		X: field(local.X), Y: field(local.Y), D: field(other.D),
	}}, nil)
	var respErr *azcore.ResponseError
	require.ErrorAs(t, err, &respErr)
}

// TestKeyVault_SDK_PSSSaltIsTheHashLength signs with PS256 and verifies offline
// with the salt length RFC 7518 section 3.5 fixes: the hash's output size.
func TestKeyVault_SDK_PSSSaltIsTheHashLength(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-pss"
	createKVViaARM(t, "kv-sdk-pss-rg", vault)
	client := kvKeysClient(t, vault)

	created, err := client.CreateKey(ctx, "pss", azkeys.CreateKeyParameters{Kty: keyTypePtr(azkeys.KeyTypeRSA)}, nil)
	require.NoError(t, err)
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(created.Key.N), E: int(new(big.Int).SetBytes(created.Key.E).Int64())}
	alg := azkeys.SignatureAlgorithmPS256
	digest := sha256.Sum256([]byte("pss"))
	signed, err := client.Sign(ctx, "pss", created.Key.KID.Version(),
		azkeys.SignParameters{Algorithm: &alg, Value: digest[:]}, nil)
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, digest[:], signed.Result,
		&rsa.PSSOptions{SaltLength: sha256.Size, Hash: crypto.SHA256}))
}
