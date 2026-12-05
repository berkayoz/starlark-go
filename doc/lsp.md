# The Starlark language server

`starlark-lsp` (package `go.starlark.net/lsp`, command
`go.starlark.net/cmd/starlark-lsp`) is a language server for Starlark.
It gives any program that embeds Starlark (a *host*) editor support
for its users' files: diagnostics, completion, hover, navigation,
references, renaming, symbols, call hierarchy, code actions and
formatting. It is built on the static type system described in
[types.md](types.md).

The server is one generic program. A host doesn't embed or wrap it.
It supplies:

- **interface files** (`.stari`), which declare the names it
  predeclares and the modules it provides (see
  [Interface files](types.md#interface-files)), generated into the
  host's own cache directory;
- **a driver**: the host's program, which the server runs to get the
  **description** of a project: how load labels resolve, and which
  interface files apply to which files (see [Hosts](#hosts));
- **a manifest**, installed on the user's machine, outside any
  project, which names the driver and the marker files of the host's
  projects (such as `garden.yaml`).

Nothing is generated into the user's project. A project with no host
program can instead have a hand-written
[static description](#the-static-description), `starlark.json`, at
its root. The contract between the server and hosts, in Go, is package
`go.starlark.net/hostapi`; a host tests its editor support with
package `go.starlark.net/hostapi/hosttest`.

**This document and the server are unstable and may change.**

Contents:

- [Running the server](#running-the-server)
- [Finding the project of a file](#finding-the-project-of-a-file)
- [The static description](#the-static-description)
- [Hosts](#hosts)
- [Load labels](#load-labels)
- [Predeclared environments and interface files](#predeclared-environments-and-interface-files)
- [Files outside any project](#files-outside-any-project)
- [Settings](#settings)
- [Features](#features)
- [Protocol](#protocol)
- [Architecture](#architecture)
- [How a host integrates](#how-a-host-integrates)
- [Unusual choices, and why](#unusual-choices-and-why)
- [Known limitations](#known-limitations)
- [Tests](#tests)

## Running the server

```
starlark-lsp [serve] [-log file]
starlark-lsp check [-host manifest.json]... [path ...]
starlark-lsp hosts [-host manifest.json]... [dir]
```

With no subcommand (or `serve`), it serves the Language Server
Protocol over standard input and output. It accepts and ignores
`--stdio`, which some clients pass. `-log file` appends the server's
log to the file.

`starlark-lsp check` reports the parse, resolve, load and type errors
of files and directories, as the server would, one per line in the
form `file:line:col: message`. It exits with status 1 if there are
errors, and 2 if something couldn't be read, a static description is
invalid, or a host's driver failed. It is meant for continuous
integration, like `tsc`, `pyright` and `gopls check`.

- A **file** is checked as it is.
- A **directory** stands for the files under it that belong to its
  project (the project's packages, `include` and `exclude`). Outside
  any project, that means the `.star` files under it.
- With no arguments, it checks the current directory.
- Each file's project is [found](#finding-the-project-of-a-file) as
  the server finds it, and the files it loads are interpreted in that
  project, as in the server. The driver of each host project used
  runs once, before its files are checked. Its diagnostics with
  severity `error` are reported as errors; warnings and infos are not
  reported.
- `-host manifest.json` (repeatable) uses a host manifest before those
  [installed](#manifests). A CI job can name the manifest of the host
  version it tests.
- Problems with the installed manifests, and
  [conflicting markers](#finding-the-project-of-a-file), are warnings on
  standard error.

Its engine is `Check` in package `internal/ide`.

`starlark-lsp hosts` is a debugging aid. With no directory, it lists
the manifest directories searched and the hosts found (name, markers,
command, file), and reports the manifest files that couldn't be
loaded and the drivers that can't be started (exit status 1). With a
directory, it prints the project found for it, and for a host project
it runs the driver and prints its response as JSON (exit status 2 if
the driver fails).

A minimal VS Code client is in [`editors/vscode`](../editors/vscode).

## Finding the project of a file

A request is about one file, its *root file*: the file being edited,
hovered or checked. The server finds the root file's project by
walking up from its directory. In each directory:

1. a `starlark.json` makes it the root of a static project (see
   [The static description](#the-static-description));
2. otherwise, a marker file of a [registered host](#manifests) makes
   it the root of a host project of that host.

The nearest such directory wins, so a project can nest in another. A
`starlark.json` beside a marker overrides the host, which is a way to
describe a project by hand. If the markers of two hosts are in the
same directory, the host first in the [search order](#manifests) wins,
and the other marker gets a warning diagnostic (also shown once as a
message).

This is how `tsconfig.json`, `pyrightconfig.json` and
`compile_commands.json` are found, and how rust-analyzer finds
`Cargo.toml` and `rust-project.json`.

If walking up finds nothing:

- a file inside a package root or label directory of a project the
  server already knows belongs to that project. This is how an
  interface file in a host's cache, opened by go to definition, gets
  the project that maps it. The known projects are those found so far
  by walking up from other files and from the workspace folders (a
  host project counts once its driver has answered); if several
  contain the file, the first in the order of their description or
  marker file names wins. `starlark-lsp check` does the same;
- otherwise the file gets the
  [default project](#files-outside-any-project) of its directory.

### Files loaded by another file

Every file loaded on behalf of the root file, through load
statements, transitively, and the interface files of the predeclared
environments, is interpreted in the root file's project whenever that
project has a package that contains the loaded file: a package root,
or a [label directory](#packages). That package decides how the
loaded file's labels resolve, its predeclared environment and its
dialect. Only a file that the project knows nothing about is
interpreted in its own project, found by walking up from it as for a
root file.

So a dependency is checked as its dependent sees it, as gopls
type-checks a dependency in the view of the package that imports it.
For example, project `a` maps `@b` to `../b` and `@t` to `../ta`, and
project `b`, with its own `starlark.json`, maps `@t` to `../tb`. Both
`ta/t.stari` and `tb/t.stari` declare a record `Foo`; they are
distinct types. When `a/main.star` loads `@b//lib.star`, the
`@t//t.stari` of `lib.star` is `ta/t.stari`, so `a/main.star` can pass
its `Foo` to the functions of `lib.star`. Opened itself, `b/lib.star`
is a root file of project `b`, and its `@t` is `tb`. A host that
generates stubs per project (say, for two Kubernetes versions), or a
dependency in a local directory with a marker of its own, is the
usual case.

The same file may thus be loaded in two contexts, as a dependency in
`a` and as a root file in `b`. These are distinct modules when their
interpretations differ, and one module when they don't (see
[Caching](#architecture)). The features that follow a load into
another file say which context they use (see [Features](#features)).

A root file in the default project has no context of its own: each
file it loads is interpreted in its own project. The default project
describes only a directory that nobody described, and giving its
subdirectories its `//` would change the meaning of files that are
opened from there.

## The static description

The static description is a hand-written file named `starlark.json`,
at a project's root. The server reloads it when it changes. It names
no command, so opening a repository never runs anything the
repository controls (see [Security](#security)). A host's driver
describes a project with the same packages (see [Hosts](#hosts)). Its
JSON Schema is
[`hostapi/description.schema.json`](../hostapi/description.schema.json).
Go programs read and write it with the `Description` type of package
`go.starlark.net/hostapi`.

```json
{
  "version": 1,
  "packages": [
    {
      "name": "//",
      "root": "app",
      "include": ["**/*.star"],
      "exclude": ["vendor/**"],
      "labels": {
        "@dep": "../dep",
        "@host": "/abs/cache/host-stubs/v1",
        "@env": "/abs/cache/env"
      },
      "predeclared": [
        {"files": "tests/**/*.star", "interface": "/abs/cache/env/app-tests.stari"},
        {"files": "**/*.star", "interface": "/abs/cache/env/app.stari"}
      ],
      "dialect": {"typeSyntax": true, "staticTypeCheck": true, "checkUntypedCalls": true}
    },
    {"name": "@dep", "root": "../dep"}
  ]
}
```

Relative paths are relative to the directory of `starlark.json`.
Unknown properties are errors. An invalid description is reported as
a diagnostic at the top of each open file of the project, "invalid
project file: …"; the server then uses the
[defaults](#files-outside-any-project).

### version

Must be `1`.

### packages

Packages are separate label namespaces.

- **Membership.** A file belongs to the package with the innermost
  `root` that contains it. Package roots may nest.
- **Label directories.** A file outside every root but inside a
  directory that a package maps a label to belongs to that package,
  except that `//` means the label's directory, and it has no
  predeclared environment. Such directories include a directory of
  host interface files mapped to `@host`. This lets those files load
  each other with `//` labels (see
  [Unusual choices](#unusual-choices-and-why)).
- **Directories outside the project.** Label directories (and package
  roots) are often outside the project's directory, in a cache, with
  no description above them. Their files are interpreted in the
  project when it loads them (see
  [Files loaded by another file](#files-loaded-by-another-file)), and
  belong to it when opened (see
  [Finding the project of a file](#finding-the-project-of-a-file)). So
  a `.star` module in a cache directory, loaded through `@std//names`,
  gets the predeclared environment of a package rooted there, and its
  `//` labels resolve against its directory.

The fields of a package are:

- `name`: names the package in messages. It defaults to the root.
- `root` (required): the directory of the package's files.
- `include` and `exclude`: globs, relative to the root, that select
  the package's files for project-wide operations (workspace symbols,
  references, renaming, the check command, preloading). `include`
  defaults to `["**/*.star"]`.
  - In a glob, `**` matches any number of path segments, and `*`, `?`
    and `[...]` match within a segment.
  - Directories whose names start with `.` are skipped.
- `labels`: maps the repository part of a label, `//` or `@name`, to a
  directory. `//` defaults to the root.
- `repoDefault`: the file that a label naming only a repository,
  `@name`, loads: a slash-separated path relative to the repository's
  directory, such as `"lib.star"`. Then `load("@redis", "x")` means
  `load("@redis//lib.star", "x")`. Without it, `@name` is an invalid
  label. (Bazel resolves `@repo` to `@repo//:repo`; since the default
  file differs between hosts, it is configurable here.)
- `predeclared`: a list of `{"files": glob, "interface": file}`
  entries. The first entry whose glob (relative to the root) matches a
  file gives that file's predeclared environment.
- `dialect`: the [file options](../syntax/options.go) of the package's
  `.star` files. The keys are `set`, `while`, `topLevelControl`,
  `globalReassign`, `recursion`, `typeSyntax`, `tolerateInvalidTypes`,
  `staticTypeCheck`, `dynamicTypeCheck` (which has no effect on the
  server) and `checkUntypedCalls`. A missing key has its default:
  - `typeSyntax` and `staticTypeCheck` default to true;
  - the others default to false.

  Interface files always use the interface-file options.
  `hostapi.DialectOf` gives the dialect of a host's `syntax.FileOptions`.

## Hosts

A host describes its projects itself. It installs a **manifest**
naming the marker files of its projects and a **driver** command; for
each project the server runs the driver, which prints a description
of the project. The Go types and helpers are in package
`go.starlark.net/hostapi`. This follows gopls and `go list` (or
`GOPACKAGESDRIVER`), rust-analyzer and `cargo metadata`, terraform-ls
and `terraform providers schema -json`, and the connection files of
the Build Server Protocol.

### Manifests

A manifest is a JSON file, `<name>.json`, in a manifest directory. Its
JSON Schema is
[`hostapi/manifest.schema.json`](../hostapi/manifest.schema.json).

```json
{
  "version": 1,
  "name": "garden",
  "markers": ["garden.yaml"],
  "command": ["/usr/local/bin/garden", "lsp-driver"]
}
```

- `version` must be `1`.
- `name` names the host; it matches `[a-z0-9][a-z0-9._-]*`.
- `markers` are base names of files (no separators or globs). A
  directory containing one is the root of a project of the host.
- `command` is the driver's argument list. It is run directly, not
  by a shell. `command[0]` is an absolute file name, or a name looked
  up in `PATH`. A host's install command usually records its own
  path. It should prefer one that stays valid when the host is
  upgraded, such as a link that a package manager maintains, over a
  versioned directory that an upgrade removes. If the program no
  longer exists or isn't executable, the server says so plainly, on
  the marker and in a message, names the manifest file, and asks for
  the host's install command to be run again.

The server searches for manifests in this order; the first manifest
of a host name wins:

1. the hosts given by the client: the `hosts` initialization option
   and the `hosts` [setting](#settings), each an array of manifest
   objects, in that order (and `-host` files for `check` and `hosts`);
2. each directory in `$STARLARK_HOSTS_PATH` (separated like `PATH`);
3. the user's directory, `starlark/hosts` in the user configuration
   directory (`os.UserConfigDir`: `$XDG_CONFIG_HOME/starlark/hosts`,
   by default `~/.config/starlark/hosts`, on Linux; the platform's
   equivalent elsewhere), `hostapi.UserManifestDir`;
4. on Unix, `starlark/hosts` in each directory of `$XDG_CONFIG_DIRS`
   (by default `/etc/xdg`), for manifests installed by system
   packages.

`hostapi.ManifestDirs` returns the directories of 2 to 4. Every file
in a directory whose name ends in `.json` and doesn't begin with `.`
is read, in order of name. A file that can't be read or is invalid
(unknown fields are errors) is logged and shown once as a message,
and the others still load. An invalid manifest given by the client is
reported the same way. The server reads the manifests again when a
file in a manifest directory changes or the `hosts` setting changes.

### The driver

For a project, the server runs the driver in the project's root, with
the server's environment, and a request on its standard input:

```json
{"version": 1, "root": "/home/me/beds", "marker": "garden.yaml", "interfaceVersions": [1]}
```

- `root` is the absolute directory that contains the marker, and
  `marker` the marker's base name.
- `interfaceVersions` are the versions of the interface-file language
  the server reads.

The driver prints a response on its standard output and exits with
status 0:

```json
{
  "version": 1,
  "interfaceVersion": 1,
  "packages": [
    {
      "root": ".",
      "labels": {"@garden": "/home/me/.cache/garden/stubs/v1"},
      "predeclared": [{"files": "**/*.star", "interface": "/home/me/.cache/garden/stubs/v1/env.stari"}]
    }
  ],
  "inputs": ["garden.yaml", "beds/**/*.yaml"],
  "diagnostics": [{"line": 3, "col": 7, "severity": "warning", "message": "unknown bed kind"}]
}
```

- `packages` are as in [the static description](#packages).
- `inputs` are globs of the files on which the description depends:
  `**` matches any number of path segments, and `*`, `?` and `[...]`
  match within one. A relative glob may begin with `../` segments; a
  glob may also be absolute. A change to a matching file runs the
  driver again.
- `diagnostics` are problems the host found, such as an invalid marker
  file. `file` is the file (the default is the marker file); `line`
  and `col` are 1-based, `col` counted in Unicode code points, and 0
  means the whole file or line; `severity` is `error` (the default),
  `warning` or `info`; `message` is required.
- **Paths.** Relative paths (package roots, label directories,
  interface files, inputs, the files of diagnostics) are relative to
  the request's `root`. Absolute paths are allowed everywhere;
  interface files in a cache are usually absolute.
- **Versions.** `version` is `1`. `interfaceVersion` must be one of
  the request's `interfaceVersions`. A server that gets another
  reports "host garden writes interface version 2; this starlark-lsp
  reads [1]; upgrade starlark-lsp" (or "upgrade garden", for an older
  version). A driver that can't write any of them fails, saying which
  to upgrade.
- **Failure.** On failure the driver exits with a non-zero status and
  writes the reason to standard error; the server quotes the start of
  it (4 KiB). Unknown fields in the response are errors. The
  response's JSON Schema is
  [`hostapi/response.schema.json`](../hostapi/response.schema.json).

A driver written in Go calls `hostapi.Main`, which reads the request,
checks the interface versions, fills in `version` and
`interfaceVersion` if they are 0, validates the response, and writes
it, or prints the error and exits with status 1.

**What a driver may do.** A driver is a query, like `go list` or
`cargo metadata`:

- it runs once per query and exits; it isn't a server;
- it reads the project (the marker, the files that its answer depends
  on, which it lists in `inputs`);
- it writes only into the host's own cache directory: generated
  interface files belong there (see
  [Where generated files live](#where-generated-files-live-and-why)),
  written atomically (to a temporary file, then renamed), and
  rewritten only when their contents change;
- it doesn't write into the project, change the user's files, or
  start processes that outlive it;
- it shouldn't need the network: the server runs it when a file is
  opened, and the user may be offline. A host whose stubs come from
  elsewhere (a schema registry, a package index) should fetch them
  when its own commands run, and have the driver use what is cached,
  reporting what is missing as a diagnostic.

The server kills a driver that takes more than 5 minutes.

### Views

The server keeps a **view** of each host project, identified by the
host's name and the project's root.

- **First query.** The server runs the driver of each host project
  in the workspace folders when it starts, and of any other when one
  of its files is first used, right away. Until the driver answers,
  the project's files use the [defaults](#files-outside-any-project),
  and their diagnostics aren't published; when the driver answers, the
  server computes them. (This keeps every request on one consistent
  snapshot, instead of blocking requests on a program that may be
  slow.)
- **Running the driver.** It runs in the background, with work-done
  progress "Querying ‹host›", for at most 5 minutes. Only one run of a
  view's driver is in progress at a time; a change during a run starts
  another after it. When the server exits, a running driver is killed
  (with the processes it started, on Unix).
- **When it runs again.** After a pause (`hostQueryDelay`, 500ms by
  default), when one of these changes: a file matching `inputs`, the
  marker file, the host's manifest file, or the driver program (by
  size and modification time). The server learns of changes from the
  client's file watchers; without them, it compares the files' states
  on disk at the same moments as for
  [other files](#protocol). It always checks the driver program and
  the manifest that way, since clients don't watch them.
- **Success.** The server uses the new description, discards
  everything it has read from disk (the host may have regenerated its
  interface files), and computes diagnostics again. The driver's
  diagnostics are published on the files they name, open or not,
  alongside the server's own, and replace those of the previous
  response.
- **Failure.** A driver program that can't be started, a non-zero
  exit, a timeout, an invalid response or an unsupported interface
  version is an error diagnostic on the marker file (open or not) and
  a message. The last good description stays in use, with its
  diagnostics. The next success clears the error.

A file loaded by a file of another project that knows it doesn't need
its own project's view (see
[Files loaded by another file](#files-loaded-by-another-file)), so it
runs no driver of its own until it is opened.

## Load labels

A load statement's module string is a label. A label resolves to a
file name as follows, given the package of the loading file (in the
context of the root file; see
[Files loaded by another file](#files-loaded-by-another-file)):

| Label | Resolves relative to |
|---|---|
| `//path/to/x.star` | the package's `//` directory |
| `//path/to:x.star` | the same; Bazel's `pkg:name` is `pkg/name` |
| `@name//path/to/x.star`, `@name//path/to:x.star` | the directory of `labels["@name"]` |
| `@//path/x.star` | the same as `//path/x.star` |
| `:x.star`, `x.star`, `sub/x.star` | the directory of the loading file (relative labels) |
| `@name` | the file `repoDefault` in the directory of `labels["@name"]`, if the package has a `repoDefault` |

- **Paths** use `/`. A path may not contain empty, `.` or `..`
  segments, so a label can't escape the directory it is relative to.
- **Extensions.** A label may omit the extension. Then `path.stari` is
  tried first, then `path.star`.
- **Interface files win.** A label naming `x.star` also prefers
  `x.stari` if it exists, as Python type checkers prefer `.pyi` to `.py`.
- **Errors.** An unknown repository, an invalid label, a file that
  doesn't exist, a load cycle, or a symbol that the module doesn't
  export is a diagnostic at the load statement.

Every label the editor writes (label completion and auto-import)
must also load at run time, where interface files don't exist. So it
writes labels the same way:

- a module with a source file `x.star` is written `x.star`, with its
  extension, even when an interface file `x.stari` beside it is the
  file the editor loads;
- a module with only an interface file `x.stari` is a native module,
  which the host implements itself (as a C extension of Python has
  only a `.pyi` stub). It is written without an extension, `x`. A
  `.stari` label is never written;
- `@name` alone is written when the package has a `repoDefault` and
  `@name` loads the same file;
- among the labels for the file, the shortest is chosen, with `//`
  preferred among labels of equal length.

It never writes a label that doesn't resolve, or that loads another
file. This follows Bazel and Buck2, whose labels always name files
with their extension; a module that exists only as a stub has no file
to name, so its label names the module, as a Python import does. The
resolver still accepts labels without an extension and `.stari`
labels, and interface files load each other with `.stari` labels.

`Package.Label` (package `internal/workspace`) chooses among the
labels the same way, without consulting the file system: it keeps the
extension of the file name it is given, and writes `@name` alone only
if that label resolves to exactly the file (`Package.RepoLabel`). The
editor, which reads the file system, chooses which file to name and
drops `.stari`.

## Predeclared environments and interface files

A `.star` file's names are resolved in three layers:

1. the Starlark universe, plus the universal type names (`Any`,
   `Mapping`, `Sequence`, `Literal`, `Callable` and the rest);
2. the predeclared environment: the exports of the interface file of
   the first matching `predeclared` entry (`iface.NewEnv`). Its type
   names may be used in annotations;
3. the file's own loads and globals.

Interface files have no predeclared environment. They load what they
need, and `Literal`, `TypedDict`, `Required` and `NotRequired` are
available in them without loading. An environment's interface file
loads host modules through labels, so its directory should be mapped
to a label (such as `@env` above) to make it part of a package. Names
that begin with `_` are not exported, so an interface file can't
predeclare them (see [Known limitations](#known-limitations)).

See [types.md](types.md#interface-files) for the syntax of interface
files. Everything the server does in `.star` files also works in
`.stari` files: diagnostics, hover, go to definition (on a type in a
field annotation, a return type, a loaded type), references, symbols
and so on. Generated interface files usually live outside the
workspace, in a cache directory. The server watches them, and
[rename](#references-document-highlight-and-rename) refuses names
declared in them.

## Files outside any project

A file with no project (no `starlark.json` or host marker in its
directory or any ancestor, and in no package of a known project)
still gets every feature, in the *default project* of its directory:

- the file's directory is the root of its only package, and `//` maps
  to it;
- the universe and the universal type names are the only predeclared
  names, so `Mapping`, `Sequence` and `Any` are known, and undefined
  names are reported;
- the dialect has the defaults above: the type syntax and static
  checking of annotated code are on, and `checkUntypedCalls` is off.

A workspace folder without a description is treated the same way, as
a project of the `.star` files under it. The files of a host project
use the default project until the host's driver first answers, and
the files of a project whose description is invalid use it too.

## Settings

The server reads these from the `starlark` section of the client's
configuration (`workspace/configuration`), at startup and when they
change:

- `diagnosticDelay`: the pause after a change before diagnostics are
  computed, in milliseconds (default 200).
- `hostQueryDelay`: the pause after a change to a host project's
  inputs before its driver runs again, in milliseconds (default 500).
- `hosts`: an array of host [manifests](#manifests), as JSON objects,
  used before the installed ones. A client must take it only from
  the user's own settings, never from a project's (see
  [Security](#security)).

The initialization option `hosts` (in `initializationOptions`) is the
same as the `hosts` setting, for clients that start the server with a
host of their own. Go programs set the delays with `lsp.Options`.

## Features

Every feature works across files through loads. They use the checker's
types: `types.Table`, binding types, and the expected type of
expressions. For tools, `types.Infer` also infers the types of
unannotated code, without reporting errors in it. Each feature works
in `.star` and `.stari` files.

Features on a file use the modules loaded on its behalf, in its
project (see
[Files loaded by another file](#files-loaded-by-another-file)): the
hover of a name loaded from another project's file shows the types of
this project. Go to definition jumps to a file and position, and the
file opened there is a root file of its own project.

### Diagnostics

The server reports diagnostics for the files open in the editor, as
pyright does by default. They cover:

- parse errors;
- resolve errors, with "did you mean" suggestions;
- load errors;
- type errors, according to the package's dialect;
- errors in the static description;
- the [diagnostics of a host's driver](#views), and its failures, on
  the files they name, open or not;
- markers that another host's marker overrides.

Diagnostics are updated while typing, after a short pause (200ms by
default; set it with the `diagnosticDelay` setting). The server
publishes them with `textDocument/publishDiagnostics`, each set
tagged with the document's version. It sends a file's diagnostics
again only when they change, and an empty list when they're gone.
After any change, it recomputes the diagnostics of every open file,
since a change to one file can change those of the files that load
it, in any project.

The server doesn't offer pull diagnostics (`textDocument/diagnostic`,
LSP 3.17). Every client supports push, and it's what most language
servers use, gopls, rust-analyzer and clangd among them. Pull lets
the client decide when diagnostics are computed. That matters when
they're expensive, but checking a file here takes milliseconds and
the results are cached. Offering both would mean two code paths, and
diagnostics of files that aren't open would need pushing anyway, or
workspace pull.

A diagnostic with a spelling suggestion carries it in its `data`, for
the quick fix.

### Completion

Trigger characters: `.` `"` `'` `/` `=` space `:` `-` `(` `@`.

- **Names in scope.** Locals, globals, loaded names, predeclared
  names and the universe, each with its kind and, as its detail, its
  type or signature.
- **After `.`.** The fields and methods of the receiver's type:
  - records, dict shapes, and application types (through
    `HasFieldNames`);
  - the class fields (static methods) of a record's class, after its
    name, such as `Garden.`;
  - the built-in methods of `str`, `bytes`, `list`, `dict` and `set`.

  The detail is the read type. If the receiver's type isn't known
  because of a type error, such as a field of an optional value, the
  server still offers the fields of the type without `None`.
- **Keyword arguments** of the enclosing call, from the callee's
  signature. Arguments already given, by keyword or by position, are
  left out. The detail is the parameter's type, plus " (required)"
  where it applies.
- **Dict-literal keys**, when the expected type of the dict is a dict
  shape or a union containing one. This includes:
  - nested dicts, such as a dict in a list in a field of a shape;
  - list elements, such as `xs[0] = {"‸"}`.

  Keys already present are left out, and the detail is the key's type,
  plus " (required)". Inside quotes the item inserts the key; at a bare
  key position it inserts `"key": `. A constant index `x["‸"]` offers
  the keys of `x`'s type.
- **String literal values**, when the expected type contains `Literal`
  types. That covers arguments, list elements and dict values. In a
  path type `T["‸"]` it offers the paths of `T`: the fields, with `[]`
  variants for lists and mappings, one segment at a time.
- **Load labels.** The repositories (`//`, `@name//`, and `@name`
  alone if its `repoDefault` file exists), then the directories and
  Starlark files under the typed directory, written as in
  [Load labels](#load-labels). `x.star` and `x.stari` are one module
  (a label naming `x.star` loads `x.stari`), so when both exist only
  `x.star` is offered; it is also the label that loads at run time.
  An interface file `x.stari` with no `.star` beside it is offered as
  `x`.
- **Load symbols.** The names the module exports, with their types,
  also in an empty string (`load("//x.star", "‸")`).
- **Auto-import.** Names exported by the modules reachable from the
  file's package (the files under its label directories) that the
  file hasn't loaded, loaded in the file's project. They are matched
  by prefix, ignoring case, and the list is marked incomplete after
  100 items. Each item carries `additionalTextEdits` that do one of
  two things:
  - add the name to an existing `load` of that module;
  - add a new `load` statement after the others, or at the top after
    the module docstring, with a label written as in
    [Load labels](#load-labels).
- **Type names** inside annotations.

Code being typed often doesn't parse: `x.` has no field name, `f(a,`
is unclosed, `{"k` has no value. The server then analyzes a copy of
the file in which the cursor holds a placeholder identifier, followed
by whatever closes the open brackets and string, and `: None` at a
dict key.

A syntax error elsewhere in the file doesn't switch the features off
either. For hover, definition, references, completion and the other
features, the server analyzes a repaired copy of an open file that
doesn't parse. In that copy, the top-level statements that don't
parse are replaced by spaces, keeping line breaks, so every other
position is unchanged. It blanks first the statements changed since
the last version of the file that parsed, then the statement of each
remaining error. If an error is at the start of a statement, it tries
the statement before it first, which is where an unclosed bracket
usually is. Diagnostics still come from the file itself, so only the
syntax error is reported until it is fixed.

### Hover

Hover returns Markdown: a `starlark` code block with the declaration
or signature, then the docs.

Hover, completion details and signature help print types with the
names of the type aliases that denote them. A union equal to an
alias, or containing all of its elements, is shown by the alias's
name: `season: Season | None`, not the four literals. The aliases
come from the file (its own and the ones it loads), its environment,
and the modules it depends on, in that order of preference. Other
unions show at most 12 elements (`Literal["a", "b", … 288 more]`).
The hover of an alias shows what it denotes, up to 50 elements.

- **Assignment targets** `x = v` show the type of the assigned value
  where the variable's type would be `Any`, as in code without
  annotations, where the checker gives the target `Any` and only its
  uses the type of the value. Pyright shows the narrowed type of an
  assignment target the same way. A variable declared `x: Any = v`
  shows `Any`. Go to type definition uses the same type.
- **Field reads** show the read type (`(field) Probe.httpGet:
  HTTPGetAction | None`). When the assign type differs, the line
  "Accepts `‹assign type›` on assignment." follows.
- **Writes** show the accepted type. Writes are:
  - keyword arguments;
  - dict keys in a literal with a shape;
  - assignment targets `x.f = ...` and `x["k"] = ...`.
- **Links.** A "Type: [`T`](file:///…#L12)" line links the named types
  in a value's type to their declarations, including those in
  interface files.
- **Docs** come from several places:
  - docstrings of defs and modules;
  - field docstrings, and the docstring after a variable or alias;
  - `HasDoc`, `HasFieldDocs` and `HasParamDocs`;
  - the `Args:` section of a def's docstring, for parameters.
- **Labels** in load statements show the module's file and docstring.
  **Path types** `T["a.b"]` show the type at the path.

### Signature help

Signature help gives the callee's signature with parameter types and
docs, and the active parameter. A keyword argument selects its
parameter by name. An argument being typed after keyword arguments
selects the first parameter not yet given. Trigger characters are `(`
and `,`; it retriggers on `=`.

### Go to definition

- **Names** go to their binding, through loads to the defining file
  and line, following re-exports. A re-export is `x = y` where `y` is
  loaded (or, in an interface file, any alias).
- **A load label** goes to the module file. **A load symbol string**
  goes to the symbol's definition.
- **An attribute or field** goes to its declaration, such as the
  field's line in an interface file. **A dict key** in a literal with
  a shape goes to the key's declaration.
- **A keyword argument** goes to the parameter, or for a record
  constructor, to the field.
- **Type names and path types** in annotations go to the type's
  (or field's) declaration.

### Go to type definition

Go to type definition goes to the declaration of the expression's type.
It unwraps `None` unions and collection element types, so the loop
variable of `for c in d.spec.containers:` goes to `Container`. It works
for keyword arguments, dict keys, attributes, variables (including
the target of an assignment, as for hover) and loop variables.

### References, document highlight and rename

References are scope-aware and cross-file.

- **Where.** The server searches the files of the project of the file
  of the request and the open files, plus the interface files under
  the project's package roots.
- **In which context.** Every file searched is analyzed on behalf of
  the file of the request, in its project (see
  [Files loaded by another file](#files-loaded-by-another-file)),
  since the symbol's types are that project's. So in the example
  there, the references to the field `x` of `a`'s `Foo`, sought from
  `a/main.star`, include `foo.x` in `b/lib.star`, whose `foo` is `a`'s
  `Foo` when `a` loads it; sought from `b/lib.star`, they are those of
  `b`'s `Foo`. Each file is searched once, in one context, so a
  location is never reported twice. Rename and incoming calls search
  the same way.
- **What counts.** A name's references are the identifiers whose
  binding leads, through loads and re-exports, to the same
  declaration, under the same name. They also include:
  - the strings of `load` statements that load it;
  - for a function's parameter, the keyword arguments at the call
    sites of that function;
  - for a field or key, keyword arguments of the record constructor.
- **Highlight.** Document highlight is references within the file,
  with assignments marked as writes.

**Possible references.** When an attribute is accessed on a value of
unknown type (`Any`) with the same name as the field being sought, the
access is a possible reference. References include it. Rename puts it
under the change annotation "Possible references" with
`needsConfirmation`, when the client supports change annotations, and
otherwise leaves it out.

**Rename.**

- Renaming a loaded symbol updates the load strings.
- References under another name (aliases) are not renamed.
- `prepareRename` refuses these:
  - predeclared names and built-ins;
  - names declared in interface files;
  - fields declared outside the project's package roots (such as
    generated host interface files).

  Fields declared in the project's own interface files may be renamed.

### Symbols

- **Document symbols** are hierarchical. They cover defs (with nested
  defs), top-level assignments (constants have all-uppercase names),
  type aliases, and classes in interface files with their fields,
  properties and methods.
- **Workspace symbols** match the query as a case-insensitive
  subsequence, across the projects of the workspace folders, the
  label directories of their packages, and the open files. The limit
  is 500 results.

### Call hierarchy

Call hierarchy shows the incoming and outgoing calls of defs, across
files. A call at top level comes from the file, shown as a module
item. Incoming calls are sought as references are, in the project of
the function's file.

### Code actions

- **Quick fix** "Change to ‹suggestion›", for each diagnostic with a
  spelling suggestion: undefined names, unknown fields, keys, keyword
  arguments, and fields in path types.
- **`source.organizeImports`** "Organize loads":
  - sorts the load statements by label, and their names;
  - merges duplicate loads of a module;
  - removes unused loaded names, and loads left empty.

### Formatting

Formatting uses buildifier's printer, `github.com/bazel-contrib/buildtools/v10/build`
(the current home of `bazelbuild/buildtools`), as a library, as gopls
embeds gofmt. It formats a file as buildifier formats a `.bzl` file.
The formatter is package `go.starlark.net/syntax/format`, which hosts
can import without the server.

- **String literals in type expressions.** buildtools parses
  annotations but not the string literals inside type expressions
  (`Values["image.tag"]`, `T["spec.items[]"]`, `Literal["a"]`). Until it
  does, the formatter hides each such literal behind a placeholder
  identifier before formatting, and restores it afterwards. **Proper
  support in buildtools is the long-term fix**, after which the
  workaround can be removed.
- **Long unions.** Multi-line parenthesized unions are formatted with
  a trailing `|` on each line but the last, and the parser accepts
  that:

  ```python
  type Value = (
      int |
      str |
      list[str]
  )
  ```
- **Interface files.** buildtools can't parse the `class` statements
  and decorators of interface files, so formatting such a file is an
  error. Interface files without classes are formatted. The stub
  writer's output is already in canonical form.

## Protocol

The protocol types (package `go.starlark.net/lsp/protocol`) are
generated from the official LSP 3.17 `metaModel.json`. The metaModel
and its generator live in the repository, as gopls keeps them, and
`go generate ./lsp/protocol` regenerates the types.

The server:

- **Text sync.** Uses incremental text sync.
- **Position encoding.** Negotiates it between UTF-8, when the client
  offers it, and UTF-16, the default.
- **Cancellation.** Honours `$/cancelRequest`: a cancelled request
  fails with `RequestCancelled`, and long requests (references, rename,
  workspace symbols, call hierarchy) stop early. They stop between
  files, not within the check of a single file. Checking a file takes
  milliseconds, and the result is shared by every request on the
  snapshot, so interrupting it for one cancelled request would only
  repeat the work for the next.
- **Progress.** Reports work-done progress while a project loads
  ("Loading ‹dir›/‹description or marker file›", or "Loading ‹dir›"
  for a default project; the server preloads the files of the
  workspace's projects so later requests are fast), and while a
  host's driver runs ("Querying ‹host›").
- **Workspace folders.** Supports multiple workspace folders, with
  `workspace/didChangeWorkspaceFolders`.
- **Watched files.** Registers `workspace/didChangeWatchedFiles`
  dynamically, when the client supports it, for:
  - `**/starlark.json`, `**/*.stari` and `**/*.star`;
  - `**/‹marker›` for each marker of the registered hosts;
  - the `inputs` of host projects;
  - the label directories and environment directories outside the
    workspace;
  - `*.json` in the manifest directories.

  Watchers of directories outside the workspace are relative patterns
  where the client supports them.

  It registers again when the set of watchers changes.

  If the client can't register watchers, or rejects them, the server
  checks the files it has read from disk itself. It compares their
  size and modification time when a file is opened or saved, and
  before references, rename and workspace symbols. A changed file is
  handled as if the client had reported it. Without watchers, the
  server only notices files that it has read, and, for a host
  project, the files matching its `inputs` and the directories that
  may hold them.
- **Diagnostics.** Pushes them (`textDocument/publishDiagnostics`).
- **Configuration.** Reads the `starlark` section of
  `workspace/configuration`, at startup and on
  `workspace/didChangeConfiguration` (see [Settings](#settings)).
- **Messages.** Shows `window/showMessage` when a driver fails (again
  only if it then fails differently), and once for each invalid
  manifest or marker conflict.
- **Rename edits.** Uses `documentChanges` with change annotations in
  rename edits when the client supports them, and `changes`
  otherwise.

## Architecture

The server is in layers, whose dependencies point downward only. A
test, `internal/layering_test.go`, checks the imports of every package
against a table of rules.

| Layer | Packages |
|---|---|
| language | `syntax`, `resolve`, `types` |
| static loading | `types/iface`, `types/stubgen` |
| host contract | `hostapi`: manifests, requests, responses, descriptions; imports only the standard library and `syntax` |
| project model | `internal/workspace`: manifests in use, discovery, running drivers, resolved projects, label resolution |
| session | `internal/session`: snapshots, open files, what was read from disk, loading modules in contexts, repairing files that don't parse; no protocol types |
| features | `internal/ide`: hover, completion, references, rename, symbols, call hierarchy, code actions, diagnostics, `Check`, as functions of a snapshot, in the data types of `lsp/protocol`, with no connection or server state |
| server | `lsp`: JSON-RPC, capabilities, watched files, progress, settings, publishing diagnostics, the views of host projects; exports only `Serve` and `Options` |
| host testing | `hostapi/hosttest`: `Check` and `Loader` for a host's tests, over the session and the features, without the server |
| programs | `cmd/starlark-lsp` |

As in gopls, the server's state is a sequence of immutable snapshots
(package `internal/session`).

- **Snapshots.** Every change (an edit, a file changed on disk, a
  reloaded description) makes a new snapshot from the previous one. A
  snapshot holds the contents of open files and memoizes what it
  reads from disk, the projects it finds, and the modules it loads.
- **Contexts.** A snapshot loads modules in *contexts*, one per
  project of a root file, each with its own `iface.Loader` whose
  callbacks interpret files in that project (see
  [Files loaded by another file](#files-loaded-by-another-file)). The
  modules a snapshot loads are memoized by context and file name.
- **Views.** The server owns the views of host projects (in
  `lsp/views.go`) and runs their drivers. A snapshot holds the hosts in
  use and an immutable copy of each view's last good description and
  last error. A driver's answer makes a new snapshot through the same
  path as any other change.
- **Directory index.** The file lists that references, rename,
  workspace symbols, auto-import and load-label completion need come
  from directory listings that are memoized like file contents. They
  are shared with later snapshots until the directory changes. Before
  those requests, and when a file is opened or saved, the server
  compares each listed directory's modification time with the one
  recorded, and reads again only the directories that changed. A
  directory listed less than two seconds after it last changed is
  always read again, in case the file system's clock is coarse.
  Reported creations and deletions of files also drop the listings of
  their directories. Open files that haven't been saved are included.
- **Requests.** A request runs on the snapshot that was current when
  it arrived, concurrently with later messages.
- **Caching.** Parsing, resolving and type-checking are cached in an
  `iface.Cache` shared by all snapshots and contexts. The key is a
  hash of each module's file name, contents, options, environment (or
  the error loading it) and the keys of its dependencies (or the
  errors resolving them). So a module is checked again only when it
  or one of its dependencies through loads changes, and a file loaded
  in two contexts is one module unless its interpretations differ.
  `types.Info` and the type printer are computed once per module.
- **Eviction.** After each round of diagnostics, the cache keeps only
  the latest module of each file as a root file, the modules of the
  current snapshot in every context, and their dependencies.

With 1,000 records and a 300-member literal type in one module set,
warm completion and hover answer in well under a millisecond, and
completion of the literal's values in a few milliseconds
(`TestScale`).

## How a host integrates

1. **Generate interface files** from the Go types the runtime uses,
   with package `go.starlark.net/types/stubgen`. Typically there is one
   interface file per module the host provides, and one per predeclared
   environment.
2. **Write them into the host's cache directory**
   (`os.UserCacheDir`), such as `~/.cache/garden/stubs/v1`, keyed by
   what they depend on: the host's version, or, if they depend on the
   project, the project. Not into the user's project.
3. **Add a driver subcommand** (such as `garden lsp-driver`) that
   calls `hostapi.Main`. Given the request, it reads the marker,
   makes sure the interface files are in the cache, and returns the
   packages: label directories for the host's interface files (for
   example `@garden`), the `predeclared` entries, and the dialect
   (`hostapi.DialectOf` of the options the host runs files with). It
   lists in `inputs` the files its answer depends on, and reports
   problems in the marker as `diagnostics`. See
   [what a driver may do](#the-driver).
4. **Add an install command** (such as `garden install-editor-support`)
   that writes the manifest with `Manifest.Write(dir)`, where `dir` is
   `hostapi.UserManifestDir()`, and `command[0]` a stable path to the
   host. A system package can install the manifest into
   `/etc/xdg/starlark/hosts` instead.
5. **Test it** with package `go.starlark.net/hostapi/hosttest`, in
   process: call the driver's handler with `hosttest.Request(root,
   marker)`, then
   - load each generated interface file with `hosttest.Loader(req,
     resp)` and compare it with the Go types with
     `stubgen.CompareModule`, a test in the manner of mypy's stubtest,
     so that the two can't drift apart;
   - check example projects with `hosttest.Check(req, resp, paths...)`,
     which reports what `starlark-lsp check` would, without running a
     program or reading installed manifests.

   `hosttest.CheckStatic` and `hosttest.StaticLoader` do the same for
   a static description.
6. **Optionally, run `starlark-lsp check` in CI**, with `-host` naming
   the manifest if it isn't installed there.

`starlark-lsp hosts dir` shows what the server will see. See the
examples of packages `hostapi` and `hostapi/hosttest`, and the example
host in [`editors/vscode/example-host`](../editors/vscode/example-host),
a complete host in one file whose driver derives an interface file
from a data file of the project.

Host-specific checks, such as lint, are out of scope. Deliver them
through standard formats like SARIF and the editors' linter
integrations.

## Unusual choices, and why

- **Label directories belong to packages.** Generated interface files
  usually live outside the workspace, in a cache, and load each other
  and are loaded by user files. Treating a label directory as part of
  the package that maps it gives those files a label namespace without
  a description of their own.
- **A loaded file is interpreted in its loader's project.** Two
  projects may map the same label to different interface files, and a
  dependency may have a description of its own. If each file were
  interpreted in its own project, the types that a dependency's
  functions take would not be those its dependent passes, and a
  correct program would fail to check, with errors such as "got value
  of type 'Foo', want 'Foo'". gopls type-checks a dependency in the
  view of its importer for the same reason; the cost is that a file
  can be checked twice, in two contexts.
- **The first query doesn't block.** Features on a host project's
  files answer from the defaults until its driver first answers,
  instead of waiting for a program that may be slow, so every request
  runs on one snapshot and tests are deterministic.
- **Completing incomplete code with a placeholder.** The Starlark
  parser doesn't recover from errors, and the dict-key, keyword and
  string completions above need the syntax tree around the cursor.
  For the same reason, the server blanks out the top-level statements
  that don't parse, instead of answering from the last version that
  parsed. That keeps positions the same in both copies, so no edit
  mapping is needed, and the rest of the file stays current.
- **`types.Infer`.** This infers the types of unannotated code for
  tools, without reporting errors in it, because hover and completion
  in unannotated user code are the main use of the server.
- **Possible references.** Starlark code often passes host objects
  through unannotated parameters, so a field rename that ignored them
  would miss real uses. As in rename tools for dynamic languages, the
  server proposes them, under a change annotation that needs
  confirmation.

### Where generated files live, and why

- **Nothing in the project.** A generated file in the user's
  repository must be ignored, kept up to date, and not edited, and it
  shows up in searches and reviews. The description comes from the
  driver, on demand, as `go list` answers gopls; the only file in the
  project is the marker, which the host needs anyway.
- **Stubs in the host's cache, as real files.** Interface files are
  written to disk, under `os.UserCacheDir`, rather than passed in the
  response. Go to definition, hover links and references then point
  at files that every editor can open, as rust-analyzer's and
  pyright's do for library sources and stubs. The server watches them
  and reads them again when the driver answers.
- **The manifest is install-time, per machine.** Which hosts exist,
  and where their programs are, is a fact about the machine, not
  about a project, like the kernels of Jupyter and the connection
  files of the Build Server Protocol. So the manifest is written once,
  by the host's install command, into a configuration directory, and
  a repository can't add one.

### Security

- **A static description can't name a command.** `starlark.json` is
  data: opening an untrusted repository runs nothing it controls. It
  can make the server read Starlark files anywhere the user can read
  (its label directories), and show them in hover and definition, as
  `tsconfig.json` paths can.
- **Commands come only from the user.** A driver runs only if its
  manifest was installed by the user (or the system administrator)
  in a manifest directory, or given by the client's settings. A
  client must take the `hosts` setting only from the user's own
  settings: the VS Code client declares it, and the server's path,
  with the `machine` scope, so that a workspace's settings can't set
  them.
- **What the trust implies.** A driver runs with the user's
  privileges, in the project's root directory, as soon as a file of
  the project is opened (or a workspace folder containing its marker
  is opened), with no prompt. Installing a host's manifest therefore
  means trusting the host to read any project marked by its markers
  without doing harm, as running the host's own commands in that
  project would. A host whose driver evaluates project code (rather
  than reading data files) should say so, and should not do it in
  its driver.

## Known limitations

- **Files that aren't open are read from disk.** The types of an open
  file come from the editor, and every open file's diagnostics are
  recomputed after any edit. A file that isn't open is read from disk,
  so the files that load it see an edit made outside the editor when
  it is saved and reported (by a watcher, or by the stat polling
  below).
- **Private predeclared names.** Names that begin with `_` are not
  exported, so an interface file can't declare them. A host's own
  Starlark sources that use private predeclared names (such as a
  standard library implemented in Starlark with `_internal` helpers)
  show those names as undefined when opened.
- **Stat polling.** Without file watchers, the server notices a
  change only when a file is opened or saved, or before references,
  rename and workspace symbols. It sees only the files it has read,
  and for a host project's `inputs`, at most 5,000 matching files and
  directories that may hold them, recorded at its last query; a change
  beyond those is noticed only with watchers. A change that keeps a
  file's size and modification time (within a coarse clock's tick) is
  not noticed.
- **The first answer.** Until a host's driver first answers, its
  project's files are analyzed with the defaults, and their
  diagnostics aren't published.

## Tests

The server's tests are marker tests, as in gopls, rust-analyzer,
pyright and clangd.

- **Fixtures.** Each fixture project in `lsp/testdata/*.txtar` is a
  txtar archive of source files, interface files and static
  descriptions. In a file, `‸` marks a cursor, and `#@ directive:
  expectation` comments next to it state the expected answer. See
  `lsp/marker_test.go` for the directives.
- **Encodings.** Every fixture runs with both position encodings.
- **The host fixture.** `host.txtar` is a made-up host, a garden
  planner. It has:
  - about 20 records and dict shapes, with nested shapes, asymmetric
    fields, required fields, non-identifier keys, cross-module loads
    and docstrings;
  - a predeclared environment with a context record, documented
    built-ins and literal-typed parameters;
  - two packages with a `@dep` label.
- **Contexts.** `contexts.txtar` has two projects that map `@t` to
  different interface files, one loading the other's file; both files
  are open and clean, and references are sought in each context.
- **Protocol tests** (`protocol_test.go`) cover diagnostics,
  progress, watched files, multiple folders, cancellation, the
  publication of diagnostics of files that aren't open, and the
  eviction of old modules, also of a file loaded in two contexts.
- **Host tests** (`host_test.go`) use the test binary itself as a
  fake driver (package `internal/drivertest`), whose answer, failure or
  delay a control file in the project root selects. They cover
  discovery, the features on files of a host project and on its
  cached interface files, a host project that loads the files of
  another, re-running the driver, failures, a missing driver program,
  the driver's diagnostics, single-flight runs, shutdown, client-given
  hosts and reloaded manifests. The tests set `$STARLARK_HOSTS_PATH`,
  `$XDG_CONFIG_HOME`, `$XDG_CONFIG_DIRS` and `$HOME` to temporary
  directories, so installed manifests don't affect them.
- **Scale test.** `scale_test.go` covers 1,000 records.
- **Check tests** (`internal/ide/check_test.go`) cover the engine of
  the check command, including host projects and contexts;
  `cmd/starlark-lsp` tests the command itself.
- **Host testing.** `hostapi/hosttest` has its own tests and example,
  and the example host's test runs its driver in process with it.
- **Unit tests** go with their code, such as contexts and eviction
  (`internal/session/context_test.go`), the repair of files that
  don't parse (`internal/session/repair_test.go`), and the cache keys
  of modules in two contexts (`types/iface/loader_test.go`).

The marker, protocol, host and scale tests, in `lsp`, drive a real
server over JSON-RPC.
