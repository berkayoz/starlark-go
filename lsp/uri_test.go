// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import "testing"

func TestWindowsPath(t *testing.T) {
	for _, test := range []struct{ path, host, want string }{
		{"/c:/Users/me/a.star", "", "C:/Users/me/a.star"}, // VS Code: file:///c%3A/Users/me/a.star
		{"/C:/Users/me/a.star", "", "C:/Users/me/a.star"},
		{"/d:/", "", "D:/"},
		{"/share/a.star", "server", "//server/share/a.star"},
		{"/home/me/a.star", "", "/home/me/a.star"},
	} {
		if got := windowsPath(test.path, test.host); got != test.want {
			t.Errorf("windowsPath(%q, %q) = %q, want %q", test.path, test.host, got, test.want)
		}
	}
}
