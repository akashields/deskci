import React, { useCallback, useEffect, useState } from 'react';
import {
  AlertTriangle,
  FileDiff,
  FolderInput,
  GitCommitHorizontal,
  History,
  RotateCcw,
  Undo2,
} from 'lucide-react';
import { api } from '../api';
import type { CommitDetailResponse, HistoryListResponse, PipelineRecord } from '../types';

interface HistoryPageProps {
  activePipeline: PipelineRecord | null;
  onOpenSettings: () => void;
  onChanged: (msg: string) => void;
}

export const HistoryPage: React.FC<HistoryPageProps> = ({
  activePipeline,
  onOpenSettings,
  onChanged,
}) => {
  const [scope, setScope] = useState<'current' | 'all'>('current');
  const [history, setHistory] = useState<HistoryListResponse | null>(null);
  const [selectedSha, setSelectedSha] = useState<string>('');
  const [detail, setDetail] = useState<CommitDetailResponse | null>(null);
  const [confirmAction, setConfirmAction] = useState<'restore' | 'revert' | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const scopedPid = scope === 'current' && activePipeline ? activePipeline.id : undefined;

  const loadHistory = useCallback(async () => {
    try {
      const res = await api.listHistory(scopedPid);
      setHistory(res);
      setError(null);
      setSelectedSha((curr) =>
        curr && res.commits.some((c) => c.sha === curr) ? curr : res.commits[0]?.sha || ''
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [scopedPid]);

  useEffect(() => {
    loadHistory();
  }, [loadHistory]);

  useEffect(() => {
    setConfirmAction(null);
    if (!selectedSha) {
      setDetail(null);
      return;
    }
    api
      .getCommitDetail(selectedSha, scopedPid)
      .then(setDetail)
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  }, [selectedSha, scopedPid]);

  const handleImportExternal = async () => {
    if (!activePipeline) return;
    setBusy(true);
    try {
      await api.importPipelineToManaged(activePipeline.id);
      onChanged(`Imported "${activePipeline.name}" YAML into ~/.deskci Git storage`);
      await loadHistory();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRestore = async () => {
    if (!detail) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.restoreCommit(detail.commit.sha, scopedPid);
      setConfirmAction(null);
      onChanged(
        `Restored ${
          scopedPid && activePipeline ? activePipeline.name : 'all pipelines'
        } to ${detail.commit.shortSha} (new commit ${res.commitSha})`
      );
      await loadHistory();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRevert = async () => {
    if (!detail) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.revertCommit(detail.commit.sha);
      setConfirmAction(null);
      onChanged(`Reverted commit ${detail.commit.shortSha} (new commit ${res.commitSha})`);
      await loadHistory();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (history && !history.available) {
    return (
      <div className="empty-hero">
        <AlertTriangle size={36} className="st-queued" />
        <h2>Git Executable Not Found</h2>
        <p>
          Configure a path to <code>git.exe</code> (or a portable Git install) on the Settings page
          to enable pipeline version history and one-click revert.
        </p>
        <button className="btn-primary" onClick={onOpenSettings}>
          Configure Git Path in Settings
        </button>
      </div>
    );
  }

  return (
    <div className="history-layout">
      {/* Left sidebar: Commit Timeline */}
      <aside className="history-sidebar">
        <div className="sidebar-head">
          <span>
            <History size={13} style={{ verticalAlign: -2, marginRight: 5 }} />
            Revision History
          </span>
          <div className="scope-toggle">
            <button
              className={scope === 'current' ? 'active' : ''}
              onClick={() => setScope('current')}
            >
              Current
            </button>
            <button className={scope === 'all' ? 'active' : ''} onClick={() => setScope('all')}>
              All
            </button>
          </div>
        </div>

        {history && (
          <div className="git-repo-strip" title={history.gitExe}>
            <code>{history.repoDir}</code>
          </div>
        )}

        {scope === 'current' && history && !history.managedByGit && activePipeline && (
          <div className="external-git-banner">
            <p>
              <strong>{activePipeline.name}</strong> currently stores its YAML outside{' '}
              <code>~/.deskci</code> (at <code>{activePipeline.pipelinesDir}</code>).
            </p>
            <button
              className="btn-primary small full-width"
              disabled={busy}
              onClick={handleImportExternal}
            >
              <FolderInput size={13} /> Move YAML into ~/.deskci &amp; Track History
            </button>
          </div>
        )}

        <div className="commits-list">
          {!history || history.commits.length === 0 ? (
            <div className="empty-sidebar">
              No commits recorded yet for{' '}
              <strong>
                {scope === 'current' ? activePipeline?.name || 'this pipeline' : '~/.deskci'}
              </strong>
              . Save an edit in the <strong>Editor</strong> to record a revision.
            </div>
          ) : (
            history.commits.map((c) => (
              <button
                key={c.sha}
                className={`commit-item ${selectedSha === c.sha ? 'active' : ''}`}
                onClick={() => setSelectedSha(c.sha)}
              >
                <div className="commit-msg">{c.message}</div>
                <div className="commit-badges">
                  <span className="sha-chip">
                    <GitCommitHorizontal size={11} /> {c.shortSha}
                  </span>
                  {c.pipelines.map((slug) => (
                    <span key={slug} className="meta-chip lock">
                      {history.slugNames?.[slug] || slug}
                    </span>
                  ))}
                </div>
                <div className="commit-meta">
                  <span>{c.author}</span>
                  <span>
                    {c.timestamp
                      ? new Date(c.timestamp).toLocaleString([], {
                          month: 'short',
                          day: 'numeric',
                          hour: '2-digit',
                          minute: '2-digit',
                        })
                      : ''}
                  </span>
                </div>
              </button>
            ))
          )}
        </div>
      </aside>

      {/* Right pane: Commit Diff & Safe Revert/Restore Controls */}
      <main className="history-main">
        {error && (
          <div className="editor-error-bar">
            <AlertTriangle size={14} />
            <span>{error}</span>
          </div>
        )}

        {!detail ? (
          <div className="empty-state">Select a commit on the left to inspect changes or revert.</div>
        ) : (
          <>
            <div className="commit-detail-head">
              <div>
                <h2>{detail.commit.message}</h2>
                <div className="commit-detail-sub">
                  <code className="sha-chip">{detail.commit.shortSha}</code>
                  <span>by {detail.commit.author}</span>
                  <span>•</span>
                  <span>{new Date(detail.commit.timestamp).toLocaleString()}</span>
                  <span>•</span>
                  <span>{detail.commit.files.length} file(s)</span>
                </div>
              </div>

              <div className="commit-actions">
                {confirmAction === 'restore' ? (
                  <div className="confirm-bar">
                    <span>
                      Restore{' '}
                      <strong>
                        {scopedPid && activePipeline ? activePipeline.name : 'all pipelines'}
                      </strong>{' '}
                      to <code>{detail.commit.shortSha}</code>?
                    </span>
                    <button className="btn-warn" disabled={busy} onClick={handleRestore}>
                      Confirm Restore
                    </button>
                    <button className="btn-ghost small" onClick={() => setConfirmAction(null)}>
                      Cancel
                    </button>
                  </div>
                ) : confirmAction === 'revert' ? (
                  <div className="confirm-bar">
                    <span>
                      Undo changes from commit <code>{detail.commit.shortSha}</code>?
                    </span>
                    <button className="btn-danger" disabled={busy} onClick={handleRevert}>
                      Confirm Undo
                    </button>
                    <button className="btn-ghost small" onClick={() => setConfirmAction(null)}>
                      Cancel
                    </button>
                  </div>
                ) : (
                  <>
                    <button
                      className="btn-ghost"
                      onClick={() => setConfirmAction('revert')}
                      title="Create a new forward commit that undoes just this single commit"
                    >
                      <Undo2 size={14} /> Undo This Commit
                    </button>
                    <button
                      className="btn-warn"
                      onClick={() => setConfirmAction('restore')}
                      title="Roll the pipeline back to match this exact snapshot (creates a new forward commit so no history is lost)"
                    >
                      <RotateCcw size={14} /> Restore to This Snapshot
                    </button>
                  </>
                )}
              </div>
            </div>

            {detail.commit.files.length > 0 && (
              <div className="commit-files-strip">
                <FileDiff size={13} className="muted" />
                {detail.commit.files.map((f) => (
                  <code key={f} className="meta-chip">
                    {f}
                  </code>
                ))}
              </div>
            )}

            <div className="diff-viewer">
              {!detail.diff.trim() ? (
                <div className="empty-state">No YAML diff lines in this scope.</div>
              ) : (
                detail.diff.split('\n').map((line, idx) => {
                  let cls = 'diff-line';
                  if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('diff ')) {
                    cls += ' diff-file';
                  } else if (line.startsWith('@@')) {
                    cls += ' diff-hunk';
                  } else if (line.startsWith('+')) {
                    cls += ' diff-add';
                  } else if (line.startsWith('-')) {
                    cls += ' diff-del';
                  }
                  return (
                    <div key={idx} className={cls}>
                      {line || ' '}
                    </div>
                  );
                })
              )}
            </div>
          </>
        )}
      </main>
    </div>
  );
};
