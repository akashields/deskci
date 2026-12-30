import React, { useState } from 'react';
import { Copy, FolderOpen, Plus, Save, Trash2, X } from 'lucide-react';
import { api } from '../api';
import type { PipelineRecord } from '../types';

export type PipelineModalMode = 'create' | 'edit' | 'clone';

interface PipelineModalProps {
  mode: PipelineModalMode;
  source?: PipelineRecord | null;
  pipelinesRoot: string;
  onClose: () => void;
  onSaved: (rec: PipelineRecord | null, msg: string) => void;
}

export const PipelineModal: React.FC<PipelineModalProps> = ({
  mode,
  source,
  pipelinesRoot,
  onClose,
  onSaved,
}) => {
  const [name, setName] = useState(() => {
    if (mode === 'edit' && source) return source.name;
    if (mode === 'clone' && source) return `${source.name} (Hotfix)`;
    return '';
  });
  const [description, setDescription] = useState(() => {
    if (mode === 'edit' && source) return source.description || '';
    if (mode === 'clone' && source) return `Cloned from ${source.name}`;
    return '';
  });
  const [workspaceDir, setWorkspaceDir] = useState(() =>
    source ? source.workspaceDir : ''
  );
  const [copyYamlFiles, setCopyYamlFiles] = useState(true);
  const [showCustomYamlDir, setShowCustomYamlDir] = useState(
    mode === 'edit'
  );
  const [pipelinesDir, setPipelinesDir] = useState(() =>
    mode === 'edit' && source ? source.pipelinesDir : ''
  );

  const [varRows, setVarRows] = useState<Array<{ key: string; value: string }>>(() => {
    const entries = Object.entries(source?.variables || {});
    if (entries.length > 0 && (mode === 'edit' || mode === 'clone')) {
      return entries.map(([key, value]) => ({ key, value }));
    }
    return [
      { key: 'Major', value: '27' },
      { key: 'Minor', value: '1' },
    ];
  });

  const [submitting, setSubmitting] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const buildVarsMap = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const r of varRows) {
      const k = r.key.trim();
      if (k) out[k] = r.value;
    }
    return out;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) {
      setErr('Pipeline name is required.');
      return;
    }
    if (!workspaceDir.trim()) {
      setErr('Source code workspace folder is required (click Browse or enter a path).');
      return;
    }
    setSubmitting(true);
    setErr(null);
    try {
      const variables = buildVarsMap();
      if (mode === 'create') {
        const rec = await api.createPipeline({
          name: name.trim(),
          description: description.trim(),
          workspaceDir: workspaceDir.trim(),
          pipelinesDir: showCustomYamlDir ? pipelinesDir.trim() : undefined,
          variables,
        });
        onSaved(rec, `Created pipeline "${rec.name}"`);
      } else if (mode === 'clone' && source) {
        const rec = await api.clonePipeline(source.id, {
          name: name.trim(),
          description: description.trim(),
          workspaceDir: workspaceDir.trim(),
          copyYamlFiles,
          variables,
        });
        onSaved(rec, `Cloned "${source.name}" -> "${rec.name}"`);
      } else if (mode === 'edit' && source) {
        const rec = await api.updatePipeline(source.id, {
          name: name.trim(),
          description: description.trim(),
          workspaceDir: workspaceDir.trim(),
          pipelinesDir: pipelinesDir.trim() || undefined,
          variables,
        });
        onSaved(rec, `Updated pipeline "${rec.name}"`);
      }
      onClose();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async () => {
    if (!source) return;
    setSubmitting(true);
    try {
      await api.deletePipeline(source.id, false);
      onSaved(null, `Removed pipeline "${source.name}" from registry`);
      onClose();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
      setSubmitting(false);
    }
  };

  const title =
    mode === 'create'
      ? 'New Pipeline'
      : mode === 'clone'
        ? `Clone Pipeline: ${source?.name}`
        : `Edit Pipeline: ${source?.name}`;

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-card wide" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h3>{title}</h3>
          <button className="icon-btn" onClick={onClose}>
            <X size={18} />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="modal-form">
          <div className="form-section">
            <div className="form-field">
              <label>Pipeline Name</label>
              <input
                type="text"
                placeholder="e.g. Enterprise Suite (Dev), Suite (Hotfix 27.1), Auth API"
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoFocus
              />
            </div>

            <div className="form-field">
              <label>Source Code Workspace Folder (TFVC branch, Git repo, or solution root)</label>
              <div style={{ display: 'flex', gap: 6 }}>
                <input
                  type="text"
                  style={{ flex: 1 }}
                  placeholder="e.g. C:\TFS\Dev or C:\TFS\Hotfix-27.1"
                  value={workspaceDir}
                  onChange={(e) => setWorkspaceDir(e.target.value)}
                />
                <button
                  type="button"
                  className="btn-ghost small"
                  onClick={async () => {
                    try {
                      const res = await api.pickFolder(workspaceDir, 'Select Source Workspace Folder');
                      if (!res.cancelled && res.path) setWorkspaceDir(res.path);
                    } catch (e) {
                      setErr(e instanceof Error ? e.message : String(e));
                    }
                  }}
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
              <span className="muted small">
                Builds run here (`$(Build.SourcesDirectory)`). You can move or update this path anytime.
              </span>
            </div>

            <div className="form-field">
              <label>Description (optional)</label>
              <input
                type="text"
                placeholder="Branch / release notes..."
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
          </div>

          {mode === 'clone' && (
            <div className="form-section">
              <div className="form-label-head">YAML Configuration Strategy</div>
              <label className="checkbox-inline">
                <input
                  type="checkbox"
                  checked={copyYamlFiles}
                  onChange={(e) => setCopyYamlFiles(e.target.checked)}
                />
                <span>
                  <strong>Copy YAML files into a separate folder</strong> (recommended when branches
                  will drift over time; uncheck to share the exact same YAML files)
                </span>
              </label>
            </div>
          )}

          {mode !== 'clone' && (
            <div className="form-section">
              <div className="form-label-head" style={{ display: 'flex', justifyContent: 'space-between' }}>
                <span>Pipeline YAML Storage</span>
                {mode === 'create' && (
                  <button
                    type="button"
                    className="link-btn"
                    onClick={() => setShowCustomYamlDir((v) => !v)}
                  >
                    {showCustomYamlDir ? 'Use managed ~/.deskci folder' : 'Custom YAML folder...'}
                  </button>
                )}
              </div>
              {showCustomYamlDir ? (
                <div className="form-field">
                  <div style={{ display: 'flex', gap: 6 }}>
                    <input
                      type="text"
                      style={{ flex: 1 }}
                      value={pipelinesDir}
                      onChange={(e) => setPipelinesDir(e.target.value)}
                      placeholder={`${pipelinesRoot}\\my-pipeline`}
                    />
                    <button
                      type="button"
                      className="btn-ghost small"
                      onClick={async () => {
                        try {
                          const res = await api.pickFolder(pipelinesDir || pipelinesRoot, 'Select Pipeline YAML Folder');
                          if (!res.cancelled && res.path) setPipelinesDir(res.path);
                        } catch (e) {
                          setErr(e instanceof Error ? e.message : String(e));
                        }
                      }}
                    >
                      <FolderOpen size={13} /> Browse
                    </button>
                  </div>
                </div>
              ) : (
                <div className="muted small">
                  Stored automatically under <code>{pipelinesRoot}\&lt;slug&gt;\deskci.yml</code>
                </div>
              )}
            </div>
          )}

          <div className="form-section">
            <div className="form-label-head" style={{ display: 'flex', justifyContent: 'space-between' }}>
              <span>Pipeline Variable Overrides (e.g. Major / Minor version per branch)</span>
              <button
                type="button"
                className="link-btn"
                onClick={() => setVarRows((prev) => [...prev, { key: '', value: '' }])}
              >
                + Add Variable
              </button>
            </div>
            <div className="vars-editor-list">
              {varRows.map((row, idx) => (
                <div key={idx} className="var-editor-row">
                  <input
                    type="text"
                    placeholder="Variable name (e.g. Major)"
                    value={row.key}
                    onChange={(e) =>
                      setVarRows((prev) =>
                        prev.map((r, i) => (i === idx ? { ...r, key: e.target.value } : r))
                      )
                    }
                  />
                  <input
                    type="text"
                    placeholder="Value (e.g. 27)"
                    value={row.value}
                    onChange={(e) =>
                      setVarRows((prev) =>
                        prev.map((r, i) => (i === idx ? { ...r, value: e.target.value } : r))
                      )
                    }
                  />
                  <button
                    type="button"
                    className="icon-btn danger"
                    onClick={() => setVarRows((prev) => prev.filter((_, i) => i !== idx))}
                    title="Remove variable"
                  >
                    <Trash2 size={14} />
                  </button>
                </div>
              ))}
            </div>
          </div>

          {err && <div className="error-banner">{err}</div>}

          <div className="modal-actions" style={{ justifyContent: 'space-between' }}>
            <div>
              {mode === 'edit' && source && (
                confirmDelete ? (
                  <span style={{ display: 'inline-flex', gap: 6, alignItems: 'center' }}>
                    <button
                      type="button"
                      className="btn-danger"
                      disabled={submitting}
                      onClick={handleDelete}
                    >
                      Confirm Remove
                    </button>
                    <button
                      type="button"
                      className="btn-ghost small"
                      onClick={() => setConfirmDelete(false)}
                    >
                      Cancel
                    </button>
                  </span>
                ) : (
                  <button
                    type="button"
                    className="btn-danger"
                    onClick={() => setConfirmDelete(true)}
                  >
                    <Trash2 size={13} /> Remove Pipeline
                  </button>
                )
              )}
            </div>
            <div style={{ display: 'flex', gap: 8 }}>
              <button type="button" className="btn-ghost" onClick={onClose}>
                Cancel
              </button>
              <button type="submit" className="btn-primary" disabled={submitting}>
                {mode === 'clone' ? <Copy size={14} /> : mode === 'create' ? <Plus size={14} /> : <Save size={14} />}
                {submitting
                  ? 'Saving...'
                  : mode === 'clone'
                    ? 'Clone Pipeline'
                    : mode === 'create'
                      ? 'Create Pipeline'
                      : 'Save Changes'}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
};
