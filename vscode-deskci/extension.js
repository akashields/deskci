const vscode = require('vscode');
const cp = require('child_process');
const path = require('path');

/**
 * @param {vscode.ExtensionContext} context
 */
function activate(context) {
  const output = vscode.window.createOutputChannel('DeskCI Pipelines');

  const getConfig = () => vscode.workspace.getConfiguration('deskci');

  const resolvePipelineFile = () => {
    const editor = vscode.window.activeTextEditor;
    if (editor && /deskci\.ya?ml$/i.test(editor.document.fileName)) {
      return editor.document.fileName;
    }
    const folders = vscode.workspace.workspaceFolders;
    if (folders && folders.length > 0) {
      return path.join(folders[0].uri.fsPath, 'deskci.yml');
    }
    return editor ? editor.document.fileName : 'deskci.yml';
  };

  context.subscriptions.push(
    vscode.commands.registerCommand('deskci.validate', () => {
      const cfg = getConfig();
      const bin = cfg.get('binaryPath', 'deskci');
      const file = resolvePipelineFile();
      output.show(true);
      output.appendLine(`> ${bin} validate -f "${file}"`);

      cp.execFile(bin, ['validate', '-f', file], (err, stdout, stderr) => {
        if (stdout) output.appendLine(stdout.trim());
        if (stderr) output.appendLine(stderr.trim());
        if (err) {
          vscode.window.showErrorMessage(`DeskCI validation failed: ${stderr || err.message}`);
        } else {
          vscode.window.showInformationMessage('DeskCI pipeline is valid!');
        }
      });
    })
  );

  context.subscriptions.push(
    vscode.commands.registerCommand('deskci.openUI', () => {
      const cfg = getConfig();
      const url = cfg.get('serverUrl', 'http://127.0.0.1:5050');
      vscode.env.openExternal(vscode.Uri.parse(url));
    })
  );

  context.subscriptions.push(
    vscode.commands.registerCommand('deskci.runPipeline', () => {
      const cfg = getConfig();
      const bin = cfg.get('binaryPath', 'deskci');
      const url = cfg.get('serverUrl', 'http://127.0.0.1:5050');
      const file = resolvePipelineFile();
      const term = vscode.window.createTerminal({ name: 'DeskCI Run' });
      term.show();
      term.sendText(`${bin} run --server "${url}" -f "${file}" --watch`);
    })
  );
}

function deactivate() {}

module.exports = { activate, deactivate };
