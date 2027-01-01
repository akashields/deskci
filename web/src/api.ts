import type {
  AgentRecord,
  ArtifactItem,
  CommitDetailResponse,
  ConfigResponse,
  DraftValidationResponse,
  EditorFileInfo,
  HistoryListResponse,
  LockSnapshot,
  LogEntry,
  PipelineMetaResponse,
  PipelineRecord,
  PipelinesListResponse,
  RunDetailResponse,
  RunRecord,
  StorageSettings,
} from './types';

async function jsonFetch<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const body = await res.json();
      if (body.error) msg = body.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }
  return res.json() as Promise<T>;
}

export const api = {
  listPipelines: () => jsonFetch<PipelinesListResponse>('/api/pipelines'),
  createPipeline: (payload: {
    name: string;
    description?: string;
    workspaceDir: string;
    pipelinesDir?: string;
    variables?: Record<string, string>;
  }) =>
    jsonFetch<PipelineRecord>('/api/pipelines', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  selectPipeline: (id: string) =>
    jsonFetch<PipelineRecord>(`/api/pipelines/${encodeURIComponent(id)}/select`, {
      method: 'POST',
    }),
  updatePipeline: (
    id: string,
    payload: {
      name?: string;
      description?: string;
      workspaceDir?: string;
      pipelinesDir?: string;
      pipelineFile?: string;
      variables?: Record<string, string>;
    }
  ) =>
    jsonFetch<PipelineRecord>(`/api/pipelines/${encodeURIComponent(id)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  clonePipeline: (
    id: string,
    payload: {
      name: string;
      description?: string;
      workspaceDir: string;
      copyYamlFiles: boolean;
      variables?: Record<string, string>;
    }
  ) =>
    jsonFetch<PipelineRecord>(`/api/pipelines/${encodeURIComponent(id)}/clone`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  deletePipeline: (id: string, deleteFiles = false) =>
    jsonFetch<{ deleted: boolean }>(`/api/pipelines/${encodeURIComponent(id)}?deleteFiles=${deleteFiles}`, {
      method: 'DELETE',
    }),
  importPipelineToManaged: (id: string) =>
    jsonFetch<PipelineRecord>(`/api/pipelines/${encodeURIComponent(id)}/import`, {
      method: 'POST',
    }),

  getPipeline: (pipelineId?: string) =>
    jsonFetch<PipelineMetaResponse>(
      `/api/pipeline${pipelineId ? `?pipelineId=${encodeURIComponent(pipelineId)}` : ''}`
    ),
  listRuns: (pipelineId?: string) =>
    jsonFetch<RunRecord[]>(
      `/api/runs${pipelineId ? `?pipelineId=${encodeURIComponent(pipelineId)}` : ''}`
    ),
  getRun: (id: string) => jsonFetch<RunDetailResponse>(`/api/runs/${id}`),
  startRun: (payload: {
    pipelineId?: string;
    params?: Record<string, unknown>;
    targets?: string[];
    from?: string[];
    failFast?: boolean;
    buildMode?: 'incremental' | 'clean' | 'resume';
    cleanPackageCache?: boolean;
  }) =>
    jsonFetch<RunRecord>('/api/runs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  cancelRun: (id: string) =>
    jsonFetch<{ status: string }>(`/api/runs/${id}/cancel`, { method: 'POST' }),
  deleteRun: (id: string) =>
    jsonFetch<{ deleted: boolean }>(`/api/runs/${id}`, { method: 'DELETE' }),
  retryRun: (id: string) =>
    jsonFetch<RunRecord>(`/api/runs/${id}/retry`, { method: 'POST' }),
  retryJob: (runId: string, jobId: string, fromStep = 0) =>
    jsonFetch<RunRecord>(`/api/runs/${runId}/jobs/${encodeURIComponent(jobId)}/retry`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ fromStep }),
    }),
  getJobLogs: (runId: string, jobId: string) =>
    jsonFetch<LogEntry[]>(`/api/runs/${runId}/jobs/${encodeURIComponent(jobId)}/logs`),
  listArtifacts: (runId: string) =>
    jsonFetch<ArtifactItem[]>(`/api/runs/${runId}/artifacts`),
  listAgents: () => jsonFetch<AgentRecord[]>('/api/agents'),
  drainAgent: (id: string, drained: boolean) =>
    jsonFetch<AgentRecord>(`/api/agents/${id}/drain`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ drained }),
    }),
  listLocks: () => jsonFetch<LockSnapshot[]>('/api/locks'),
  getSettings: () => jsonFetch<StorageSettings>('/api/settings'),
  getConfig: () => jsonFetch<ConfigResponse>('/api/config'),
  updateConfig: (values: Record<string, string>) =>
    jsonFetch<ConfigResponse>('/api/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ values }),
    }),
  resetConfig: (key: string) =>
    jsonFetch<ConfigResponse>(`/api/config/${encodeURIComponent(key)}`, { method: 'DELETE' }),
  listHistory: (pipelineId?: string) =>
    jsonFetch<HistoryListResponse>(
      `/api/history${pipelineId ? `?pipelineId=${encodeURIComponent(pipelineId)}` : ''}`
    ),
  getCommitDetail: (sha: string, pipelineId?: string) =>
    jsonFetch<CommitDetailResponse>(
      `/api/history/${encodeURIComponent(sha)}${
        pipelineId ? `?pipelineId=${encodeURIComponent(pipelineId)}` : ''
      }`
    ),
  restoreCommit: (sha: string, pipelineId?: string, message?: string) =>
    jsonFetch<{ restored: boolean; commitSha: string }>('/api/history/restore', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sha, pipelineId, message }),
    }),
  revertCommit: (sha: string, message?: string) =>
    jsonFetch<{ reverted: boolean; commitSha: string }>('/api/history/revert', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sha, message }),
    }),
  pickFolder: (initialDir?: string, title?: string) =>
    jsonFetch<{ path: string; cancelled: boolean }>('/api/system/pick-folder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ initialDir, title }),
    }),
  pickFile: (initialDir?: string, title?: string, filter?: string) =>
    jsonFetch<{ path: string; cancelled: boolean }>('/api/system/pick-file', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ initialDir, title, filter }),
    }),
  updateSettings: (payload: { pipelinesDir?: string; pipelineFile?: string; workspaceDir?: string }) =>
    jsonFetch<StorageSettings>('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  listEditorFiles: (pipelineId?: string) =>
    jsonFetch<EditorFileInfo[]>(
      `/api/editor/files${pipelineId ? `?pipelineId=${encodeURIComponent(pipelineId)}` : ''}`
    ),
  readEditorFile: (path: string, pipelineId?: string) =>
    jsonFetch<{ path: string; content: string; hasMatrix: boolean }>(
      `/api/editor/file?path=${encodeURIComponent(path)}${
        pipelineId ? `&pipelineId=${encodeURIComponent(pipelineId)}` : ''
      }`
    ),
  writeEditorFile: (path: string, content: string, pipelineId?: string, commitMessage?: string) =>
    jsonFetch<{
      saved: boolean;
      committed?: boolean;
      commitSha?: string;
      path: string;
      hasMatrix: boolean;
    }>('/api/editor/file', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ pipelineId, path, content, commitMessage }),
    }),
  validateDraft: (path: string, content: string, pipelineId?: string) =>
    jsonFetch<DraftValidationResponse>('/api/editor/validate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ pipelineId, path, content }),
    }),
  testNpmProxy: (registryUrl?: string, pkg?: string) =>
    jsonFetch<{
      ok: boolean;
      status: number;
      authSource: string;
      registryUrl: string;
      testedUrl: string;
      latencyMs: number;
      message: string;
    }>('/api/npm/test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ registryUrl, package: pkg }),
    }),
  stageArtifacts: (runId: string, destDir: string, name?: string) =>
    jsonFetch<{ destDir: string; copiedFiles: number; totalBytes: number }>(
      `/api/runs/${encodeURIComponent(runId)}/artifacts/stage`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ destDir, name: name || '' }),
      }
    ),
  initAIWorkspace: (targetDir?: string, force?: boolean) =>
    jsonFetch<{ targetDir: string; created: string[]; skipped: string[] }>(
      '/api/system/init-ai',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ targetDir: targetDir || '', force: !!force }),
      }
    ),
  analyzePipelines: () =>
    jsonFetch<
      {
        pipelineId: string;
        name: string;
        pipelinesDir: string;
        managedByGit: boolean;
        gitRoot: string;
        strayCount: number;
        files: { path: string; category: string; size: number; note?: string }[];
      }[]
    >('/api/pipelines/analyze'),
  initConfigDefaults: () =>
    jsonFetch<{ dir: string }>('/api/init-config/defaults'),
  initConfigLoad: (dir: string) =>
    jsonFetch<{ dir: string; exists: boolean; path: string; content?: string; config?: Record<string, any> }>(
      '/api/init-config/load',
      { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir }) }
    ),
  initConfigSave: (dir: string, content: string, overwrite: boolean) =>
    jsonFetch<{ saved: boolean; path: string; dir: string }>(
      '/api/init-config/save',
      { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir, content, overwrite }) }
    ),
  initConfigTestTLS: (payload: {
    baseDir?: string;
    pfxFile?: string;
    pfxPassword?: string;
    certFile?: string;
    keyFile?: string;
    thumbprint?: string;
  }) =>
    jsonFetch<{ ok: boolean; subject?: string; issuer?: string; notAfter?: string; dnsNames?: string[]; message: string }>(
      '/api/init-config/test-tls',
      { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) }
    ),
};

export function formatDuration(start?: string, end?: string): string {
  if (!start) return '—';
  const s = new Date(start).getTime();
  const e = end ? new Date(end).getTime() : Date.now();
  const ms = Math.max(0, e - s);
  if (ms < 1000) return `${ms}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(1)}s`;
  const m = Math.floor(sec / 60);
  const r = Math.floor(sec % 60);
  return `${m}m ${r}s`;
}
