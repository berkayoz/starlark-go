// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonrpc2

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

// TestNoWriteDeadlock checks that two peers connected by unbuffered
// pipes, each sending messages from its read goroutine, do not wait
// for each other forever.
func TestNoWriteDeadlock(t *testing.T) {
	abR, abW := io.Pipe()
	baR, baW := io.Pipe()
	a := NewConn(baR, abW)
	b := NewConn(abR, baW)
	const n = 200
	var pongs atomic.Int64
	done := make(chan struct{})
	go a.Run(context.Background(), func(ctx context.Context, req *Request, reply Replier) {
		if req.Method == "pong" {
			// Acknowledge from the read goroutine, while b is sending.
			a.Notify("ack", nil)
			if pongs.Add(1) == n {
				close(done)
			}
		}
	})
	go b.Run(context.Background(), func(ctx context.Context, req *Request, reply Replier) {
		if req.Method == "ping" {
			// Reply from the read goroutine, while a is sending.
			b.Notify("pong", map[string]int{"x": 1})
		}
	})
	for i := 0; i < n; i++ {
		if err := a.Notify("ping", map[string]int{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("deadlock: %d of %d pongs", pongs.Load(), n)
	}
	abW.Close()
	baW.Close()
}
