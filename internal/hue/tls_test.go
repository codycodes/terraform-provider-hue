package hue_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/codycodes/terraform-provider-hue/certs"
	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

// newHueStyleServer serves the light list over TLS with a certificate shaped
// like a real bridge's: signed by a private root, with the bridge ID as the
// Common Name and no subject alternative names. Go's standard hostname check
// rejects such a certificate, which is what this test guards against.
func newHueStyleServer(t *testing.T, bridgeID string) (*httptest.Server, string) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{Country: []string{"NL"}, Organization: []string{"Philips Hue"}, CommonName: "root-bridge"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{Country: []string{"NL"}, Organization: []string{"Philips Hue"}, CommonName: bridgeID},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errors":[],"data":[]}`))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
}

func TestHueStyleCertificate(t *testing.T) {
	const id = "001788fffe0a1b2c"
	srv, caPEM := newHueStyleServer(t, id)
	addr := srv.Listener.Addr().String()

	connect := func(cfg hue.Config) error {
		cfg.Address, cfg.ApplicationKey, cfg.RequestsPerSecond = addr, "k", 1000
		c, err := hue.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.ListLights(context.Background())
		return err
	}

	if err := connect(hue.Config{CACertPEM: caPEM, BridgeID: "001788FFFE0A1B2C"}); err != nil {
		t.Errorf("matching bridge ID (any case) should connect: %v", err)
	}
	if err := connect(hue.Config{CACertPEM: caPEM}); err != nil {
		t.Errorf("trusted chain without a bridge ID should connect: %v", err)
	}
	if err := connect(hue.Config{CACertPEM: caPEM, BridgeID: "ecb5fafffe000000"}); err == nil || !strings.Contains(err.Error(), "not to bridge ID") {
		t.Errorf("wrong bridge ID should be rejected, got %v", err)
	}
	if err := connect(hue.Config{BridgeID: id}); err == nil || !strings.Contains(err.Error(), "trusted Hue CA") {
		t.Errorf("a certificate not signed by the real Hue roots should be rejected by default, got %v", err)
	}
}

func TestEmbeddedHueRoots(t *testing.T) {
	var names []string
	rest := []byte(certs.HueRootCAs)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if !cert.IsCA {
			t.Errorf("%s is not a CA certificate", cert.Subject.CommonName)
		}
		names = append(names, cert.Subject.CommonName)
	}
	if strings.Join(names, ",") != "root-bridge,Hue Root CA 01" {
		t.Fatalf("embedded roots = %v, want root-bridge and Hue Root CA 01", names)
	}
}
