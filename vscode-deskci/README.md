# DeskCI Pipelines — Sideloadable VS Code Extension

Provides Azure Pipelines–style editing ergonomics for `deskci.yml`, `pipelines/*.yml`, and `templates/*.yml` without needing to publish to the VS Code Marketplace:

- **Schema Validation & Autocomplete** (via `redhat.vscode-yaml`): hover documentation, key completion, enum suggestions, and error squiggles for `deskci.yml`, `pipelines/*.yml`, and `templates/*.yml`.
- **Snippets**: `deskci-pipeline`, `deskci-stage`, `deskci-job`, `deskci-cake`, `deskci-pwsh`, `deskci-matrix`, `deskci-publish`, `deskci-vso-var`.
- **Commands** (`Ctrl+Shift+P`):
  - `DeskCI: Validate Pipeline`
  - `DeskCI: Run Current Pipeline`
  - `DeskCI: Open Web UI`

## Sideload Locally (No Build / No Publishing Required)

```powershell
.\vscode-deskci\install.ps1
```

Then reload VS Code (`Ctrl+Shift+P` → `Developer: Reload Window`).

To share with teammates as a `.vsix` file later:
```powershell
cd vscode-deskci
npx @vscode/vsce package
code --install-extension deskci-vscode-0.1.0.vsix
```
