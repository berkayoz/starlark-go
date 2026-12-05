# Starlark for VS Code

A minimal VS Code client for `starlark-lsp`, the Starlark language server
of go.starlark.net. It registers a `starlark` language for `.star` files
and `.stari` interface files, with syntax highlighting (VS Code's built-in
Python grammar), and starts `starlark-lsp` over stdio; everything else
(diagnostics, completion, hover, navigation, formatting) lives in the
server, except the bridge to the YAML extension for data files (below). It
is not published.

If your settings associate `*.star` with another language (for example
`"files.associations": {"*.star": "python"}`), remove that association, or
`.star` files open in that language instead of Starlark. The server is
started for `.star` and `.stari` files whatever their language, though.

## Install

1. Build `starlark-lsp` for the machine that VS Code's extension host runs
   on (the WSL distribution or container in a Remote session), from the
   root of the repository:

   ```sh
   go build ./cmd/starlark-lsp                                      # this machine
   GOOS=windows go build ./cmd/starlark-lsp                         # Windows
   GOOS=darwin GOARCH=arm64 go build ./cmd/starlark-lsp             # macOS (Apple silicon)
   ```

2. Run `npm install` in this folder (it needs Node.js).

3. Either open this folder in VS Code and press F5 (an "Extension
   Development Host" window opens, in which you open your Starlark
   files), or copy this folder, with its `node_modules`, to
   `~/.vscode/extensions/starlark-lsp` (`~/.vscode-server/extensions/`
   in a Remote session) and reload the window.

## Settings

- `starlark.server.path`: the path of the `starlark-lsp` binary (default
  `starlark-lsp`). Use an absolute path if it is not on the extension
  host's PATH.
- `starlark.server.args`: the arguments of `starlark-lsp` (default none:
  it serves LSP over stdio).
- `starlark.trace.server`: `off`, `messages`, or `verbose` to log the LSP
  messages.
- `starlark.host.command` and `starlark.host.markers`: the host query, which
  tells the server what the program that embeds Starlark knows about a
  project (its packages, labels, environments and schemas). The command is a
  list of words, in which `{dir}` is the directory of the nearest marker
  file above a file, such as `["tool", "starlark-query", "{dir}"]` with
  `["tool.yaml"]`. Both are *restricted*: since the command is a program,
  VS Code ignores the values in a workspace's settings until you trust the
  workspace. See "The host query" in `doc/lsp.md`.

## Data files

If the YAML extension (`redhat.vscode-yaml`) is installed, the client gives
it the JSON Schemas that the host reports for its YAML data files
(`dataSchemas` in the host's answer), through the YAML extension's schema
contributor API: completion, hover and validation in those files follow the
host's schemas, with the host's merge patches and keyword rewrites applied.
The YAML extension asks contributors for a file's schema synchronously, so
the client asks the server (`starlark/dataSchemaFor`) when a YAML file is
opened and answers from that; a schema that arrives after the file's first
validation applies from its next edit. Without the YAML extension, nothing
happens.

Output and errors are in View > Output > "Starlark". Changing the path or
the arguments restarts the server; after rebuilding the server, run
"Starlark: Restart language server" from the command palette.

Format on save and organize loads on save, in `settings.json`:

```json
"[starlark]": {
  "editor.formatOnSave": true,
  "editor.codeActionsOnSave": { "source.organizeImports": "explicit" }
}
```

"Go to Type Definition" (in the context menu) jumps from a name to the
declaration of its type. It has no default key binding; bind
`editor.action.goToTypeDefinition`, for example to `ctrl+shift+F12`.

## Testing

`TESTING.md`, in this folder of the repository, is a checklist for
testing the client and the server by hand, with the example workspace
in `example/`, on Linux, macOS and Windows.
