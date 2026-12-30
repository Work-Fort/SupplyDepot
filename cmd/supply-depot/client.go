// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
)

// client asks a running Supply Depot.
type client struct {
	base    *url.URL
	token   string
	timeout time.Duration
	http    *http.Client
}

// connectionEnv are the connection flags that the environment can set too.
var connectionEnv = map[string]string{
	"url":         "SUPPLY_DEPOT_URL",
	"token":       "SUPPLY_DEPOT_TOKEN",
	"token-file":  "SUPPLY_DEPOT_TOKEN_FILE",
	"client-cert": "SUPPLY_DEPOT_CLIENT_CERT",
	"client-key":  "SUPPLY_DEPOT_CLIENT_KEY",
	"ca-cert":     "SUPPLY_DEPOT_CA_CERT",
}

func addConnectionFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	text := func(name, value, usage string) { flags.String(name, value, usage+" ($"+connectionEnv[name]+")") }
	text("url", "http://127.0.0.1:17300", "base URL of Supply Depot")
	text("token", "", "bearer token")
	text("token-file", "", "file with the bearer token")
	text("client-cert", "", "client certificate (PEM)")
	text("client-key", "", "key of --client-cert (PEM)")
	text("ca-cert", "", "more authorities to trust for HTTPS (PEM)")
	flags.Duration("timeout", 30*time.Second, "longest wait for an answer")
	flags.Bool("json", false, "print the answer as JSON")
	cmd.MarkFlagsMutuallyExclusive("token", "token-file")
}

// connection reads a connection flag, or its environment variable when the
// flag isn't given.
func connection(cmd *cobra.Command, name string) string {
	flag := cmd.Flags().Lookup(name)
	if flag.Changed {
		return flag.Value.String()
	}
	return cmp.Or(os.Getenv(connectionEnv[name]), flag.DefValue)
}

func newClient(cmd *cobra.Command) (*client, error) {
	// A URL that can't be parsed isn't repeated: it may have a password in it.
	base, err := url.Parse(connection(cmd, "url"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, errors.New("--url must be an http:// or https:// URL")
	}
	token, err := readToken(cmd)
	if err != nil {
		return nil, err
	}
	conf, err := clientTLS(connection(cmd, "client-cert"), connection(cmd, "client-key"), connection(cmd, "ca-cert"))
	if err != nil {
		return nil, err
	}
	timeout, err := cmd.Flags().GetDuration("timeout")
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		return nil, errors.New("--timeout must be more than 0")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = conf
	return &client{base: base, token: token, timeout: timeout, http: &http.Client{
		Transport: transport,
		Timeout:   timeout,
		// Supply Depot doesn't redirect; whoever does must not get the token.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// readToken returns the bearer token, or "" without one. Its errors never have
// the token in them.
func readToken(cmd *cobra.Command) (string, error) {
	token, file := connection(cmd, "token"), connection(cmd, "token-file")
	switch {
	case cmd.Flags().Changed("token"):
		file = ""
	case cmd.Flags().Changed("token-file"):
		token = ""
	}
	from := "the token"
	if token == "" && file != "" {
		text, err := os.ReadFile(file) //nolint:gosec // the caller names their own file
		if err != nil {
			return "", fmt.Errorf("read the token: %w", err)
		}
		if token = strings.TrimSpace(string(text)); token == "" {
			return "", fmt.Errorf("%s has no token", file)
		}
		from = file
	}
	token = strings.TrimSpace(token)
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%s isn't a single token", from)
	}
	return token, nil
}

func clientTLS(cert, key, ca string) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if (cert == "") != (key == "") {
		return nil, errors.New("--client-cert and --client-key go together")
	}
	if cert != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, fmt.Errorf("load the client certificate: %w", err)
		}
		conf.Certificates = []tls.Certificate{pair}
	}
	if ca != "" {
		pem, err := os.ReadFile(ca) //nolint:gosec // the caller names their own file
		if err != nil {
			return nil, fmt.Errorf("read --ca-cert: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates in %s", ca)
		}
		conf.RootCAs = pool
	}
	return conf, nil
}

func (c *client) get(ctx context.Context, path string, query url.Values, answer proto.Message) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, query, nil, answer)
}

// do sends a request, with body unless it is nil. It decodes the answer, and
// returns it as it came too.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body []byte, answer proto.Message) ([]byte, error) {
	target := c.base.JoinPath(path)
	// The service takes a "+" for itself, not for a space.
	target.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "supply-depot/"+Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.unreachable(err)
	}
	defer res.Body.Close() //nolint:errcheck // only read
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, c.unreachable(err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, refusal(res, raw)
	}
	if err := wire.Unmarshal(raw, answer); err != nil {
		return nil, fmt.Errorf("%s didn't answer as Supply Depot does", c.base.Redacted())
	}
	return raw, nil
}

func (c *client) unreachable(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err // without the query
	}
	var slow interface{ Timeout() bool }
	if errors.As(err, &slow) && slow.Timeout() {
		return fmt.Errorf("can't reach Supply Depot at %s: no answer in %s", c.base.Redacted(), c.timeout)
	}
	return fmt.Errorf("can't reach Supply Depot at %s: %w", c.base.Redacted(), err)
}

// refusal says why the service didn't answer the question.
func refusal(res *http.Response, raw []byte) error {
	var answer allotv1.QuotaError
	_ = wire.Unmarshal(raw, &answer) // a proxy may answer with anything
	why := clean(cmp.Or(answer.Error, http.StatusText(res.StatusCode)))
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("not signed in (401): %s", why)
	case http.StatusForbidden:
		return fmt.Errorf("no permission (403): %s", why)
	}
	return fmt.Errorf("supply depot refused (%d): %s", res.StatusCode, why)
}
