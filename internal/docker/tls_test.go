package docker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue returns a PEM certificate and key, valid for ips.
func (ca *testCA) issue(t *testing.T, usage x509.ExtKeyUsage, ips ...net.IP) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "test leaf"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func listHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/containers/json" {
		http.NotFound(w, r)
		return
	}
	io.WriteString(w, "[]")
}

// startTLSServer serves on 127.0.0.1 with a certificate for ip, requires a
// client certificate from ca, and returns the tcp:// address.
func startTLSServer(t *testing.T, ca *testCA, ip string) string {
	t.Helper()
	certPEM, keyPEM := ca.issue(t, x509.ExtKeyUsageServerAuth, net.ParseIP(ip))
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(listHandler))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return "tcp://" + srv.Listener.Addr().String()
}

// writeFiles writes the non-nil files into dir.
func writeFiles(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, data := range files {
		if data == nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func setTLSEnv(t *testing.T, verify, certPath string) {
	t.Helper()
	t.Setenv("DOCKER_TLS_VERIFY", verify)
	t.Setenv("DOCKER_CERT_PATH", certPath)
}

func listIDs(t *testing.T, host string) error {
	t.Helper()
	c, err := NewClient(host)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.http.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ids, err := c.ListIDs(ctx)
	if err == nil && len(ids) != 0 {
		t.Errorf("ids = %v, want none", ids)
	}
	return err
}

func TestTLSConnect(t *testing.T) {
	ca, otherCA := newTestCA(t), newTestCA(t)
	cert, key := ca.issue(t, x509.ExtKeyUsageClientAuth)
	host := startTLSServer(t, ca, "127.0.0.1")
	wrongName := startTLSServer(t, ca, "127.0.0.2")

	isUnknownCA := func(err error) bool {
		var e x509.UnknownAuthorityError
		return errors.As(err, &e)
	}
	isWrongName := func(err error) bool {
		var e x509.HostnameError
		return errors.As(err, &e)
	}
	isRejected := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "certificate required")
	}
	ok := func(err error) bool { return err == nil }

	for _, tc := range []struct {
		name          string
		host          string
		verify        string
		ca, cert, key []byte
		want          func(error) bool
	}{
		{"verify with client cert", host, "1", ca.pem, cert, key, ok},
		{"any non-empty verify value", host, "0", ca.pem, cert, key, ok},
		{"wrong CA", host, "1", otherCA.pem, cert, key, isUnknownCA},
		{"wrong server name", wrongName, "1", ca.pem, cert, key, isWrongName},
		{"no client cert", host, "1", ca.pem, nil, nil, isRejected},
		{"cert path only", host, "", nil, cert, key, ok},
		{"cert path only, unrelated CA", wrongName, "", otherCA.pem, cert, key, ok},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string][]byte{"ca.pem": tc.ca, "cert.pem": tc.cert, "key.pem": tc.key})
			setTLSEnv(t, tc.verify, dir)
			if err := listIDs(t, tc.host); !tc.want(err) {
				t.Errorf("unexpected result: %v", err)
			}
		})
	}
}

func TestTLSBadFiles(t *testing.T) {
	ca := newTestCA(t)
	cert, key := ca.issue(t, x509.ExtKeyUsageClientAuth)
	garbage := []byte("garbage")
	for _, tc := range []struct {
		name          string
		ca, cert, key []byte
		file          string
	}{
		{"missing CA", nil, cert, key, "ca.pem"},
		{"garbage CA", garbage, cert, key, "ca.pem"},
		{"cert without key", ca.pem, cert, nil, "key.pem"},
		{"key without cert", ca.pem, nil, key, "cert.pem"},
		{"garbage cert", ca.pem, garbage, key, "cert.pem"},
		{"garbage key", ca.pem, cert, garbage, "key.pem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string][]byte{"ca.pem": tc.ca, "cert.pem": tc.cert, "key.pem": tc.key})
			setTLSEnv(t, "1", dir)
			_, err := NewClient("tcp://127.0.0.1:2376")
			if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, tc.file)) {
				t.Errorf("err = %v, want one naming %s", err, tc.file)
			}
		})
	}
}

func TestTLSConfig(t *testing.T) {
	if cfg, err := tlsConfig("", "", "/nonexistent"); cfg != nil || err != nil {
		t.Errorf("no env: got %v, %v, want nil, nil", cfg, err)
	}
	if _, err := tlsConfig("1", "", ""); err == nil {
		t.Error("unknown home: no error")
	}

	home := t.TempDir()
	dir := filepath.Join(home, ".docker")
	if _, err := tlsConfig("1", "", home); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "ca.pem")) {
		t.Errorf("err = %v, want one naming the default ca.pem", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ca := newTestCA(t)
	cert, key := ca.issue(t, x509.ExtKeyUsageClientAuth)
	writeFiles(t, dir, map[string][]byte{"ca.pem": ca.pem, "cert.pem": cert, "key.pem": key})
	cfg, err := tlsConfig("1", "", home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InsecureSkipVerify || cfg.RootCAs == nil || len(cfg.Certificates) != 1 || cfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("unexpected config: skip verify %v, roots %v, %d certificates, min version %#x",
			cfg.InsecureSkipVerify, cfg.RootCAs != nil, len(cfg.Certificates), cfg.MinVersion)
	}
}

func TestPlainTCP(t *testing.T) {
	setTLSEnv(t, "", "")
	srv := httptest.NewServer(http.HandlerFunc(listHandler))
	defer srv.Close()
	if err := listIDs(t, "tcp://"+srv.Listener.Addr().String()); err != nil {
		t.Error(err)
	}
}

func TestUnixIgnoresTLSEnv(t *testing.T) {
	setTLSEnv(t, "1", filepath.Join(t.TempDir(), "missing"))
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(listHandler)}
	go srv.Serve(l)
	defer srv.Close()
	if err := listIDs(t, "unix://"+sock); err != nil {
		t.Error(err)
	}
}
