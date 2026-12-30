import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  X,
  ChevronDown,
  ChevronRight,
  Search,
  AlertTriangle,
  Copy,
  Check,
  Lock,
  RotateCcw,
  Tag,
} from 'lucide-react';
import type { JobRunRecord, LogEntry } from '../types';
import { formatDuration } from '../api';
import { AnsiLine } from '../ansi';
import { StatusIcon } from './DagGraph';

interface LogViewerProps {
  job: JobRunRecord;
  logs: LogEntry[];
  onRetryJob?: (jobId: string, fromStep?: number) => void;
  onClose: () => void;
}

export const LogViewer: React.FC<LogViewerProps> = ({ job, logs, onRetryJob, onClose }) => {
  const [query, setQuery] = useState('');
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [collapsed, setCollapsed] = useState<Record<number, boolean>>({});
  const [copied, setCopied] = useState(false);
  const endRef = useRef<HTMLDivElement>(null);

  const logsByStep = useMemo(() => {
    const map = new Map<number, LogEntry[]>();
    const q = query.trim().toLowerCase();
    for (const entry of logs) {
      if (errorsOnly && entry.stream !== 'stderr' && !/error\s+[a-z]{2,6}\d+/i.test(entry.text)) {
        continue;
      }
      if (q && !entry.text.toLowerCase().includes(q)) continue;
      if (!map.has(entry.stepIndex)) map.set(entry.stepIndex, []);
      map.get(entry.stepIndex)!.push(entry);
    }
    return map;
  }, [logs, query, errorsOnly]);

  useEffect(() => {
    if (job.status === 'running' || job.status === 'leased') {
      endRef.current?.scrollIntoView({ behavior: 'smooth' });
    }
  }, [logs.length, job.status]);

  const copyLogs = () => {
    const raw = logs.map((l) => l.text).join('\n');
    navigator.clipboard.writeText(raw).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    });
  };

  const steps = job.steps || [];

  return (
    <div className="log-drawer">
      <div className="log-drawer-header">
        <div className="log-title-group">
          <StatusIcon status={job.status} size={18} />
          <div>
            <h3>{job.displayName}</h3>
            <div className="log-subtitle">
              <span>Stage: {job.stageId}</span>
              <span>•</span>
              <span>Agent: {job.agentName ? `${job.agentName}#${job.slotIndex}` : 'unassigned'}</span>
              <span>•</span>
              <span>Duration: {formatDuration(job.startedAt, job.finishedAt)}</span>
              {job.attempt > 1 && <span>• Attempt #{job.attempt}</span>}
            </div>
          </div>
        </div>
        <button className="icon-btn" onClick={onClose} title="Close logs">
          <X size={18} />
        </button>
      </div>

      {/* Metadata chips & outputs */}
      {(job.locks?.length || job.demands?.length || (job.outputs && Object.keys(job.outputs).length > 0)) && (
        <div className="log-meta-strip">
          {job.locks?.map((lk) => (
            <span key={lk} className="meta-chip lock">
              <Lock size={11} /> {lk}
            </span>
          ))}
          {job.demands?.map((d) => (
            <span key={d} className="meta-chip">
              <Tag size={11} /> {d}
            </span>
          ))}
          {job.outputs &&
            Object.entries(job.outputs).map(([k, v]) => (
              <span key={k} className="meta-chip output">
                out:{k}={v}
              </span>
            ))}
        </div>
      )}

      {/* Structured warnings/errors */}
      {job.issues && job.issues.length > 0 && (
        <div className="issues-box">
          <div className="issues-title">
            <AlertTriangle size={14} /> Issues ({job.issues.length})
          </div>
          {job.issues.map((iss, idx) => (
            <div key={idx} className={`issue-row issue-${iss.type}`}>
              <span className="issue-badge">{iss.type}</span>
              <span className="issue-msg">{iss.message}</span>
            </div>
          ))}
        </div>
      )}

      {/* Toolbar */}
      <div className="log-toolbar">
        <div className="search-box small">
          <Search size={13} />
          <input
            type="text"
            placeholder="Search logs..."
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <label className="checkbox-inline">
          <input
            type="checkbox"
            checked={errorsOnly}
            onChange={(e) => setErrorsOnly(e.target.checked)}
          />
          Errors only
        </label>
        <button className="btn-ghost small" onClick={copyLogs}>
          {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? 'Copied' : 'Copy'}
        </button>
        {onRetryJob && (job.status === 'failed' || job.status === 'cancelled') && (
          <button
            className="btn-warn small"
            onClick={() => onRetryJob(job.jobId, 0)}
            title="Retry this job and unblock its downstream dependents within the same build number"
          >
            <RotateCcw size={12} /> Retry Job
          </button>
        )}
      </div>

      {/* Step sections */}
      <div className="log-body">
        {steps.map((st) => {
          const isCollapsed = !!collapsed[st.stepIndex];
          const entries = logsByStep.get(st.stepIndex) || [];
          return (
            <div key={st.stepIndex} className="step-section">
              <button
                className={`step-header status-${st.status}`}
                onClick={() =>
                  setCollapsed((prev) => ({ ...prev, [st.stepIndex]: !prev[st.stepIndex] }))
                }
              >
                <span className="step-left">
                  {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                  <StatusIcon status={st.status} size={14} />
                  <span className="step-name">{st.name}</span>
                  <span className="step-kind">{st.kind}</span>
                </span>
                <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  {onRetryJob &&
                    st.stepIndex > 0 &&
                    (st.status === 'failed' || st.status === 'cancelled') &&
                    (job.status === 'failed' || job.status === 'cancelled') && (
                      <span
                        role="button"
                        tabIndex={0}
                        className="lens-btn accent"
                        onClick={(e) => {
                          e.stopPropagation();
                          onRetryJob(job.jobId, st.stepIndex);
                        }}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.stopPropagation();
                            onRetryJob(job.jobId, st.stepIndex);
                          }
                        }}
                        title={`Skip earlier succeeded steps and resume directly at step ${st.stepIndex + 1}`}
                      >
                        Retry from step {st.stepIndex + 1}
                      </span>
                    )}
                  <span className="step-dur">{formatDuration(st.startedAt, st.finishedAt)}</span>
                </span>
              </button>
              {!isCollapsed && (
                <div className="step-logs">
                  {entries.length === 0 ? (
                    <div className="log-empty">
                      {st.status === 'pending' ? 'Waiting...' : 'No output lines.'}
                    </div>
                  ) : (
                    entries.map((entry) => (
                      <div key={entry.seq} className={`log-line stream-${entry.stream}`}>
                        <span className="log-ts">
                          {new Date(entry.ts).toLocaleTimeString([], {
                            hour12: false,
                            hour: '2-digit',
                            minute: '2-digit',
                            second: '2-digit',
                          })}
                        </span>
                        <span className="log-text">
                          <AnsiLine text={entry.text} />
                        </span>
                      </div>
                    ))
                  )}
                </div>
              )}
            </div>
          );
        })}
        <div ref={endRef} />
      </div>
    </div>
  );
};
