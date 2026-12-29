import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  Code2,
  FileCode,
  FilePlus,
  FolderCog,
  RotateCcw,
  Save,
  Sparkles,
  Table2,
  XCircle,
} from 'lucide-react';
import { api } from '../api';
import type { DraftValidationResponse, EditorFileInfo, StorageSettings } from '../types';
import { DagGraph } from './DagGraph';
import { MatrixEditor } from './MatrixEditor';
import { SnippetAssistant } from './SnippetAssistant';

interface PipelineEditorProps {
  onSaved?: (msg: string) => void;
}

export const PipelineEditor: React.FC<PipelineEditorProps> = ({ onSaved }) => {
  const [files, setFiles] = useState<EditorFileInfo[]>([]);
  const [activePath, setActivePath] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [content, setContent] = useState<string>('');
  const [mode, setMode] = useState<'yaml' | 'matrix'>('yaml');
  const [showAssistant, setShowAssistant] = useState(false);
  const [saving, setSaving] = useState(false);
  const [validation, setValidation] = useState<DraftValidationResponse | null>(null);
  const [selectedPreviewJob, setSelectedPreviewJob] = useState<string | null>(null);
  const [creatingFile, setCreatingFile] = useState(false);
  const [newFilePath, setNewFilePath] = useState('pipelines/new-module.yml');
  const [settings, setSettings] = useState<StorageSettings | null>(null);
  const [editingPaths, setEditingPaths] = useState(false);
  const [pipelinesDirInput, setPipelinesDirInput] = useState('');
  const [workspaceDirInput, setWorkspaceDirInput] = useState('');

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const isDirty = content !== savedContent;
  const hasMatrix = content.includes('matrix:');

  const loadFiles = useCallback(async () => {
    const [list, cfg] = await Promise.all([
      api.listEditorFiles(),
      api.getSettings().catch(() => null),
    ]);
    setFiles(list);
    if (cfg) {
      setSettings(cfg);
      setPipelinesDirInput(cfg.pipelinesDir);
      setWorkspaceDirInput(cfg.workspaceDir);
    }
    setActivePath((curr) => (curr && list.some((f) => f.path === curr) ? curr : list[0]?.path || ''));
  }, []);

  useEffect(() => {
    loadFiles().catch(console.error);
  }, [loadFiles]);

  // Load file contents when switching files
  useEffect(() => {
    if (!activePath) return;
    api
      .readEditorFile(activePath)
      .then((res) => {
        setContent(res.content);
        setSavedContent(res.content);
        setMode(res.hasMatrix ? 'matrix' : 'yaml');
      })
      .catch(console.error);
  }, [activePath]);

  // Live debounced validation against the full multi-file pipeline!
  useEffect(() => {
    if (!activePath) return;
    const timer = setTimeout(() => {
      api
        .validateDraft(activePath, content)
        .then(setValidation)
        .catch((err) =>
          setValidation({ valid: false, error: err instanceof Error ? err.message : String(err) })
        );
    }, 280);
    return () => clearTimeout(timer);
  }, [activePath, content]);

  const handleSave = useCallback(async () => {
    if (!activePath || saving) return;
    setSaving(true);
    try {
      await api.writeEditorFile(activePath, content);
      setSavedContent(content);
      await loadFiles();
      onSaved?.(`Saved ${activePath}`);
    } catch (e) {
      onSaved?.(`Save failed: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setSaving(false);
    }
  }, [activePath, content, saving, loadFiles, onSaved]);

  // Ctrl+S / Cmd+S shortcut
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        handleSave();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [handleSave]);

  const handleInsertSnippet = (snippet: string) => {
    setMode('yaml');
    const el = textareaRef.current;
    if (!el) {
      setContent((prev) => prev.trimEnd() + '\n\n' + snippet + '\n');
      return;
    }
    const start = el.selectionStart ?? content.length;
    const end = el.selectionEnd ?? content.length;
    // Detect current line indentation so inserted block aligns naturally
    const lineStart = content.lastIndexOf('\n', Math.max(0, start - 1)) + 1;
    const currentLine = content.slice(lineStart, start);
    const indentMatch = currentLine.match(/^(\s*)/);
    const indent = indentMatch ? indentMatch[1] : '';
    const indented = snippet
      .split('\n')
      .map((line, i) => (i === 0 && currentLine.trim() === '' ? line : indent + line))
      .join('\n');

    const prefix = content.slice(0, start);
    const suffix = content.slice(end);
    const needsNewline = prefix.length > 0 && !prefix.endsWith('\n') && currentLine.trim() !== '';
    const next = prefix + (needsNewline ? '\n' + indent : '') + indented + '\n' + suffix;
    setContent(next);
    setTimeout(() => {
      el.focus();
    }, 30);
  };

  const handleCreateFile = async (e: React.FormEvent) => {
    e.preventDefault();
    const p = newFilePath.trim();
    if (!p) return;
    const starter = p.includes('template')
      ? `job: "\${{ parameters.name }}"\ndisplayName: "\${{ parameters.name }}"\ndependsOn: "\${{ parameters.dependsOn }}"\nsteps:\n  - name: Build\n    pwsh: Write-Host "Building \${{ parameters.name }}"\n`
      : `stages:\n  - stage: NewStage\n    displayName: New Stage\n    jobs:\n      - job: NewJob\n        steps:\n          - name: Build\n            pwsh: Write-Host "Running NewJob"\n`;
    await api.writeEditorFile(p, starter);
    setCreatingFile(false);
    await loadFiles();
    setActivePath(p);
    onSaved?.(`Created ${p}`);
  };

  const handleSavePaths = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      const updated = await api.updateSettings({
        pipelinesDir: pipelinesDirInput.trim(),
        workspaceDir: workspaceDirInput.trim(),
      });
      setSettings(updated);
      setEditingPaths(false);
      setActivePath('');
      setContent('');
      setSavedContent('');
      await loadFiles();
      onSaved?.(`Updated pipeline storage to ${updated.pipelinesDir}`);
    } catch (err) {
      onSaved?.(`Path update failed: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const lineCount = useMemo(() => content.split('\n').length, [content]);
  const availableJobs = validation?.order || [];
  const availableLocks = Object.keys(validation?.locks || {});

  return (
    <div className="editor-layout">
      {/* Left sidebar: workspace YAML files */}
      <aside className="editor-sidebar">
        <div className="sidebar-head">
          <span>Pipeline Files</span>
          <div style={{ display: 'flex', gap: 4 }}>
            <button
              className="icon-btn"
              title="Configure pipeline storage & workspace folders"
              onClick={() => setEditingPaths((v) => !v)}
            >
              <FolderCog size={14} />
            </button>
            <button
              className="icon-btn"
              title="Create new YAML file"
              onClick={() => setCreatingFile((v) => !v)}
            >
              <FilePlus size={14} />
            </button>
          </div>
        </div>

        {editingPaths && (
          <form className="paths-form" onSubmit={handleSavePaths}>
            <label>Pipelines Storage Folder</label>
            <input
              type="text"
              value={pipelinesDirInput}
              onChange={(e) => setPipelinesDirInput(e.target.value)}
              placeholder="C:\Users\alex\deskci-pipelines"
            />
            <label>Source Workspace Folder</label>
            <input
              type="text"
              value={workspaceDirInput}
              onChange={(e) => setWorkspaceDirInput(e.target.value)}
              placeholder="C:\TFS\Main"
            />
            <div style={{ display: 'flex', gap: 6, justifyContent: 'flex-end' }}>
              <button type="button" className="btn-ghost small" onClick={() => setEditingPaths(false)}>
                Cancel
              </button>
              <button type="submit" className="btn-primary small">
                Apply
              </button>
            </div>
          </form>
        )}

        {settings && !editingPaths && (
          <div className="storage-path-strip" title={`Pipelines: ${settings.pipelinesDir}\nWorkspace: ${settings.workspaceDir}`}>
            <span className="muted">Storage:</span>{' '}
            <code>{settings.pipelinesDir}</code>
          </div>
        )}

        {creatingFile && (
          <form className="new-file-form" onSubmit={handleCreateFile}>
            <input
              type="text"
              value={newFilePath}
              onChange={(e) => setNewFilePath(e.target.value)}
              placeholder="pipelines/foo.yml"
              autoFocus
            />
            <button type="submit" className="btn-primary small">
              Create
            </button>
          </form>
        )}

        <div className="editor-file-list">
          {files.map((f) => (
            <button
              key={f.path}
              className={`editor-file-item ${activePath === f.path ? 'active' : ''}`}
              onClick={() => setActivePath(f.path)}
            >
              <FileCode size={14} className="muted" />
              <span className="file-path" title={f.path}>
                {f.path}
              </span>
              {f.kind === 'root' && <span className="badge">root</span>}
              {f.hasMatrix && <span className="badge matrix">matrix</span>}
            </button>
          ))}
        </div>

        <div className="editor-sidebar-foot">
          <a href="/api/schema" target="_blank" rel="noreferrer" className="schema-link">
            Download deskci.schema.json
          </a>
        </div>
      </aside>

      {/* Center: YAML / Matrix Editor */}
      <div className="editor-center">
        <div className="editor-toolbar">
          <div className="editor-toolbar-left">
            <strong className="mono">{activePath || 'Select a file'}</strong>
            {isDirty && <span className="dirty-dot" title="Unsaved changes" />}
            <div className="mode-toggle">
              <button
                className={`mode-btn ${mode === 'yaml' ? 'active' : ''}`}
                onClick={() => setMode('yaml')}
              >
                <Code2 size={13} /> YAML
              </button>
              <button
                className={`mode-btn ${mode === 'matrix' ? 'active' : ''}`}
                onClick={() => setMode('matrix')}
                disabled={!hasMatrix}
                title={hasMatrix ? 'Edit matrix rows in spreadsheet view' : 'File has no matrix: block'}
              >
                <Table2 size={13} /> Matrix Table
              </button>
            </div>
          </div>

          <div className="editor-toolbar-right">
            {validation && (
              <span className={`val-pill ${validation.valid ? 'ok' : 'err'}`}>
                {validation.valid ? (
                  <>
                    <CheckCircle2 size={13} /> Valid • {validation.order?.length || 0} jobs
                  </>
                ) : (
                  <>
                    <XCircle size={13} /> Invalid
                  </>
                )}
              </span>
            )}
            <button
              className={`btn-ghost small ${showAssistant ? 'active-btn' : ''}`}
              onClick={() => setShowAssistant((v) => !v)}
            >
              <Sparkles size={13} /> Step Assistant
            </button>
            {isDirty && (
              <button
                className="btn-ghost small"
                onClick={() => setContent(savedContent)}
                title="Revert unsaved edits"
              >
                <RotateCcw size={13} /> Revert
              </button>
            )}
            <button
              className="btn-primary small"
              disabled={!isDirty || saving}
              onClick={handleSave}
              title="Save (Ctrl+S)"
            >
              <Save size={13} /> {saving ? 'Saving...' : 'Save'}
            </button>
          </div>
        </div>

        {validation && !validation.valid && validation.error && (
          <div className="editor-error-bar">
            <XCircle size={14} />
            <span>{validation.error}</span>
          </div>
        )}

        <div className="editor-split">
          <div className="editor-input-pane">
            {mode === 'matrix' ? (
              <MatrixEditor
                yamlText={content}
                availableJobs={availableJobs}
                availableLocks={availableLocks}
                onChange={setContent}
              />
            ) : (
              <div className="code-editor-wrap">
                <div className="line-gutter" aria-hidden="true">
                  {Array.from({ length: lineCount }, (_, i) => (
                    <div key={i}>{i + 1}</div>
                  ))}
                </div>
                <textarea
                  ref={textareaRef}
                  className="yaml-textarea"
                  value={content}
                  spellCheck={false}
                  onChange={(e) => setContent(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Tab') {
                      e.preventDefault();
                      const el = e.currentTarget;
                      const start = el.selectionStart;
                      const end = el.selectionEnd;
                      const next = content.slice(0, start) + '  ' + content.slice(end);
                      setContent(next);
                      requestAnimationFrame(() => {
                        el.selectionStart = el.selectionEnd = start + 2;
                      });
                    }
                  }}
                />
              </div>
            )}
          </div>

          {showAssistant && (
            <SnippetAssistant
              availableJobs={availableJobs}
              availableLocks={availableLocks}
              onInsert={handleInsertSnippet}
              onClose={() => setShowAssistant(false)}
            />
          )}

          {/* Live DAG Preview Pane */}
          <div className="editor-preview-pane">
            <div className="preview-head">
              <span>Live DAG Preview</span>
              <span className="muted small">Updates automatically as you edit</span>
            </div>
            {validation?.valid && validation.stages && validation.jobs ? (
              <DagGraph
                stages={validation.stages}
                jobs={validation.jobs}
                selectedJobId={selectedPreviewJob}
                onSelectJob={setSelectedPreviewJob}
              />
            ) : (
              <div className="empty-state">
                {validation?.error
                  ? 'Fix the validation error above to preview the live DAG.'
                  : 'Loading pipeline graph...'}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
};
