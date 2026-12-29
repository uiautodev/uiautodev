'use strict';

const { Command } = require('commander');

function parseArgs(argv) {
  const result = {
    command: 'run',
    version: null,
    force: false,
    debug: false,
    help: false,
    name: null,
    template: null,
    passthrough: [],
  };

  const program = new Command()
    .name('uiautodev')
    .usage('[options] <command> [args]')
    .description('Download the UIAutoDev server binary and run it.')
    .option('--version <v>', 'Use a specific version (default: latest)')
    .option('-f, --force', 'Force re-download even if cached')
    .option('--debug', 'Enable debug output')
    .argument('[args...]', 'arguments passed to the server binary')
    .allowUnknownOption(true)
    .enablePositionalOptions()
    .exitOverride();

  program
    .command('run')
    .helpOption(false)
    .description('Download (if needed) and run the server binary (default)')
    .argument('[args...]', 'arguments passed to the server binary')
    .passThroughOptions()
    .allowUnknownOption(true)
    .action((args) => {
      result.passthrough = args;
    });

  program
    .command('download')
    .description('Download the server binary only and print its path')
    .option('--version <v>', 'Use a specific version (default: latest)')
    .option('-f, --force', 'Force re-download even if cached')
    .option('--debug', 'Enable debug output')
    .action((opts) => {
      result.command = 'download';
      result.force = result.force || Boolean(opts.force);
      result.version = result.version || opts.version || null;
      result.debug = result.debug || Boolean(opts.debug);
    });

  program
    .command('path')
    .description('Print the path to the server binary without downloading')
    .action(() => {
      result.command = 'path';
    });

  program
    .command('create')
    .description('Create a new plugin project from a template')
    .argument('<name>', 'directory name of the new project')
    .option('-t, --template <name>', 'template to use (skip the prompt)')
    .option('-f, --force', 'overwrite the target directory if it exists')
    .action((name, opts) => {
      result.command = 'create';
      result.name = name;
      result.template = opts.template || null;
      result.force = result.force || Boolean(opts.force);
    });

  program
    .command('mcp')
    .helpOption(false)
    .description('Run a standalone stdio MCP server without starting the HTTP server')
    .argument('[args...]', 'arguments passed to the server binary')
    .passThroughOptions()
    .allowUnknownOption(true)
    .action((args) => {
      result.command = 'mcp';
      result.passthrough = args;
    });

  program
    .command('help')
    .description('Show help')
    .action(() => {
      program.help();
    });

  program.action((args) => {
    result.passthrough = args;
  });

  program.showHelpAfterError();

  try {
    program.parse(argv, { from: 'user' });
  } catch (err) {
    if (err.code === 'commander.helpDisplayed' || err.code === 'commander.help') {
      result.help = true;
      return result;
    }
    throw err;
  }

  result.version = result.version || program.opts().version || null;
  result.force = result.force || Boolean(program.opts().force);
  result.debug = result.debug || Boolean(program.opts().debug);

  return result;
}

module.exports = { parseArgs };
