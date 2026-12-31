import React, { useState } from 'react';
import { Play, X } from 'lucide-react';
import type { PipelineMetaResponse } from '../types';

interface RunLauncherModalProps {
  meta: PipelineMetaResponse | null;
  onClose: () => void;
  onLaunch: (payload: {
    params: Record<string, unknown>;
    targets: string[];
    from: string[];
    failFast: boolean;
    buildMode: 'incremental' | 'clean';
    cleanPackageCache: boolean;
  }) => Promise<void>;
}

export const RunLauncherModal: React.FC<RunLauncherModalProps> = ({ meta, onClose, onLaunch }) => {
  const paramSpecs = meta?.pipeline?.parameters || [];
  const [params, setParams] = useState<Record<string, unknown>>(() => {
    const init: Record<string, unknown> = {};
    for (const p of paramSpecs) init[p.name] = p.default ?? '';
    return init;
  });
  const [targetsText, setTargetsText] = useState('');
  const [fromText, setFromText] = useState('');
  const [failFast, setFailFast] = useState(false);
  const [buildMode, setBuildMode] = useState<'incremental' | 'clean'>('incremental');
  const [cleanPackageCache, setCleanPackageCache] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr(null);
    try {
      const splitCSV = (s: string) =>
        s
          .split(',')
          .map((x) => x.trim())
          .filter(Boolean);
      await onLaunch({
        params,
        targets: splitCSV(targetsText),
        from: splitCSV(fromText),
        failFast,
        buildMode,
        cleanPackageCache: buildMode === 'clean' && cleanPackageCache,
      });
      onClose();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-card" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h3>Run Pipeline: {meta?.pipeline?.name || 'deskci.yml'}</h3>
          <button className="icon-btn" onClick={onClose}>
            <X size={18} />
          </button>
        </div>

        <form onSubmit={submit} className="modal-form">
          {paramSpecs.length > 0 && (
            <div className="form-section">
              <div className="form-label-head">Parameters</div>
              {paramSpecs.map((p) => (
                <div key={p.name} className="form-field">
                  <label>{p.displayName || p.name}</label>
                  {p.type === 'boolean' ? (
                    <label className="checkbox-inline">
                      <input
                        type="checkbox"
                        checked={Boolean(params[p.name])}
                        onChange={(e) =>
                          setParams((prev) => ({ ...prev, [p.name]: e.target.checked }))
                        }
                      />
                      Enabled
                    </label>
                  ) : p.values && p.values.length > 0 ? (
                    <select
                      value={String(params[p.name] ?? '')}
                      onChange={(e) =>
                        setParams((prev) => ({ ...prev, [p.name]: e.target.value }))
                      }
                    >
                      {p.values.map((v) => (
                        <option key={v} value={v}>
                          {v}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <input
                      type="text"
                      value={String(params[p.name] ?? '')}
                      onChange={(e) =>
                        setParams((prev) => ({ ...prev, [p.name]: e.target.value }))
                      }
                    />
                  )}
                </div>
              ))}
            </div>
          )}

          <div className="form-section">
            <div className="form-label-head">Build Mode</div>
            <div className="mode-toggle" style={{ width: 'fit-content' }}>
              <button
                type="button"
                className={`mode-btn ${buildMode === 'incremental' ? 'active' : ''}`}
                onClick={() => {
                  setBuildMode('incremental');
                  setCleanPackageCache(false);
                }}
              >
                Incremental
              </button>
              <button
                type="button"
                className={`mode-btn ${buildMode === 'clean' ? 'active' : ''}`}
                onClick={() => setBuildMode('clean')}
              >
                Clean
              </button>
            </div>
            {buildMode === 'clean' ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6 }}>
                <span className="muted small">
                  Removes <code>bin/</code>, <code>obj/</code>, <code>TestResults/</code>, generated{' '}
                  <code>.nupkg</code>, and build artifacts before starting (keeps source &amp; VCS intact).
                  Mutually exclusive with Resume.
                </span>
                <label className="checkbox-inline">
                  <input
                    type="checkbox"
                    checked={cleanPackageCache}
                    onChange={(e) => setCleanPackageCache(e.target.checked)}
                  />
                  Also clean package cache / local feed cache (expensive)
                </label>
              </div>
            ) : (
              <span className="muted small">
                Preserves prior build outputs. To resume a failed run from a specific step, use{' '}
                <strong>Retry from step N</strong> in the job&apos;s Log Viewer.
              </span>
            )}
          </div>

          <div className="form-section">
            <div className="form-label-head">Scoped Execution (Optional)</div>
            <div className="form-field">
              <label>Target Jobs/Stages (--target, builds targets + dependencies)</label>
              <input
                type="text"
                placeholder="e.g. App_Billing, App_Portal (leave blank for full suite)"
                value={targetsText}
                onChange={(e) => setTargetsText(e.target.value)}
              />
            </div>
            <div className="form-field">
              <label>Start From (--from, builds jobs + downstream dependents)</label>
              <input
                type="text"
                placeholder="e.g. Lib_Domain"
                value={fromText}
                onChange={(e) => setFromText(e.target.value)}
              />
            </div>
            <label className="checkbox-inline">
              <input
                type="checkbox"
                checked={failFast}
                onChange={(e) => setFailFast(e.target.checked)}
              />
              Fail-fast (cancel remaining jobs on first failure)
            </label>
          </div>

          {err && <div className="error-banner">{err}</div>}

          <div className="modal-actions">
            <button type="button" className="btn-ghost" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="btn-primary" disabled={submitting}>
              <Play size={14} /> {submitting ? 'Starting...' : 'Start Build'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
