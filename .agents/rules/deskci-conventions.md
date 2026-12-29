---
trigger: always_on
description: Core DeskCI repository conventions and build invariants.
---

# DeskCI Conventions

- Keep Go code **zero-CGO** (`CGO_ENABLED=0`) and cross-compilable for `windows/amd64`, `linux/amd64`, and `linux/arm64`.
- After editing `web/src/**`, run `cd web && npm run build` so `internal/server/ui_dist/` stays current for `//go:embed`.
- Keep `internal/server/docs_yaml_ref.md` and `docs/yaml-reference.md` in sync.
- Keep `internal/server/deskci.schema.json` and `vscode-deskci/schemas/deskci.schema.json` in sync.
- Always run `CGO_ENABLED=0 go test ./...` before committing.
- Never hardcode paths to external CLIs (`git`, `docker`, `helm`, `kubectl`); resolve via `PATH` with optional explicit overrides from Settings / env vars.
