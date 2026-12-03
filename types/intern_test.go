// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

func internTabLen() int {
	n := 0
	internTab.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}

func TestInternIdentity(t *testing.T) {
	x := Tuple(Int, Str)
	if y := Tuple(Int, Str); x != y {
		t.Errorf("Tuple(int, str) is not canonical")
	}
	if List(x) != List(Tuple(Int, Str)) {
		t.Errorf("List(Tuple(int, str)) is not canonical")
	}
	if Union(x, None) != Union(None, Tuple(Int, Str)) {
		t.Errorf("Union(Tuple(int, str), None) is not canonical")
	}
	runtime.KeepAlive(x)
}

// TestInternConcurrent checks that types created concurrently, while
// cleanups of freed types run, are canonical.
func TestInternConcurrent(t *testing.T) {
	const n = 64
	want := make([]Type, n) // kept alive: the canonical types
	for i := range want {
		want[i] = List(Tuple(slices.Repeat([]Type{Str}, i)...))
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for iter := range 200 {
				i := (g + iter) % n
				if got := List(Tuple(slices.Repeat([]Type{Str}, i)...)); got != want[i] {
					t.Errorf("type %s is not canonical", got)
					return
				}
				// Garbage: types that become unreachable at once.
				_ = Set(Tuple(slices.Repeat([]Type{Int}, iter)...))
				if iter%50 == 0 {
					runtime.GC()
				}
			}
		})
	}
	wg.Wait()
	runtime.KeepAlive(want)
}

// TestInternConcurrentCreation checks that goroutines that create the
// same new type at the same time all obtain the same type, including
// when the type is being recreated after a previous instance was freed.
func TestInternConcurrentCreation(t *testing.T) {
	const goroutines = 16
	for round := range 300 {
		// The types of each round are new, or were created by an
		// earlier round and have since been freed (or are being freed).
		elems := slices.Repeat([]Type{Bytes}, round%40)
		start := make(chan struct{})
		results := make([]Type, goroutines)
		var wg sync.WaitGroup
		for g := range goroutines {
			wg.Go(func() {
				<-start
				results[g] = Set(Tuple(elems...))
			})
		}
		close(start)
		wg.Wait()
		for g, got := range results {
			if got != results[0] {
				t.Fatalf("round %d: goroutine %d got a different instance of %s", round, g, got)
			}
		}
		if round%10 == 0 {
			runtime.GC() // free the types, so later rounds recreate them
		}
	}
}

// TestInternFreesUnreferencedTypes checks that interning does not
// retain types that are no longer referenced. (Dynamic type checking
// creates a type for each distinct shape of argument value, so a
// strong intern table would grow without bound.)
func TestInternFreesUnreferencedTypes(t *testing.T) {
	before := internTabLen()

	live := make([]Type, 0, 1000)
	for n := range cap(live) {
		elems := make([]Type, n)
		for i := range elems {
			elems[i] = Int
		}
		live = append(live, List(Tuple(elems...)))
	}
	if after := internTabLen(); after < before+len(live) {
		t.Fatalf("intern table grew by %d entries, want at least %d", after-before, len(live))
	}
	runtime.KeepAlive(live)

	// Cleanups run asynchronously, after the types are found unreachable.
	deadline := time.Now().Add(10 * time.Second)
	for internTabLen() > before {
		if time.Now().After(deadline) {
			t.Fatalf("intern table has %d entries after GC, want at most %d", internTabLen(), before)
		}
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
}
