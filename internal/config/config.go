// SPDX-License-Identifier: Apache-2.0

// Package config reads the bootstrap settings: only what the service needs to
// open its database and listeners. Everything else is kept in the database.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	envPrefix   = "SUPPLY_DEPOT"
	defaultBind = "127.0.0.1"
	defaultPort = 17300
)

// MTLS configures the client-certificate listener. It is off when Addr is "".
type MTLS struct {
	Addr         string
	CertFile     string
	KeyFile      string
	ClientCAFile string
	SANSuffix    string
}

// OIDC configures bearer tokens. They are all refused when Issuer is "".
type OIDC struct {
	Issuer     string
	JWKSURL    string
	Audiences  []string
	CACertFile string
}

// Hive configures where the team directory comes from. Without a URL no team is
// known, and grants to teams apply to nobody.
type Hive struct {
	URL        string
	CACertFile string
	CertFile   string
	KeyFile    string
}

// Config is the validated bootstrap configuration.
type Config struct {
	Addr            string
	DB              string
	LogLevel        string
	MTLS            MTLS
	OIDC            OIDC
	Hive            Hive
	BootstrapAdmins []domain.Principal
	// WebhookKeys sign the webhooks that this service receives; none when they
	// needn't be signed.
	WebhookKeys [][]byte
}

// AddFlags declares every setting on flags. Each is also read from the
// environment (--mtls-cert is SUPPLY_DEPOT_MTLS_CERT) and the config file.
func AddFlags(flags *pflag.FlagSet) {
	flags.String("config", "", "config file (default <XDG_CONFIG_HOME>/supply-depot/config.yaml, if it exists)")
	flags.String("bind", defaultBind, "address of the bearer-token listener")
	flags.Int("port", defaultPort, "port of the bearer-token listener")
	flags.String("db", "", "SQLite database file (default <XDG_STATE_HOME>/supply-depot/supply-depot.db)")
	flags.String("log-level", "info", "debug, info, warn or error")
	flags.String("mtls-addr", "", "host:port of the client-certificate listener; empty turns it off")
	flags.String("mtls-cert", "", "server certificate of the client-certificate listener (PEM)")
	flags.String("mtls-key", "", "key of --mtls-cert (PEM)")
	flags.String("mtls-client-ca", "", "authorities that client certificates must chain to (PEM)")
	flags.String("mtls-san-suffix", "", "domain of the callers' DNS SANs: agents.example takes <name>.agents.example")
	flags.String("oidc-issuer", "", "exact iss claim of accepted tokens; empty refuses every token")
	flags.String("oidc-jwks-url", "", "URL of the issuer's keys (default: found by OIDC discovery)")
	flags.StringSlice("oidc-audiences", nil, "accepted aud claims; needed with --oidc-issuer")
	flags.String("oidc-ca-cert", "", "more authorities to trust for the issuer's HTTPS (PEM)")
	flags.String("hive-url", "", "base URL of Hive, for its team directory; empty turns it off")
	flags.String("hive-ca-cert", "", "more authorities to trust for Hive's HTTPS (PEM)")
	flags.String("hive-client-cert", "", "client certificate to sign in to Hive with (PEM)")
	flags.String("hive-client-key", "", "key of --hive-client-cert (PEM)")
	flags.String("webhook-secret-file", "", "file with the whsec_ secrets that webhooks must be signed with, one per line; empty asks for no signature")
	flags.StringSlice("bootstrap-admin", nil, "first super admins, as user:<sub> or mtls:<name>; read once per database")
}

// Load reads the settings from flags, the environment and the config file, in
// that order of precedence, and validates them.
func Load(flags *pflag.FlagSet) (*Config, error) {
	v := viper.New()
	v.SetEnvPrefix(envPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	if err := v.BindPFlags(flags); err != nil {
		return nil, err
	}

	file, explicit := v.GetString("config"), true
	if file == "" {
		explicit = false
		// Without a home directory there is no default file, which is fine.
		if dir, err := xdgDir("XDG_CONFIG_HOME", ".config"); err == nil {
			file = filepath.Join(dir, "config.yaml")
		}
	}
	if file != "" {
		v.SetConfigFile(file)
		if err := v.ReadInConfig(); err != nil && (explicit || !errors.Is(err, os.ErrNotExist)) {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}

	port := v.GetInt("port")
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("port %q is not between 1 and 65535", v.GetString("port"))
	}
	cfg := &Config{
		Addr:     net.JoinHostPort(v.GetString("bind"), strconv.Itoa(port)),
		DB:       v.GetString("db"),
		LogLevel: v.GetString("log-level"),
		MTLS: MTLS{
			Addr:         v.GetString("mtls-addr"),
			CertFile:     v.GetString("mtls-cert"),
			KeyFile:      v.GetString("mtls-key"),
			ClientCAFile: v.GetString("mtls-client-ca"),
			SANSuffix:    strings.Trim(v.GetString("mtls-san-suffix"), "."),
		},
		OIDC: OIDC{
			Issuer:     v.GetString("oidc-issuer"),
			JWKSURL:    v.GetString("oidc-jwks-url"),
			Audiences:  list(v, "oidc-audiences"),
			CACertFile: v.GetString("oidc-ca-cert"),
		},
		Hive: Hive{
			URL:        v.GetString("hive-url"),
			CACertFile: v.GetString("hive-ca-cert"),
			CertFile:   v.GetString("hive-client-cert"),
			KeyFile:    v.GetString("hive-client-key"),
		},
	}
	for _, s := range list(v, "bootstrap-admin") {
		p, err := domain.ParsePrincipal(s)
		if err != nil {
			return nil, fmt.Errorf("bootstrap-admin: %w", err)
		}
		cfg.BootstrapAdmins = append(cfg.BootstrapAdmins, p)
	}
	if name := v.GetString("webhook-secret-file"); name != "" {
		var err error
		if cfg.WebhookKeys, err = readWebhookKeys(name); err != nil {
			return nil, fmt.Errorf("webhook-secret-file: %w", err)
		}
	}
	if cfg.DB == "" {
		dir, err := xdgDir("XDG_STATE_HOME", ".local/state")
		if err != nil {
			return nil, fmt.Errorf("no place for the database, set db: %w", err)
		}
		cfg.DB = filepath.Join(dir, "supply-depot.db")
	}
	return cfg, cfg.validate()
}

// readWebhookKeys reads Standard Webhooks secrets ("whsec_<base64>"), one per
// line, so that a new one can be added before the old one goes. Its errors
// don't show them.
func readWebhookKeys(name string) ([][]byte, error) {
	text, err := os.ReadFile(name) //nolint:gosec // the operator names it
	if err != nil {
		return nil, err
	}
	var keys [][]byte
	for _, secret := range strings.Fields(string(text)) {
		key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
		if err != nil || len(key) == 0 {
			return nil, fmt.Errorf("secret %d is not whsec_<base64>", len(keys)+1)
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("there is no secret in it")
	}
	return keys, nil
}

func (c *Config) validate() error {
	m := c.MTLS
	set := 0
	for _, s := range []string{m.Addr, m.CertFile, m.KeyFile, m.ClientCAFile, m.SANSuffix} {
		if s != "" {
			set++
		}
	}
	if set != 0 && set != 5 {
		return errors.New("mtls-addr, mtls-cert, mtls-key, mtls-client-ca and mtls-san-suffix must be set together")
	}
	h := c.Hive
	if h.URL == "" && h != (Hive{}) {
		return errors.New("the hive settings need hive-url")
	}
	if (h.CertFile == "") != (h.KeyFile == "") {
		return errors.New("hive-client-cert and hive-client-key must be set together")
	}
	if h.URL != "" {
		if err := CheckIssuerURL(h.URL); err != nil {
			return fmt.Errorf("hive-url: %w", err)
		}
	}
	o := c.OIDC
	if o.Issuer == "" {
		if o.JWKSURL != "" || len(o.Audiences) > 0 || o.CACertFile != "" {
			return errors.New("the oidc settings need oidc-issuer")
		}
		return nil
	}
	if len(o.Audiences) == 0 {
		return errors.New("oidc-issuer needs oidc-audiences")
	}
	if err := CheckIssuerURL(o.Issuer); err != nil {
		return fmt.Errorf("oidc-issuer: %w", err)
	}
	if o.JWKSURL != "" {
		if err := CheckIssuerURL(o.JWKSURL); err != nil {
			return fmt.Errorf("oidc-jwks-url: %w", err)
		}
	}
	return nil
}

// CheckIssuerURL refuses a URL whose answer could be forged on the way: keys
// come over HTTPS, or plain HTTP from this machine itself.
func CheckIssuerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopback)) {
		return fmt.Errorf("%q must be an https:// URL (http:// only on loopback)", raw)
	}
	return nil
}

// list reads a setting that is a list in the file and on the command line, and
// comma-separated in the environment.
func list(v *viper.Viper, key string) []string {
	var out []string
	for _, item := range v.GetStringSlice(key) {
		for s := range strings.SplitSeq(item, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func xdgDir(env, fallback string) (string, error) {
	base := os.Getenv(env)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(base, "supply-depot"), nil
}
