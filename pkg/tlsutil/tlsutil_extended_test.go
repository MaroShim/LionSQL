package tlsutil

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestCertFiles(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}), 0600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

func TestNewSelfSignedTLSConfig_EnforcesTLS12AndSANs(t *testing.T) {
	cfg, err := NewSelfSignedTLSConfig()
	if err != nil {
		t.Fatalf("NewSelfSignedTLSConfig failed: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected MinVersion TLS 1.2 (%d), got %d", tls.VersionTLS12, cfg.MinVersion)
	}
	if len(cfg.Certificates) != 1 || len(cfg.Certificates[0].Certificate) == 0 {
		t.Fatalf("expected 1 certificate in TLS config")
	}
	leaf, err := x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	if err := leaf.VerifyHostname("localhost"); err != nil {
		t.Fatalf("expected localhost SAN to verify: %v", err)
	}
	if err := leaf.VerifyHostname("127.0.0.1"); err != nil {
		t.Fatalf("expected 127.0.0.1 SAN to verify: %v", err)
	}
}

func TestLoadTLSConfig_ValidAndErrorCases(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeTestCertFiles(t, dir)

	cfg, err := LoadTLSConfig(certPath, keyPath)
	if err != nil {
		t.Fatalf("LoadTLSConfig valid failed: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected MinVersion TLS 1.2, got %d", cfg.MinVersion)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("expected 1 loaded certificate, got %d", len(cfg.Certificates))
	}

	// Missing files must fail closed
	if _, err := LoadTLSConfig(filepath.Join(dir, "missing.pem"), keyPath); err == nil {
		t.Fatalf("expected error for missing cert file")
	}

	// Corrupt PEM must fail closed
	corruptCert := filepath.Join(dir, "corrupt.pem")
	if err := os.WriteFile(corruptCert, []byte("not-a-pem"), 0644); err != nil {
		t.Fatalf("write corrupt cert: %v", err)
	}
	if _, err := LoadTLSConfig(corruptCert, keyPath); err == nil {
		t.Fatalf("expected error for corrupt cert PEM")
	}
}

type failAfterNReader struct {
	remaining int
}

func (r *failAfterNReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, errors.New("injected rng failure")
	}
	n := len(p)
	if n > r.remaining {
		n = r.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = byte(i + 1)
	}
	r.remaining -= n
	return n, nil
}

func TestGenerateSelfSignedCert_ErrorPathsAndHandshake(t *testing.T) {
	// Key generation failure when rand.Reader fails immediately
	if _, err := generateSelfSignedCert(&failAfterNReader{remaining: 0}, 2048); err == nil {
		t.Fatalf("expected error when RNG fails during key generation")
	}
	// Serial / cert creation failure when RNG runs dry
	if _, err := generateSelfSignedCert(io.LimitReader(rand.Reader, 128), 512); err == nil {
		t.Fatalf("expected error when RNG runs dry mid-generation")
	}

	// Verify real TLS 1.2+ handshake using NewSelfSignedTLSConfig
	srvCfg, err := NewSelfSignedTLSConfig()
	if err != nil {
		t.Fatalf("NewSelfSignedTLSConfig: %v", err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer ln.Close()

	done := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			done <- acceptErr
			return
		}
		defer conn.Close()
		buf := make([]byte, 4)
		_, _ = io.ReadFull(conn, buf)
		_, _ = conn.Write(buf)
		done <- nil
	}()

	cliConn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls.Dial: %v", err)
	}
	if _, err := cliConn.Write([]byte("ping")); err != nil {
		t.Fatalf("cliConn.Write: %v", err)
	}
	resp := make([]byte, 4)
	if _, err := io.ReadFull(cliConn, resp); err != nil {
		t.Fatalf("io.ReadFull: %v", err)
	}
	_ = cliConn.Close()
	if string(resp) != "ping" {
		t.Fatalf("expected 'ping', got %q", string(resp))
	}
	if err := <-done; err != nil {
		t.Fatalf("server accept error: %v", err)
	}
}
