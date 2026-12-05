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
		p = windowsPath(p, u.Host)
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// windowsPath returns the Windows file name (with slashes) of the path
// and host of a file URI: "/c:/x" => "C:/x", and a UNC name if host is
// set. The drive letter is upper-cased, as in the names the operating
// system returns, since VS Code sends it in lower case
// (file:///c%3A/x), and the same file must have the same name
// whichever way it was found.
func windowsPath(p, host string) string {
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	if len(p) >= 2 && p[1] == ':' && 'a' <= p[0] && p[0] <= 'z' {
		p = string(p[0]-'a'+'A') + p[1:]
	}
	if host != "" {
		p = "//" + host + p
	}
	return p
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
