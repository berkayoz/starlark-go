// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !unix

package drivertest

// Alive reports whether the process exists. On this platform, it
// always reports false.
func Alive(pid int) bool { return false }
