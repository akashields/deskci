package tlscfg

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

func makeSelfSigned(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "*.corp.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"*.corp.local", "localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

func TestLoadDisabled(t *testing.T) {
	cfg, err := (Options{}).Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil tls.Config when disabled")
	}
}

func TestLoadPEM(t *testing.T) {
	cert, key := makeSelfSigned(t)
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}

	tlsCfg, err := (Options{CertFile: certFile, KeyFile: keyFile}).Load()
	if err != nil {
		t.Fatalf("Load PEM failed: %v", err)
	}
	if tlsCfg == nil || len(tlsCfg.Certificates) != 1 {
		t.Fatalf("expected 1 loaded PEM certificate")
	}
}

func TestLoadPFX(t *testing.T) {
	cert, key := makeSelfSigned(t)
	pfxBytes, err := pkcs12.Modern.Encode(key, cert, nil, "test-pass")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pfxFile := filepath.Join(dir, "wildcard.pfx")
	if err := os.WriteFile(pfxFile, pfxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Test explicit PFXFile
	tlsCfg, err := (Options{PFXFile: pfxFile, PFXPassword: "test-pass"}).Load()
	if err != nil {
		t.Fatalf("Load PFX failed: %v", err)
	}
	if tlsCfg == nil || len(tlsCfg.Certificates) != 1 {
		t.Fatalf("expected 1 loaded PFX certificate")
	}

	// Test .pfx passed via CertFile without KeyFile
	tlsCfg2, err := (Options{CertFile: pfxFile, PFXPassword: "test-pass"}).Load()
	if err != nil || tlsCfg2 == nil {
		t.Fatalf("Load PFX via CertFile failed: %v", err)
	}
}
