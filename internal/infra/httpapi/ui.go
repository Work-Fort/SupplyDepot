// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
)

// uiRoutes serves the web UI, a module that Scope loads, and says to Pylon
// whether there is one. Its files hold no data, so they need no sign-in.
func (a *API) uiRoutes(mux *http.ServeMux) {
	hash := uiHash(a.UI)
	mux.HandleFunc("GET /ui/health", func(w http.ResponseWriter, r *http.Request) { a.manifest(w, r, hash) })
	if hash == "" {
		return
	}
	files := http.StripPrefix("/ui/", http.FileServerFS(a.UI))
	mux.HandleFunc("GET /ui/{path...}", func(w http.ResponseWriter, r *http.Request) {
		path := r.PathValue("path")
		if info, err := fs.Stat(a.UI, strings.TrimSuffix(path, "/")); path != "" && (err != nil || info.IsDir()) {
			notFound(w, r)
			return
		}
		// The names of assets change with their content.
		if strings.HasPrefix(path, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	})
}

// uiHash is a short hash of every file, by which Scope notices a new build. It
// is "" when there is no UI.
func uiHash(files fs.FS) string {
	if files == nil {
		return ""
	}
	if _, err := fs.Stat(files, "remoteEntry.js"); err != nil {
		return ""
	}
	sum := sha256.New()
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		one := sha256.Sum256(content)
		sum.Write([]byte(path + "\x00"))
		sum.Write(one[:])
		return nil
	})
	if err != nil {
		slog.Error("the web UI can't be read", "err", err)
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}
