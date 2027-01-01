# DeskCI Documentation

Welcome to the **DeskCI** documentation. Each guide below focuses on a single topic with practical YAML, PowerShell, and CLI examples, and links to related guides.

> **For AI Assistants:** Start with [yaml-reference.md](yaml-reference.md) for `deskci.yml` syntax, or fetch the combined embedded reference from a running DeskCI server at `/llms.txt` or `GET /api/docs/markdown`.

---

## Guides

| Guide | What's Inside |
| :--- | :--- |
| **[Getting Started & Concepts](getting-started.md)** | Mental model (`Stages → Jobs → Steps`), `~/.deskci` multi-pipeline registry, Git revision history, CLI commands, mid-run retry, and `.NET` pipeline best practices. |
| **[YAML Pipeline Reference](yaml-reference.md)** | Complete `deskci.yml` schema, stage/job properties, every step type (`pwsh`, `cake`, `msbuild`, `devenv`, `docker`, `helm`, `kubectl`, `publish`, `download`, `tool`, `copy`, `archive`), `inputs:` caching, `include:`/`template:`/`matrix:`, expressions/variables, and `##vso[...]` commands. |
| **[Packages, Feeds & npm Proxy](packages-and-feeds.md)** | Standard artifact folders (`nupkg`, `publish`, `content`), build-scoped NuGet V3 feed, persistent static `nugetFeeds:`, auto-generated `NuGet.config`, NuGet Package Explorer, Azure Artifacts npm proxy, `.npmrc` fallback (`vsts-npm-auth`), and Settings **Test Connection**. |
| **[Remote Agents & Shared Pool Broker](remote-agents-and-broker.md)** | Job-level `sources:` (`local` / `pre-synced` / `sync`), `syncPaths:`, `deskci broker` architecture & deployment, CPU/RAM guardrails, pause/evict controls, build modes (`incremental`/`clean`/`resume`), and agent cleanup. |
| **[Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md)** | Spawning stock Linux & Windows `.NET SDK` Kubernetes Jobs from `deskci broker` using vanilla `initContainer` binary downloads, RBAC manifest, and Deployment YAML. |
| **[Configuration, Windows Services & HTTPS](configuration-and-services.md)** | Convention-based `deskci.config.yml`, NSSM-style `stdoutLog`/`stderrLog`, running multiple Windows services from one `deskci.exe`, verification commands, and pure-Go HTTPS/TLS (PFX/P12, PEM, Windows Certificate Store thumbprint). |
| **[Built-In MCP Server & AI Tooling](mcp-and-ai.md)** | Connecting VS Code, Cursor, Claude, or Antigravity to `POST /mcp`, available MCP tools/resources, and workspace scanning. |

---

## Quick Links

- **Project Overview & Quick Start:** [../README.md](../README.md)
- **Live JSON Schema:** `http://127.0.0.1:5050/api/schema` (or `deskci schema -o deskci.schema.json`)
- **Live Combined Docs (for AI tools):** `http://127.0.0.1:5050/llms.txt`
- **Sample Pipeline:** [../examples/dotnet-cake-suite/deskci.yml](../examples/dotnet-cake-suite/deskci.yml)
- **VS Code Extension:** [../vscode-deskci/](../vscode-deskci/)
