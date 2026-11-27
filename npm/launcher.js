#!/usr/bin/env node
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');

const platforms = {
  'darwin-arm64': 'sshtui-darwin-arm64',
  'darwin-x64': 'sshtui-darwin-amd64',
  'linux-arm64': 'sshtui-linux-arm64',
  'linux-x64': 'sshtui-linux-amd64',
};

const key = `${process.platform}-${process.arch}`;
const executable = platforms[key];
if (!executable) {
  console.error(
    `sshtui does not support ${process.platform}/${process.arch}. ` +
      'Supported platforms: macOS and Linux on arm64 or x64.'
  );
  process.exit(1);
}

const binary =
  process.env.SSHTUI_BINARY ||
  path.join(__dirname, '..', 'dist', executable);

if (!fs.existsSync(binary)) {
  console.error(
    `sshtui binary not found at ${binary}.\n` +
      'If you are running from a source checkout, run "npm run build:npm" first.'
  );
  process.exit(1);
}

try {
  fs.chmodSync(binary, 0o755);
} catch {
  // The npm tarball normally preserves the executable bit. If it does not,
  // spawn will report the real permission error below.
}

const child = spawn(binary, process.argv.slice(2), {
  stdio: 'inherit',
  env: process.env,
});

// Ctrl+C is delivered by the terminal to the foreground process group (both
// this wrapper and the child). Ignoring it here prevents Node from exiting
// before the TUI child has restored its terminal state.
process.on('SIGINT', () => {});
process.on('SIGTERM', () => {
  if (!child.killed) child.kill('SIGTERM');
});
process.on('SIGHUP', () => {
  if (!child.killed) child.kill('SIGHUP');
});

child.on('error', (err) => {
  console.error(`failed to start ${binary}: ${err.message}`);
  process.exit(1);
});

child.on('exit', (code, signal) => {
  if (signal) {
    process.exit(128 + (signalNumber(signal) || 0));
  }
  process.exit(code === null ? 1 : code);
});

function signalNumber(signal) {
  const numbers = {
    SIGHUP: 1,
    SIGINT: 2,
    SIGQUIT: 3,
    SIGKILL: 9,
    SIGTERM: 15,
  };
  return numbers[signal] || 0;
}
