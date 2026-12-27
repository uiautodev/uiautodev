'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');

const { buildStdioArgs } = require('../src/commands/mcp.js');

test('buildStdioArgs enables stdio mode', () => {
  assert.deepEqual(buildStdioArgs([]), ['-mcp-stdio']);
});

test('buildStdioArgs passes extra server flags through', () => {
  assert.deepEqual(buildStdioArgs(['-allow-remote', '-config-dir', '/tmp/ua']), [
    '-mcp-stdio',
    '-allow-remote',
    '-config-dir',
    '/tmp/ua',
  ]);
});
