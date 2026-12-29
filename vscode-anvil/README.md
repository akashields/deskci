# Anvil Pipelines — Sideloadable VS Code Extension

Provides Azure Pipelines–style editing ergonomics for `anvil.yml`, `pipelines/*.yml`, and `templates/*.yml` without needing to publish to the VS Code Marketplace:

- **Schema Validation & Autocomplete** (via `redhat.vscode-yaml`): hover documentation, key completion, enum suggestions, and error squiggles for `anvil.yml`, `pipelines/*.yml`, and `templates/*.yml`.
- **Snippets**: `anvil-pipeline`, `anvil-stage`, `anvil-job`, `anvil-cake`, `anvil-pwsh`, `anvil-matrix`, `anvil-publish`, `anvil-vso-var`.
- **Commands** (`Ctrl+Shift+P`):
  - `Anvil: Validate Pipeline`
  - `Anvil: Run Current Pipeline`
  - `Anvil: Open Web UI`

## Sideload Locally (No Build / No Publishing Required)

```powershell
.\vscode-anvil\install.ps1
```

Then reload VS Code (`Ctrl+Shift+P` → `Developer: Reload Window`).

To share with teammates as a `.vsix` file later:
```powershell
cd vscode-anvil
npx @vscode/vsce package
code --install-extension anvil-vscode-0.1.0.vsix
```
