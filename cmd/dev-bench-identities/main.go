// DEV ONLY. Issues bench CA/client/server material and policy snapshot files for Phase 6b.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mavlink-device-video-service/internal/devcert"
)

const (
	dmID   = "11111111-1111-4111-8111-111111111111"
	gcsOK  = "22222222-2222-4222-8222-222222222222"
	gcsNo  = "33333333-3333-4333-8333-333333333333"
	outDef = "deploy/bench"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "dev-bench-identities: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	days := 7
	if v := strings.TrimSpace(os.Getenv("DEV_CERT_DAYS")); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &days); err != nil || days < 1 {
			return fmt.Errorf("DEV_CERT_DAYS must be a positive integer")
		}
	}
	names := []string{"localhost"}
	if v := strings.TrimSpace(os.Getenv("DEV_SERVER_NAMES")); v != "" {
		names = nil
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				names = append(names, p)
			}
		}
		if len(names) == 0 {
			return fmt.Errorf("DEV_SERVER_NAMES had no usable names")
		}
	}
	root := outDef
	if v := strings.TrimSpace(os.Getenv("DEV_BENCH_OUT")); v != "" {
		root = v
	}
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	caDir := filepath.Join(root, "ca")
	ca, err := initLongCA(caDir, days+1)
	if err != nil {
		return err
	}
	validity := daysValidity(days)
	if err := issueServerMulti(ca, filepath.Join(root, "server"), names, validity); err != nil {
		return err
	}
	type client struct {
		dir  string
		id   string
		role string
	}
	clients := []client{
		{filepath.Join(root, "dm_link"), dmID, devcert.RoleDMLink},
		{filepath.Join(root, "gcs_granted"), gcsOK, devcert.RoleGCS},
		{filepath.Join(root, "gcs_denied"), gcsNo, devcert.RoleGCS},
	}
	fps := map[string]string{}
	for _, c := range clients {
		fp, err := ca.IssueClient(c.dir, c.id, c.role, validity)
		if err != nil {
			return err
		}
		fps[c.id] = fp
		if err := copyFile(filepath.Join(caDir, "ca.pem"), filepath.Join(c.dir, "ca.pem")); err != nil {
			return err
		}
		readme := fmt.Sprintf("DEV ONLY endpoint id=%s role=%s fingerprint=%s\n", c.id, c.role, fp)
		if err := os.WriteFile(filepath.Join(c.dir, "README"), []byte(readme), 0o644); err != nil {
			return err
		}
	}
	if err := writeSnapshots(root, fps); err != nil {
		return err
	}
	fmt.Printf("DEV ONLY wrote %s (CA %dd, leaves %dd, SANs=%s)\n", root, days+1, days, strings.Join(names, ","))
	fmt.Printf("  dm_link=%s\n  gcs_granted=%s\n  gcs_denied=%s\n", dmID, gcsOK, gcsNo)
	return nil
}

func daysValidity(days int) devcert.Validity {
	now := time.Now()
	return devcert.Validity{NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Duration(days) * 24 * time.Hour)}
}

func initLongCA(out string, days int) (*devcert.CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "mavlink-video-bench-dev-ca"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Duration(days) * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(out, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(out, "ca.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, err
	}
	return devcert.LoadCA(out)
}

func issueServerMulti(ca *devcert.CA, out string, names []string, v devcert.Validity) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	var dns []string
	var ips []net.IP
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			ips = append(ips, ip)
			continue
		}
		dns = append(dns, n)
	}
	cn := names[0]
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    v.NotBefore,
		NotAfter:     v.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     dns,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "server.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "server.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
}

func writeSnapshots(root string, fps map[string]string) error {
	type endpoint struct {
		ID          string `json:"id"`
		Fingerprint string `json:"fingerprint"`
	}
	type connection struct {
		DMLink string `json:"dm_link"`
		GCS    string `json:"gcs"`
		Mode   string `json:"mode"`
	}
	type routerConfig struct {
		DMLink        []endpoint   `json:"dm_link"`
		GCSController []endpoint   `json:"gcs_controller"`
		Connections   []connection `json:"connections"`
	}
	type msg struct {
		EventType    string       `json:"event_type"`
		Revision     int64        `json:"revision"`
		PublishedAt  string       `json:"published_at"`
		RouterConfig routerConfig `json:"router_config"`
	}
	base := msg{
		EventType:   "router.policy.published",
		PublishedAt: time.Now().UTC().Format(time.RFC3339),
		RouterConfig: routerConfig{
			DMLink: []endpoint{{ID: dmID, Fingerprint: fps[dmID]}},
			GCSController: []endpoint{
				{ID: gcsOK, Fingerprint: fps[gcsOK]},
				{ID: gcsNo, Fingerprint: fps[gcsNo]},
			},
		},
	}
	grant := base
	grant.Revision = 1
	grant.RouterConfig.Connections = []connection{{DMLink: dmID, GCS: gcsOK, Mode: "full-duplex"}}
	revoke := base
	revoke.Revision = 2
	revoke.RouterConfig.Connections = []connection{}
	if err := writeJSON(filepath.Join(root, "policy-grant.json"), grant); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(root, "policy-revoke.json"), revoke); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "revision"), []byte("0\n"), 0o644)
}

func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func copyFile(src, dst string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0o644)
}
