package native

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"testing"
	"time"

	"kaliumterm/storage"
)

// A host limited to TLS 1.0, RSA key exchange and 3DES, as z/OS 1.5 can be.
func TestOldHostTLS(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA},
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	for version, works := range map[string]bool{"": false, "1.1": false, "1.0": true} {
		cfg, err := sessionOptions{Port: storage.Default3270Port, mainframe: storage.Host{TLSMin: version}}.mainframeConfig("host:992")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TLS.InsecureSkipVerify {
			t.Fatal("certificates are not verified by default")
		}
		client := cfg.TLS.Clone()
		client.InsecureSkipVerify = true // the test certificate is self-signed
		a, b := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = tls.Server(b, server).Handshake()
			_ = b.Close()
		}()
		_ = a.SetDeadline(time.Now().Add(5 * time.Second))
		err = tls.Client(a, client).Handshake()
		_ = a.Close()
		<-done
		if (err == nil) != works {
			t.Errorf("minimum %q: handshake error %v", version, err)
		}
	}
	cfg, err := sessionOptions{Port: storage.Default3270Port, mainframe: storage.Host{TLSInsecure: true}}.mainframeConfig("host:992")
	if err != nil || !cfg.TLS.InsecureSkipVerify {
		t.Fatalf("bad certificates not accepted: %v", err)
	}
}
