import React, { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  BookOpen,
  FileCode2,
  GitBranch,
  BarChart3,
  Package,
  Play,
  RotateCcw,
  Square,
  Server,
  Hammer,
  Radio,
  Settings as SettingsIcon,
} from 'lucide-react';
import { api, formatDuration } from './api';
import type {
  AgentRecord,
  ArtifactItem,
  JobRunRecord,
  LockSnapshot,
  LogEntry,
  PipelineMetaResponse,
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

export default function App() {
  const [nav, setNav] = useState<'runs' | 'editor' | 'agents' | 'docs' | 'settings'>('runs');
  const [subTab, setSubTab] = useState<'dag' | 'gantt' | 'artifacts'>('dag');
  const [connected, setConnected] = useState(false);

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

  const notify = (msg: string) => {
    setToast(msg);
    setTimeout(() => setToast(null), 3500);
  };

  const refreshAll = useCallback(async () => {
    try {
      const [meta, rList, agList, lkList] = await Promise.all([
        api.getPipeline().catch(() => null),
        api.listRuns(),
        api.listAgents(),
        api.listLocks(),
      ]);
      if (meta) setPipelineMeta(meta);
      setRuns(rList);
      setAgents(agList);
      setLocks(lkList);
      setSelectedRunId((curr) => curr || (rList[0]?.id ?? null));
    } catch (e) {
      console.error(e);
    }
  }, []);

  useEffect(() => {
    refreshAll();
  }, [refreshAll]);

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
  }) => {
    const run = await api.startRun(payload);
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

  const handleCancelRun = async () => {
    if (!runDetail) return;
    try {
      await api.cancelRun(runDetail.run.id);
      notify(`Cancelling run ${runDetail.run.buildNumber}...`);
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
          <span className="brand-name">DESKCI</span>
          <span className="brand-sub">{pipelineMeta?.pipeline?.name || 'Local Build Runner'}</span>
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
          <AgentsPanel agents={agents} locks={locks} onToggleDrain={handleToggleDrain} />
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
      ) : nav === 'editor' ? (
        <main className="editor-main">
          <PipelineEditor
            onSaved={(msg) => {
              notify(msg);
              api.getPipeline().then(setPipelineMeta).catch(() => {});
            }}
          />
        </main>
      ) : (
        <div className="workspace-layout">
          {/* Left sidebar: Run History */}
          <aside className="runs-sidebar">
            <div className="sidebar-head">
              <span>Build Runs</span>
              <span className="muted">{runs.length}</span>
            </div>
            <div className="runs-list">
              {runs.length === 0 ? (
                <div className="empty-sidebar">
                  No builds yet. Click <strong>Run Pipeline</strong> to start.
                </div>
              ) : (
                runs.map((r) => (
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
                      <span>#{r.buildId}</span>
                      <span>
                        {r.jobCounts.succeeded}/{r.jobCounts.total} passed
                        {r.jobCounts.failed > 0 ? ` • ${r.jobCounts.failed} failed` : ''}
                      </span>
                    </div>
                  </button>
                ))
              )}
            </div>
          </aside>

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
                          <table className="art-table">
                            <thead>
                              <tr>
                                <th>Artifact File</th>
                                <th>Source</th>
                                <th>Size</th>
                              </tr>
                            </thead>
                            <tbody>
                              {artifacts.map((a) => (
                                <tr key={`${a.name}/${a.path}`}>
                                  <td>
                                    <a
                                      href={`/api/runs/${run.id}/artifacts/default/${a.path}`}
                                      target="_blank"
                                      rel="noreferrer"
                                    >
                                      {a.path}
                                    </a>
                                  </td>
                                  <td>{a.name}</td>
                                  <td>{(a.size / 1024).toFixed(1)} KB</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        )}
                      </div>
                    )}
                  </div>

                  {selectedJob && (
                    <LogViewer
                      job={selectedJob}
                      logs={activeLogs}
                      onClose={() => setSelectedJobId(null)}
                    />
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
    </div>
  );
}
