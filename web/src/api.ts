import type {
  AgentRecord,
  ArtifactItem,
  ConfigResponse,
  DraftValidationResponse,
  EditorFileInfo,
  LockSnapshot,
  LogEntry,
  PipelineMetaResponse,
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
  getPipeline: () => jsonFetch<PipelineMetaResponse>('/api/pipeline'),
  listRuns: () => jsonFetch<RunRecord[]>('/api/runs'),
  getRun: (id: string) => jsonFetch<RunDetailResponse>(`/api/runs/${id}`),
  startRun: (payload: {
    params?: Record<string, unknown>;
    targets?: string[];
    from?: string[];
    failFast?: boolean;
  }) =>
    jsonFetch<RunRecord>('/api/runs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  cancelRun: (id: string) =>
    jsonFetch<{ status: string }>(`/api/runs/${id}/cancel`, { method: 'POST' }),
  retryRun: (id: string) =>
    jsonFetch<RunRecord>(`/api/runs/${id}/retry`, { method: 'POST' }),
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
  updateSettings: (payload: { pipelinesDir?: string; pipelineFile?: string; workspaceDir?: string }) =>
    jsonFetch<StorageSettings>('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  listEditorFiles: () => jsonFetch<EditorFileInfo[]>('/api/editor/files'),
  readEditorFile: (path: string) =>
    jsonFetch<{ path: string; content: string; hasMatrix: boolean }>(
      `/api/editor/file?path=${encodeURIComponent(path)}`
    ),
  writeEditorFile: (path: string, content: string) =>
    jsonFetch<{ saved: boolean; path: string; hasMatrix: boolean }>('/api/editor/file', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, content }),
    }),
  validateDraft: (path: string, content: string) =>
    jsonFetch<DraftValidationResponse>('/api/editor/validate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, content }),
    }),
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
