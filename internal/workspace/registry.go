// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"go.starlark.net/hostapi"
)

// A Registry is the set of hosts in use: their manifests, in order of
// precedence, and the problems found while loading them.
type Registry struct {
	// Hosts are the manifests in use, in order of precedence. Their
	// names are distinct.
	Hosts []*hostapi.Manifest
	// Dirs are the manifest directories searched, in order.
	Dirs []string
	// Errors are the problems found while loading the manifests: a
	// manifest file that cannot be read or is invalid, or an invalid
	// explicit manifest. They do not stop the other manifests from
	// loading.
	Errors []error
}

// NewRegistry returns the registry of the explicit manifests (such as
// those given by an editor or on the command line), followed by those
// in the manifest directories dirs, in order (see
// [hostapi.LoadManifests]). The first manifest of a host name wins.
// An explicit manifest that is invalid is reported in the registry's
// Errors.
func NewRegistry(explicit []*hostapi.Manifest, dirs []string) *Registry {
	r := &Registry{Dirs: slices.Clone(dirs)}
	seen := make(map[string]bool)
	add := func(m *hostapi.Manifest) {
		if seen[m.Name] {
			return
		}
		seen[m.Name] = true
		r.Hosts = append(r.Hosts, m)
	}
	for _, m := range explicit {
		if err := m.Validate(); err != nil {
			name := m.Path
			if name == "" {
				name = fmt.Sprintf("host %q", m.Name)
			}
			r.Errors = append(r.Errors, fmt.Errorf("%s: %v", name, err))
			continue
		}
		add(m)
	}
	ms, errs := hostapi.LoadManifests(dirs)
	r.Errors = append(r.Errors, errs...)
	for _, m := range ms {
		add(m)
	}
	return r
}

// LoadRegistry returns the registry of the explicit manifests,
// followed by those in the directories of [hostapi.ManifestDirs].
func LoadRegistry(explicit []*hostapi.Manifest) *Registry {
	return NewRegistry(explicit, hostapi.ManifestDirs())
}

// Host returns the manifest of the named host, or nil. A nil registry
// has no hosts.
func (r *Registry) Host(name string) *hostapi.Manifest {
	if r == nil {
		return nil
	}
	for _, m := range r.Hosts {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// Markers returns the marker names of the registry's hosts, without
// duplicates, in order of precedence.
func (r *Registry) Markers() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, m := range r.Hosts {
		for _, mk := range m.Markers {
			if !slices.Contains(out, mk) {
				out = append(out, mk)
			}
		}
	}
	return out
}

// IsMarker reports whether base is the base name of a marker file of
// one of the registry's hosts.
func (r *Registry) IsMarker(base string) bool {
	return slices.Contains(r.Markers(), base)
}

// A Location is the result of discovery for a directory (see
// [Registry.Find]): where the project of its files is defined.
type Location struct {
	// Kind is KindStatic for a static description, KindHost for a
	// host's marker, or KindDefault if no project applies.
	Kind Kind
	// Root is the directory of the static description or the
	// marker; for KindDefault, the directory searched from.
	Root string
	// File is the static description file or the marker file, or ""
	// for KindDefault.
	File string
	// Host is the host of a marker, for KindHost.
	Host *hostapi.Manifest
	// Ignored are the markers of other hosts found in Root, which a
	// host earlier in the registry's order overrides (see
	// [Registry.Find]).
	Ignored []Marker
}

// A Marker is a marker file of a host.
type Marker struct {
	Host *hostapi.Manifest
	File string // absolute
}

// Marker returns the base name of the marker file of a host location.
func (l *Location) Marker() string { return filepath.Base(l.File) }

// Find returns where the project of the files of the directory dir
// is defined. It walks up from dir; at each directory, a static
// description file (hostapi.StaticFileName) makes it the root of a
// static project, or else a marker file of a host makes it the root
// of a host project. The nearest such directory wins. If the markers
// of two or more hosts are in that directory, the host earlier in the
// registry's order wins, and the others are reported in
// [Location.Ignored]. If no directory is found, the result has
// KindDefault.
//
// The exists function reports whether a file exists; if it is nil,
// Find consults the file system. A nil registry has no hosts.
func (r *Registry) Find(dir string, exists func(name string) bool) *Location {
	if exists == nil {
		exists = fileExists
	}
	var hosts []*hostapi.Manifest
	if r != nil {
		hosts = r.Hosts
	}
	for d := dir; ; {
		if p := filepath.Join(d, hostapi.StaticFileName); exists(p) {
			return &Location{Kind: KindStatic, Root: d, File: p}
		}
		var loc *Location
		for _, m := range hosts {
			for _, mk := range m.Markers {
				p := filepath.Join(d, mk)
				if !exists(p) {
					continue
				}
				if loc == nil {
					loc = &Location{Kind: KindHost, Root: d, File: p, Host: m}
				} else if loc.Host != m {
					loc.Ignored = append(loc.Ignored, Marker{Host: m, File: p})
				}
				break // a host's first marker present
			}
		}
		if loc != nil {
			return loc
		}
		parent := filepath.Dir(d)
		if parent == d {
			return &Location{Kind: KindDefault, Root: dir}
		}
		d = parent
	}
}

// Conflict returns a message about the markers of a host location
// that the location's host overrides, or "".
func (l *Location) Conflict() string {
	if len(l.Ignored) == 0 {
		return ""
	}
	var names []string
	for _, ig := range l.Ignored {
		names = append(names, fmt.Sprintf("%s (host %s)", filepath.Base(ig.File), ig.Host.Name))
	}
	return fmt.Sprintf("%s is the root of a project of host %s (marker %s), which takes precedence over %s; ignoring %s",
		l.Root, l.Host.Name, l.Marker(), joinAnd(names), pluralThem(len(names)))
}

func joinAnd(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	out := ""
	for i, x := range s {
		switch {
		case i == 0:
		case i == len(s)-1:
			out += " and "
		default:
			out += ", "
		}
		out += x
	}
	return out
}

func pluralThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func fileExists(name string) bool {
	fi, err := os.Stat(name)
	return err == nil && !fi.IsDir()
}
