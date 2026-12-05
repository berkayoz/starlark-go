# Manual test checklist

The language server's behaviour is covered by Go tests (`go test ./lsp/...`),
which drive it through an in-process LSP client. Those tests can't cover
three things, which this checklist does:

- the VS Code client in this folder;
- real file watching and VS Code's own handling of diagnostics and edits;
- Windows paths.

It uses the example workspace in [`example/`](example), a project with a
static description (`starlark.json`), and the example host in
[`example-host/`](example-host), a host program and a sample project of it
(see [A host project](#a-host-project)). Run it on Linux or macOS, and on
Windows (natively, not in WSL). Each step says what you should
see. If you see anything else, note the step and the "Starlark" output
channel's log (set `starlark.trace.server` to `messages` for the protocol
traffic).

## Setup

1. Build the server from the root of the repository, for the machine that
   VS Code's extension host runs on:

   ```sh
   go build -o starlark-lsp ./cmd/starlark-lsp          # Linux, macOS
   go build -o starlark-lsp.exe ./cmd/starlark-lsp      # Windows (PowerShell)
   ```

2. In this folder, run `npm ci`. This also checks that `package-lock.json`,
   which was written by hand, matches `package.json`. If it fails, run
   `npm install` and commit the new lock file.
3. Open this folder in VS Code and press F5. An "Extension Development Host"
   window opens. (Or install the extension as a package: run
   `npx @vscode/vsce package` in this folder, which writes
   `starlark-lsp-‹version›.vsix`, then "Extensions: Install from VSIX..."
   in VS Code. A `.vsix` in this folder may be older than `package.json`;
   package it again after changing `package.json`, since the settings'
   declarations, such as their scope, are part of the package.) In it:
   - set `starlark.server.path`, in your user settings (it can't be set
     in a workspace's settings), to the absolute path of the binary from
     step 1;
   - open the `example` folder (File > Open Folder).

   On Windows, also copy `example` to a path with a space and a non-ASCII
   letter, such as `C:\Users\you\My Gärten\example`, open that copy, and
   repeat the checklist there.

## Checklist

### Start-up

- [ ] Open `main.star`. The status bar shows the language "Starlark", and
      the "Starlark" output channel shows no errors.
- [ ] A progress notification "Loading …/starlark.json" appears
      briefly, then the Problems panel is empty.

### Diagnostics

- [ ] Add the line `bad: int = labels` at the end of `main.star`. Within
      about a second, it is underlined: "cannot assign type 'list[str]' to
      'bad' of type 'int'". Delete the line, and the error goes away.
- [ ] Add `p: Plant = plant("x", kind = "tomatoe")`. It is underlined: "in
      call to 'plant()', parameter 'kind' got value of type
      'Literal["tomatoe"]', …". The annotation makes the line typed. Calls
      in unannotated code, like the `beds` list, are not checked unless the
      project's dialect sets `checkUntypedCalls`. Delete the line.

### Files with syntax errors

- [ ] Add the line `oops = (` after the `load` statement. The Problems panel
      shows only the syntax error.
- [ ] Without fixing it, hover over `total_spacing` on the `width = …` line.
      Its signature and docs appear. Then Ctrl+click it (F12), and
      `garden/util.star` opens. Delete the line again.

### Hover

- [ ] Hover over `plant`. You see `def plant(name: str, *, kind: PlantKind,
      season: Season = ..., spacing: int = ...) -> Plant`, then the
      docstring with its Args section. The alias names are kept, and the
      literals are not expanded.
- [ ] Hover over `season`, in a call to `plant`. You see `(parameter) season:
      Season` and "When to plant it."
- [ ] Add `s: Season = "spring"` and hover over `Season`. You see `type
      Season = Literal["autumn", "spring", "summer", "winter"]` and "A
      season of the year."

### Completion and signature help

- [ ] In `plant("b1", kind = "basil", …)`, delete `basil` and press
      Ctrl+Space between the quotes. You see `tomato`, `basil` and `mint`,
      each with the detail `PlantKind`.
- [ ] Type `x = beds[0].`. The list shows the fields `name`, `kind`,
      `season` and `spacing`, and the `Mapping` methods `get`, `keys`,
      `items` and `values`.
- [ ] Type `plant(` on a new line. Signature help shows the parameters, with
      `name` highlighted. Type `"x", `, and no parameter is highlighted,
      since the rest are keyword-only. Type `kind = `, and `kind` is
      highlighted.
- [ ] Create `garden/more.star` and type `n = nam`. Accept `names` from the
      list. A `load("//garden/util.star", "names")` line is added at the top.

### Navigation

- [ ] F12 on `total_spacing` opens `garden/util.star` at its `def`.
- [ ] F12 on `plant` opens `env.stari` at its `def`. F12 on `PlantKind` in
      `env.stari` opens `kinds.stari`.
- [ ] Right-click `beds` on the `first = …` line and choose "Go to Type
      Definition". It opens `env.stari` at `class Plant`.
- [ ] Shift+F12 on `total_spacing` lists three references: the `def`, the
      `load` string, and the call.
- [ ] Ctrl+T (Go to Symbol in Workspace), type `total`. `total_spacing` is
      listed.
- [ ] Ctrl+Shift+O shows the outline of `main.star`: `beds`, `width`,
      `labels` and `first`.
- [ ] Right-click `total_spacing` and choose "Show Call Hierarchy". It shows
      the call from `main.star`.

### Edits

- [ ] F2 on `total_spacing`, then rename it to `spacing_sum`. Both files
      change, including the `load` statement. Undo in both files.
- [ ] Misspell a call as `total_spacng(beds)`. The error, "undefined:
      total_spacng (did you mean total_spacing?)", offers a quick fix
      (Ctrl+.), "Change to total_spacing". Apply it.
- [ ] Mess up the indentation and spacing of the `beds` list and run Format
      Document (Shift+Alt+F). The list is formatted as buildifier formats
      it.
- [ ] Replace the `load` statement with two:
      `load("//garden/util.star", "total_spacing")` and
      `load("//garden/util.star", "names")`. Run "Organize Imports"
      (Shift+Alt+O); the code action is called "Organize loads". The two
      become one, `load("//garden/util.star", "names", "total_spacing")`.
      Delete the `labels = …` line and run it again. `"names"` is removed,
      because it is no longer used. Undo.

### Changes outside the editor

- [ ] In a terminal, create `garden/extra.star` containing `def
      harvest() -> None: pass`. Ctrl+T, `harvest`: it is listed.
- [ ] Edit `garden/util.star` in another editor, or with `git stash`, to
      change `names` to return `list[int]`. The diagnostics of `main.star`
      update without reopening it. Revert.

### The static description

- [ ] Add `"carrot"` to the literal in `kinds.stari` and save it. Completion
      between the quotes of `kind = ""` in `main.star` offers `carrot`.
- [ ] In `starlark.json`, add an unknown property, such as `"extra": 1`, and
      save it. `main.star` shows an error at its top, "invalid project
      file: …", naming the unknown field `extra`. Remove it and save, and
      the error goes away.
- [ ] Add `"command": ["echo"]` to `starlark.json` and save it. It is
      an unknown field, reported the same way: a static description can't
      name a program. Remove it.
- [ ] Add `"starlark.hosts": []` to the workspace's settings
      (`.vscode/settings.json`). VS Code greys it out: the setting can be
      set only in user settings. Remove it.
- [ ] Undo the change to `kinds.stari`, to restore the example.

### Positions with non-ASCII text

- [ ] Add `note = "🌱 Gärten"; w2 = total_spacing(beds)` on one line. Hover
      over `total_spacing` and F12 on it, at its first and last letters.
      Both work. An error placed after the emoji, such as `+ 1` after
      `beds)`, is underlined at the right columns.

### The client

- [ ] Run "Starlark: Restart language server" from the command palette. The
      server restarts, and the features above still work.
- [ ] Set `starlark.server.path` to a path that doesn't exist. You see an
      error saying the server could not be started. Set it back, and the
      server starts again without reloading the window.
- [ ] Add `"[starlark]": {"editor.formatOnSave": true}` to your settings,
      then save a badly formatted file. It is formatted.

### Windows only

- [ ] Run the whole checklist in the copy of `example` whose path has a
      space and a non-ASCII letter.
- [ ] After a definition jump, open the same file from the Explorer. VS Code
      shows a single tab, not two, and Shift+F12 lists no duplicate
      references. This checks that the drive letter's case is normalized.
- [ ] Open `main.star` from a path that differs only in the drive letter's
      case (for example, open the folder as `c:\…` from a terminal with
      `code c:\…`). The features above work.

## A host project

This part needs nothing but Go. The example host, `example-host`, marks
its projects with `garden.json`, which lists kinds of plants; its driver
writes interface files derived from that list into your cache directory
(`~/.cache/starlark-example-host` on Linux, `~/Library/Caches/…` on macOS,
`%LocalAppData%\starlark-example-host` on Windows).

1. Install the host, from the root of the repository:

   ```sh
   go install ./editors/vscode/example-host
   example-host install
   ```

   `go install` puts the program in `$(go env GOPATH)/bin`, which should be
   on your PATH; `install` writes its manifest, naming the program, and
   prints where (`~/.config/starlark/hosts/garden.json` on Linux).
2. Run `starlark-lsp hosts`. It lists the host `garden`, with the marker
   `garden.json` and the command `…/example-host driver`.
3. Run `starlark-lsp check editors/vscode/example-host/project`. It prints
   nothing and exits with status 0.
4. In the Extension Development Host window, open the folder
   `editors/vscode/example-host/project` (File > Open Folder).

### Checklist

- [ ] Open `main.star`. A progress notification "Querying garden"
      appears briefly, then "Loading project/garden.json", and the
      Problems panel is empty.
- [ ] Hover over `plant`. You see `def plant(name: str, kind: PlantKind)
      -> Plant` and "Returns a new plant.", with the docs of its
      parameters.
- [ ] F12 on `plant` opens `env.stari` in the cache directory. It has no
      problems. F12 on `PlantKind` in it opens `kinds.stari`, beside it.
      Close both.
- [ ] Between the quotes of `plant("t1", "tomato")`, delete `tomato` and
      press Ctrl+Space. You see `basil`, `mint` and `tomato`. Undo.
- [ ] In `garden.json`, add `"carrot"` to the list and save it. "Querying
      garden" appears again. Completion between the quotes now also offers
      `carrot`.
- [ ] Remove `"basil"` from the list and save. Within a second,
      `favourite: PlantKind = "basil"` in `main.star` is underlined:
      "cannot assign type 'Literal["basil"]' to 'favourite' …". Put it
      back and save, and the error goes away.
- [ ] Replace the contents of `garden.json` by `{"kind": []}` and save. An
      error on `garden.json` and a message say that the driver failed:
      "garden.json: json: unknown field "kind"". The features of
      `main.star` still work, with the last good description. Undo and
      save, and the error goes away.
- [ ] Replace them by `{}` and save. `garden.json` shows a warning, "no
      kinds of plants: any string is a kind", and `PlantKind` is `str`.
      Undo and save.
- [ ] Move the program away: `mv $(go env GOPATH)/bin/example-host /tmp/`
      (on Windows, move `example-host.exe` to another folder). Edit and save
      `garden.json`. An error on `garden.json` and a message say "driver
      program … does not exist; it is named by the manifest …/garden.json;
      run the host's install command again". Move the program back, and
      save `garden.json` again. The error goes away.
- [ ] Open `beds/util.star`. Hover over `Plant`: it is the record of
      `env.stari`. Shift+F12 on `name` in `p.name` lists its declaration in
      `env.stari` and its use.
- [ ] Nothing was written into the project: `git status` shows no new
      files under `editors/vscode/example-host/project`.

When you are done, run `example-host uninstall`, which removes the
manifest, and delete the cache directory.
