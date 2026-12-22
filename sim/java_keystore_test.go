package sim

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509/pkix"
	"os"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/simca"
)

// A PKCS #12 keystore keytool wrote under the JDK's password takes the
// workload roots with a MAC the same password opens, and a keystore whose
// MAC that password does not open is refused, not rewritten.
func TestPKCS12KeystoreKeepsAMACTheJDKsPasswordOpens(t *testing.T) {
	store, err := os.ReadFile("testdata/keystore/changeit.p12")
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root, err := simca.SelfSign(simca.AuthorityTemplate(pkix.Name{CommonName: "keystore test"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)), key)
	if err != nil {
		t.Fatal(err)
	}
	once, err := addKeystoreRoots(store, []byte(root.PEM()))
	if err != nil {
		t.Fatalf("keytool's keystore: %v", err)
	}
	if _, err := addKeystoreRoots(once, []byte(root.PEM())); err != nil {
		t.Fatalf("the rewritten keystore's MAC: %v", err)
	}
	tampered := append([]byte(nil), store...)
	tampered[len(tampered)/2]++
	if _, err := addKeystoreRoots(tampered, []byte(root.PEM())); err == nil {
		t.Fatal("a keystore changed after its MAC was rewritten")
	}
}
