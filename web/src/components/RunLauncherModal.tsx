import React, { useMemo, useState } from 'react';
import { ChevronDown, Play, Search, X } from 'lucide-react';
import type { PipelineMetaResponse } from '../types';

interface ScopeOption {
  id: string;
  label: string;
  kind: 'stage' | 'job';
}

interface MultiScopePickerProps {
  label: string;
  placeholder: string;
  options: ScopeOption[];
  selected: string[];
  onChange: (next: string[]) => void;
}

const MultiScopePicker: React.FC<MultiScopePickerProps> = ({
  label,
  placeholder,
  options,
  selected,
  onChange,
}) => {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter(
      (o) => o.id.toLowerCase().includes(q) || o.label.toLowerCase().includes(q) || o.kind.includes(q)
    );
  }, [options, query]);

  const toggle = (id: string) => {
    if (selected.includes(id)) {
      onChange(selected.filter((x) => x !== id));
    } else {
      onChange([...selected, id]);
    }
  };

  const addCustom = (raw: string) => {
    const parts = raw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    if (parts.length === 0) return;
    const next = [...selected];
    for (const p of parts) {
      if (!next.includes(p)) next.push(p);
    }
    onChange(next);
    setQuery('');
  };

  return (
    <div className="form-field" style={{ position: 'relative' }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <label>{label}</label>
        {selected.length > 0 && (
          <button
            type="button"
            className="btn-ghost small"
            style={{ padding: '1px 6px', fontSize: 10.5 }}
            onClick={() => onChange([])}
          >
            Clear ({selected.length})
          </button>
        )}
      </div>

      {selected.length > 0 && (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4, marginBottom: 4 }}>
          {selected.map((id) => (
            <span key={id} className="meta-chip lock">
              {id}
              <button
                type="button"
                className="chip-x"
                onClick={() => onChange(selected.filter((x) => x !== id))}
              >
                <X size={10} />
              </button>
            </span>
          ))}
        </div>
      )}

      <div style={{ display: 'flex', gap: 4, alignItems: 'center' }}>
        <div style={{ position: 'relative', flex: 1 }}>
          <Search
            size={12}
            style={{
              position: 'absolute',
              left: 8,
              top: '50%',
              transform: 'translateY(-50%)',
              opacity: 0.55,
              pointerEvents: 'none',
            }}
          />
          <input
            type="text"
            placeholder={placeholder}
            value={query}
            style={{ paddingLeft: 26, width: '100%' }}
            onFocus={() => setOpen(true)}
            onChange={(e) => {
              setQuery(e.target.value);
              setOpen(true);
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && query.trim()) {
                e.preventDefault();
                addCustom(query);
              }
            }}
          />
        </div>
        <button
          type="button"
          className="btn-ghost small"
          title={open ? 'Hide options' : 'Browse stages & jobs'}
          onClick={() => setOpen((o) => !o)}
          style={{ padding: '6px 8px' }}
        >
          <ChevronDown size={13} style={{ transform: open ? 'rotate(180deg)' : undefined }} />
        </button>
      </div>

      {open && (
        <div
          style={{
            marginTop: 4,
            maxHeight: 190,
            overflowY: 'auto',
            border: '1px solid var(--border)',
            borderRadius: 6,
            background: '#0d1117',
            padding: 4,
            display: 'flex',
            flexDirection: 'column',
            gap: 2,
          }}
        >
          {filtered.length === 0 ? (
            <div className="muted small" style={{ padding: '6px 8px' }}>
              No matching stages/jobs. Press <strong>Enter</strong> to add custom value.
            </div>
          ) : (
            filtered.map((opt) => {
              const checked = selected.includes(opt.id);
              return (
                <label
                  key={`${opt.kind}:${opt.id}`}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: 8,
                    padding: '4px 8px',
                    borderRadius: 4,
                    cursor: 'pointer',
                    fontSize: 12,
                    background: checked ? 'rgba(88, 166, 255, 0.14)' : 'transparent',
                  }}
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={() => toggle(opt.id)}
                  />
                  <span
                    className="muted small"
                    style={{
                      textTransform: 'uppercase',
                      fontSize: 9.5,
                      letterSpacing: 0.4,
                      minWidth: 38,
                    }}
                  >
                    {opt.kind}
                  </span>
                  <span style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {opt.label}
                  </span>
                </label>
              );
            })
          )}
        </div>
      )}
    </div>
  );
};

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
  const scopeOptions = useMemo<ScopeOption[]>(() => {
    const out: ScopeOption[] = [];
    const seen = new Set<string>();
    for (const st of meta?.pipeline?.stages || []) {
      if (st.id && !seen.has(`stage:${st.id}`)) {
        seen.add(`stage:${st.id}`);
        out.push({ id: st.id, label: st.displayName || st.id, kind: 'stage' });
      }
      for (const jid of st.jobIds || []) {
        if (jid && !seen.has(`job:${jid}`)) {
          seen.add(`job:${jid}`);
          out.push({ id: jid, label: jid, kind: 'job' });
        }
      }
    }
    return out;
  }, [meta]);

  const [params, setParams] = useState<Record<string, unknown>>(() => {
    const init: Record<string, unknown> = {};
    for (const p of paramSpecs) init[p.name] = p.default ?? '';
    return init;
  });
  const [targets, setTargets] = useState<string[]>([]);
  const [fromList, setFromList] = useState<string[]>([]);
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
      await onLaunch({
        params,
        targets,
        from: fromList,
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
            <MultiScopePicker
              label="Target Jobs/Stages (--target, builds targets + dependencies)"
              placeholder="Filter stages/jobs or type custom + Enter..."
              options={scopeOptions}
              selected={targets}
              onChange={setTargets}
            />
            <MultiScopePicker
              label="Start From (--from, builds jobs + downstream dependents)"
              placeholder="Filter stages/jobs or type custom + Enter..."
              options={scopeOptions}
              selected={fromList}
              onChange={setFromList}
            />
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
