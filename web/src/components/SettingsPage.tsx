import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  FolderOpen,
  Power,
  RotateCcw,
  Save,
  SlidersHorizontal,
  Undo2,
  XCircle,
} from 'lucide-react';
import { api } from '../api';
import type { ConfigItem, ConfigResponse } from '../types';

interface SettingsPageProps {
  onSaved?: (msg: string) => void;
}

const SOURCE_LABELS: Record<ConfigItem['source'], { text: string; cls: string; title: string }> = {
  saved: {
    text: 'Saved override',
    cls: 'src-saved',
    title: 'Changed in the UI, API, or MCP and stored in the DeskCI database. Overrides the startup value.',
  },
  startup: {
    text: 'Startup value',
    cls: 'src-startup',
    title: 'Comes from a CLI flag, environment variable, or the built-in default.',
  },
  runtime: {
    text: 'Read-only',
    cls: 'src-runtime',
    title: 'Reported by the running server.',
  },
};

export const SettingsPage: React.FC<SettingsPageProps> = ({ onSaved }) => {
  const [config, setConfig] = useState<ConfigResponse | null>(null);
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [npmTestPkg, setNpmTestPkg] = useState('');
  const [npmTesting, setNpmTesting] = useState(false);
  const [npmTestResult, setNpmTestResult] = useState<{
    ok: boolean;
    message: string;
    authSource: string;
    status: number;
    latencyMs: number;
  } | null>(null);

  const handleTestNpm = async () => {
    setNpmTesting(true);
    setNpmTestResult(null);
    try {
      const regItem = config?.items.find((i) => i.key === 'npmRegistryUrl');
      const registryUrl = drafts['npmRegistryUrl'] ?? regItem?.value ?? '';
      const res = await api.testNpmProxy(registryUrl, npmTestPkg.trim() || undefined);
      setNpmTestResult(res);
    } catch (e) {
      setNpmTestResult({
        ok: false,
        status: 0,
        authSource: 'none',
        latencyMs: 0,
        message: e instanceof Error ? e.message : String(e),
      });
    } finally {
      setNpmTesting(false);
    }
  };

  const load = useCallback(async () => {
    try {
      const c = await api.getConfig();
      setConfig(c);
      setDrafts({});
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const groups = useMemo(() => {
    const out: { name: string; items: ConfigItem[] }[] = [];
    for (const item of config?.items || []) {
      let g = out.find((x) => x.name === item.group);
      if (!g) {
        g = { name: item.group, items: [] };
        out.push(g);
      }
      g.items.push(item);
    }
    return out;
  }, [config]);

  const dirtyKeys = useMemo(
    () =>
      Object.keys(drafts).filter(
        (k) => drafts[k] !== config?.items.find((i) => i.key === k)?.value
      ),
    [drafts, config]
  );

  const handleSave = async () => {
    if (dirtyKeys.length === 0) return;
    setSaving(true);
    setError(null);
    try {
      const values: Record<string, string> = {};
      for (const k of dirtyKeys) values[k] = drafts[k];
      const res = await api.updateConfig(values);
      setConfig(res);
      setDrafts({});
      onSaved?.(`Saved ${dirtyKeys.length} setting${dirtyKeys.length === 1 ? '' : 's'}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const handleReset = async (item: ConfigItem) => {
    setError(null);
    try {
      const res = await api.resetConfig(item.key);
      setConfig(res);
      setDrafts((prev) => {
        const next = { ...prev };
        delete next[item.key];
        return next;
      });
      onSaved?.(`Cleared saved override for ${item.label}. The startup value applies on next restart.`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleBrowse = async (item: ConfigItem, current: string) => {
    setError(null);
    try {
      const isFile = item.key === 'pipelineFile' || item.key.endsWith('Exe');
      const filter =
        item.key === 'pipelineFile'
          ? 'YAML files (*.yml;*.yaml)|*.yml;*.yaml|All files (*.*)|*.*'
          : 'Executables (*.exe)|*.exe|All files (*.*)|*.*';
      const res = isFile
        ? await api.pickFile('', `Select ${item.label}`, filter)
        : await api.pickFolder(current, `Select ${item.label}`);
      if (!res.cancelled && res.path) {
        setDrafts((prev) => ({ ...prev, [item.key]: res.path }));
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const v = config?.validation;

  const handleStopServer = async () => {
    if (!window.confirm('Stop the running DeskCI server process?')) return;
    try {
      await fetch('/api/system/shutdown', { method: 'POST' });
      onSaved?.('DeskCI server is stopping — you can close this tab or restart from your terminal.');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="settings-page">
      <div className="settings-inner">
        <div className="settings-header">
          <div>
            <h1>
              <SlidersHorizontal size={20} /> Settings
            </h1>
            <p className="muted">
              View and change DeskCI configuration. Edits take effect immediately and are saved in
              the DeskCI database, so they override CLI flags and environment variables on later
              restarts.
            </p>
          </div>
          <div className="settings-actions">
            <button
              className="btn-ghost"
              disabled={dirtyKeys.length === 0 || saving}
              onClick={() => setDrafts({})}
            >
              <Undo2 size={14} /> Discard
            </button>
            <button
              className="btn-primary"
              disabled={dirtyKeys.length === 0 || saving}
              onClick={handleSave}
            >
              <Save size={14} />{' '}
              {saving
                ? 'Saving...'
                : dirtyKeys.length > 0
                  ? `Save Changes (${dirtyKeys.length})`
                  : 'Save Changes'}
            </button>
          </div>
        </div>

        {v && (
          <div className={`settings-validation ${v.valid ? 'ok' : 'err'}`}>
            {v.valid ? <CheckCircle2 size={15} /> : <XCircle size={15} />}
            {v.valid ? (
              <span>
                Root pipeline is valid: <strong>{v.pipelineName}</strong> • {v.stages} stages •{' '}
                {v.jobs} jobs
              </span>
            ) : (
              <span>Root pipeline problem: {v.error}</span>
            )}
          </div>
        )}

        {error && (
          <div className="error-banner">
            <AlertTriangle size={14} /> {error}
          </div>
        )}

        {groups.map((group) => (
          <section key={group.name} className="settings-group">
            <h2>{group.name}</h2>
            {group.items.map((item) => {
              const draft = drafts[item.key];
              const current = draft ?? item.value;
              const isDirty = draft !== undefined && draft !== item.value;
              const src = SOURCE_LABELS[item.source];
              return (
                <div key={item.key} className={`setting-row ${isDirty ? 'dirty' : ''}`}>
                  <div className="setting-meta">
                    <div className="setting-label-row">
                      <strong>{item.label}</strong>
                      <span className={`src-badge ${src.cls}`} title={src.title}>
                        {src.text}
                      </span>
                      {item.requiresRestart && (
                        <span className="src-badge src-restart">Set at startup</span>
                      )}
                      {isDirty && <span className="src-badge src-dirty">Unsaved</span>}
                    </div>
                    <p className="setting-desc">{item.description}</p>
                    {(item.cliFlag || item.envVar) && (
                      <div className="setting-hints">
                        {item.cliFlag && (
                          <span>
                            CLI <code>{item.cliFlag}</code>
                          </span>
                        )}
                        {item.envVar && (
                          <span>
                            Env <code>{item.envVar}</code>
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                  <div className="setting-control">
                    {item.editable ? (
                      <>
                        <input
                          type="text"
                          className="setting-input"
                          value={current}
                          placeholder={item.placeholder}
                          spellCheck={false}
                          onChange={(e) =>
                            setDrafts((prev) => ({ ...prev, [item.key]: e.target.value }))
                          }
                        />
                        {item.type === 'path' && (
                          <button
                            type="button"
                            className="btn-ghost small"
                            title="Browse..."
                            onClick={() => handleBrowse(item, current)}
                          >
                            <FolderOpen size={13} /> Browse
                          </button>
                        )}
                      </>
                    ) : (
                      <code className="setting-readonly">{item.value || '—'}</code>
                    )}
                    {item.source === 'saved' && (
                      <button
                        className="btn-ghost small"
                        title="Clear the saved override and use the startup value on next restart"
                        onClick={() => handleReset(item)}
                      >
                        <RotateCcw size={12} /> Reset
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
            {group.name === 'Azure Artifacts npm Proxy' && (
              <div className="setting-row" style={{ alignItems: 'flex-start' }}>
                <div className="setting-meta">
                  <div className="setting-label-row">
                    <strong>Test Connection</strong>
                  </div>
                  <p className="setting-desc">
                    Verifies reachability and credentials (PAT first, then local <code>~/.npmrc</code>) without exposing secrets.
                  </p>
                  {npmTestResult && (
                    <div
                      className={`settings-validation ${npmTestResult.ok ? 'ok' : 'err'}`}
                      style={{ marginTop: 8, marginBottom: 0, padding: '6px 10px', fontSize: 12 }}
                    >
                      {npmTestResult.ok ? <CheckCircle2 size={14} /> : <XCircle size={14} />}
                      <span>{npmTestResult.message}</span>
                    </div>
                  )}
                </div>
                <div className="setting-control">
                  <input
                    type="text"
                    className="setting-input"
                    value={npmTestPkg}
                    placeholder="Optional package (e.g. @scope/pkg)"
                    spellCheck={false}
                    onChange={(e) => setNpmTestPkg(e.target.value)}
                  />
                  <button
                    type="button"
                    className="btn-ghost small"
                    disabled={npmTesting}
                    onClick={handleTestNpm}
                  >
                    {npmTesting ? 'Testing...' : 'Test Connection'}
                  </button>
                </div>
              </div>
            )}
          </section>
        ))}

        <section className="settings-group">
          <div className="setting-row" style={{ alignItems: 'center' }}>
            <div className="setting-info">
              <div className="setting-label-row">
                <strong>Stop DeskCI Server</strong>
              </div>
              <div className="setting-desc">
                Gracefully exits the running <code>deskci</code> server process (and its embedded local worker).
              </div>
            </div>
            <div className="setting-control" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn-danger" onClick={handleStopServer}>
                <Power size={14} /> Stop Server
              </button>
            </div>
          </div>
        </section>
      </div>
    </div>
  );
};
