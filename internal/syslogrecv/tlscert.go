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
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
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

// recheckEvery is how often the certificate is looked at again.
const recheckEvery = time.Minute

// certProvider hands the TLS listener its certificate, and looks again at most once a
// minute: a certificate given by path is read again when its file or its key's changed
// (an ACME client renews it in place), and a self-signed one is made again when it is close
// to its end. Connections made after the change use the new certificate, with no restart.
type certProvider struct {
	certPath, keyPath, dir string
	now                    func() time.Time
	log                    *slog.Logger
	every                  time.Duration

	mu      sync.Mutex
	cert    *tls.Certificate
	file    string
	checked time.Time
	mtimes  [2]time.Time
}

func newCertProvider(certPath, keyPath, dir string, now func() time.Time, log *slog.Logger) (*certProvider, error) {
	p := &certProvider{certPath: certPath, keyPath: keyPath, dir: dir, now: now, log: log, every: recheckEvery}
	if err := p.load(); err != nil {
		return nil, err
	}
	log.Info("syslog TLS certificate", "file", p.file)
	return p, nil
}

func (p *certProvider) load() error {
	c, path, err := loadCertificate(p.certPath, p.keyPath, p.dir, p.now())
	if err != nil {
		return err
	}
	p.cert, p.file, p.checked = &c, path, p.now()
	p.mtimes = p.stat()
	return nil
}

func (p *certProvider) stat() [2]time.Time {
	files := [2]string{p.certPath, p.keyPath}
	if p.certPath == "" {
		files = [2]string{filepath.Join(p.dir, certFile), filepath.Join(p.dir, keyFile)}
	}
	var out [2]time.Time
	for i, f := range files {
		if fi, err := os.Stat(f); err == nil {
			out[i] = fi.ModTime()
		}
	}
	return out
}

// get is tls.Config.GetCertificate. A failed reload keeps the certificate in use.
func (p *certProvider) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := p.now(); now.Sub(p.checked) >= p.every {
		p.checked = now
		changed := p.stat() != p.mtimes
		if p.certPath != "" && changed || p.certPath == "" && (changed || p.expiring(now)) {
			if err := p.load(); err != nil {
				p.log.Warn("syslog TLS certificate could not be reloaded; keeping the one in use", "file", p.file, "err", err)
			} else {
				p.log.Info("syslog TLS certificate reloaded", "file", p.file)
			}
		}
	}
	return p.cert, nil
}

// expiring says whether the self-signed certificate has under renewBefore left.
func (p *certProvider) expiring(now time.Time) bool {
	leaf, err := x509.ParseCertificate(p.cert.Certificate[0])
	return err != nil || leaf.NotAfter.Sub(now) <= renewBefore
}
