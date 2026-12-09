package syslogrecv

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	certFile = "cert.pem"
	keyFile  = "key.pem"
	// certValidity is how long a generated certificate lasts. Senders pin it by hand, so it
	// is long, and Flowmon makes a new one when under renewBefore is left.
	certValidity = 5 * 365 * 24 * time.Hour
	renewBefore  = 30 * 24 * time.Hour
)

// SelfSignedDir is where a Source's generated certificate is kept, under the data dir.
func SelfSignedDir(dataDir, sourceID string) string {
	return filepath.Join(dataDir, "syslog", sourceID)
}

// loadCertificate returns the certificate the TLS listener uses: the one at certPath and
// keyPath when they are set, else a self-signed one kept in dir, made on first use and
// again when it has less than 30 days left. path says where the certificate file is.
func loadCertificate(certPath, keyPath, dir string, now time.Time) (cert tls.Certificate, path string, err error) {
	if certPath != "" {
		cert, err = tls.LoadX509KeyPair(certPath, keyPath)
		return cert, certPath, err
	}
	path = filepath.Join(dir, certFile)
	if c, err := tls.LoadX509KeyPair(path, filepath.Join(dir, keyFile)); err == nil {
		if leaf, err := x509.ParseCertificate(c.Certificate[0]); err == nil && leaf.NotAfter.Sub(now) > renewBefore {
			return c, path, nil
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := generateSelfSigned(dir, now); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("making a self-signed certificate: %w", err)
	}
	cert, err = tls.LoadX509KeyPair(path, filepath.Join(dir, keyFile))
	return cert, path, err
}

func generateSelfSigned(dir string, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Flowmon syslog"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		tmpl.DNSNames = append(tmpl.DNSNames, h)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// The key first: a certificate with no key is never picked up as complete.
	if err := writePEM(filepath.Join(dir, keyFile), "PRIVATE KEY", keyDER, 0o600); err != nil {
		return err
	}
	return writePEM(filepath.Join(dir, certFile), "CERTIFICATE", der, 0o644)
}

func writePEM(path, typ string, der []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
