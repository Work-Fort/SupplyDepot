// SPDX-License-Identifier: Apache-2.0

// Package mtls authenticates callers by client certificate.
package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// Files are the PEM files of the listener.
type Files struct {
	Cert     string
	Key      string
	ClientCA string
}

// ServerConfig returns a TLS 1.3 configuration that takes only clients with a
// certificate from ClientCA. Step-CA certificates are short-lived, so it reads
// the files again when they change. Files it can't use leave the last good
// ones in place; at the start they are an error.
func ServerConfig(files Files) (*tls.Config, error) {
	r := &reloader{files: files}
	if _, err := r.current(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			return r.current()
		},
	}, nil
}

type reloader struct {
	files Files

	mu     sync.Mutex
	config *tls.Config
	mtimes [3]time.Time
}

func (r *reloader) current() (*tls.Config, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.reload()
	if err != nil && r.config != nil {
		slog.Warn("mtls: keeping the certificates in use", "err", err)
		return r.config, nil
	}
	return r.config, err
}

func (r *reloader) reload() error {
	var mtimes [3]time.Time
	for i, name := range []string{r.files.Cert, r.files.Key, r.files.ClientCA} {
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		mtimes[i] = info.ModTime()
	}
	if r.config != nil && mtimes == r.mtimes {
		return nil
	}
	cert, err := tls.LoadX509KeyPair(r.files.Cert, r.files.Key)
	if err != nil {
		return fmt.Errorf("load server certificate: %w", err)
	}
	pem, err := os.ReadFile(r.files.ClientCA)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return fmt.Errorf("no certificates in %s", r.files.ClientCA)
	}
	r.mtimes = mtimes
	r.config = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		NextProtos:   []string{"h2", "http/1.1"},
		// Every connection proves its certificate against the current ClientCAs.
		SessionTicketsDisabled: true,
	}
	return nil
}

// Authenticator names the caller by the DNS SAN <name>.<suffix> of its verified
// certificate. The common name is never used.
func Authenticator(suffix string) func(*http.Request) (domain.Principal, error) {
	return func(r *http.Request) (domain.Principal, error) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			return domain.Principal{}, fmt.Errorf("%w: a client certificate is needed", domain.ErrUnauthenticated)
		}
		leaf := r.TLS.VerifiedChains[0][0]
		// The handshake checked this, but a connection can outlive it.
		if !time.Now().Before(leaf.NotAfter) {
			return domain.Principal{}, fmt.Errorf("%w: the client certificate has expired", domain.ErrUnauthenticated)
		}
		name := nameIn(leaf.DNSNames, suffix)
		if name == "" {
			return domain.Principal{}, fmt.Errorf("%w: the client certificate needs a DNS name under %s",
				domain.ErrUnauthenticated, suffix)
		}
		return domain.Principal{Type: domain.PrincipalMTLS, Name: name}, nil
	}
}

// nameIn returns the one label before suffix, in lower case, or "".
func nameIn(dnsNames []string, suffix string) string {
	for _, dns := range dnsNames {
		label, ok := strings.CutSuffix(strings.ToLower(dns), "."+strings.ToLower(suffix))
		if ok && label != "" && !strings.ContainsAny(label, ".*") {
			return label
		}
	}
	return ""
}
