---
name: build-and-release
description: Build DeskCI's embedded React UI, run all Go tests, cross-compile Windows/Linux binaries, and cut a GitHub Release.
---

# Build and Release Runbook

1. Sync canonical docs and schema if modified:
   - Copy `internal/server/docs_yaml_ref.md` -> `docs/yaml-reference.md`
   - Copy `internal/server/deskci.schema.json` -> `vscode-deskci/schemas/deskci.schema.json`
2. Build embedded Web UI:
   ```powershell
   cd web; npm run build
   ```
3. Run Go tests and cross-compile:
   ```powershell
   CGO_ENABLED=0 go test ./... -v
   .\build.ps1 -SkipUI -SkipTests -CrossCompile
   ```
4. Cut a GitHub Release (only when requested):
   ```powershell
   git tag -a vX.Y.Z -m "DeskCI vX.Y.Z: <summary>"
   git push origin vX.Y.Z
   ```
   GitHub Actions (`.github/workflows/release.yml`) builds and publishes `deskci-windows-amd64.exe`, `deskci-linux-amd64`, `deskci-linux-arm64`, `deskci-vscode-X.Y.Z.zip`, `deskci.schema.json`, and `SHA256SUMS.txt`.
