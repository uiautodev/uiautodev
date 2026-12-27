'use strict';

const { spawn } = require('node:child_process');

// spawnBinary runs the server binary with inherited stdio and forwards signals.
function spawnBinary(binPath, args) {
  return new Promise((resolve) => {
    const proc = spawn(binPath, args, { stdio: 'inherit' });
    for (const sig of ['SIGINT', 'SIGTERM']) {
      process.on(sig, () => proc.kill(sig));
    }
    proc.on('error', (err) => {
      process.stderr.write(`uiautodev: failed to start server: ${err.message}\n`);
      process.exitCode = 1;
      resolve();
    });
    proc.on('exit', (code, signal) => {
      if (signal) process.exitCode = 1;
      else if (code != null) process.exitCode = code;
      resolve();
    });
  });
}

module.exports = { spawnBinary };
