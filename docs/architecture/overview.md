# DeskCI Architecture Overview

DeskCI is a single-binary local build orchestrator and distributed agent runner built in **Go (`CGO_ENABLED=0`)** with an embedded **React + TypeScript (Vite)** Web UI.

## Component Map

```text
cmd/deskci/                Unified CLI (up, server, agent run, run, validate, schema)
internal/
├── pipeline/              YAML parser, include/template/matrix expander, param substitution, DAG validator
├── version/               Azure DevOps-style build number template engine ($(Date:yyyyMMdd)$(Rev:r))
├── store/                 Pure-Go SQLite (modernc.org/sqlite, WAL) + append-only JSONL step logs
├── scheduler/             DAG state machine, atomic resource locks, agent demand routing, retry-failed
├── protocol/              Shared JSON/WebSocket envelopes (agent <-> server) and SSE UI events
├── server/                HTTP REST API, WS agent hub, SSE stream, Artifact Store, Docs (/llms.txt),
│                          Settings registry (/api/config), Multi-Pipeline Registry (/api/pipelines),
│                          Git History (/api/history), Streamable HTTP MCP (/mcp), //go:embed UI
├── agent/                 Outbound WS agent client, multi-slot execution, capability detection, --path-map
├── runner/                Step executors (pwsh, powershell, cmd, bash, script, cake, publish, download),
│                          ##vso[...] & compiler issue parser, Windows Job Objects / POSIX process groups
├── scanner/               .sln/.slnx/.csproj/.vbproj/.btproj + Cake (.cake, Cake.Sdk .csproj/.cs) scanner
└── gitrepo/               Linear Git revision history wrapper for ~/.deskci/pipelines/
web/                       React 19 + TypeScript + Vite SPA (builds into internal/server/ui_dist/)
vscode-deskci/             Sideloadable VS Code extension (schema, snippets, commands)
docs/                      YAML syntax reference & portable architecture docs
```

## Runtime Data Layout (`~/.deskci` / `DESKCI_HOME`)

```text
~/.deskci/
├── deskci.db              SQLite database (pipelines registry, settings, revisions, runs, agents)
├── logs/<run-id>/         Append-only JSONL step logs per job
└── pipelines/             Managed YAML folders (also optional local Git repo for revision history)
    └── <slug>/            deskci.yml, pipelines/*.yml, templates/*.yml
```

## Key Data Flows
1. **Agent Connectivity**: Agents always dial **outbound** to `ws://<host>:5050/api/agent/ws`, avoiding firewall rules on worker machines and working naturally from WSL2 to Windows.
2. **Parallel Local Workspaces**: Same-machine agents share the pipeline's `workspaceDir` (zero multi-GB copy). Shared `.csproj`/`.vbproj` collisions are prevented via DAG ordering and atomic named `locks:`.
3. **Live UI Updates**: Server broadcasts `protocol.UIEvent` messages over SSE (`/api/events`).
4. **AI / MCP Integration**: Every running DeskCI server exposes Streamable HTTP MCP (`2025-03-26`) at `POST /mcp`—no separate process required.
