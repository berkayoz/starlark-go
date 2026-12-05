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
4. Go must be on the PATH: the example's rebuild command is `go run gen.go`.

## Checklist

### Start-up

- [ ] Open `main.star`. The status bar shows the language "Starlark", and
      the "Starlark" output channel shows no errors.
- [ ] A progress notification "Loading …/starlark-project.json" appears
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
      `env.stari` opens `generated/kinds.stari`.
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

### The rebuild command

- [ ] Add a line `carrot` to `plants.txt` and save it. A "Rebuilding"
      progress notification appears. Afterwards, `generated/kinds.stari`
      lists carrot, and completion between the quotes of `kind = ""`
      offers `carrot`.
- [ ] Add a line `fail` and save it. An error notification says the rebuild
      command failed, with "plants.txt: invalid plant list". The Problems
      panel shows the error on `plants.txt`, even though it isn't open, and
      completion still offers `carrot`.
- [ ] Remove `fail` and save it. The error disappears from the Problems
      panel.
- [ ] Remove `carrot` and save it, to restore the example.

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
