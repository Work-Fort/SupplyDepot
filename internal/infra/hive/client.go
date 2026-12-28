// SPDX-License-Identifier: Apache-2.0

// Package hive reads Hive's team directory.
package hive

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	fetchTimeout = 10 * time.Second
	maxBody      = 16 << 20
)

// Config says where Hive is and how to sign in to it.
type Config struct {
	URL        string
	CACertFile string // more authorities for Hive's HTTPS
	CertFile   string // client certificate; it needs Hive's team:read
	KeyFile    string
}

// Client implements domain.DirectorySource.
type Client struct {
	url    string
	client *http.Client
}

var _ domain.DirectorySource = (*Client)(nil)

// New returns a Client. The client certificate is read for each connection, so
// that a renewed one is used without a restart.
func New(cfg Config) (*Client, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CACertFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		pem, err := os.ReadFile(cfg.CACertFile)
		if err != nil {
			return nil, fmt.Errorf("read Hive's CA: %w", err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates in %s", cfg.CACertFile)
		}
		conf.RootCAs = pool
	}
	if cfg.CertFile != "" {
		load := func() (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
			return &cert, err
		}
		if _, err := load(); err != nil {
			return nil, fmt.Errorf("load the client certificate for Hive: %w", err)
		}
		conf.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return load() }
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = conf
	transport.IdleConnTimeout = 30 * time.Second // less than between two fetches
	return &Client{
		url: strings.TrimRight(cfg.URL, "/") + "/v1/directory/teams",
		client: &http.Client{
			Transport: transport,
			Timeout:   fetchTimeout,
			// Hive doesn't redirect; whoever does must not be believed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// URL implements domain.DirectorySource.
func (c *Client) URL() string { return c.url }

// Fetch implements domain.DirectorySource.
func (c *Client) Fetch(ctx context.Context, etag string) (*domain.Directory, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // only read
	if res.StatusCode == http.StatusNotModified && etag != "" {
		return nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hive answered %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, errors.New("hive's directory is too large")
	}
	var answer hivev1.TeamDirectory
	if err := wire.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("read Hive's directory: %w", err)
	}
	if answer.TeamCount != nil && int(answer.GetTeamCount()) != len(answer.GetTeams()) {
		return nil, fmt.Errorf("hive's directory has %d teams, not the %d it says", len(answer.GetTeams()), answer.GetTeamCount())
	}
	d := directory(&answer)
	// The header has the same value, quoted as Hive wants it back.
	if header := res.Header.Get("ETag"); d.ETag != "" && header != "" {
		d.ETag = header
	} else if d.ETag != "" {
		d.ETag = `"` + d.ETag + `"`
	}
	return d, nil
}

func directory(answer *hivev1.TeamDirectory) *domain.Directory {
	d := &domain.Directory{ETag: answer.GetEtag()}
	for _, t := range answer.GetTeams() {
		team := domain.HiveTeam{ID: domain.HiveTeamID(t.GetId()), Slug: t.GetSlug(), Name: t.GetDisplayName()}
		for _, m := range t.GetMembers() {
			switch {
			case m.GetPrincipal() == "":
			case m.GetKind() == "agent":
				team.Members = append(team.Members, domain.Principal{Type: domain.PrincipalMTLS, Name: strings.ToLower(m.GetPrincipal())})
			case m.GetKind() == "user":
				team.Members = append(team.Members, domain.Principal{Type: domain.PrincipalUser, Name: m.GetPrincipal()})
			}
		}
		for _, p := range t.GetProjects() {
			team.Projects = append(team.Projects, domain.HiveProject{ID: domain.HiveProjectID(p.GetId()), Name: p.GetName(),
				LeadAgentIDs: p.GetLeadAgentIds()})
		}
		d.Teams = append(d.Teams, team)
	}
	return d
}
