// Unit tests of the client parts that do not need VS Code (#3).
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';
import {
  copyReproCommand,
  copyText,
  criticalPathCommand,
  cursorCommand,
  debugRunCommand,
  debugCommand,
  debugConfiguration,
  debugType,
  forwardedKeys,
  launchOf,
  Inspected,
  pathLocations,
  restartServerCommand,
  serverCommand,
  serverSettings,
  showOutputCommand,
  showStateMachineCommand,
  StateMachine,
  stateDiagram,
  stateMachinePage,
  WaveformCursor,
  WaveformFollower,
} from '../../src/gohard';

// out/test/unit -> editors/vscode
const extDir = join(__dirname, '..', '..', '..');
const manifest = JSON.parse(readFileSync(join(extDir, 'package.json'), 'utf8'));

function inspector(values: Record<string, Inspected>) {
  return (key: string) => values[key];
}

test('serverSettings sends nothing the user did not set', () => {
  assert.deepEqual(
    serverSettings(() => undefined),
    { gohard: {} },
  );
  assert.deepEqual(
    serverSettings(() => ({})),
    { gohard: {} },
  );
});

test('serverSettings nests the gohard.yaml keys', () => {
  const got = serverSettings(
    inspector({
      'inlay_hints.parameter_names': { globalValue: true },
      'inlay_hints.values': { globalValue: false },
    }),
  );
  assert.deepEqual(got, {
    gohard: { inlay_hints: { parameter_names: true, values: false } },
  });
});

test('serverSettings follows VS Code precedence', () => {
  const key = 'inlay_hints.types';
  const cases: [Inspected, unknown][] = [
    [{ globalValue: true }, true],
    [{ globalValue: true, workspaceValue: false }, false],
    [{ workspaceValue: false, workspaceFolderValue: true }, true],
    [{ globalValue: false, workspaceFolderValue: true }, true],
  ];
  for (const [inspected, want] of cases) {
    const got = serverSettings(inspector({ [key]: inspected }));
    assert.deepEqual(got, { gohard: { inlay_hints: { types: want } } });
  }
});

test('serverSettings asks only for the forwarded keys', () => {
  const asked: string[] = [];
  serverSettings((key) => {
    asked.push(key);
    return undefined;
  });
  assert.deepEqual(asked, [...forwardedKeys]);
});

test('serverCommand runs gohard lsp', () => {
  assert.deepEqual(serverCommand(undefined), {
    command: 'gohard',
    args: ['lsp'],
  });
  assert.deepEqual(serverCommand('  '), { command: 'gohard', args: ['lsp'] });
  assert.deepEqual(serverCommand(' /opt/gohard/bin/gohard '), {
    command: '/opt/gohard/bin/gohard',
    args: ['lsp'],
  });
});

test('copyText copies only the repro command', () => {
  const cmd = 'gohard check --sim --repro .gohard/repro/tb-42.repro';
  assert.equal(copyText(copyReproCommand, cmd), cmd);
  assert.equal(copyText(copyReproCommand, ''), undefined);
  assert.equal(copyText(copyReproCommand, { error: 'x' }), undefined);
  assert.equal(copyText('gohard.runTestbench', cmd), undefined);
});

test('launchOf starts only the debugger of a property', () => {
  const launch = {
    type: 'gohard',
    request: 'launch',
    name: 'GoHard: fair of arb',
    cwd: '/work',
    trace: '.gohard/traces/arb-fair.replay.trace',
  };
  assert.deepEqual(launchOf(debugRunCommand, launch), launch);
  assert.equal(launchOf(debugRunCommand, null), undefined);
  assert.equal(launchOf(debugRunCommand, { ...launch, type: 'x' }), undefined);
  assert.equal(launchOf(copyReproCommand, launch), undefined);
});

test('pathLocations lists the places of critical paths once', () => {
  const at = (line: number) => ({
    uri: 'file:///w/a.vhd',
    range: { start: { line, character: 0 }, end: { line, character: 4 } },
  });
  const paths = [
    { hops: [{ location: at(3) }, {}, { location: at(1) }] },
    { hops: [{ location: at(3) }, { location: at(2) }] },
  ];
  assert.deepEqual(pathLocations(criticalPathCommand, paths), [
    at(3),
    at(1),
    at(2),
  ]);
  assert.deepEqual(pathLocations(criticalPathCommand, []), []);
  assert.equal(pathLocations(criticalPathCommand, null), undefined);
  assert.equal(pathLocations(copyReproCommand, paths), undefined);
});

test('package.json forwards exactly the forwarded keys', () => {
  const props = Object.keys(manifest.contributes.configuration.properties);
  // The settings of the extension itself.
  const own = [
    'gohard.path',
    'gohard.trace.server',
    'gohard.debug.moveWaveformCursor',
  ];
  const forwarded = props
    .filter((p) => !own.includes(p))
    .map((p) => p.replace(/^gohard\./, ''));
  assert.deepEqual(forwarded.sort(), [...forwardedKeys].sort());
  for (const key of forwardedKeys) {
    const p = manifest.contributes.configuration.properties['gohard.' + key];
    assert.equal(p.type, 'boolean', key);
    assert.equal(p.default, false, key);
  }
});

test('package.json contributes the commands the extension registers', () => {
  const ids = manifest.contributes.commands.map(
    (c: { command: string }) => c.command,
  );
  assert.deepEqual(ids, [
    restartServerCommand,
    showOutputCommand,
    showStateMachineCommand,
  ]);
});

function count(s: string, re: RegExp): number {
  return (s.match(re) ?? []).length;
}

test('the state machine view draws what the server answers', () => {
  const want = join(
    extDir, '..', '..', 'testdata', 'lsp', 'fsm', 'architecture',
    'want.stdout',
  );
  const ms: StateMachine[] = JSON.parse(readFileSync(want, 'utf8'));
  assert.ok(ms.length > 1);
  for (const m of ms) {
    const svg = stateDiagram(m);
    assert.equal(count(svg, /<rect /g), m.states.length);
    assert.equal(count(svg, /class="edge"/g), m.transitions.length);
    assert.equal(count(svg, /class="state reset"/g), 1);
    assert.doesNotMatch(svg, /NaN|Infinity|undefined/);
  }
  const page = stateMachinePage(ms);
  assert.equal(count(page, /<h2>/g), ms.length);
  assert.match(page, /<td>never<\/td><td><code>10<\/code><\/td><td>unreachable/);
  assert.match(page, /<td>failure<\/td>.*?dead end/);
});

test('the state machine view escapes names and has no reset state', () => {
  const m: StateMachine = {
    name: '<b>', module: 'a&b', encoding: 'binary', reset: -1,
    states: [{ name: '\\"x<\\', code: '0' }],
    transitions: [{ from: 0, to: 0, when: [["c = '1'", 'a < b'], ['d']] }],
  };
  const page = stateMachinePage([m]);
  assert.doesNotMatch(page, /<b>|x<\\|NaN|Infinity/);
  assert.match(page, /a &lt; b or d/);
  assert.doesNotMatch(page, /class="state reset"|<script/);
});

test('debugCommand runs gohard dap from gohard.path', () => {
  assert.deepEqual(debugCommand(''), { command: 'gohard', args: ['dap'] });
  assert.deepEqual(debugCommand('/opt/gohard'), {
    command: '/opt/gohard',
    args: ['dap'],
  });
});

test('debugConfiguration fills in only an empty configuration', () => {
  assert.deepEqual(debugConfiguration({}, 'vhdl'), {
    type: debugType,
    request: 'launch',
    name: 'GoHard: debug testbench',
    stopOnEntry: true,
  });
  assert.equal(debugConfiguration({}, 'c'), undefined);
  assert.equal(debugConfiguration({}, undefined), undefined);
  const own = { type: debugType, request: 'launch', name: 'x', trace: 't' };
  assert.equal(debugConfiguration(own, 'c'), own);
});

test('package.json contributes the debugger', () => {
  assert.deepEqual(manifest.contributes.breakpoints, [{ language: 'vhdl' }]);
  const [d, ...rest] = manifest.contributes.debuggers;
  assert.equal(rest.length, 0);
  assert.equal(d.type, debugType);
  assert.ok(manifest.activationEvents.includes('onDebugResolve:' + debugType));
  const launch = d.configurationAttributes.launch.properties;
  const configurations = [
    ...d.initialConfigurations,
    ...d.configurationSnippets.map((s: { body: unknown }) => s.body),
  ];
  for (const c of configurations) {
    for (const key of Object.keys(c)) {
      assert.ok(['type', 'request', 'name'].includes(key) || launch[key], key);
    }
  }
});

function stop(arg: unknown) {
  return { type: 'event', event: 'stopped', body: { gohardCursor: arg } };
}

test('a stop of the debugger moves the waveform cursor', async () => {
  assert.equal(cursorCommand, 'gohard.setWaveformCursor');
  const sent: unknown[] = [];
  const f = new WaveformFollower(
    new WaveformCursor(async (arg) => sent.push(arg)),
  );
  await f.message({ type: 'event', event: 'output', body: {} });
  await f.message({ type: 'event', event: 'stopped' });
  await f.message({ type: 'response', body: { gohardCursor: 1 } });
  await f.message(undefined);
  await f.end();
  assert.deepEqual(sent, []); // no stop, so no cursor to remove
  await f.message(stop('a'));
  await f.end();
  assert.deepEqual(sent, ['a', {}]);
});

test('only the last of the stops during a command is sent', async () => {
  const sent: unknown[] = [];
  let release = () => {};
  const cursor = new WaveformCursor((arg) => {
    sent.push(arg);
    return new Promise((_, reject) => {
      release = () => reject(new Error('no viewer'));
    });
  });
  const f = new WaveformFollower(cursor);
  const done = f.message(stop('a'));
  await f.message(stop('b'));
  await f.message(stop('c'));
  assert.deepEqual(sent, ['a']);
  release(); // an error does not end the following
  await new Promise(setImmediate);
  assert.deepEqual(sent, ['a', 'c']);
  release();
  await done;
  void f.message(stop('d'));
  assert.deepEqual(sent, ['a', 'c', 'd']);
  release();
});

test('the end of a session keeps the cursor of another one', async () => {
  const sent: unknown[] = [];
  const cursor = new WaveformCursor(async (arg) => sent.push(arg));
  const run = new WaveformFollower(cursor);
  const fork = new WaveformFollower(cursor);
  await run.message(stop('run'));
  await fork.message(stop('fork'));
  await run.end();
  assert.deepEqual(sent, ['run', 'fork']);
  await fork.end();
  await fork.end();
  assert.deepEqual(sent, ['run', 'fork', {}]);
});
