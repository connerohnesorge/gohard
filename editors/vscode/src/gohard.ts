// The parts of the client that do not need VS Code (#3): the server
// command line, the settings sent to the server, the command results
// the client copies and the order of the client's starts and stops.
// The unit tests run them under plain Node.

/** The commands the extension contributes. */
export const restartServerCommand = 'gohard.restartServer';
export const showOutputCommand = 'gohard.showOutput';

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
