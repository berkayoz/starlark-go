# The Starlark language server

`starlark-lsp` (package `go.starlark.net/lsp`, command
`go.starlark.net/cmd/starlark-lsp`) is a language server for Starlark.
It gives any program that embeds Starlark (a *host*) editor support
for its users' files: diagnostics, completion, hover, navigation,
references, renaming, symbols, call hierarchy, code actions and
formatting. It is built on the static type system described in
[types.md](types.md).

The host doesn't embed or wrap the server. It supplies two kinds of
files:

- **interface files** (`.stari`), which declare the names it
  predeclares and the modules it provides (see
  [Interface files](types.md#interface-files));
- **a project file** (`starlark-project.json`), which says how load
  labels resolve and which interface files apply to which source files.

**This document and the server are unstable and may change.**

Contents:

- [Running the server](#running-the-server)
- [The project file](#the-project-file)
- [Load labels](#load-labels)
- [Predeclared environments and interface files](#predeclared-environments-and-interface-files)
- [The rebuild command](#the-rebuild-command)
- [Without a project file](#without-a-project-file)
- [Features](#features)
- [Protocol](#protocol)
- [Architecture](#architecture)
- [How a host integrates](#how-a-host-integrates)
- [Unusual choices, and why](#unusual-choices-and-why)
- [Tests](#tests)

## Running the server

```
starlark-lsp [serve] [-log file]
starlark-lsp check [-project file] [path ...]
```

With no subcommand (or `serve`), it serves the Language Server
Protocol over standard input and output. It accepts and ignores
`--stdio`, which some clients pass.

`starlark-lsp check` reports the parse, resolve, load and type errors
of files and directories, as the server would, one per line in the
form `file:line:col: message`. It exits with status 1 if there are
errors and 2 if something couldn't be read. It is meant for continuous
integration, like `tsc`, `pyright` and `gopls check`.

- A **file** is checked as it is.
- A **directory** stands for the files under it that belong to its
  project (the project's packages, `include` and `exclude`). Outside
  any project, that means the `.star` files under it.
- With no arguments, it checks the current directory.
- `-project file` uses that project file for every file, instead of
  the one found by walking up from each.

The same check is available to Go programs as `lsp.Check(paths, opts)`.

A minimal VS Code client is in [`editors/vscode`](../editors/vscode).

## The project file

The project file is named `starlark-project.json`. The server finds it
by walking up from a source file's directory, the way `tsconfig.json`,
`pyrightconfig.json` and `compile_commands.json` are found, and reloads
it when it changes. Its JSON Schema is
[`lsp/project/starlark-project.schema.json`](../lsp/project/starlark-project.schema.json).
Go programs can read and write it with package `go.starlark.net/lsp/project`.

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
  ],
  "rebuild": {
    "command": ["host-tool", "write-project"],
    "cwd": ".",
    "watch": ["**/host.yaml", "schema.star"]
  }
}
```

Relative paths are relative to the directory of the project file. A
file with an unknown property, or any other error, is reported as a
diagnostic at the top of each file of the project; the server then
uses the [defaults](#without-a-project-file).

### version

Must be `1`.

### packages

Packages are separate label namespaces.

- **Membership.** A file belongs to the package with the innermost
  `root` that contains it. Package roots may nest.
- **Label directories.** A file outside every root but inside a
  directory that a package maps a label to belongs to that package,
  except that `//` means the label's directory. Such directories
  include a directory of host interface files mapped to `@host`. This
  lets such files load each other with `//` labels. (See
  [Unusual choices](#unusual-choices-and-why).)
- **Files outside the project directory.** Such label directories
  (and package roots) are often outside the project file's directory,
  in a cache, with no project file above them. A file found there,
  for which walking up finds no project file, belongs to a project the
  server knows whose package root or label directory contains it: the
  project of the file that loaded it, if any, or else the first of the
  projects found so far (by walking up from other files and from the
  workspace folders), in order of their file names. So a `.star`
  module in a cache directory, loaded through `@std//names`, gets the
  predeclared environment of the package rooted there, and its `//`
  labels resolve against its directory. `starlark-lsp check` does the
  same without `-project`.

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
  `staticTypeCheck`, `dynamicTypeCheck` and `checkUntypedCalls`. A
  missing key has its default:
  - `typeSyntax` and `staticTypeCheck` default to true;
  - the others default to false.

  Interface files always use the interface-file options.

### rebuild

`rebuild` is optional; see [The rebuild command](#the-rebuild-command).

## Load labels

A load statement's module string is a label. A label resolves to a
file name as follows, given the package of the loading file:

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

`Package.Label` (package `lsp/project`) chooses among the labels the
same way, without consulting the file system: it keeps the extension
of the file name it is given, and writes `@name` alone only if that
label resolves to exactly the file (`Package.RepoLabel`). The editor,
which reads the file system, chooses which file to name and drops
`.stari`.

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
to a label (such as `@env` above) to make it part of a package.

See [types.md](types.md#interface-files) for the syntax of interface
files. Everything the server does in `.star` files also works in
`.stari` files: diagnostics, hover, go to definition (on a type in a
field annotation, a return type, a loaded type), references, symbols
and so on. Generated interface files often live outside the
workspace (in a cache directory). The server watches them, and
[rename](#features) refuses names declared in them.

## The rebuild command

Some hosts derive interface files by evaluating user code, for example
a schema written in Starlark. The project file can name a command that
regenerates the project's derived files, such as the project file
itself and the interface files:

- `command` (required): the program and its arguments. It is run
  directly, not by a shell.
- `cwd`: the working directory. It defaults to the directory of the
  project file.
- `watch`: globs of the files whose changes trigger the command.
  A glob is relative to the directory of the project file, and may
  begin with `../` segments to name files outside it, such as the
  schema files of a sibling dependency (`"../dep/**/*.star"`), as
  tsconfig's `include` accepts `../shared/**`; or it is an absolute
  path, as pyright's `extraPaths` are. A file matches a relative glob
  by its name relative to the project directory, and an absolute one
  by its absolute name. (`File.WatchPatterns` splits each glob into an
  absolute base directory and the rest.)

When the client reports a change to a watched file
(`workspace/didChangeWatchedFiles`), the server does the following:

1. It waits for a pause in changes, the rebuild delay (500ms by
   default; set it with the `rebuildDelay` setting).
2. It runs the command, one run at a time, with a work-done progress
   report titled "Rebuilding".
3. On success, it rereads everything from disk, including the project
   file and the interface files, then reloads the project and
   recomputes diagnostics.
4. On failure (a non-zero exit, or a run longer than five minutes), it
   keeps the last good state and reports the command's standard error
   in two ways:
   - through `window/showMessage`;
   - as a diagnostic at the top of each file that triggered the run.

   The next successful run clears the diagnostic. It is published
   whether or not the file is open.

gopls and rust-analyzer similarly ask the build tool for project
information.

## Without a project file

A file with no `starlark-project.json` in its directory or any
ancestor still gets every feature, with these defaults:

- the file's directory is the root of its only package, and `//` maps
  to it;
- the universe and the universal type names are the only predeclared
  names, so `Mapping`, `Sequence` and `Any` are known, and undefined
  names are reported;
- the dialect has the defaults above: the type syntax and static
  checking of annotated code are on, and `checkUntypedCalls` is off.

A workspace folder without a project file is treated the same way, as
a project of the `.star` files under it.

## Features

Every feature works across files through loads. They use the checker's
types: `types.Table`, binding types, and the expected type of
expressions. For tools, `types.Infer` also infers the types of
unannotated code, without reporting errors in it. Each feature works
in `.star` and `.stari` files.

### Diagnostics

The server reports diagnostics for the files open in the editor, as
pyright does by default. They cover:

- parse errors;
- resolve errors, with "did you mean" suggestions;
- load errors;
- type errors, according to the package's dialect;
- errors in the project file;
- failures of the rebuild command.

Diagnostics are updated while typing, after a short pause (200ms by
default; set it with the `diagnosticDelay` setting). The server
publishes them with `textDocument/publishDiagnostics`, each set
tagged with the document's version. It sends a file's diagnostics
again only when they change, and an empty list when they're gone.
After any change, it recomputes the diagnostics of every open file,
since a change to one file can change those of the files that load
it.

The server doesn't offer pull diagnostics (`textDocument/diagnostic`,
LSP 3.17). Every client supports push, and it's what most language
servers use, gopls, rust-analyzer and clangd among them. Pull lets
the client decide when diagnostics are computed. That matters when
they're expensive, but checking a file here takes milliseconds and
the results are cached. Offering both would mean two code paths, and
rebuild errors for files that aren't open would need pushing anyway,
or workspace pull.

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
  file hasn't loaded. They are matched by prefix, ignoring case, and
  the list is marked incomplete after 100 items. Each item carries
  `additionalTextEdits` that do one of two things:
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

- **Where.** The server searches the files of the project and the
  open files, plus the interface files under the project's package
  roots.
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
  subsequence, across the projects of the workspace folders and the
  label directories of their packages. The limit is 500 results.

### Call hierarchy

Call hierarchy shows the incoming and outgoing calls of defs, across
files. A call at top level comes from the file, shown as a module item.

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
  ("Loading …"; the server preloads each project's files so later
  requests are fast) and while the rebuild command runs.
- **Workspace folders.** Supports multiple workspace folders, with
  `workspace/didChangeWorkspaceFolders`.
- **Watched files.** Registers `workspace/didChangeWatchedFiles`
  dynamically, when the client supports it, for:
  - `**/starlark-project.json`, `**/*.stari` and `**/*.star`;
  - the rebuild command's watch globs, each as the directory of its
    leading segments without glob characters (resolving `../`) and the
    rest, as a relative pattern where the client supports them;
  - the label directories and environment directories outside the
    workspace, as relative patterns where the client supports them.

  It registers again when the set of watchers changes.

  If the client can't register watchers, or rejects them, the server
  checks the files it has read from disk itself. It compares their
  size and modification time when a file is opened or saved, and
  before references, rename and workspace symbols. A changed file is
  handled as if the client had reported it, including starting the
  rebuild command if the file matches its watch globs. Without
  watchers, the server only notices files that it has read.
- **Diagnostics.** Pushes them (`textDocument/publishDiagnostics`).
- **Configuration.** Reads the `starlark` section of
  `workspace/configuration`, at startup and on
  `workspace/didChangeConfiguration`:
  - `diagnosticDelay`, in milliseconds (default 200);
  - `rebuildDelay`, in milliseconds (default 500).
- **Rename edits.** Uses `documentChanges` with change annotations in
  rename edits when the client supports them, and `changes`
  otherwise.

## Architecture

As in gopls, the server's state is a sequence of immutable snapshots
(in `lsp/snapshot.go`).

- **Snapshots.** Every change (an edit, a file changed on disk, a
  rebuild) makes a new snapshot from the previous one. A snapshot holds
  the contents of open files and memoizes what it reads from disk, the
  project files it finds, and the modules it loads.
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
  `iface.Cache` shared by all snapshots. The key is a hash of each
  module's file name, contents, options, environment and the keys of
  its dependencies, so a module is checked again only when it or one
  of its dependencies through loads changes. `types.Info` is computed
  once per module.
- **Eviction.** After each round of diagnostics, the cache keeps only
  the latest module of each file and that module's dependencies.

With 1,000 records and a 300-member literal type in one module set,
warm completion and hover answer in well under a millisecond, and
completion of the literal's values in a few milliseconds
(`TestScale`).

## How a host integrates

1. **Generate interface files** from the Go types the runtime uses,
   with package `go.starlark.net/types/stubgen`. Typically there is one
   interface file per module the host provides, and one per predeclared
   environment.
2. **Test them** with `stubgen.CompareModule` against the real types
   (a stubtest-style test), so the two can't drift apart.
3. **Write `starlark-project.json`** for the user's files:
   - the packages and their roots;
   - label directories for the host's interface files (for example
     `@host`) and for its environments;
   - the `predeclared` entries;
   - the dialect.
4. **Optionally, provide a rebuild command** if some interface files
   depend on user code, with the files it depends on as `watch` globs.
5. **Run `starlark-lsp check` in CI** with the same project file.

Host-specific checks, such as lint, are out of scope. Deliver them
through standard formats like SARIF and the editors' linter
integrations.

## Unusual choices, and why

- **The rebuild command.** This is needed because a host may derive
  interface files by evaluating user code, which a static server
  can't do. It follows gopls's and rust-analyzer's practice of asking
  the build tool for project information.
- **Label directories belong to packages.** Generated interface files
  usually live outside the workspace, in a cache, and load each other
  and are loaded by user files. Treating a label directory as part of
  the package that maps it gives those files a label namespace without
  a project file of their own.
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

## Tests

The server's tests are marker tests, as in gopls, rust-analyzer,
pyright and clangd.

- **Fixtures.** Each fixture project in `lsp/testdata/*.txtar` is a
  txtar archive of source files, interface files and a project file.
  In a file, `‸` marks a cursor, and `#@ directive: expectation`
  comments next to it state the expected answer. See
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
- **Protocol tests** (`protocol_test.go`) cover diagnostics,
  progress, watched files, multiple folders,
  cancellation, the check command, and the rebuild command. For the
  rebuild command, the test binary rewrites an interface file, and
  the test checks that completion changes after the watched file is
  touched.
- **Scale test.** `scale_test.go` covers 1,000 records.
