package docker

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// tlsConfig builds the TLS configuration selected by the values of
// DOCKER_TLS_VERIFY and DOCKER_CERT_PATH. It returns nil when both are empty.
// The caller sets ServerName.
func tlsConfig(verify, certPath, home string) (*tls.Config, error) {
	if verify == "" && certPath == "" {
		return nil, nil
	}
	if certPath == "" {
		if home == "" {
			return nil, errors.New("docker TLS: DOCKER_CERT_PATH is unset and the home directory is unknown")
		}
		certPath = filepath.Join(home, ".docker")
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: verify == "",
	}
	if verify != "" {
		caFile := filepath.Join(certPath, "ca.pem")
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("docker TLS: CA certificate: %w", err)
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("docker TLS: CA certificate: no valid certificate in %s", caFile)
		}
	}
	cert, err := clientCert(filepath.Join(certPath, "cert.pem"), filepath.Join(certPath, "key.pem"))
	if err != nil {
		return nil, fmt.Errorf("docker TLS: client certificate: %w", err)
	}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	return cfg, nil
}

// clientCert loads a key pair. It returns nil when neither file exists.
func clientCert(certFile, keyFile string) (*tls.Certificate, error) {
	certPEM, certErr := os.ReadFile(certFile)
	keyPEM, keyErr := os.ReadFile(keyFile)
	if errors.Is(certErr, fs.ErrNotExist) && errors.Is(keyErr, fs.ErrNotExist) {
		return nil, nil
	}
	if err := errors.Join(certErr, keyErr); err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("%s, %s: %w", certFile, keyFile, err)
	}
	return &cert, nil
}
