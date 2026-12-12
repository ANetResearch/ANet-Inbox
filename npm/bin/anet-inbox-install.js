#!/usr/bin/env node
// Installs ANet Inbox for the current user by running the install.sh that
// this package carries, with the arguments given (for example --yes).
//
// The package has no dependencies and no install scripts: nothing runs and
// nothing is downloaded when the package is installed. Only this command,
// run explicitly, downloads the release's checksum file and the binary for
// this system, verifies the binary's SHA-256, prints what it will write and
// asks before writing it (see install.sh).
"use strict";

const { spawnSync } = require("node:child_process");
const path = require("node:path");

if (process.platform !== "linux" && process.platform !== "darwin") {
  console.error("anet-inbox-install: ANet Inbox releases exist for Linux and macOS only.");
  process.exit(1);
}

const script = path.join(__dirname, "..", "install.sh");
const r = spawnSync("/bin/sh", [script, ...process.argv.slice(2)], { stdio: "inherit" });
if (r.error) {
  console.error(`anet-inbox-install: cannot run ${script}: ${r.error.message}`);
  process.exit(1);
}
process.exit(r.status === null ? 1 : r.status);
