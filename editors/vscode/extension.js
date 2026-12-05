// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// A minimal VS Code client for starlark-lsp: it starts the server over
// stdio for .star and .stari files. Everything else lives in the
// server, except the bridge that gives the YAML extension
// (redhat.vscode-yaml) the schemas of the host's data files.

const vscode = require("vscode");
const { LanguageClient } = require("vscode-languageclient/node");

let client;
let outputChannel;
let pending = Promise.resolve(); // serializes starts and stops
let started = false;

function serverOptions() {
  const config = vscode.workspace.getConfiguration("starlark.server");
  return {
    command: config.get("path") || "starlark-lsp",
    args: config.get("args") || [],
  };
}

// hostSetting returns the "host" setting of the server. In an
// untrusted workspace, VS Code ignores the workspace's values of these
// restricted settings.
function hostSetting() {
  const config = vscode.workspace.getConfiguration("starlark.host");
  return { command: config.get("command") || [], markers: config.get("markers") || [] };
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
    initializationOptions: { host: hostSetting() },
    // Send workspace/didChangeConfiguration, after which the server
    // reads the "starlark" settings again.
    synchronize: { configurationSection: "starlark" },
    outputChannel,
  });
  try {
    await client.start();
    client.onNotification("starlark/dataSchemasChanged", () => dataSchemas.reset());
    dataSchemas.reset();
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

// ensureStarted starts the server the first time it is needed: for a
// Starlark file, or, with a host command, for a YAML file.
function ensureStarted() {
  if (!started) {
    started = true;
    pending = pending.then(start);
  }
  return pending;
}

function isStarlark(doc) {
  return doc.languageId === "starlark" || /\.stari?$/.test(doc.uri.path);
}

// Data-file schemas.
//
// The YAML extension asks a contributor for the schema of a file with
// a synchronous function, requestSchema(resource), so the server
// can't be asked at that moment. Instead, when a YAML file is opened,
// the client asks the server (starlark/dataSchemaFor) and caches the
// answer; requestSchema answers from the cache, and
// requestSchemaContent serves the schema. The YAML extension asks
// again when the file changes, so a schema that arrives after the
// file's first validation applies from its next edit.

const SCHEME = "starlark-data-schema";

const dataSchemas = {
  byResource: new Map(), // resource URI => schema URI, or null
  contents: new Map(), // schema URI => JSON text

  async fetch(doc) {
    if (doc.languageId !== "yaml" || doc.uri.scheme !== "file" || !client) {
      return;
    }
    const resource = doc.uri.toString();
    try {
      const res = await client.sendRequest("starlark/dataSchemaFor", { uri: resource });
      if (!res) {
        this.byResource.set(resource, null);
        return;
      }
      const uri = `${SCHEME}://schema/${res.id}/${encodeURIComponent(res.name)}`;
      this.contents.set(uri, res.content);
      this.byResource.set(resource, uri);
    } catch (err) {
      outputChannel.appendLine(`data schema of ${resource}: ${err}`);
    }
  },

  // reset forgets the cache and asks again for the open YAML files.
  reset() {
    this.byResource.clear();
    this.contents.clear();
    for (const doc of vscode.workspace.textDocuments) {
      this.fetch(doc);
    }
  },
};

async function registerYAMLContributor() {
  const yaml = vscode.extensions.getExtension("redhat.vscode-yaml");
  if (!yaml) {
    return; // Without the YAML extension, there is nothing to do.
  }
  let api;
  try {
    api = await yaml.activate();
  } catch (err) {
    outputChannel.appendLine(`activating the YAML extension: ${err}`);
    return;
  }
  if (!api || typeof api.registerContributor !== "function") {
    outputChannel.appendLine("the YAML extension has no registerContributor API");
    return;
  }
  api.registerContributor(
    SCHEME,
    (resource) => dataSchemas.byResource.get(resource) || undefined,
    (uri) => dataSchemas.contents.get(uri) || "{}",
  );
}

exports.activate = (context) => {
  outputChannel = vscode.window.createOutputChannel("Starlark");
  context.subscriptions.push(
    outputChannel,
    vscode.commands.registerCommand("starlark.restartServer", () => {
      started = true;
      return restart();
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (
        started &&
        (e.affectsConfiguration("starlark.server.path") || e.affectsConfiguration("starlark.server.args"))
      ) {
        restart();
      }
    }),
    vscode.workspace.onDidOpenTextDocument((doc) => {
      if (isStarlark(doc)) {
        ensureStarted();
      } else if (doc.languageId === "yaml" && hostSetting().command.length > 0) {
        ensureStarted().then(() => dataSchemas.fetch(doc));
      }
    }),
    vscode.workspace.onDidCloseTextDocument((doc) => dataSchemas.byResource.delete(doc.uri.toString())),
  );
  registerYAMLContributor();
  const docs = vscode.workspace.textDocuments;
  if (docs.some(isStarlark) || (docs.some((d) => d.languageId === "yaml") && hostSetting().command.length > 0)) {
    ensureStarted();
  }
  return pending;
};

exports.deactivate = () => {
  pending = pending.then(stop);
  return pending;
};
