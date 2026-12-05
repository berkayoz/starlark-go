// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"testing"

	"go.starlark.net/internal/drivertest"
)

// The test binary is also the fake driver of the tests (see package
// drivertest).
func TestMain(m *testing.M) { drivertest.Main(m) }
