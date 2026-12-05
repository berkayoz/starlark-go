// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hostapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// A Manifest registers a host with the language server. It is stored
// as <dir>/<name>.json in one of the [ManifestDirs].
type Manifest struct {
	// Version is the format version; it must be 1.
	Version int `json:"version"`
	// Name identifies the host. It matches [a-z0-9][a-z0-9._-]*.
	Name string `json:"name"`
	// Markers are the base names of the files that mark the root of a
	// project of the host, such as "piri.yaml". There is at least
	// one; they contain no path separators or glob characters.
	Markers []string `json:"markers"`
	// Command is the driver: the program and its arguments, run
	// directly (not by a shell), in the project root. Command[0] is
	// an absolute file name, or a name looked up in PATH.
	//
	// A host's install command typically records its own executable
	// (os.Executable). Prefer a path that stays valid when the host
	// is upgraded: a symbolic link that a package manager maintains
	// (such as /usr/local/bin/x or ~/go/bin/x) rather than a
	// versioned directory that an upgrade removes (such as a
	// Homebrew Cellar or a Nix store path), or a bare name looked up
	// in PATH. If the program no longer exists, the language server
	// reports it and asks the user to run the install command again.
	Command []string `json:"command"`

	// Path is the name of the file from which the manifest was read,
	// or "".
	Path string `json:"-"`
}

// ParseManifest parses and validates the contents of the named
// manifest file. The result's Path is name.
func ParseManifest(name string, data []byte) (*Manifest, error) {
	m := new(Manifest)
	if err := decodeStrict(data, m); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	m.Path = name
	return m, nil
}

// Validate checks the manifest's version and fields.
func (m *Manifest) Validate() error {
	if m.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", m.Version, Version)
	}
	if !validHostName(m.Name) {
		return fmt.Errorf("invalid name %q (want [a-z0-9][a-z0-9._-]*)", m.Name)
	}
	if len(m.Markers) == 0 {
		return fmt.Errorf("no markers")
	}
	for _, mk := range m.Markers {
		if mk == "" || mk == "." || mk == ".." || strings.ContainsAny(mk, `/\*?[]{}`) || strings.ContainsRune(mk, 0) {
			return fmt.Errorf("invalid marker %q (want a plain file name)", mk)
		}
	}
	if len(m.Command) == 0 || m.Command[0] == "" {
		return fmt.Errorf("missing command")
	}
	if c := m.Command[0]; !filepath.IsAbs(c) && strings.ContainsAny(c, `/\`) {
		return fmt.Errorf("invalid command %q (want an absolute file name, or a name to look up in PATH)", c)
	}
	return nil
}

func validHostName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		alnum := 'a' <= r && r <= 'z' || '0' <= r && r <= '9'
		if !alnum && (i == 0 || r != '.' && r != '_' && r != '-') {
			return false
		}
	}
	return true
}

// ManifestDirs returns the directories in which to look for
// manifests, in order of precedence:
//
//  1. each directory in $STARLARK_HOSTS_PATH (a list separated by
//     [os.PathListSeparator]);
//  2. the user's directory, [UserManifestDir];
//  3. on Unix, <dir>/starlark/hosts for each dir in $XDG_CONFIG_DIRS
//     (by default, /etc/xdg).
//
// The directories need not exist.
func ManifestDirs() []string {
	var dirs []string
	seen := make(map[string]bool)
	add := func(dir string) {
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	for _, dir := range filepath.SplitList(os.Getenv("STARLARK_HOSTS_PATH")) {
		add(dir)
	}
	if dir, err := UserManifestDir(); err == nil {
		add(dir)
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "plan9" {
		xdg := os.Getenv("XDG_CONFIG_DIRS")
		if xdg == "" {
			xdg = "/etc/xdg"
		}
		for _, dir := range strings.Split(xdg, ":") {
			if dir != "" {
				add(filepath.Join(dir, "starlark", "hosts"))
			}
		}
	}
	return dirs
}

// UserManifestDir returns the user's manifest directory:
// starlark/hosts in the user's configuration directory
// ([os.UserConfigDir]), such as ~/.config/starlark/hosts on Linux.
func UserManifestDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "starlark", "hosts"), nil
}

// LoadManifests reads the manifests, the files whose names end in
// ".json" (and do not begin with "."), in each of the directories, in
// order, and in each directory in order of their names. The first manifest of a host name wins; a
// later one with the same name is ignored. A directory that does not
// exist is skipped. A file that cannot be read or is invalid is
// reported in the errors, and does not stop the others from loading.
func LoadManifests(dirs []string) ([]*Manifest, []error) {
	var (
		out  []*Manifest
		errs []error
	)
	seen := make(map[string]bool)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(name)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			m, err := ParseManifest(name, data)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if seen[m.Name] {
				continue
			}
			seen[m.Name] = true
			out = append(out, m)
		}
	}
	return out, errs
}

// Write writes the manifest to the file <dir>/<name>.json, creating
// dir if needed, and returns the file's name. It replaces the file
// atomically, so a server reading it sees the old or the new manifest.
// A host's command that installs its editor support calls it, usually
// with [UserManifestDir].
func (m *Manifest) Write(dir string) (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := filepath.Join(dir, m.Name+".json")
	f, err := os.CreateTemp(dir, "."+m.Name+".json.tmp*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err1 := f.Close(); err == nil {
		err = err1
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return name, nil
}
