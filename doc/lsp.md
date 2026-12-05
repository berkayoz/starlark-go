# The Starlark language server

`starlark-lsp` (package `go.starlark.net/lsp`, command
`go.starlark.net/cmd/starlark-lsp`) is a language server for Starlark.
It gives any program that embeds Starlark (a *host*) editor support
for its users' files: diagnostics, completion, hover, navigation,
references, renaming, symbols, call hierarchy, code actions and
formatting. It is built on the static type system described in
[types.md](types.md).

Starlark leaves the meaning of `load()` module strings to the host. So
only the host knows what its labels mean, which names its files
predeclare, and which types it derives from its users' data. The host
doesn't embed or wrap the server, and nothing is generated or stored
per project. Instead it reports facts, in standard formats, at run
time:

- **The host query.** The server runs a host command that prints, as
  JSON, the host's packages (label mapping, dialect, predeclared
  environments), the JSON Schemas behind schema-backed labels, the
  schemas of its data files, and the files to watch. See
  [The host query](#the-host-query).
- **Host interface files** (`.stari`), static files that the host
  ships with its releases, which declare its built-ins: the names it
  predeclares and the modules it provides (see
  [Host interface files](#host-interface-files)).
- **JSON Schemas**, from which the language tooling computes types
  (see [Types from JSON Schema](types.md#types-from-json-schema)).

The language tooling does all the type work.

**This document and the server are unstable and may change.**

Contents:

- [Running the server](#running-the-server)
- [The host query](#the-host-query)
- [Load labels](#load-labels)
- [Host interface files](#host-interface-files)
- [Without a host](#without-a-host)
- [Features](#features)
- [Protocol](#protocol)
- [Architecture](#architecture)
- [How a host integrates](#how-a-host-integrates)
- [Unusual choices, and why](#unusual-choices-and-why)
- [Tests](#tests)

## Running the server

```
starlark-lsp [serve] [-log file]
starlark-lsp check [--host-command command] [--host-marker name ...] [path ...]
```

With no subcommand (or `serve`), it serves the Language Server
Protocol over standard input and output. It accepts and ignores
`--stdio`, which some clients pass.

`starlark-lsp check` reports the parse, resolve, load and type errors
of files and directories, as the server would, one per line in the
form `file:line:col: message`. It exits with status 1 if there are
errors and 2 if something couldn't be read or a host query failed. It
is meant for continuous integration, like `tsc`, `pyright` and
`gopls check`.

- A **file** is checked as it is.
- A **directory** stands for the files under it that belong to its
  project (the host's packages, `include` and `exclude`). Without a
  host, that means the `.star` files under it.
- With no arguments, it checks the current directory.
- `--host-command` and `--host-marker` (repeatable) ask the host, as
  the `host` setting does. The command is split into words as a shell
  would, with quotes and backslashes but no expansions.

The same check is available to Go programs as `lsp.Check(paths, opts)`.
`CheckOptions.Host` is a `host.Config`: a command and markers, or
markers and an in-process function
`func(ctx context.Context, dir string) (*host.Answer, error)`, with
which a host's own tests check its users' packages with nothing written
and no process.

A minimal VS Code client is in [`editors/vscode`](../editors/vscode).

## The host query

The server asks the host about a project by running a command. This
follows **pyright**, which asks the configured Python interpreter for
`sys.path` by running a script in it, and **starpls**, a Starlark
language server for Bazel, which runs `bazel mod dump_repo_mapping` to
learn what `@repo` labels mean. Both then do the type work
themselves, as this server does.

### The setting

The server setting `host` (in `initializationOptions`, and in the
`starlark` section of `workspace/configuration`) says how to ask:

```json
"host": {"command": ["tool", "starlark-query", "{dir}"], "markers": ["tool.yaml"]}
```

- When a file is opened, or a workspace folder added, the server walks
  up from it, stopping at the workspace folder that contains it (or
  at the root, for a file outside every folder), to the nearest
  directory that contains a marker, such as the host's configuration
  file.
- It runs the command there, with `{dir}` (anywhere in an argument)
  replaced by that directory: directly, not through a shell. The
  command prints one JSON document (the *answer*) on its standard
  output and exits.
- Since it runs a program, the VS Code client declares the setting in
  `restrictedConfigurations`: a workspace's value is ignored until the
  workspace is trusted.

Go programs pass `Options.Host` to `lsp.Serve`, which may answer in
process (`host.Config.Func`). Package `go.starlark.net/lsp/host`
defines the setting and the answer as Go types.

### The answer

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
        "@host": "/opt/tool/starlark/v1",
        "@env": "/opt/tool/starlark/env",
        "@values": {"schema": "app values"}
      },
      "repoDefault": "lib.star",
      "predeclared": [
        {"files": "tests/**/*.star", "interface": "/opt/tool/starlark/env/test.stari"},
        {"files": "**/*.star", "interface": "/opt/tool/starlark/env/app.stari"}
      ],
      "dialect": {"typeSyntax": true, "staticTypeCheck": true, "checkUntypedCalls": true}
    },
    {"name": "@dep", "root": "../dep", "labels": {"@values": {"schema": "dep values"}}}
  ],
  "schemas": {
    "modules": {
      "app values": {
        "doc": "The values of the application.",
        "exports": {
          "Values": {"file": "values.schema.yaml"},
          "Deployment": {
            "file": "/opt/tool/openapi.json",
            "pointer": "/components/schemas/io.k8s.api.apps.v1.Deployment",
            "dialect": "openapi-3.0",
            "patch": {"properties": {"status": null}}
          }
        }
      },
      "dep values": {
        "exports": {
          "Values": {
            "schema": {"type": "object", "properties": {"replicas": {"type": "integer"}}},
            "location": {"file": "/src/tool/values.go", "line": 42}
          }
        }
      }
    },
    "rewrites": {
      "x-tool-int-or-string": {"type": null, "anyOf": [{"type": "integer"}, {"type": "string"}]}
    }
  },
  "dataSchemas": [
    {"files": "**/values.yaml", "schema": {"file": "values.schema.yaml", "document": 0}}
  ],
  "watch": ["tool.yaml", "values.schema.yaml", "../dep/**/*.star"]
}
```

Relative file names are relative to the marker's directory. An answer
with an unknown property, or any other error, is a failure (below).

- **`version`** must be `1`.
- **`packages`** are the package model, below.
- **`schemas.modules`** are the schema-backed modules, by name. A
  package's label maps to one with `{"schema": "name"}`. Each has
  `exports`, from an exported name to a schema reference, and an
  optional `doc`. A reference is either:
  - a `file` (JSON or YAML), with an optional YAML `document` index and
    a JSON `pointer` within it (`""`, the default, is the whole
    document);
  - or an inline `schema`, with an optional `location` (`file` and
    `line`) for go to definition and links.

  In both cases it has an optional `dialect` (`2020-12`, the default,
  `openapi-3.0` or `openapi-3.1`) and an optional JSON Merge Patch,
  `patch` (RFC 7386), applied before mapping. The types are computed
  as [Types from JSON Schema](types.md#types-from-json-schema)
  describes.
- **`schemas.rewrites`** is the host's keyword-rewrite table, for
  schemas it takes from its users, which use its own vendor keywords
  (see [Keyword rewrites](types.md#keyword-rewrites)). It applies to
  every module and data schema.
- **`dataSchemas`** map a glob of non-Starlark data files, relative to
  the marker's directory, to a schema reference: the first whose glob
  matches a file applies. Editors validate those files with them
  (see [Protocol](#protocol)).
- **`watch`** are globs of the files whose changes call for asking
  again. A glob is relative to the marker's directory, and may begin
  with `../` segments to name files outside it, such as the schema
  files of a sibling dependency (`"../dep/**/*.star"`), as tsconfig's
  `include` accepts `../shared/**`; or it is an absolute path, as
  pyright's `extraPaths` are. A file matches a relative glob by its
  name relative to the directory, and an absolute one by its absolute
  name. (`Project.WatchPatterns` splits each glob into an absolute base
  directory and the rest.) The markers are always watched, and so are
  the schema files of the answer: a change to a schema file recomputes
  its types without asking again.

### Packages

Packages are separate label namespaces.

- **Membership.** A file belongs to the package with the innermost
  `root` that contains it. Package roots may nest.
- **Files outside every package root** (dependency directories, host
  interface directories, a cache) belong to the package that loaded
  them, among the current answers. Then `//` means the label
  directory that contains the file, or the file's own directory. So
  shipped interface files load each other with `//` labels, and a
  `.star` module in a cache directory, loaded through `@std//names`,
  resolves its labels as the package that loads it does. A file
  opened directly, with no marker above it, belongs to the package
  that loaded it, or else to the first answer (in order of directory)
  with a package root or label directory containing it, or the
  directory of one of its predeclared environments. `starlark-lsp
  check` does the same. (See [Unusual choices](#unusual-choices-and-why).)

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
  directory (`//` defaults to the root), or `@name` to a schema-backed
  module, `{"schema": "name"}`.
- `repoDefault`: the file that a label naming only a repository,
  `@name`, loads: a slash-separated path relative to the repository's
  directory, such as `"lib.star"`. Then `load("@redis", "x")` means
  `load("@redis//lib.star", "x")`. Without it, `@name` is an invalid
  label, unless it names a schema-backed module. (Bazel resolves
  `@repo` to `@repo//:repo`; since the default file differs between
  hosts, it is configurable here.)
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

Package `go.starlark.net/lsp/project` implements the package model
(`Resolve`, `Label`, `RepoLabel`, `PackageOf`, `WatchPatterns`).

### Watching and errors

When the client reports a change to a watched file
(`workspace/didChangeWatchedFiles`), the server does the following:

1. It waits for a pause in changes, the query delay (500ms by default;
   set it with the `queryDelay` setting).
2. It runs the command again, one run at a time per directory, with a
   work-done progress report titled "Updating project". Unsaved
   buffers are not sent: the host reads the disk.
3. On success, it reloads the labels, the schema-backed modules and
   the diagnostics.
4. On failure (a non-zero exit, invalid JSON, or a run longer than five
   minutes), it keeps the last good answer and reports the command's
   standard error in two ways:
   - through `window/showMessage`;
   - as a diagnostic at the top of each file that triggered the run
     (the opened file, or the changed watched file).

   The next successful run clears the diagnostic. It is published
   whether or not the file is open. Without a good answer, the files
   have the [defaults](#without-a-host).

The diagnostics of a file wait for the first answer of its host.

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
| `@name`, mapped to `{"schema": "m"}` | the schema-backed module `m` (`@name//...` is an error) |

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
  `@name` loads the same file, and for a schema-backed module;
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

## Host interface files

A host describes its built-ins with static `.stari` interface files
that it ships with its releases: written once, never generated per
project. Its answer maps a label to their directory (such as `@host`
above) and names its environments in `predeclared`. This follows
**lua-language-server's addons** for hosts that embed Lua,
**typeshed**, and the **`.d.ts` files** that npm packages ship. See
[types.md](types.md#interface-files) for their syntax.

A `.star` file's names are resolved in three layers:

1. the Starlark universe, plus the universal type names (`Any`,
   `Mapping`, `Sequence`, `Literal`, `Callable` and the rest);
2. the predeclared environment: the exports of the interface file of
   the first matching `predeclared` entry (`iface.NewEnv`). Its type
   names may be used in annotations;
3. the file's own loads and globals.

Interface files have no predeclared environment. They load what they
need, and `Literal`, `TypedDict`, `Required` and `NotRequired` are
available in them without loading.

**Per-package environments.** A predeclared environment is shipped
once by the host and shared by every package, but it is instantiated
per package: its `load()`s resolve with the label mapping of the
package whose file uses it, not by the interface file's own location
(which is outside every package root). So one shipped `env.stari` that
does

```python
load("@values", _Values = "Values")

values: _Values
```

gives each package its own `Values`, from the schema-backed `@values`
of that package. The files that the environment loads, outside every
package root, are instantiated the same way. The server keeps a
loader per package, and caches modules by content and dependencies,
so the packages share every module whose loads resolve alike. This is
what lets shipped files stay static.

**Schema-backed modules.** The interface file of a schema-backed
module is computed from its schemas (`jsonschema.Generate`), and never
written. It is loaded like any interface file, so everything below
works on its types: hover (with the schema's `description`),
completion, signature help, references, diagnostics, label completion
and auto-import. Go to definition and the links of hover go to the
schema: the file and line of the schema object, or, for an inline
schema, the host's `location`.

Everything the server does in `.star` files also works in `.stari`
files: diagnostics, hover, go to definition (on a type in a field
annotation, a return type, a loaded type), references, symbols and so
on. Shipped interface files often live outside the workspace (in an
installation or cache directory). The server watches them, and
[rename](#features) refuses names declared in them.

## Without a host

A file with no marker above it (or with a `host` setting that names no
command) still gets every feature, with these defaults:

- the file's directory is the root of its only package, and `//` maps
  to it;
- the universe and the universal type names are the only predeclared
  names, so `Mapping`, `Sequence` and `Any` are known, and undefined
  names are reported;
- the dialect has the defaults above: the type syntax and static
  checking of annotated code are on, and `checkUntypedCalls` is off.

A workspace folder without a host is treated the same way, as a
project of the `.star` files under it.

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
- failures of the host query.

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
host query errors for files that aren't open would need pushing anyway,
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
  field's line in an interface file, or, for a type computed from a
  schema, the property in the schema file (or the host's `location`
  of an inline schema). **A dict key** in a literal with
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
  requests are fast) and while the host query runs ("Updating
  project").
- **Workspace folders.** Supports multiple workspace folders, with
  `workspace/didChangeWorkspaceFolders`.
- **Watched files.** Registers `workspace/didChangeWatchedFiles`
  dynamically, when the client supports it, for:
  - `**/*.stari`, `**/*.star` and `**/MARKER` for each host marker;
  - the hosts' watch globs, each as the directory of its leading
    segments without glob characters (resolving `../`) and the rest,
    as a relative pattern where the client supports them;
  - the schema files of the hosts' answers;
  - the label directories and environment directories outside the
    workspace, as relative patterns where the client supports them.

  It registers again when the set of watchers changes.

  If the client can't register watchers, or rejects them, the server
  checks the files it has read from disk itself. It compares their
  size and modification time when a file is opened or saved, and
  before references, rename and workspace symbols. A changed file is
  handled as if the client had reported it, including asking its host
  again if the file matches the host's watch globs. Without
  watchers, the server only notices files that it has read.
- **Diagnostics.** Pushes them (`textDocument/publishDiagnostics`).
- **Configuration.** Reads the `starlark` section of
  `workspace/configuration`, at startup and on
  `workspace/didChangeConfiguration`:
  - `host`, `{"command": [...], "markers": [...]}` (see
    [The host query](#the-host-query)); also read from
    `initializationOptions`;
  - `diagnosticDelay`, in milliseconds (default 200);
  - `queryDelay`, in milliseconds (default 500).
- **Data-file schemas.** The request `starlark/dataSchemaFor`, with
  params `{"uri": ...}`, returns the schema of a data file from its
  host's `dataSchemas`, or `null`: `{"id", "name", "content"}`, where
  `content` is a standalone JSON Schema with the reference's merge
  patch and the host's keyword rewrites applied
  (`jsonschema.DataSchema`), and `id` identifies it. It waits for the
  host's first answer. The notification `starlark/dataSchemasChanged`
  follows each new answer. The VS Code client passes the schemas to
  the YAML extension.
- **Rename edits.** Uses `documentChanges` with change annotations in
  rename edits when the client supports them, and `changes`
  otherwise.

## Architecture

As in gopls, the server's state is a sequence of immutable snapshots
(in `lsp/snapshot.go`).

- **Snapshots.** Every change (an edit, a file changed on disk, a
  host's answer) makes a new snapshot from the previous one. A snapshot
  holds the contents of open files and the hosts' answers, and memoizes
  what it reads from disk, the markers it finds, the schema-backed
  modules it computes, and the modules it loads.
- **Load contexts.** A snapshot has a loader per package (in
  `lsp/context.go`), so that predeclared environments, and the files
  outside every package root that they load, are instantiated per
  package (see [Host interface files](#host-interface-files)).
- **Schema-backed modules.** Their interface files are computed from
  their schemas and served through the loader's `ReadFile`, at a name
  under the directory `.starlark-schema` of the marker's directory,
  which exists only for the server. A `jsonschema.Cache` parses each
  schema file once by content, and maps only what the exports reach.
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

1. **Ship interface files** for the host's built-ins, written once,
   with its releases: one per module the host provides, and one per
   predeclared environment. Package `go.starlark.net/types/stubgen`
   writes them from the Go types the runtime uses, and
   `stubgen.CompareModule` tests them against the real types (a
   stubtest-style test), so the two can't drift apart.
2. **Describe data with JSON Schemas**, and report them in the answer
   as schema-backed modules and data schemas. Use the same mapping at
   run time (`jsonschema.Generate` and `Module.Load`), so that the
   host's checks and the editor agree. Vendor keywords
   (`x-starlark-type`, `x-starlark-base`, ...) say what a schema can't;
   `rewrites` adapt schemas with the host's own keywords.
3. **Add a query command** that prints the answer for the directory of
   the host's configuration file: the packages and their roots, label
   directories for the shipped interface files (for example `@host`),
   schema-backed labels, the `predeclared` entries, the dialect, and
   the files to watch.
4. **Test it in process**, with `lsp.Check` and `CheckOptions.Host`
   set to a function that calls the host's own code.
5. **Run `starlark-lsp check --host-command ... --host-marker ...` in
   CI.**

Host-specific checks, such as lint, are out of scope. Deliver them
through standard formats like SARIF and the editors' linter
integrations.

## Unusual choices, and why

- **The host query, not generated files.** Hosts used to write a
  project file, and interface files derived from user code, to disk.
  Generated files sat in users' repositories and caches, and a fresh
  checkout showed errors until someone ran the host's command. Now the
  host reports facts at run time, as pyright and starpls ask Python and
  Bazel, and the language tooling computes the types, from schemas, as
  F# type providers do.
- **Files outside every root belong to the package that loads them.**
  Shipped interface files live outside the workspace, in an
  installation or cache directory, and load each other and are loaded
  by user files. Treating them as part of the package that loads them
  gives them a label namespace without a project of their own, and
  lets one shipped environment serve every package.
- **Schema-backed modules are interface files.** The types of a
  schema-backed module are written as an interface file that exists
  only in the server, so every feature that works on interface files
  works on them, and their positions map back to the schema.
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
  txtar archive of source files, interface files and the host's
  files: a `starlark-host.json` that a test host returns as its
  answer, or the garden planner's `garden.yaml`.
  In a file, `‸` marks a cursor, and `#@ directive: expectation`
  comments next to it state the expected answer. See
  `lsp/marker_test.go` for the directives.
- **Encodings.** Every fixture runs with both position encodings.
- **The host fixture.** `host.txtar` is a made-up host, a garden
  planner (package `lsp/internal/gardenhost`, whose query also runs as
  the command `garden-query`, which the tests build). Its query reads
  `garden.yaml`. It has:
  - shipped interface files with about 20 records and dict shapes,
    with nested shapes, asymmetric fields, required fields,
    non-identifier keys, cross-module loads and docstrings;
  - a shipped predeclared environment with a context record,
    documented built-ins and literal-typed parameters, which loads the
    schema-backed `@values` of each package;
  - two packages with a `@dep` label, each with its own values schema,
    which uses the host's vendor keywords and their rewrites;
  - a data-file schema.
- **Protocol tests** (`protocol_test.go`, `host_test.go`,
  `garden_test.go`) cover diagnostics, progress, watched files,
  multiple folders, cancellation, the check command, and the host
  query: an answer on open, no marker, a watched change leading to a
  new answer and new diagnostics, failures kept and reported, files
  outside every root (D0b), `starlark/dataSchemaFor`, and the garden
  host both as a process and in process, through `lsp.Check` and the
  server.
- **Scale test.** `scale_test.go` covers 1,000 records.
