// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/Work-Fort/SupplyDepot/internal/config"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	key := newKey(t)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return authority{cert, key}
}

// issue returns a certificate and key as PEM.
func (a authority) issue(t *testing.T, serial int64, usage x509.ExtKeyUsage, dns ...string) (cert, key []byte) {
	t.Helper()
	k := newKey(t)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "node-9"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: dns, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, k.Public(), a.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

func (a authority) client(t *testing.T, cert, key []byte) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(a.cert)
	conf := &tls.Config{RootCAs: pool}
	if cert != nil {
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			t.Fatal(err)
		}
		conf.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: conf, DisableKeepAlives: true}}
}

func write(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // test cleanup
	return l.Addr().String()
}

func get(t *testing.T, c *http.Client, url, token string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close() //nolint:errcheck // test cleanup
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

// start runs the daemon until the test ends, and checks that it stops cleanly.
func start(t *testing.T, cfg *config.Config) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runDaemon(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("daemon: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("the daemon did not stop")
		}
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if c, err := net.Dial("tcp", cfg.Addr); err == nil {
			_ = c.Close()
			return
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("the daemon stopped: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon does not listen")
		}
	}
}

// newIssuer runs an OIDC issuer, and returns its URL and what signs a token for
// a sub.
func newIssuer(t *testing.T) (url string, sign func(sub string) string) {
	t.Helper()
	key := newKey(t)
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/keys" {
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": idp.URL, "jwks_uri": idp.URL + "/keys"})
	}))
	t.Cleanup(idp.Close)
	js, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return idp.URL, func(sub string) string {
		t.Helper()
		token, err := jwt.Signed(js).Claims(map[string]any{
			"iss": idp.URL, "sub": sub, "aud": "depot", "exp": time.Now().Add(time.Hour).Unix(),
		}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
}

func TestBearerListener(t *testing.T) {
	issuer, sign := newIssuer(t)
	cfg := &config.Config{
		Addr: freeAddr(t), DB: filepath.Join(t.TempDir(), "x.db"), LogLevel: "error",
		OIDC: config.OIDC{Issuer: issuer, Audiences: []string{"depot"}},
	}
	start(t, cfg)
	base := "http://" + cfg.Addr
	c := &http.Client{Timeout: 5 * time.Second}

	if res, body := get(t, c, base+"/v1/health", ""); res.StatusCode != 200 || body != `{"ok":true}` {
		t.Errorf("health: %d %s", res.StatusCode, body)
	}
	res, body := get(t, c, base+"/ui/health", "")
	if res.StatusCode != 267 || !strings.Contains(body, `"name":"supply-depot"`) ||
		!strings.Contains(body, `"setup_mode":false`) || !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("manifest: %d %s", res.StatusCode, body)
	}
	if res, body := get(t, c, base+"/v1/made-up", ""); res.StatusCode != 401 ||
		body != `{"ok":false,"error":"unauthenticated"}` {
		t.Errorf("no token: %d %s", res.StatusCode, body)
	}
	if res, _ := get(t, c, base+"/made-up", ""); res.StatusCode != 404 {
		t.Errorf("unknown path: %d", res.StatusCode)
	}

	token := sign("kim")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		res, body := get(t, c, base+"/v1/made-up", token) // 404: past authentication
		if res.StatusCode == 404 {
			break
		}
		if res.StatusCode != 503 || res.Header.Get("Retry-After") != "1" || time.Now().After(deadline) {
			t.Fatalf("token: %d %s", res.StatusCode, body)
		}
	}

	// A token alone allows nothing.
	if res, body := get(t, c, base+"/v1/pools", token); res.StatusCode != 403 {
		t.Errorf("pools: %d %s", res.StatusCode, body)
	}
	const budget = "/v1/budget?provider=claude&account=kim"
	if res, body := get(t, c, base+budget, token); res.StatusCode != 403 {
		t.Errorf("budget: %d %s", res.StatusCode, body)
	}
	execIn(t, cfg.DB, "INSERT INTO grants VALUES ('user', 'kim', 'super_admin', 0)")
	if res, body := get(t, c, base+budget, token); res.StatusCode != 404 {
		t.Errorf("a super admin's budget of no account: %d %s", res.StatusCode, body)
	}

	_, metrics := get(t, c, base+"/metrics", "")
	for _, want := range []string{
		`supply_depot_http_requests_total{route="GET /v1/health",status="200"} 1`,
		`supply_depot_http_requests_total{route="/",status="404"} 1`,
		"supply_depot_database_up 1", "supply_depot_build_info", "supply_depot_oidc_keys_refreshed_timestamp_seconds",
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
}

func TestCertificateListener(t *testing.T) {
	ca, stranger, dir := newAuthority(t), newAuthority(t), t.TempDir()
	files := config.MTLS{
		Addr: freeAddr(t), SANSuffix: "agents.example",
		CertFile: filepath.Join(dir, "s.crt"), KeyFile: filepath.Join(dir, "s.key"), ClientCAFile: filepath.Join(dir, "ca.crt"),
	}
	install := func(serial int64) {
		cert, key := ca.issue(t, serial, x509.ExtKeyUsageServerAuth, "localhost")
		write(t, files.CertFile, cert)
		write(t, files.KeyFile, key)
	}
	install(100)
	write(t, files.ClientCAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	cfg := &config.Config{Addr: freeAddr(t), DB: filepath.Join(dir, "x.db"), LogLevel: "error", MTLS: files}
	start(t, cfg)
	base := "https://" + files.Addr

	cert, key := ca.issue(t, 2, x509.ExtKeyUsageClientAuth, "Node-7.agents.example")
	agent := ca.client(t, cert, key)
	if res, _ := get(t, agent, base+"/v1/health", ""); res.StatusCode != 200 || res.TLS.Version != tls.VersionTLS13 {
		t.Errorf("health: %d", res.StatusCode)
	}
	if res, _ := get(t, agent, base+"/v1/made-up", ""); res.StatusCode != 404 {
		t.Errorf("agent: %d", res.StatusCode)
	}

	for _, san := range []string{"agents.example", "a.b.agents.example", "*.agents.example", "node-7.other.example"} {
		cert, key := ca.issue(t, 3, x509.ExtKeyUsageClientAuth, san)
		if res, body := get(t, ca.client(t, cert, key), base+"/v1/made-up", ""); res.StatusCode != 401 {
			t.Errorf("%s: %d %s", san, res.StatusCode, body)
		}
	}

	serverCert, serverKey := ca.issue(t, 4, x509.ExtKeyUsageServerAuth, "node-7.agents.example")
	foreignCert, foreignKey := stranger.issue(t, 5, x509.ExtKeyUsageClientAuth, "node-7.agents.example")
	for name, c := range map[string]*http.Client{
		"no certificate":     ca.client(t, nil, nil),
		"other authority":    ca.client(t, foreignCert, foreignKey),
		"server certificate": ca.client(t, serverCert, serverKey),
	} {
		if res, err := c.Get(base + "/v1/health"); err == nil {
			_ = res.Body.Close()
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}

	install(200)
	later := time.Now().Add(time.Minute) // in case the file times are coarse
	if err := os.Chtimes(files.CertFile, later, later); err != nil {
		t.Fatal(err)
	}
	if res, _ := get(t, agent, base+"/v1/health", ""); res.TLS.PeerCertificates[0].SerialNumber.Int64() != 200 {
		t.Error("the renewed certificate is not served")
	}
	write(t, files.KeyFile, []byte("half written"))
	if res, _ := get(t, agent, base+"/v1/health", ""); res.StatusCode != 200 {
		t.Errorf("with a broken key file: %d", res.StatusCode)
	}
}
