// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build race

package lsp

// raceEnabled reports whether the race detector is on (which makes
// timings meaningless).
const raceEnabled = true
