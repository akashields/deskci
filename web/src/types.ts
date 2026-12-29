export interface JobCounts {
  total: number;
  pending: number;
  queued: number;
  running: number;
  succeeded: number;
  failed: number;
  skipped: number;
  cancelled: number;
}

export interface RunRecord {
  id: string;
  pipelineId?: string;
  buildId: number;
  buildNumber: string;
  pipelineName: string;
  pipelineFile: string;
  workspaceDir: string;
  artifactsDir: string;
  status: string;
  failFast: boolean;
  params: Record<string, unknown>;
  variables: Record<string, string>;
  targets?: string[];
  from?: string[];
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  jobCounts: JobCounts;
}

export interface Issue {
  type: string;
  message: string;
  step?: string;
  source?: string;
}

export interface StepRunRecord {
  runId: string;
  jobId: string;
  stepIndex: number;
  name: string;
  kind: string;
  status: string;
  exitCode: number;
  startedAt?: string;
  finishedAt?: string;
}

export interface JobRunRecord {
  runId: string;
  jobId: string;
  stageId: string;
  displayName: string;
  status: string;
  agentId?: string;
  agentName?: string;
  slotIndex: number;
  attempt: number;
  dependsOn: string[];
  locks?: string[];
  demands?: string[];
  outputs?: Record<string, string>;
  issues?: Issue[];
  exitCode: number;
  errorMsg?: string;
  queuedAt?: string;
  startedAt?: string;
  finishedAt?: string;
  steps?: StepRunRecord[];
}

export interface StageInfo {
  id: string;
  displayName: string;
  dependsOn: string[];
  jobIds: string[];
}

export interface RunDetailResponse {
  run: RunRecord;
  stages: StageInfo[];
  locks: Record<string, number>;
  jobs: JobRunRecord[];
}

export interface LogEntry {
  seq: number;
  ts: string;
  stepIndex: number;
  stream: 'stdout' | 'stderr' | 'system';
  text: string;
}

export interface AgentRecord {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  cpuCount: number;
  slots: number;
  busySlots: number;
  tags: string[];
  capabilities: Record<string, string>;
  status: 'online' | 'offline';
  drained: boolean;
  connectedAt: string;
  lastSeenAt: string;
}

export interface LockSnapshot {
  name: string;
  capacity: number;
  inUse: number;
  holders: string[];
}

export interface ParameterSpec {
  name: string;
  displayName?: string;
  type: string;
  default: unknown;
  values?: string[];
}

export interface PipelineRecord {
  id: string;
  slug: string;
  name: string;
  description?: string;
  pipelinesDir: string;
  pipelineFile: string;
  workspaceDir: string;
  variables: Record<string, string>;
  createdAt: string;
  updatedAt: string;
  lastRun?: RunRecord;
}

export interface PipelinesListResponse {
  activePipelineId: string;
  pipelinesRoot: string;
  pipelines: PipelineRecord[];
}

export interface PipelineMetaResponse {
  loaded: boolean;
  workspaceDir?: string;
  pipelineRecord?: PipelineRecord;
  pipeline?: {
    name: string;
    sourceFile: string;
    buildNumberFormat: string;
    parameters: ParameterSpec[];
    stages: StageInfo[];
    locks: Record<string, number>;
    order: string[];
  };
}

export interface ArtifactItem {
  name: string;
  path: string;
  size: number;
}

export interface EditorFileInfo {
  path: string;
  kind: 'root' | 'include' | 'template' | 'yaml';
  hasMatrix: boolean;
}

export interface StorageSettings {
  pipelinesDir: string;
  pipelineFile: string;
  workspaceDir: string;
  dataDir: string;
}

export interface ConfigItem {
  key: string;
  label: string;
  description: string;
  group: string;
  type: 'path' | 'string';
  value: string;
  editable: boolean;
  requiresRestart: boolean;
  source: 'saved' | 'startup' | 'runtime';
  cliFlag?: string;
  envVar?: string;
  placeholder?: string;
}

export interface ConfigResponse {
  items: ConfigItem[];
  validation: {
    valid: boolean;
    error?: string;
    pipelineName?: string;
    stages?: number;
    jobs?: number;
  };
}

export interface GitCommitInfo {
  sha: string;
  shortSha: string;
  author: string;
  timestamp: string;
  message: string;
  files: string[];
  pipelines: string[];
}

export interface HistoryListResponse {
  available: boolean;
  gitExe: string;
  gitVersion: string;
  repoDir: string;
  managedByGit: boolean;
  slugNames: Record<string, string>;
  commits: GitCommitInfo[];
}

export interface CommitDetailResponse {
  commit: GitCommitInfo;
  diff: string;
}

export interface DraftValidationResponse {
  valid: boolean;
  error?: string;
  pipelineName?: string;
  stages?: StageInfo[];
  jobs?: JobRunRecord[];
  locks?: Record<string, number>;
  order?: string[];
}
