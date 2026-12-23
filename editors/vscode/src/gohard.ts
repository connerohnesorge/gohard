// The parts of the client that do not need VS Code (#3): the server
// command line, the settings sent to the server, the command results
// the client copies and the order of the client's starts and stops.
// The unit tests run them under plain Node.

/** The commands the extension contributes. */
export const restartServerCommand = 'gohard.restartServer';
export const showOutputCommand = 'gohard.showOutput';
export const showStateMachineCommand = 'gohard.showStateMachine';

/** The server request for the state machines at a position: the one of
 * the register there, else those of the file (#97). */
export const stateMachinesRequest = 'gohard/fsm';

/** The server command whose string result is copied to the clipboard,
 * so the "Copy repro" lens copies (internal/server/sim.go CmdRepro). */
export const copyReproCommand = 'gohard.copyRepro';
export const criticalPathCommand = 'gohard.criticalPath';

/** The constraint files the client sends to the server (#82), as
 * internal/constraint.Extensions lists them. */
export const constraintPattern = '**/*.{cst,lpf,pcf,pdc,qsf,sdc,xdc}';

/** The gohard.yaml keys the extension forwards (#56). Each is the VS
 * Code setting "gohard." + key. */
export const forwardedKeys = [
  'inlay_hints.parameter_names',
  'inlay_hints.types',
  'inlay_hints.values',
  'inlay_hints.widths',
] as const;

/** The values WorkspaceConfiguration.inspect reports that count here:
 * the ones a user wrote in a settings file. */
export interface Inspected {
  globalValue?: unknown;
  workspaceValue?: unknown;
  workspaceFolderValue?: unknown;
}

/** The settings object the server reads from initializationOptions and
 * workspace/didChangeConfiguration: the gohard.yaml keys under
 * "gohard". */
export interface ServerSettings {
  gohard: Record<string, unknown>;
}

/**
 * serverSettings returns the settings to send: every forwarded key the
 * user set in a settings file, nested as in gohard.yaml, with VS Code's
 * precedence (folder over workspace over user). A key left at its
 * default is not sent, so gohard.yaml decides it and the server's
 * "gohard.yaml sets KEY" log names only keys the user set in both.
 */
export function serverSettings(
  inspect: (key: string) => Inspected | undefined,
): ServerSettings {
  const gohard: Record<string, unknown> = {};
  for (const key of forwardedKeys) {
    const i = inspect(key);
    const v = i?.workspaceFolderValue ?? i?.workspaceValue ?? i?.globalValue;
    if (v === undefined) {
      continue;
    }
    const parts = key.split('.');
    let obj = gohard;
    for (const p of parts.slice(0, -1)) {
      if (typeof obj[p] !== 'object' || obj[p] === null) {
        obj[p] = {};
      }
      obj = obj[p] as Record<string, unknown>;
    }
    obj[parts[parts.length - 1]] = v;
  }
  return { gohard };
}

/** serverCommand returns the command line of the server for the
 * gohard.path setting: `gohard lsp`, with "gohard" looked up on PATH
 * when the setting is empty. */
export function serverCommand(path: string | undefined): {
  command: string;
  args: string[];
} {
  const command = (path ?? '').trim();
  return { command: command === '' ? 'gohard' : command, args: ['lsp'] };
}

/** The debugger type the extension contributes (#74). */
export const debugType = 'gohard';

/** debugCommand returns the command line of the debug adapter for the
 * gohard.path setting: `gohard dap`. */
export function debugCommand(path: string | undefined): {
  command: string;
  args: string[];
} {
  return { command: serverCommand(path).command, args: ['dap'] };
}

/** debugConfiguration completes a configuration before a session
 * starts. One with no type, request and name is VS Code's "Run and
 * Debug" without a launch.json: in a VHDL file it debugs the project's
 * only testbench, elsewhere undefined starts nothing. */
export function debugConfiguration<
  C extends { type?: string; request?: string; name?: string },
>(config: C, language: string | undefined): C | undefined {
  if (config.type || config.request || config.name) {
    return config;
  }
  if (language !== 'vhdl') {
    return undefined;
  }
  return {
    ...config,
    type: debugType,
    request: 'launch',
    name: 'GoHard: debug testbench',
    stopOnEntry: true,
  };
}

/** The server command that sets the time of the values in hovers and
 * inlay hints, and Surfer's cursor (internal/server/wave.go). */
export const cursorCommand = 'gohard.setWaveformCursor';

/**
 * WaveformCursor is the one cursor that all debug sessions move. One
 * command runs at a time, and of the stops that come meanwhile only the
 * last one counts, so a held step key queues nothing.
 */
export class WaveformCursor {
  /** owner is the session that set the cursor last. */
  owner: WaveformFollower | undefined;
  private next: { arg: unknown } | undefined;
  private busy = false;

  /** send runs cursorCommand with an argument. */
  constructor(private readonly send: (arg: unknown) => Promise<unknown>) {}

  async push(arg: unknown): Promise<void> {
    this.next = { arg };
    if (this.busy) {
      return;
    }
    this.busy = true;
    while (this.next !== undefined) {
      const { arg } = this.next;
      this.next = undefined;
      try {
        await this.send(arg);
      } catch {
        // The debugger works without a waveform.
      }
    }
    this.busy = false;
  }
}

/**
 * WaveformFollower moves the waveform cursor to where a debug session
 * stops (#74, #76). gohard dap puts the argument of cursorCommand in the
 * body of its stopped events. The end of the session removes the cursor
 * if no other session has moved it since.
 */
export class WaveformFollower {
  constructor(private readonly cursor: WaveformCursor) {}

  /** message takes a message of the debug adapter. */
  message(m: unknown): Promise<void> {
    const e = m as {
      type?: string;
      event?: string;
      body?: { gohardCursor?: unknown };
    };
    const arg = e?.body?.gohardCursor;
    if (e?.type !== 'event' || e.event !== 'stopped' || arg === undefined) {
      return Promise.resolve();
    }
    this.cursor.owner = this;
    return this.cursor.push(arg);
  }

  /** end ends the session. */
  end(): Promise<void> {
    if (this.cursor.owner !== this) {
      return Promise.resolve();
    }
    this.cursor.owner = undefined;
    return this.cursor.push({});
  }
}

/** copyText returns the text to copy to the clipboard for the result of
 * a server command, or undefined. */
export function copyText(command: string, result: unknown): string | undefined {
  if (
    command === copyReproCommand &&
    typeof result === 'string' &&
    result !== ''
  ) {
    return result;
  }
  return undefined;
}

/** The server command that answers with a launch configuration of the
 * debugger for the run of a property (internal/server/proof.go). */
export const debugRunCommand = 'gohard.debugCounterexample';

/** launchOf returns the debug configuration to start for the result of a
 * server command, or undefined. */
export function launchOf(
  command: string,
  result: unknown,
): { type: string; request: string; name: string } | undefined {
  const c = result as { type?: unknown; request?: unknown; name?: unknown };
  if (
    command === debugRunCommand &&
    c?.type === debugType &&
    typeof c.request === 'string' &&
    typeof c.name === 'string'
  ) {
    return { ...c, type: debugType, request: c.request, name: c.name };
  }
  return undefined;
}

/** A step of a critical path as gohard.criticalPath answers it. */
interface TimingStep {
  location?: {
    uri: string;
    range: {
      start: { line: number; character: number };
      end: { line: number; character: number };
    };
  };
}

/** pathLocations returns the places of the critical paths that the
 * result of a server command holds, in the order of the paths and each
 * once, or undefined for another command. */
export function pathLocations(
  command: string,
  result: unknown,
): NonNullable<TimingStep['location']>[] | undefined {
  if (command !== criticalPathCommand || !Array.isArray(result)) {
    return undefined;
  }
  const seen = new Set<string>();
  return (result as { hops: TimingStep[] }[])
    .flatMap((p) => p.hops)
    .flatMap((h) => (h.location ? [h.location] : []))
    .filter((l) => {
      const key = JSON.stringify(l);
      const first = !seen.has(key);
      seen.add(key);
      return first;
    });
}

/** The part of LanguageClient that Lifecycle uses. */
export interface Client {
  start(): Promise<void>;
  dispose(): Promise<void>;
}

/**
 * Lifecycle starts and stops the language client, one request at a
 * time. LanguageClient cannot stop a client that is still starting:
 * dispose throws, and the client goes on to start and register the
 * server's commands, so the next client's start fails on a command that
 * already exists while the first server runs on unreferenced. A restart
 * or stop therefore waits until the one before it has ended, a restart
 * ends when its client's start has ended, and so no client is disposed
 * while it starts. A server that never answers initialize keeps later
 * restarts waiting until the window reloads.
 */
export class Lifecycle<C extends Client> {
  private current: C | undefined;
  private last: Promise<void> = Promise.resolve();

  /** make returns a new client with the current settings. */
  constructor(private readonly make: () => C) {}

  /** client returns the client of the last restart, or undefined after
   * stop. */
  client(): C | undefined {
    return this.current;
  }

  /** restart stops the client, if any, and starts a new one. A start
   * that fails is reported by the client, so restart resolves anyway. */
  restart(): Promise<void> {
    return this.queue(async () => {
      await this.stopNow();
      this.current = this.make();
      try {
        await this.current.start();
      } catch {
        // Reported by the client.
      }
    });
  }

  /** stop stops the client, if any. */
  stop(): Promise<void> {
    return this.queue(() => this.stopNow());
  }

  private queue(op: () => Promise<void>): Promise<void> {
    const done = this.last.then(op);
    this.last = done.catch(() => undefined);
    return done;
  }

  private async stopNow(): Promise<void> {
    const c = this.current;
    this.current = undefined;
    if (c === undefined) {
      return;
    }
    try {
      await c.dispose();
    } catch {
      // A client whose start failed cannot be stopped; dropping it is
      // enough.
    }
  }
}

/** A state machine as gohard/fsm answers it (internal/server/synth.go
 * StateMachine), the parts the view shows. */
export interface StateMachine {
  name: string;
  module: string;
  encoding: string;
  /** The index of the reset state, or -1. */
  reset: number;
  states: {
    name: string;
    code: string;
    unreachable?: boolean;
    deadEnd?: boolean;
  }[];
  /** when is a disjunction of conjunctions; [[]] is always. */
  transitions: { from: number; to: number; when: string[][] }[];
}

function escape(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function condition(when: string[][]): string {
  if (when.some((c) => c.length === 0)) {
    return 'always';
  }
  return when.map((c) => c.join(' and ')).join(' or ');
}

/** stateDiagram draws the states of m on a circle, the reset state on
 * top, as an SVG. An edge carries its condition as its tooltip. */
export function stateDiagram(m: StateMachine): string {
  const n = m.states.length;
  const w = Math.max(80, ...m.states.map((s) => 9 * s.name.length + 24));
  const h = 32;
  const r = n < 2 ? 0 : Math.max(90, ((w + 50) * n) / (2 * Math.PI));
  const cx = r + w / 2 + 50;
  const cy = r + h / 2 + 50;
  const num = (x: number) => String(Math.round(x * 10) / 10);
  const first = Math.max(m.reset, 0);
  const at = m.states.map((_, i) => {
    const a = (2 * Math.PI * (i - first)) / n - Math.PI / 2;
    return { x: cx + r * Math.cos(a), y: cy + r * Math.sin(a) };
  });
  // border is where the line from the middle of a box towards (dx, dy)
  // leaves it.
  const border = (p: { x: number; y: number }, dx: number, dy: number) => {
    const k = Math.min(
      dx === 0 ? Infinity : w / 2 / Math.abs(dx),
      dy === 0 ? Infinity : h / 2 / Math.abs(dy),
    );
    return { x: p.x + dx * k, y: p.y + dy * k };
  };
  const out: string[] = [];
  for (const t of m.transitions) {
    const a = at[t.from];
    const b = at[t.to];
    let d: string;
    if (t.from === t.to) {
      const x = a.x + w / 2;
      d =
        `M${num(x)} ${num(a.y - 8)} C${num(x + 34)} ${num(a.y - 24)} ` +
        `${num(x + 34)} ${num(a.y + 24)} ${num(x)} ${num(a.y + 8)}`;
    } else {
      // Bent to one side, so that the two directions are apart.
      const dx = b.x - a.x;
      const dy = b.y - a.y;
      const qx = (a.x + b.x) / 2 - dy * 0.15;
      const qy = (a.y + b.y) / 2 + dx * 0.15;
      const s = border(a, qx - a.x, qy - a.y);
      const e = border(b, qx - b.x, qy - b.y);
      d = `M${num(s.x)} ${num(s.y)} Q${num(qx)} ${num(qy)} ${num(e.x)} ${num(e.y)}`;
    }
    const title =
      `${m.states[t.from].name} \u2192 ${m.states[t.to].name}: ` +
      condition(t.when);
    out.push(
      `<path class="edge" d="${d}" marker-end="url(#arrow)">` +
        `<title>${escape(title)}</title></path>`,
    );
  }
  m.states.forEach((s, i) => {
    const kind =
      (i === m.reset ? ' reset' : '') +
      (s.unreachable ? ' unreachable' : '') +
      (s.deadEnd ? ' dead-end' : '');
    const p = at[i];
    out.push(
      `<rect class="state${kind}" x="${num(p.x - w / 2)}" ` +
        `y="${num(p.y - h / 2)}" width="${num(w)}" height="${h}" rx="8"/>`,
      `<text x="${num(p.x)}" y="${num(p.y + 4)}">${escape(s.name)}</text>`,
    );
  });
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" width="${num(2 * cx)}" ` +
    `height="${num(2 * cy)}"><defs><marker id="arrow" viewBox="0 0 8 8" ` +
    'refX="8" refY="4" markerWidth="8" markerHeight="8" orient="auto">' +
    '<path class="tip" d="M0 0 L8 4 L0 8 z"/></marker></defs>' +
    out.join('') +
    '</svg>'
  );
}

/** stateMachinePage is the page of the state machine view: per machine
 * the diagram and its transitions as a table. It runs no script and
 * loads nothing. */
export function stateMachinePage(machines: StateMachine[]): string {
  const body = machines.map((m) => {
    const states = m.states.map((s, i) => {
      const notes = [
        i === m.reset ? 'reset' : '',
        s.unreachable ? 'unreachable' : '',
        s.deadEnd ? 'dead end' : '',
      ].filter((x) => x !== '');
      return (
        `<tr><td>${escape(s.name)}</td><td><code>${escape(s.code)}</code>` +
        `</td><td>${notes.join(', ')}</td></tr>`
      );
    });
    const rows = m.transitions.map(
      (t) =>
        `<tr><td>${escape(m.states[t.from].name)}</td>` +
        `<td>${escape(m.states[t.to].name)}</td>` +
        `<td><code>${escape(condition(t.when))}</code></td></tr>`,
    );
    return (
      `<h2>${escape(m.name)}</h2><p>${escape(m.module)}, ` +
      `${m.states.length} states, ${escape(m.encoding)}</p>` +
      stateDiagram(m) +
      '<table><tr><th>State</th><th>Code</th><th></th></tr>' +
      states.join('') +
      '</table><table><tr><th>From</th><th>To</th><th>When</th></tr>' +
      rows.join('') +
      '</table>'
    );
  });
  return `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy"
  content="default-src 'none'; style-src 'unsafe-inline'">
<title>State machines</title>
<style>
svg { max-width: 100%; height: auto; }
table { border-collapse: collapse; margin: 1em 0; }
th, td { text-align: left; padding: 2px 12px 2px 0; }
.state { fill: var(--vscode-editorWidget-background);
  stroke: var(--vscode-editor-foreground); }
.reset { stroke-width: 3; }
.unreachable { stroke-dasharray: 4 3;
  stroke: var(--vscode-editorWarning-foreground); }
.dead-end { stroke: var(--vscode-editorError-foreground); }
text { fill: var(--vscode-editor-foreground); text-anchor: middle;
  font-family: var(--vscode-editor-font-family); font-size: 13px; }
.edge { fill: none; stroke: var(--vscode-editor-foreground);
  stroke-opacity: 0.7; }
.tip { fill: var(--vscode-editor-foreground); }
</style></head><body>${body.join('')}</body></html>
`;
}
