// Package devcert issues short-lived development CA, server, and client certificates.
//
// DEV AND TEST ONLY. Copied from mavlink-device-router-service/devcert so that
// this repository builds on its own (the CI builds it without its siblings).
// Nothing in the production binary imports it.
package devcert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	caCertFile     = "ca.pem"
	caKeyFile      = "ca.key"
	serverCertFile = "server.pem"
	serverKeyFile  = "server.key"
	clientCertFile = "client.pem"
	clientKeyFile  = "client.key"

	leafLifetime = 4 * time.Hour
	caLifetime   = 24 * time.Hour
	keyPerm      = 0o600
)

// RoleDMLink and RoleGCS are the only client roles.
const (
	RoleDMLink = "dm_link"
	RoleGCS    = "gcs"
)

var (
	ErrInvalidRole = errors.New("devcert: role must be dm_link or gcs")
	ErrInvalidID   = errors.New("devcert: id is required")
	ErrInvalidDNS  = errors.New("devcert: dns name is required")
)

// Validity is the not-before / not-after window of a certificate.
type Validity struct {
	NotBefore time.Time
	NotAfter  time.Time
}

// LeafValidity returns a few-hour window for a normal test certificate.
func LeafValidity() Validity {
	now := time.Now()
	return Validity{NotBefore: now.Add(-time.Minute), NotAfter: now.Add(leafLifetime)}
}

// ExpiredValidity returns a window that has already ended.
func ExpiredValidity() Validity {
	now := time.Now()
	return Validity{NotBefore: now.Add(-5 * time.Hour), NotAfter: now.Add(-time.Hour)}
}

// CA is a development certificate authority.
type CA struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// InitCA writes ca.pem and ca.key under out.
func InitCA(out string) (*CA, error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          mustSerial(),
		Subject:               pkix.Name{CommonName: "mavlink-arch-dev-ca"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(caLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	if err := writePair(out, caCertFile, caKeyFile, der, key); err != nil {
		return nil, err
	}
	return &CA{Cert: cert, Key: key}, nil
}

// LoadCA reads ca.pem and ca.key from dir.
func LoadCA(dir string) (*CA, error) {
	cert, err := loadCert(filepath.Join(dir, caCertFile))
	if err != nil {
		return nil, err
	}
	key, err := loadKey(filepath.Join(dir, caKeyFile))
	if err != nil {
		return nil, err
	}
	return &CA{Cert: cert, Key: key}, nil
}

// IssueServer writes server.pem and server.key with dns in the SAN.
func (ca *CA) IssueServer(out, dns string, v Validity) error {
	if dns == "" {
		return ErrInvalidDNS
	}
	key, der, err := ca.issue(pkix.Name{CommonName: dns}, v, []string{dns}, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return err
	}
	return writePair(out, serverCertFile, serverKeyFile, der, key)
}

// IssueClient writes client.pem and client.key under out and returns the fingerprint.
func (ca *CA) IssueClient(out, id, role string, v Validity) (string, error) {
	if id == "" {
		return "", ErrInvalidID
	}
	if role != RoleDMLink && role != RoleGCS {
		return "", ErrInvalidRole
	}
	key, der, err := ca.issue(pkix.Name{CommonName: id}, v, nil, x509.ExtKeyUsageClientAuth)
	if err != nil {
		return "", err
	}
	if err := writePair(out, clientCertFile, clientKeyFile, der, key); err != nil {
		return "", err
	}
	return fingerprintDER(der), nil
}

// Fingerprint is lowercase hex SHA-256 of cert.Raw, with no colons.
func Fingerprint(cert *x509.Certificate) string {
	return fingerprintDER(cert.Raw)
}

func fingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func (ca *CA) issue(subject pkix.Name, v Validity, dns []string, usage x509.ExtKeyUsage) (*ecdsa.PrivateKey, []byte, error) {
	if v.NotAfter.IsZero() {
		v = LeafValidity()
	}
	key, err := newKey()
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: mustSerial(),
		Subject:      subject,
		NotBefore:    v.NotBefore,
		NotAfter:     v.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		DNSNames:     dns,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		return nil, nil, err
	}
	return key, der, nil
}

func mustSerial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		panic(err)
	}
	return n
}

func newKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

func writePair(dir, certName, keyName string, der []byte, key *ecdsa.PrivateKey) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeCert(filepath.Join(dir, certName), der); err != nil {
		return err
	}
	return writeKey(filepath.Join(dir, keyName), key)
}

func writeCert(path string, der []byte) error {
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func writeKey(path string, key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), keyPerm); err != nil {
		return err
	}
	return os.Chmod(path, keyPerm)
}

func loadCert(path string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("devcert: no certificate in %s", path)
	}
	return x509.ParseCertificate(block.Bytes)
}

func loadKey(path string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("devcert: no key in %s", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("devcert: not an EC key")
	}
	return key, nil
}
