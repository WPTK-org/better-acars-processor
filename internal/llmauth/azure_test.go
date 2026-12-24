package llmauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// slowPFX writes a PFX file whose password check is made to take far longer
// than a fetch is given.
func slowPFX(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "made up"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	// Its MAC is the older kind, whose iteration count is outside the encryption.
	data, err := pkcs12.Modern2023.Encode(key, certificate, nil, "made-up")
	if err != nil {
		t.Fatal(err)
	}
	var pfx struct {
		Version  int
		AuthSafe asn1.RawValue
		MacData  struct {
			Mac        asn1.RawValue
			MacSalt    []byte
			Iterations int
		}
	}
	if _, err = asn1.Unmarshal(data, &pfx); err != nil {
		t.Fatal(err)
	}
	pfx.MacData.Iterations = 3_000_000
	if data, err = asn1.Marshal(pfx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "slow.pfx")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAzureCertificateDecodeIsBounded(t *testing.T) {
	path, decoding := slowPFX(t), make(chan struct{}, 1)
	// The second one does not start another decode beside the first.
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_, _, err := readCertificate(ctx, decoding, path, "made-up")
		cancel()
		if err == nil || !strings.Contains(err.Error(), "certificate file took too long") {
			t.Error(err)
		}
		// The slot is held until the decode ends.
		if len(decoding) != 1 {
			t.Error("waited for the decode")
		}
	}
	// Waits for the decode left behind.
	decoding <- struct{}{}
}
