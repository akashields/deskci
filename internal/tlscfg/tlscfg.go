package tlscfg

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"software.sslmate.com/src/go-pkcs12"
)

// Options configures optional HTTPS/TLS termination for DeskCI servers (up, server, broker).
type Options struct {
	CertFile    string // PEM certificate file (.crt/.pem), or .pfx/.p12 when KeyFile is empty
	KeyFile     string // PEM private key file (.key)
	PFXFile     string // PKCS#12 file (.pfx/.p12)
	PFXPassword string // Password for PFXFile (or .pfx/.p12 CertFile)
	Thumbprint  string // Windows Certificate Store SHA-1 thumbprint (LocalMachine\My or CurrentUser\My)
}

// Enabled reports whether any TLS certificate source is configured.
func (o Options) Enabled() bool {
	return strings.TrimSpace(o.PFXFile) != "" ||
		strings.TrimSpace(o.CertFile) != "" ||
		strings.TrimSpace(o.Thumbprint) != ""
}

// Load returns a *tls.Config when TLS options are configured, or (nil, nil) when disabled.
func (o Options) Load() (*tls.Config, error) {
	if !o.Enabled() {
		return nil, nil
	}

	pfxPath := strings.TrimSpace(o.PFXFile)
	certPath := strings.TrimSpace(o.CertFile)
	keyPath := strings.TrimSpace(o.KeyFile)
	thumb := strings.TrimSpace(o.Thumbprint)

	// Allow passing a .pfx/.p12 via CertFile when KeyFile is omitted.
	if pfxPath == "" && certPath != "" && keyPath == "" {
		ext := strings.ToLower(filepath.Ext(certPath))
		if ext == ".pfx" || ext == ".p12" {
			pfxPath = certPath
			certPath = ""
		}
	}

	var cert tls.Certificate
	var err error
	switch {
	case pfxPath != "":
		cert, err = loadPFX(pfxPath, o.PFXPassword)
	case certPath != "" || keyPath != "":
		if certPath == "" || keyPath == "" {
			return nil, fmt.Errorf("both --tls-cert and --tls-key are required for PEM certificates")
		}
		cert, err = tls.LoadX509KeyPair(certPath, keyPath)
	case thumb != "":
		cert, err = loadWindowsStoreThumbprint(thumb)
	}
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}, nil
}

// ServeHTTP serves srv over HTTPS if tlsCfg != nil, otherwise plain HTTP.
func ServeHTTP(srv *http.Server, tlsCfg *tls.Config) error {
	if tlsCfg == nil {
		return srv.ListenAndServe()
	}
	srv.TLSConfig = tlsCfg
	return srv.ListenAndServeTLS("", "")
}

func loadPFX(path, password string) (tls.Certificate, error) {
	pfxBytes, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("read PFX %s: %w", path, err)
	}
	return decodePFXBytes(pfxBytes, password, path)
}

func decodePFXBytes(pfxBytes []byte, password, source string) (tls.Certificate, error) {
	privKey, leaf, caCerts, err := pkcs12.DecodeChain(pfxBytes, password)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("decode PFX %s: %w", source, err)
	}
	chain := make([][]byte, 0, 1+len(caCerts))
	chain = append(chain, leaf.Raw)
	for _, ca := range caCerts {
		chain = append(chain, ca.Raw)
	}
	return tls.Certificate{
		Certificate: chain,
		PrivateKey:  privKey,
		Leaf:        leaf,
	}, nil
}

// loadWindowsStoreThumbprint exports the matching certificate (with private key) from
// Cert:\LocalMachine\My or Cert:\CurrentUser\My in memory as a base64 PFX using an
// ephemeral random password so no private key ever touches disk.
func loadWindowsStoreThumbprint(thumbprint string) (tls.Certificate, error) {
	if runtime.GOOS != "windows" {
		return tls.Certificate{}, fmt.Errorf("--tls-thumbprint is only supported on Windows (use --tls-pfx or --tls-cert/--tls-key on %s)", runtime.GOOS)
	}
	clean := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(thumbprint, " ", ""), ":", ""))
	if clean == "" {
		return tls.Certificate{}, fmt.Errorf("empty TLS thumbprint")
	}
	// Validate hex-only so it's safe inside the PowerShell command.
	if _, err := hex.DecodeString(clean); err != nil {
		return tls.Certificate{}, fmt.Errorf("invalid TLS thumbprint %q: must be hex", thumbprint)
	}

	pwBytes := make([]byte, 16)
	_, _ = rand.Read(pwBytes)
	pw := hex.EncodeToString(pwBytes)

	ps := fmt.Sprintf(`$ErrorActionPreference = 'Stop'; `+
		`$c = Get-ChildItem Cert:\LocalMachine\My\%s, Cert:\CurrentUser\My\%s -ErrorAction SilentlyContinue | Select-Object -First 1; `+
		`if (-not $c) { throw 'Certificate with thumbprint %s not found in LocalMachine\My or CurrentUser\My' }; `+
		`$sec = ConvertTo-SecureString -String '%s' -AsPlainText -Force; `+
		`$bytes = $c.Export([System.Security.Cryptography.X509Certificates.X509ContentType]::Pfx, $sec); `+
		`[Convert]::ToBase64String($bytes)`,
		clean, clean, clean, pw,
	)

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return tls.Certificate{}, fmt.Errorf("load cert thumbprint %s from Windows store: %v (%s)", clean, err, strings.TrimSpace(stderr.String()))
	}
	pfxBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(stdout.String()))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("decode exported PFX for thumbprint %s: %w", clean, err)
	}
	return decodePFXBytes(pfxBytes, pw, "windows-store:"+clean)
}
