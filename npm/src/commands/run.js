'use strict';

const { ensureBinary } = require('../download');
const { spawnBinary } = require('../spawn');
const { resolveTarget } = require('./resolve');

async function runCommand(opts) {
  const { version, binary } = await resolveTarget(opts);
  const binPath = await ensureBinary({ binary, version, force: opts.force });
  return spawnBinary(binPath, opts.passthrough);
}

module.exports = runCommand;
