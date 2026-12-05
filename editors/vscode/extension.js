// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// A minimal VS Code client for starlark-lsp: it starts the server over
// stdio for .star and .stari files. Everything else lives in the server.

const vscode = require("vscode");
const { LanguageClient } = require("vscode-languageclient/node");

let client;
let outputChannel;
let pending = Promise.resolve(); // serializes starts and stops

function serverOptions() {
  const config = vscode.workspace.getConfiguration("starlark.server");
  return {
    command: config.get("path") || "starlark-lsp",
    args: config.get("args") || [],
  };
}

async function start() {
  // The client id "starlark" makes the client honor the
  // starlark.trace.server setting.
  client = new LanguageClient("starlark", "Starlark", serverOptions(), {
    // Match by file pattern, so that it works whatever language the
    // files are associated with.
    documentSelector: [
      { scheme: "file", pattern: "**/*.star" },
      { scheme: "file", pattern: "**/*.stari" },
      { scheme: "untitled", language: "starlark" },
    ],
    outputChannel,
    // Notify the server of changes to the starlark.* settings, which
    // it reads with workspace/configuration (diagnosticDelay,
    // hostQueryDelay, hosts).
    synchronize: { configurationSection: "starlark" },
  });
  try {
    await client.start();
  } catch (err) {
    outputChannel.appendLine(`starlark-lsp failed to start: ${err}`);
    vscode.window.showErrorMessage(
      `Starlark: cannot start the language server (${serverOptions().command}); ` +
        "check the starlark.server.path setting.",
    );
  }
}

async function stop() {
  const c = client;
  client = undefined;
  if (c) {
    try {
      await c.stop();
    } catch (err) {
      outputChannel.appendLine(`stopping starlark-lsp: ${err}`);
    }
  }
}

function restart() {
  pending = pending.then(stop).then(start);
  return pending;
}

exports.activate = (context) => {
  outputChannel = vscode.window.createOutputChannel("Starlark");
  context.subscriptions.push(
    outputChannel,
    vscode.commands.registerCommand("starlark.restartServer", restart),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (
        e.affectsConfiguration("starlark.server.path") ||
        e.affectsConfiguration("starlark.server.args")
      ) {
        restart();
      }
    }),
  );
  pending = pending.then(start);
  return pending;
};

exports.deactivate = () => {
  pending = pending.then(stop);
  return pending;
};
