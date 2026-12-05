# Manual test checklist

The language server's behaviour is covered by Go tests (`go test ./lsp/...`),
which drive it through an in-process LSP client. Those tests can't cover
three things, which this checklist does:

- the VS Code client in this folder;
- real file watching and VS Code's own handling of diagnostics and edits;
- Windows paths.

It uses the example workspace in [`example/`](example). Run it on Linux or
macOS, and on Windows (natively, not in WSL). Each step says what you should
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
   window opens. In it:
   - set `starlark.server.path` to the absolute path of the binary from
     step 1;
   - open the `example` folder (File > Open Folder).

   On Windows, also copy `example` to a path with a space and a non-ASCII
   letter, such as `C:\Users\you\My Gärten\example`, open that copy, and
   repeat the checklist there.
4. Go must be on the PATH: the example's host query, set in
   `example/.vscode/settings.json`, is `go run host/query.go {dir}`, run in
   the directory of `garden.yaml`. Trust the `example` folder when VS Code
   asks: in an untrusted workspace, the `starlark.host.*` settings of the
   workspace are ignored, since they run a program.
5. For the data-file checks, install the YAML extension
   (`redhat.vscode-yaml`) in the Extension Development Host.

## Checklist

### Start-up

- [ ] Open `main.star`. The status bar shows the language "Starlark", and
      the "Starlark" output channel shows no errors.
- [ ] Progress notifications "Updating project" (the host query) and
      "Loading example" appear briefly, then the Problems panel is empty.
- [ ] In an untrusted window (Manage Workspace Trust > Don't Trust), reload:
      the host is not asked, and `bed` in `main.star` is undefined. Trust it
      again.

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
      `env.stari` opens `plants.txt` at line 1, where the host defines the
      kinds.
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

### Schema-backed types

- [ ] Hover over `rows` on the `rows = north.rows` line of `main.star`. You
      see `(field) Bed.rows: list[BedRows]`, "Accepts
      `Sequence[BedRows | BedRowsDict] | None` on assignment.", and "The rows
      of the bed."
- [ ] F12 on `rows` opens `bed.schema.yaml` at the `rows:` property. F12 on
      `Bed` in the `load` of `env.stari` opens `bed.schema.yaml` too.
- [ ] Type `north.` on a new line. The list shows `name`, `width`, `soil`
      and `rows`. Accept `width` and hover: its type is `int | str | None`,
      from the host's rewrite of `x-garden-size`.
- [ ] Add `load("@plants", "Bed")` and type `b: Bed = Bed(soil = "")`. Between
      the quotes, completion offers `clay`, `loam` and `sand`. Delete the
      lines.
- [ ] In a new file, type `load("@`. The list offers `@plants`, with the
      detail `bed.schema.yaml`.

### The host query

- [ ] Add a line `carrot` to `plants.txt` and save it. An "Updating project"
      progress notification appears. Afterwards, completion between the
      quotes of `kind = ""` offers `carrot`.
- [ ] Add a line `fail` and save it. An error notification says the host
      query failed, with "plants.txt: invalid plant list". The Problems
      panel shows the error on `plants.txt`, even though it isn't open, and
      completion still offers `carrot`.
- [ ] Remove `fail` and save it. The error disappears from the Problems
      panel.
- [ ] Remove `carrot` and save it, to restore the example.

### Data files (with the YAML extension)

- [ ] Open `beds/north.yaml`, and type a space at the end of a line (the YAML
      extension asks for schemas again when a file changes). Hover over
      `soil`: "The soil of the bed." Change `loam` to `peat`: it is
      underlined, with the allowed values `clay`, `loam` and `sand`.
- [ ] Change `width: 120cm` to `width: wide`: it is underlined. Change it to
      `width: 120`: it is accepted (an integer, from the host's rewrite of
      `x-garden-size`). Undo.
- [ ] Open `garden.yaml`. It has no schema from Starlark.
- [ ] Without the YAML extension (disable it and reload), opening
      `beds/north.yaml` gives no error in the "Starlark" output channel.
