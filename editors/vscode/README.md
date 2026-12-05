# Starlark for VS Code

A minimal VS Code client for `starlark-lsp`, the Starlark language server
of go.starlark.net. It registers a `starlark` language for `.star` files
and `.stari` interface files, with syntax highlighting (VS Code's built-in
Python grammar), and starts `starlark-lsp` over stdio; everything else
(diagnostics, completion, hover, navigation, formatting) lives in the
server. It is not published.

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
- `starlark.diagnosticDelay`, `starlark.hostQueryDelay` and
  `starlark.hosts`: settings of the server (see
  [doc/lsp.md](../../doc/lsp.md#settings)). The server reads them, and
  reads them again when they change.

`starlark.server.path`, `starlark.server.args` and `starlark.hosts`
name programs to run, so they can be set only in user (or remote)
settings, not in a workspace's `.vscode/settings.json`: opening a
repository must not run a program it names (see
[Security](../../doc/lsp.md#security)).

## Projects and hosts

The server finds the project of each file itself (see
[doc/lsp.md](../../doc/lsp.md#finding-the-project-of-a-file)): a
hand-written `starlark.json`, or the marker file of a host installed
on the machine, whose driver the server runs. A host installs itself
with its own command, which writes a manifest into
`~/.config/starlark/hosts` (or the platform's equivalent); nothing is
configured in VS Code. `starlark-lsp hosts` lists the hosts installed.

Output and errors are in View > Output > "Starlark". Changing the path or
the arguments restarts the server; after building a new server, run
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
testing the client and the server by hand, on Linux, macOS and
Windows, with the example workspace in `example/` (a static
description) and the example host in `example-host/` (a host project,
with a host program that needs nothing but Go).
