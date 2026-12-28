// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func load(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "/state")
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	AddFlags(flags)
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	return Load(flags)
}

func TestDefaults(t *testing.T) {
	cfg, err := load(t)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:17300" || cfg.DB != "/state/supply-depot/supply-depot.db" {
		t.Errorf("got %+v", cfg)
	}
}

func TestPrecedence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	body := "bind: 10.0.0.1\nport: 1\ndb: /file.db\noidc-issuer: https://id.example\noidc-audiences: [a, b]\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUPPLY_DEPOT_PORT", "2")
	t.Setenv("SUPPLY_DEPOT_DB", "/env.db")
	t.Setenv("SUPPLY_DEPOT_BOOTSTRAP_ADMIN", "user:kim, mtls:Node-7")
	cfg, err := load(t, "--config", file, "--port", "3")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "10.0.0.1:3" || cfg.DB != "/env.db" || !slices.Equal(cfg.OIDC.Audiences, []string{"a", "b"}) {
		t.Errorf("got %+v", cfg)
	}
	if len(cfg.BootstrapAdmins) != 2 || cfg.BootstrapAdmins[0].String() != "user:kim" ||
		cfg.BootstrapAdmins[1].String() != "mtls:node-7" {
		t.Errorf("admins: %v", cfg.BootstrapAdmins)
	}
}

func TestRefused(t *testing.T) {
	for name, tc := range map[string]struct{ args, want string }{
		"partial mtls":      {"--mtls-addr=:1", "must be set together"},
		"no audience":       {"--oidc-issuer=https://id.example", "oidc-audiences"},
		"no issuer":         {"--oidc-audiences=a", "need oidc-issuer"},
		"plain http issuer": {"--oidc-issuer=http://id.example --oidc-audiences=a", "https://"},
		"plain http keys":   {"--oidc-issuer=https://id.example --oidc-audiences=a --oidc-jwks-url=http://id.example/k", "https://"},
		"plain http hive":   {"--hive-url=http://hive.example", "https://"},
		"no hive":           {"--hive-client-cert=a --hive-client-key=b", "need hive-url"},
		"no hive key":       {"--hive-url=https://hive.example --hive-client-cert=a", "must be set together"},
		"untyped admin":     {"--bootstrap-admin=kim", "user:<sub>"},
		"bad port":          {"--port=0", "between 1 and 65535"},
		"missing file":      {"--config=/nonexistent.yaml", "read config"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, strings.Fields(tc.args)...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestWebhookSecrets(t *testing.T) {
	name := filepath.Join(t.TempDir(), "secrets")
	for text, want := range map[string]int{"whsec_bmV3\nb2xk\n": 2, "": 0, "whsec_\n": 0, "whsec_bmV3 whsec_not*base64": 0} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := load(t, "--db=/x.db", "--webhook-secret-file="+name)
		if want == 0 {
			if err == nil || strings.Contains(err.Error(), "base64 ") || strings.Contains(err.Error(), "not*") {
				t.Errorf("%q: %v", text, err)
			}
		} else if err != nil || len(cfg.WebhookKeys) != want || string(cfg.WebhookKeys[0]) != "new" {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestLoopbackIssuerMayUseHTTP(t *testing.T) {
	for _, u := range []string{"http://localhost:1", "http://127.0.0.1:1", "http://[::1]:1", "https://id.example"} {
		if err := CheckIssuerURL(u); err != nil {
			t.Error(err)
		}
	}
}

func TestNoHomeDirectory(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, "")
	}
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	AddFlags(flags)
	if _, err := Load(flags); err == nil || !strings.Contains(err.Error(), "set db") {
		t.Errorf("without db: %v", err)
	}
	if err := flags.Set("db", "/x.db"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(flags); err != nil {
		t.Errorf("with db: %v", err)
	}
}
