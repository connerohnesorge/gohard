// The GoHard extension (#3): a thin client that starts `gohard lsp`,
// and `gohard dap` to debug a testbench (#74).
// Every language feature, the code lenses, code actions and semantic
// tokens included, comes from the server; the extension adds only the
// VHDL language, its settings and three commands.
import * as vscode from 'vscode';
import {
  DidChangeConfigurationNotification,
  LanguageClient,
} from 'vscode-languageclient/node';
import {
  constraintPattern,
  copyText,
  cursorCommand,
  debugCommand,
  debugConfiguration,
  debugType,
  forwardedKeys,
  Lifecycle,
  launchOf,
  pathLocations,
  restartServerCommand,
  serverCommand,
  serverSettings,
  showOutputCommand,
  showStateMachineCommand,
  StateMachine,
  stateMachinePage,
  stateMachinesRequest,
  WaveformCursor,
  WaveformFollower,
} from './gohard';

let clients: Lifecycle<LanguageClient> | undefined;

function settings() {
  const c = vscode.workspace.getConfiguration('gohard');
  return serverSettings((key) => c.inspect(key));
}

function newClient(out: vscode.LogOutputChannel): LanguageClient {
  const path = vscode.workspace.getConfiguration('gohard').get<string>('path');
  // The id "gohard" makes the client read gohard.trace.server.
  return new LanguageClient('gohard', 'GoHard', serverCommand(path), {
    documentSelector: [
      { scheme: 'file', language: 'vhdl' },
      // The constraint files of gohard.yaml (#82), whatever language
      // another extension gives them.
      { scheme: 'file', pattern: constraintPattern },
    ],
    outputChannel: out,
    initializationOptions: settings,
    middleware: {
      executeCommand: async (command, args, next) => {
        const result = await next(command, args);
        const text = copyText(command, result);
        if (text !== undefined) {
          await vscode.env.clipboard.writeText(text);
        }
        const launch = launchOf(command, result);
        if (launch !== undefined) {
          await vscode.debug.startDebugging(
            vscode.workspace.workspaceFolders?.[0],
            launch,
          );
        }
        await showPath(command, result);
        return result;
      },
    },
  });
}

/** showPath peeks at the places of the critical path that a command
 * answered, in the order of the path. */
async function showPath(command: string, result: unknown): Promise<void> {
  const places = pathLocations(command, result)?.map(
    ({ uri, range: { start, end } }) =>
      new vscode.Location(
        vscode.Uri.parse(uri),
        new vscode.Range(
          start.line,
          start.character,
          end.line,
          end.character,
        ),
      ),
  );
  if (places === undefined) {
    return;
  }
  if (places.length === 0) {
    void vscode.window.showInformationMessage(
      'GoHard: no step of the critical path has a place in the VHDL.',
    );
    return;
  }
  const ed = vscode.window.activeTextEditor;
  await vscode.commands.executeCommand(
    'editor.action.goToLocations',
    ed?.document.uri ?? places[0].uri,
    ed?.selection.active ?? places[0].range.start,
    places,
    'peek',
  );
}

/** showStateMachines draws the state machine at the cursor, or those of
 * the file, beside the editor. */
async function showStateMachines(client?: LanguageClient): Promise<void> {
  const ed = vscode.window.activeTextEditor;
  if (!ed || ed.document.languageId !== 'vhdl' || !client?.isRunning()) {
    void vscode.window.showInformationMessage(
      'GoHard: open a VHDL file with the server running first.',
    );
    return;
  }
  const machines = await client.sendRequest<StateMachine[]>(
    stateMachinesRequest,
    {
      textDocument: { uri: client.code2ProtocolConverter.asUri(ed.document.uri) },
      position: client.code2ProtocolConverter.asPosition(ed.selection.active),
    },
  );
  if (machines.length === 0) {
    void vscode.window.showInformationMessage(
      'GoHard: no state machine in this file.',
    );
    return;
  }
  const panel = vscode.window.createWebviewPanel(
    'gohard.stateMachine',
    machines.length === 1 ? machines[0].name : 'State machines',
    { viewColumn: vscode.ViewColumn.Beside, preserveFocus: true },
    { enableScripts: false },
  );
  panel.webview.html = stateMachinePage(machines);
}

/** registerDebugger starts `gohard dap` in the folder of the session,
 * whose project it debugs, and lets its stops move the cursor of the
 * waveforms. */
function registerDebugger(): vscode.Disposable {
  const cursor = new WaveformCursor(async (arg) => {
    const client = clients?.client();
    if (client?.isRunning()) {
      await client.sendRequest('workspace/executeCommand', {
        command: cursorCommand,
        arguments: [arg],
      });
    }
  });
  return vscode.Disposable.from(
    vscode.debug.registerDebugConfigurationProvider(debugType, {
      resolveDebugConfiguration: (_folder, config) =>
        debugConfiguration(
          config,
          vscode.window.activeTextEditor?.document.languageId,
        ),
    }),
    vscode.debug.registerDebugAdapterDescriptorFactory(debugType, {
      createDebugAdapterDescriptor: (session) => {
        const { command, args } = debugCommand(
          vscode.workspace.getConfiguration('gohard').get<string>('path'),
        );
        const folder =
          session.workspaceFolder ?? vscode.workspace.workspaceFolders?.[0];
        const cwd = session.configuration.cwd ?? folder?.uri.fsPath;
        return new vscode.DebugAdapterExecutable(command, args, { cwd });
      },
    }),
    vscode.debug.registerDebugAdapterTrackerFactory(debugType, {
      createDebugAdapterTracker: () => {
        const on = vscode.workspace
          .getConfiguration('gohard')
          .get<boolean>('debug.moveWaveformCursor');
        if (on === false) {
          return undefined;
        }
        const follower = new WaveformFollower(cursor);
        return {
          onDidSendMessage: (m) => void follower.message(m),
          onWillStopSession: () => void follower.end(),
        };
      },
    }),
  );
}

export async function activate(ctx: vscode.ExtensionContext): Promise<void> {
  const output = vscode.window.createOutputChannel('GoHard', { log: true });
  // A server that fails to start is reported by the client in a
  // notification and the GoHard output; the extension stays active so
  // the user can fix gohard.path and restart.
  const lc = new Lifecycle(() => newClient(output));
  clients = lc;
  ctx.subscriptions.push(
    output,
    registerDebugger(),
    vscode.commands.registerCommand(restartServerCommand, () => lc.restart()),
    vscode.commands.registerCommand(showOutputCommand, () => output.show(true)),
    vscode.commands.registerCommand(showStateMachineCommand, () =>
      showStateMachines(lc.client()),
    ),
    vscode.workspace.onDidChangeConfiguration(async (e) => {
      const client = lc.client();
      if (e.affectsConfiguration('gohard.path')) {
        await lc.restart();
      } else if (
        forwardedKeys.some((k) => e.affectsConfiguration('gohard.' + k)) &&
        client?.isRunning()
      ) {
        await client.sendNotification(DidChangeConfigurationNotification.type, {
          settings: settings(),
        });
      }
    }),
  );
  await lc.restart();
}

export function deactivate(): Promise<void> | undefined {
  return clients?.stop();
}
