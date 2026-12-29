const vscode = require('vscode');
const cp = require('child_process');
const path = require('path');

/**
 * @param {vscode.ExtensionContext} context
 */
function activate(context) {
  const output = vscode.window.createOutputChannel('Anvil Pipelines');

  const getConfig = () => vscode.workspace.getConfiguration('anvil');

  const resolvePipelineFile = () => {
    const editor = vscode.window.activeTextEditor;
    if (editor && /anvil\.ya?ml$/i.test(editor.document.fileName)) {
      return editor.document.fileName;
    }
    const folders = vscode.workspace.workspaceFolders;
    if (folders && folders.length > 0) {
      return path.join(folders[0].uri.fsPath, 'anvil.yml');
    }
    return editor ? editor.document.fileName : 'anvil.yml';
  };

  context.subscriptions.push(
    vscode.commands.registerCommand('anvil.validate', () => {
      const cfg = getConfig();
      const bin = cfg.get('binaryPath', 'anvil');
      const file = resolvePipelineFile();
      output.show(true);
      output.appendLine(`> ${bin} validate -f "${file}"`);

      cp.execFile(bin, ['validate', '-f', file], (err, stdout, stderr) => {
        if (stdout) output.appendLine(stdout.trim());
        if (stderr) output.appendLine(stderr.trim());
        if (err) {
          vscode.window.showErrorMessage(`Anvil validation failed: ${stderr || err.message}`);
        } else {
          vscode.window.showInformationMessage('Anvil pipeline is valid!');
        }
      });
    })
  );

  context.subscriptions.push(
    vscode.commands.registerCommand('anvil.openUI', () => {
      const cfg = getConfig();
      const url = cfg.get('serverUrl', 'http://127.0.0.1:5050');
      vscode.env.openExternal(vscode.Uri.parse(url));
    })
  );

  context.subscriptions.push(
    vscode.commands.registerCommand('anvil.runPipeline', () => {
      const cfg = getConfig();
      const bin = cfg.get('binaryPath', 'anvil');
      const url = cfg.get('serverUrl', 'http://127.0.0.1:5050');
      const file = resolvePipelineFile();
      const term = vscode.window.createTerminal({ name: 'Anvil Run' });
      term.show();
      term.sendText(`${bin} run --server "${url}" -f "${file}" --watch`);
    })
  );
}

function deactivate() {}

module.exports = { activate, deactivate };
