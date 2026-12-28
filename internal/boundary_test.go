// SPDX-License-Identifier: Apache-2.0

package internal

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	here   = "github.com/Work-Fort/SupplyDepot/internal/"
	module = "github.com/Work-Fort/SupplyDepot"
)

func within(pkg, parent string) bool { return pkg == parent || strings.HasPrefix(pkg, parent+"/") }

// goesAround says why a package in dir, relative to internal, may not import
// pkg, or "" when it may. .golangci.yml has the same rules.
func goesAround(dir, pkg string) string {
	first, _, _ := strings.Cut(pkg, "/")
	standard := !strings.Contains(first, ".") && pkg != "C"
	switch {
	case within(pkg, "database/sql") && (within(dir, "domain") || within(dir, "app")):
		return "only adapters use a database"
	case within(dir, "domain"):
		if !standard {
			return "the domain imports only the standard library"
		}
	case within(dir, "app"):
		if !standard && pkg != here+"domain" {
			return "the application imports only the standard library and the domain"
		}
	case within(pkg, here+"infra"):
		parts := strings.Split(dir, "/")
		if parts[0] != "infra" || len(parts) < 2 {
			return "only cmd/ imports adapters"
		}
		if !within(pkg, here+"infra/"+parts[1]) {
			return "an adapter imports no other; cmd/ wires them together"
		}
	}
	return ""
}

// TestNothingGoesAroundThePorts reads the imports of every Go file here,
// whatever its build tags, and those of tests too.
func TestNothingGoesAroundThePorts(t *testing.T) {
	seen := map[string]bool{}
	err := filepath.WalkDir(".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(file) != ".go" {
			return nil
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := path.Dir(filepath.ToSlash(file))
		layer, _, _ := strings.Cut(dir, "/")
		seen[layer] = true
		for _, spec := range parsed.Imports {
			pkg, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if why := goesAround(dir, pkg); why != "" {
				t.Errorf("%s imports %s: %s", file, pkg, why)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, layer := range []string{"domain", "app", "config", "infra"} {
		if !seen[layer] {
			t.Errorf("found no code in internal/%s: were its rules left behind?", layer)
		}
	}
}

func TestBoundaryRules(t *testing.T) {
	const proto = "github.com/Work-Fort/Proto/wire"
	for _, c := range []struct {
		dir, pkg string
		ok       bool
	}{
		{"domain", "encoding/json", true}, {"domain", "github.com/tailscale/hujson", false}, {"domain", "golang.org/x/text", false},
		{"domain", here + "app", false}, {"domain", module, false}, {"domain", "C", false}, {"domain/deeper", proto, false},
		{"domain", "database/sql", false}, {"domain/deeper", "database/sql/driver", false},
		{"app", "database/sql", false}, {"app", "database/sql/driver", false}, {"infra/sqlite", "database/sql", true},
		{"app", "context", true}, {"app", here + "domain", true}, {"app", here + "domainx", false}, {"app", proto, false},
		{"app", here + "config", false}, {"app", here + "infra/sqlite", false},
		{"config", "github.com/spf13/viper", true}, {"config", here + "domain", true}, {"config", here + "infra/oidc", false},
		{"infra/httpapi", here + "app", true}, {"infra/httpapi", here + "domain", true}, {"infra/httpapi", proto, true},
		{"infra/httpapi", here + "infra/sqlite", false}, {"infra/sql", here + "infra/sqlite", false},
		{"infra/sqlite", here + "infra/sqlite/rows", true}, {"infra/sqlite/rows", here + "infra/sqlite", true},
		{"infra", here + "infra/sqlite", false}, {"helpers", here + "infra/sqlite", false}, {".", here + "infra/sqlite", false},
	} {
		if why := goesAround(c.dir, c.pkg); (why == "") != c.ok {
			t.Errorf("%s imports %s: %q", c.dir, c.pkg, why)
		}
	}
}
