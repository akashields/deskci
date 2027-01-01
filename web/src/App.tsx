import React, { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  BookOpen,
  Copy,
  FileCode2,
  FolderGit2,
  GitBranch,
  BarChart3,
  Package,
  Pencil,
  Play,
  Plus,
  RotateCcw,
  Square,
  Server,
  Hammer,
  History as HistoryIcon,
  Radio,
  Settings as SettingsIcon,
  Trash2,
} from 'lucide-react';
import { api, formatDuration } from './api';
import type {
  AgentRecord,
  ArtifactItem,
  JobRunRecord,
  LockSnapshot,
  LogEntry,
  PipelineMetaResponse,
  PipelineRecord,
  RunDetailResponse,
  RunRecord,
  StepRunRecord,
} from './types';
import { DagGraph, StatusIcon } from './components/DagGraph';
import { GanttTimeline } from './components/GanttTimeline';
import { LogViewer } from './components/LogViewer';
import { AgentsPanel } from './components/AgentsPanel';
import { RunLauncherModal } from './components/RunLauncherModal';
import { PipelineEditor } from './components/PipelineEditor';
import { DocsPortal } from './components/DocsPortal';
import { SettingsPage } from './components/SettingsPage';
import { PipelineModal, type PipelineModalMode } from './components/PipelineModal';
import { HistoryPage } from './components/HistoryPage';
import { SplitResizer, usePersistedWidth } from './components/SplitResizer';
import { NugetPackageExplorer } from './components/NugetPackageExplorer';
import { ConfigWizard } from './components/ConfigWizard';

export default function App() {
  if (typeof window !== 'undefined' && new URLSearchParams(window.location.search).get('mode') === 'init-config') {
    return <ConfigWizard standalone />;
  }
  const [nav, setNav] = useState<'runs' | 'editor' | 'history' | 'agents' | 'docs' | 'settings'>('runs');
  const [pendingEditJobId, setPendingEditJobId] = useState<string | null>(null);
  const [inspectArtifact, setInspectArtifact] = useState<{ name: string; path: string } | null>(null);
  const [stagingMsg, setStagingMsg] = useState<string | null>(null);
  const [subTab, setSubTab] = useState<'dag' | 'gantt' | 'artifacts'>('dag');
  const [connected, setConnected] = useState(false);

  const [pipelines, setPipelines] = useState<PipelineRecord[]>([]);
  const [activePipelineId, setActivePipelineId] = useState<string>('');
  const [pipelinesRoot, setPipelinesRoot] = useState<string>('');
  const [runScope, setRunScope] = useState<'current' | 'all'>('current');
  const [pipelineModalMode, setPipelineModalMode] = useState<PipelineModalMode | null>(null);

  const [pipelineMeta, setPipelineMeta] = useState<PipelineMetaResponse | null>(null);
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [runDetail, setRunDetail] = useState<RunDetailResponse | null>(null);
  const [selectedJobId, setSelectedJobId] = useState<string | null>(null);
  const [jobLogs, setJobLogs] = useState<Record<string, LogEntry[]>>({});
  const [artifacts, setArtifacts] = useState<ArtifactItem[]>([]);
  const [agents, setAgents] = useState<AgentRecord[]>([]);
  const [locks, setLocks] = useState<LockSnapshot[]>([]);
  const [showLauncher, setShowLauncher] = useState(false);
  const [toast, setToast] = useState<string | null>(null);
  const [appVersion, setAppVersion] = useState<string>('');
  const [runsSidebarW, setRunsSidebarW, resetRunsSidebarW] = usePersistedWidth(
    'deskci.width.runsSidebar',
    260,
    180,
    520
  );
  const [logDrawerW, setLogDrawerW, resetLogDrawerW] = usePersistedWidth(
    'deskci.width.logDrawer',
    520,
    240,
    1800
  );

  const notify = (msg: string) => {
    setToast(msg);
    setTimeout(() => setToast(null), 3500);
  };

  const refreshAll = useCallback(async (overridePid?: string) => {
    try {
      const pList = await api.listPipelines();
      setPipelines(pList.pipelines);
      setPipelinesRoot(pList.pipelinesRoot);
      const pid = overridePid ?? pList.activePipelineId ?? pList.pipelines[0]?.id ?? '';
      setActivePipelineId(pid);

      const [meta, rList, agList, lkList, cfg] = await Promise.all([
        api.getPipeline(pid || undefined).catch(() => null),
        api.listRuns(),
        api.listAgents(),
        api.listLocks(),
        api.getConfig().catch(() => null),
      ]);
      const verItem = cfg?.items?.find((i) => i.key === 'version');
      if (verItem?.value) setAppVersion(verItem.value);
      if (meta) setPipelineMeta(meta);
      setRuns(rList);
      setAgents(agList);
      setLocks(lkList);
      const scoped = pid ? rList.filter((r) => !r.pipelineId || r.pipelineId === pid) : rList;
      setSelectedRunId((curr) =>
        curr && scoped.some((r) => r.id === curr) ? curr : (scoped[0]?.id ?? null)
      );
    } catch (e) {
      console.error(e);
    }
  }, []);

  useEffect(() => {
    refreshAll();
  }, [refreshAll]);

  const handleSelectPipeline = async (id: string) => {
    setActivePipelineId(id);
    setSelectedJobId(null);
    await api.selectPipeline(id).catch(() => {});
    const meta = await api.getPipeline(id).catch(() => null);
    if (meta) setPipelineMeta(meta);
    const scoped = runs.filter((r) => !r.pipelineId || r.pipelineId === id);
    setSelectedRunId(scoped[0]?.id ?? null);
  };

  // Load selected run detail
  useEffect(() => {
    if (!selectedRunId) {
      setRunDetail(null);
      return;
    }
    api.getRun(selectedRunId).then(setRunDetail).catch(console.error);
    api.listArtifacts(selectedRunId).then(setArtifacts).catch(() => setArtifacts([]));
  }, [selectedRunId]);

  // Load persisted logs when selecting a job
  useEffect(() => {
    if (!selectedRunId || !selectedJobId) return;
    const key = `${selectedRunId}:${selectedJobId}`;
    api
      .getJobLogs(selectedRunId, selectedJobId)
      .then((entries) => setJobLogs((prev) => ({ ...prev, [key]: entries })))
      .catch(console.error);
  }, [selectedRunId, selectedJobId]);

  // Live SSE event stream
  useEffect(() => {
    const es = new EventSource('/api/events');
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);

    const onEvent = (e: MessageEvent) => {
      try {
        const evt = JSON.parse(e.data) as {
          type: string;
          runId?: string;
          jobId?: string;
          data: unknown;
        };
        if (evt.type === 'run_created') {
          const r = evt.data as RunRecord;
          setRuns((prev) => [r, ...prev.filter((x) => x.id !== r.id)]);
          setSelectedRunId(r.id);
        } else if (evt.type === 'run_deleted' && evt.runId) {
          const delId = evt.runId;
          setRuns((prev) => prev.filter((x) => x.id !== delId));
          setSelectedRunId((cur) => (cur === delId ? null : cur));
          setRunDetail((prev) => (prev && prev.run.id === delId ? null : prev));
        } else if (evt.type === 'run_updated') {
          const r = evt.data as RunRecord;
          setRuns((prev) => prev.map((x) => (x.id === r.id ? r : x)));
          setRunDetail((prev) => (prev && prev.run.id === r.id ? { ...prev, run: r } : prev));
          if (r.status === 'succeeded' || r.status === 'failed') {
            api.listArtifacts(r.id).then(setArtifacts).catch(() => {});
          }
        } else if (evt.type === 'job_updated') {
          const j = evt.data as JobRunRecord;
          setRunDetail((prev) => {
            if (!prev || prev.run.id !== j.runId) return prev;
            const exists = prev.jobs.some((x) => x.jobId === j.jobId);
            const jobs = exists
              ? prev.jobs.map((x) => (x.jobId === j.jobId ? j : x))
              : [...prev.jobs, j];
            return { ...prev, jobs };
          });
        } else if (evt.type === 'step_updated') {
          const st = evt.data as StepRunRecord;
          setRunDetail((prev) => {
            if (!prev || prev.run.id !== st.runId) return prev;
            const jobs = prev.jobs.map((j) => {
              if (j.jobId !== st.jobId) return j;
              const steps = (j.steps || []).map((s) =>
                s.stepIndex === st.stepIndex ? st : s
              );
              return { ...j, steps };
            });
            return { ...prev, jobs };
          });
        } else if (evt.type === 'log_batch' && evt.runId && evt.jobId) {
          const entries = evt.data as LogEntry[];
          const key = `${evt.runId}:${evt.jobId}`;
          setJobLogs((prev) => {
            const existing = prev[key] || [];
            return { ...prev, [key]: [...existing, ...entries] };
          });
        } else if (evt.type === 'agent_updated') {
          const ag = evt.data as AgentRecord;
          setAgents((prev) => {
            const exists = prev.some((x) => x.id === ag.id);
            return exists ? prev.map((x) => (x.id === ag.id ? ag : x)) : [ag, ...prev];
          });
        } else if (evt.type === 'agent_removed') {
          const { id } = evt.data as { id: string };
          setAgents((prev) => prev.filter((x) => x.id !== id));
        } else if (evt.type === 'locks_updated') {
          setLocks(evt.data as LockSnapshot[]);
        }
      } catch {
        // ignore malformed event
      }
    };

    const types = [
      'run_created',
      'run_updated',
      'job_updated',
      'step_updated',
      'log_batch',
      'agent_updated',
      'agent_removed',
      'locks_updated',
    ];
    types.forEach((t) => es.addEventListener(t, onEvent));

    return () => es.close();
  }, []);

  const onlineAgents = agents.filter((a) => a.status === 'online');
  const totalSlots = onlineAgents.reduce((sum, a) => sum + a.slots, 0);
  const busySlots = onlineAgents.reduce((sum, a) => sum + a.busySlots, 0);

  const selectedJob =
    runDetail?.jobs.find((j) => j.jobId === selectedJobId) || null;
  const activeLogs =
    selectedRunId && selectedJobId ? jobLogs[`${selectedRunId}:${selectedJobId}`] || [] : [];

  const handleLaunchRun = async (payload: {
    params: Record<string, unknown>;
    targets: string[];
    from: string[];
    failFast: boolean;
    buildMode?: 'incremental' | 'clean' | 'resume';
    cleanPackageCache?: boolean;
  }) => {
    const run = await api.startRun({
      pipelineId: activePipelineId || undefined,
      ...payload,
    });
    setSelectedRunId(run.id);
    setNav('runs');
    setSubTab('dag');
    setSelectedJobId(null);
    notify(`Started build ${run.buildNumber}`);
  };

  const handleRetryFailed = async () => {
    if (!runDetail) return;
    try {
      const updated = await api.retryRun(runDetail.run.id);
      setRunDetail((prev) => (prev ? { ...prev, run: updated } : prev));
      notify(`Retrying failed & downstream jobs for ${updated.buildNumber}`);
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e));
    }
  };

  const handleRetryJob = async (jobId: string, fromStep = 0) => {
    if (!runDetail) return;
    try {
      const updated = await api.retryJob(runDetail.run.id, jobId, fromStep);
      setRunDetail((prev) => (prev ? { ...prev, run: updated } : prev));
      notify(
        fromStep > 0
          ? `Resuming ${jobId} from step ${fromStep + 1} (${updated.buildNumber})`
          : `Retrying ${jobId} & downstream (${updated.buildNumber})`
      );
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e));
    }
  };

  const handleCancelRun = async () => {
    if (!runDetail) return;
    try {
      await api.cancelRun(runDetail.run.id);
      notify(`Cancelling run ${runDetail.run.buildNumber}...`);
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e));
    }
  };

  const handleDeleteRun = async () => {
    if (!runDetail) return;
    const { id, buildNumber } = runDetail.run;
    if (!window.confirm(`Delete build ${buildNumber} and its logs/artifacts?`)) return;
    try {
      await api.deleteRun(id);
      const remaining = runs.filter((x) => x.id !== id);
      setRuns(remaining);
      setRunDetail(null);
      setSelectedJobId(null);
      setSelectedRunId(remaining[0]?.id ?? null);
      notify(`Deleted build ${buildNumber}`);
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e));
    }
  };

  const handleToggleDrain = async (id: string, drained: boolean) => {
    try {
      await api.drainAgent(id, drained);
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e));
    }
  };

  const activePipeline = pipelines.find((p) => p.id === activePipelineId) || null;
  const visibleRuns =
    runScope === 'all' || !activePipelineId
      ? runs
      : runs.filter((r) => !r.pipelineId || r.pipelineId === activePipelineId);

  const run = runDetail?.run;
  const canRetry =
    run &&
    run.status !== 'running' &&
    (run.jobCounts.failed > 0 || run.jobCounts.cancelled > 0);

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <Hammer size={20} className="brand-icon" />
          <div className="brand-stack">
            <span className="brand-name">DESKCI</span>
            {appVersion && (
              <span className="brand-version" title={`DeskCI ${appVersion}`}>
                {appVersion.startsWith('v') || appVersion === 'dev' ? appVersion : `v${appVersion}`}
              </span>
            )}
          </div>

          <div className="pipeline-switcher">
            <select
              className="pipeline-select"
              value={activePipelineId}
              onChange={(e) => handleSelectPipeline(e.target.value)}
              title="Switch active pipeline / branch"
            >
              {pipelines.length === 0 ? (
                <option value="">No pipelines registered</option>
              ) : (
                pipelines.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))
              )}
            </select>
            {activePipeline && (
              <>
                <button
                  className="icon-btn"
                  title="Edit pipeline source path & variable overrides"
                  onClick={() => setPipelineModalMode('edit')}
                >
                  <Pencil size={13} />
                </button>
                <button
                  className="icon-btn"
                  title="Clone pipeline (e.g. for a Hotfix or Release branch)"
                  onClick={() => setPipelineModalMode('clone')}
                >
                  <Copy size={13} />
                </button>
              </>
            )}
            <button
              className="icon-btn accent"
              title="Create new pipeline for another project or branch"
              onClick={() => setPipelineModalMode('create')}
            >
              <Plus size={15} />
            </button>
          </div>
        </div>

        <nav className="top-nav">
          <button
            className={`nav-tab ${nav === 'runs' ? 'active' : ''}`}
            onClick={() => setNav('runs')}
          >
            <Activity size={15} /> Pipelines
          </button>
          <button
            className={`nav-tab ${nav === 'editor' ? 'active' : ''}`}
            onClick={() => setNav('editor')}
          >
            <FileCode2 size={15} /> Editor
          </button>
          <button
            className={`nav-tab ${nav === 'history' ? 'active' : ''}`}
            onClick={() => setNav('history')}
          >
            <HistoryIcon size={15} /> History
          </button>
          <button
            className={`nav-tab ${nav === 'agents' ? 'active' : ''}`}
            onClick={() => setNav('agents')}
          >
            <Server size={15} /> Agents & Locks
            <span className="nav-pill">
              {busySlots}/{totalSlots}
            </span>
          </button>
          <button
            className={`nav-tab ${nav === 'docs' ? 'active' : ''}`}
            onClick={() => setNav('docs')}
          >
            <BookOpen size={15} /> Docs
          </button>
          <button
            className={`nav-tab ${nav === 'settings' ? 'active' : ''}`}
            onClick={() => setNav('settings')}
          >
            <SettingsIcon size={15} /> Settings
          </button>
        </nav>

        <div className="top-actions">
          <span className={`live-indicator ${connected ? 'on' : 'off'}`}>
            <Radio size={12} /> {connected ? 'Live' : 'Reconnecting'}
          </span>
          <button className="btn-primary" onClick={() => setShowLauncher(true)}>
            <Play size={14} /> Run Pipeline
          </button>
        </div>
      </header>

      {toast && <div className="toast">{toast}</div>}

      {nav === 'agents' ? (
        <main className="main-full">
          <AgentsPanel
            agents={agents}
            locks={locks}
            onToggleDrain={handleToggleDrain}
            onRefreshAgents={() => api.listAgents().then(setAgents).catch(() => {})}
          />
        </main>
      ) : nav === 'docs' ? (
        <main className="editor-main">
          <DocsPortal />
        </main>
      ) : nav === 'settings' ? (
        <main className="main-full">
          <SettingsPage
            onSaved={(msg) => {
              notify(msg);
              api.getPipeline().then(setPipelineMeta).catch(() => {});
            }}
          />
        </main>
      ) : nav === 'history' ? (
        <main className="editor-main">
          <HistoryPage
            activePipeline={activePipeline}
            onOpenSettings={() => setNav('settings')}
            onChanged={(msg) => {
              notify(msg);
              refreshAll(activePipelineId || undefined);
            }}
          />
        </main>
      ) : nav === 'editor' ? (
        <main className="editor-main">
          <PipelineEditor
            pipelineId={activePipelineId || undefined}
            activePipeline={activePipeline}
            initialJumpJobId={pendingEditJobId}
            onConsumedJumpJob={() => setPendingEditJobId(null)}
            onEditPipeline={activePipeline ? () => setPipelineModalMode('edit') : undefined}
            onSaved={(msg) => {
              notify(msg);
              api.getPipeline(activePipelineId || undefined).then(setPipelineMeta).catch(() => {});
            }}
          />
        </main>
      ) : (
        <div className="workspace-layout">
          {/* Left sidebar: Run History */}
          <aside className="runs-sidebar" style={{ width: runsSidebarW }}>
            <div className="sidebar-head">
              <span>Build Runs</span>
              <div className="scope-toggle">
                <button
                  className={runScope === 'current' ? 'active' : ''}
                  onClick={() => setRunScope('current')}
                >
                  Current
                </button>
                <button
                  className={runScope === 'all' ? 'active' : ''}
                  onClick={() => setRunScope('all')}
                >
                  All ({runs.length})
                </button>
              </div>
            </div>
            {activePipeline && (
              <div className="pipeline-context-bar" title={`Workspace: ${activePipeline.workspaceDir}`}>
                <div className="ctx-ws">
                  <FolderGit2 size={12} />
                  <code>{activePipeline.workspaceDir}</code>
                </div>
                {Object.keys(activePipeline.variables || {}).length > 0 && (
                  <div className="ctx-vars">
                    {Object.entries(activePipeline.variables).map(([k, v]) => (
                      <span key={k} className="meta-chip">
                        {k}={v}
                      </span>
                    ))}
                  </div>
                )}
              </div>
            )}
            <div className="runs-list">
              {visibleRuns.length === 0 ? (
                <div className="empty-sidebar">
                  No builds for <strong>{activePipeline?.name || 'this pipeline'}</strong> yet. Click{' '}
                  <strong>Run Pipeline</strong> to start.
                </div>
              ) : (
                visibleRuns.map((r) => (
                  <button
                    key={r.id}
                    className={`run-item ${selectedRunId === r.id ? 'active' : ''}`}
                    onClick={() => {
                      setSelectedRunId(r.id);
                      setSelectedJobId(null);
                    }}
                  >
                    <div className="run-item-top">
                      <StatusIcon status={r.status} size={14} />
                      <span className="run-bn">{r.buildNumber}</span>
                      <span className="run-dur">{formatDuration(r.startedAt, r.finishedAt)}</span>
                    </div>
                    <div className="run-item-sub">
                      <span>#{r.buildId}{runScope === 'all' ? ` • ${r.pipelineName}` : ''}</span>
                      <span>
                        {r.jobCounts.succeeded}/{r.jobCounts.total}
                        {r.jobCounts.failed > 0 ? ` • ${r.jobCounts.failed} err` : ''}
                      </span>
                    </div>
                  </button>
                ))
              )}
            </div>
          </aside>

          <SplitResizer
            onResize={(dx) => setRunsSidebarW((w) => w + dx)}
            onReset={resetRunsSidebarW}
          />

          {/* Main Run Detail Canvas */}
          <main className="run-main">
            {!runDetail || !run ? (
              <div className="empty-hero">
                <Hammer size={40} className="muted" />
                <h2>Ready to Build</h2>
                <p>
                  {onlineAgents.length} agent(s) online with {totalSlots} concurrent worker slots.
                </p>
                <button className="btn-primary" onClick={() => setShowLauncher(true)}>
                  <Play size={15} /> Trigger First Run
                </button>
              </div>
            ) : (
              <>
                <div className="run-header">
                  <div className="run-header-left">
                    <StatusIcon status={run.status} size={22} />
                    <div>
                      <div className="run-title-row">
                        <h1>{run.buildNumber}</h1>
                        <span className={`status-pill status-${run.status}`}>{run.status}</span>
                        {run.targets && run.targets.length > 0 && (
                          <span className="meta-chip">target: {run.targets.join(', ')}</span>
                        )}
                        {run.from && run.from.length > 0 && (
                          <span className="meta-chip">from: {run.from.join(', ')}</span>
                        )}
                      </div>
                      <div className="run-meta-row">
                        <span>{run.pipelineName}</span>
                        <span>•</span>
                        <span>Build #{run.buildId}</span>
                        <span>•</span>
                        <span>Duration: {formatDuration(run.startedAt, run.finishedAt)}</span>
                        <span>•</span>
                        <span>
                          {run.jobCounts.succeeded} passed / {run.jobCounts.failed} failed /{' '}
                          {run.jobCounts.skipped} skipped / {run.jobCounts.total} total
                        </span>
                      </div>
                    </div>
                  </div>

                  <div className="run-header-actions">
                    {run.status === 'running' && (
                      <button className="btn-danger" onClick={handleCancelRun}>
                        <Square size={13} /> Cancel Run
                      </button>
                    )}
                    {canRetry && (
                      <button className="btn-warn" onClick={handleRetryFailed}>
                        <RotateCcw size={14} /> Retry Failed & Downstream
                      </button>
                    )}
                    {run.status !== 'running' && (
                      <button
                        className="btn-ghost"
                        onClick={handleDeleteRun}
                        title="Delete this build and its logs/artifacts"
                      >
                        <Trash2 size={14} /> Delete
                      </button>
                    )}
                  </div>
                </div>

                {/* Sub-tabs */}
                <div className="subtabs">
                  <button
                    className={`subtab ${subTab === 'dag' ? 'active' : ''}`}
                    onClick={() => setSubTab('dag')}
                  >
                    <GitBranch size={14} /> DAG Graph
                  </button>
                  <button
                    className={`subtab ${subTab === 'gantt' ? 'active' : ''}`}
                    onClick={() => setSubTab('gantt')}
                  >
                    <BarChart3 size={14} /> Gantt Timeline
                  </button>
                  <button
                    className={`subtab ${subTab === 'artifacts' ? 'active' : ''}`}
                    onClick={() => setSubTab('artifacts')}
                  >
                    <Package size={14} /> Artifacts ({artifacts.length})
                  </button>
                </div>

                <div className="run-content-split">
                  <div className="run-canvas-pane">
                    {subTab === 'dag' && (
                      <DagGraph
                        stages={runDetail.stages || []}
                        jobs={runDetail.jobs || []}
                        selectedJobId={selectedJobId}
                        onSelectJob={setSelectedJobId}
                        onEditJob={(jobId) => {
                          setPendingEditJobId(jobId);
                          setNav('editor');
                        }}
                      />
                    )}
                    {subTab === 'gantt' && (
                      <GanttTimeline
                        run={run}
                        jobs={runDetail.jobs || []}
                        selectedJobId={selectedJobId}
                        onSelectJob={setSelectedJobId}
                      />
                    )}
                    {subTab === 'artifacts' && (
                      <div className="artifacts-list">
                        {artifacts.length === 0 ? (
                          <div className="empty-state">
                            No artifacts published in <code>{run.artifactsDir}</code> yet.
                          </div>
                        ) : (
                          <>
                            <div
                              style={{
                                display: 'flex',
                                flexWrap: 'wrap',
                                alignItems: 'center',
                                gap: 8,
                                marginBottom: 10,
                              }}
                            >
                              <a
                                className="btn-ghost small"
                                href={`/api/runs/${encodeURIComponent(run.id)}/artifacts/download`}
                              >
                                Download All (.zip)
                              </a>
                              <button
                                type="button"
                                className="btn-ghost small"
                                onClick={async () => {
                                  setStagingMsg(null);
                                  try {
                                    const picked = await api.pickFolder('', 'Select local folder to stage artifacts');
                                    if (picked.cancelled || !picked.path) return;
                                    const res = await api.stageArtifacts(run.id, picked.path);
                                    setStagingMsg(
                                      `Staged ${res.copiedFiles} file(s) (${(res.totalBytes / 1024).toFixed(1)} KB) to ${res.destDir}`
                                    );
                                  } catch (e) {
                                    setStagingMsg(
                                      `Stage failed: ${e instanceof Error ? e.message : String(e)}`
                                    );
                                  }
                                }}
                              >
                                Stage to Folder…
                              </button>
                              {Array.from(new Set(artifacts.map((a) => a.name))).map((groupName) => (
                                <a
                                  key={groupName}
                                  className="btn-ghost small"
                                  href={`/api/runs/${encodeURIComponent(run.id)}/artifacts/download?name=${encodeURIComponent(groupName)}`}
                                  title={`Download ${groupName} as ZIP`}
                                >
                                  {groupName}.zip
                                </a>
                              ))}
                              {stagingMsg && (
                                <span className="muted small" style={{ marginLeft: 'auto' }}>
                                  {stagingMsg}
                                </span>
                              )}
                            </div>
                            <table className="art-table">
                              <thead>
                                <tr>
                                  <th>Artifact File</th>
                                  <th>Source</th>
                                  <th>Size</th>
                                  <th style={{ width: 90 }} />
                                </tr>
                              </thead>
                              <tbody>
                                {artifacts.map((a) => {
                                  const isNupkg = a.path.toLowerCase().endsWith('.nupkg');
                                  const isInspecting =
                                    inspectArtifact?.name === a.name && inspectArtifact?.path === a.path;
                                  return (
                                    <tr key={`${a.name}/${a.path}`}>
                                      <td>
                                        <a
                                          href={`/api/runs/${run.id}/artifacts/${encodeURIComponent(a.name || 'default')}/${a.path}`}
                                          target="_blank"
                                          rel="noreferrer"
                                        >
                                          {a.path}
                                        </a>
                                      </td>
                                      <td>{a.name}</td>
                                      <td>{(a.size / 1024).toFixed(1)} KB</td>
                                      <td style={{ textAlign: 'right' }}>
                                        {isNupkg && (
                                          <button
                                            type="button"
                                            className={`btn-ghost small ${isInspecting ? 'active-btn' : ''}`}
                                            onClick={() =>
                                              setInspectArtifact(isInspecting ? null : { name: a.name, path: a.path })
                                            }
                                          >
                                            {isInspecting ? 'Hide' : 'Inspect'}
                                          </button>
                                        )}
                                      </td>
                                    </tr>
                                  );
                                })}
                              </tbody>
                            </table>
                            {inspectArtifact && (
                              <NugetPackageExplorer
                                runId={run.id}
                                artifactName={inspectArtifact.name}
                                artifactPath={inspectArtifact.path}
                                onClose={() => setInspectArtifact(null)}
                              />
                            )}
                          </>
                        )}
                      </div>
                    )}
                  </div>

                  {selectedJob && (
                    <>
                      <SplitResizer
                        onResize={(dx) => setLogDrawerW((w) => w - dx)}
                        onReset={resetLogDrawerW}
                      />
                      <div className="log-drawer-host" style={{ width: logDrawerW }}>
                        <LogViewer
                          job={selectedJob}
                          logs={activeLogs}
                          onRetryJob={handleRetryJob}
                          onClose={() => setSelectedJobId(null)}
                        />
                      </div>
                    </>
                  )}
                </div>
              </>
            )}
          </main>
        </div>
      )}

      {showLauncher && (
        <RunLauncherModal
          meta={pipelineMeta}
          onClose={() => setShowLauncher(false)}
          onLaunch={handleLaunchRun}
        />
      )}

      {pipelineModalMode && (
        <PipelineModal
          mode={pipelineModalMode}
          source={pipelineModalMode === 'create' ? null : activePipeline}
          pipelinesRoot={pipelinesRoot}
          onClose={() => setPipelineModalMode(null)}
          onSaved={(rec, msg) => {
            notify(msg);
            refreshAll(rec?.id);
          }}
        />
      )}
    </div>
  );
}
