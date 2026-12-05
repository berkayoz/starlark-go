// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"go.starlark.net/lsp/protocol"
)

// uriToPath returns the file name of a file URI, or "" if the URI is
// not a file URI.
func uriToPath(uri protocol.DocumentURI) string {
	u, err := url.Parse(string(uri))
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///C:/x => C:/x
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if u.Host != "" {
			p = `\\` + u.Host + p
		}
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// pathToURI returns the file URI of a file name.
func pathToURI(name string) protocol.DocumentURI {
	p := filepath.ToSlash(name)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return protocol.DocumentURI(u.String())
}
