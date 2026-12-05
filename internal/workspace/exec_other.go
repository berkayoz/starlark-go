// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !unix

package workspace

import "os/exec"

// setProcessGroup does nothing: on this platform, only the driver
// itself is killed when the command is cancelled.
func setProcessGroup(cmd *exec.Cmd) {}
