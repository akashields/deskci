---
name: add-step-type
description: Checklist for adding a new first-class YAML step type (e.g. docker, helm, kubectl) to DeskCI.
---

# Adding a New Step Type Checklist

1. **Types & Template Expansion**:
   - Add struct + pointer field on `StepSpec` and update `Kind()` in `internal/pipeline/types.go`.
   - Perform `substituteString` / `substituteSlice` / `substituteMap` in `rawJobToJob()` in `internal/pipeline/loader.go`.
2. **Runner Execution**:
   - Pass resolved tool paths (from Settings / env vars / `PATH`) via `JobAssignment` in `internal/protocol/messages.go` and `internal/scheduler/engine.go`.
   - Implement command builder in `internal/runner/runner.go` with unit tests verifying exact command arguments and escaping.
3. **Settings (if wrapping an external CLI)**:
   - Register editable key in `editableSettingKeys` and add rows in `buildSettingItems()` in `internal/server/settings.go`.
4. **Schema, Snippets & UI**:
   - Update `internal/server/deskci.schema.json` and copy to `vscode-deskci/schemas/deskci.schema.json`.
   - Add snippet(s) in `vscode-deskci/snippets/deskci.json`.
   - Add form tab in `web/src/components/SnippetAssistant.tsx`.
5. **Docs**:
   - Document syntax and examples in `internal/server/docs_yaml_ref.md` and copy to `docs/yaml-reference.md`.
6. **Verify**:
   - Run `cd web && npm run build`, `CGO_ENABLED=0 go test ./...`, and rebuild binaries.
