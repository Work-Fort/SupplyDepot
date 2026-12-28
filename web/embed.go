// SPDX-License-Identifier: Apache-2.0

//go:build !ui

// Package web holds the web UI, a module that Scope loads.
package web

import "io/fs"

// Files is nil when built without the "ui" tag: the service then says that it
// has no UI. `mise run build:release` builds with it.
func Files() fs.FS { return nil }
