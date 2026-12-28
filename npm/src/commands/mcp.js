'use strict';

const { ensureBinary } = require('../download');
const { spawnBinary } = require('../spawn');
const { resolveTarget } = require('./resolve');

function buildStdioArgs(passthrough) {
  return ['-mcp-stdio', ...(passthrough || [])];
}

async function mcpCommand(opts) {
  const { version, binary } = await resolveTarget(opts);
  const binPath = await ensureBinary({ binary, version, force: opts.force });
  return spawnBinary(binPath, buildStdioArgs(opts.passthrough));
}

module.exports = mcpCommand;
module.exports.buildStdioArgs = buildStdioArgs;
