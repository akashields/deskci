import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  Code2,
  FileCode,
  FilePlus,
  FolderCog,
  GripVertical,
  ListTree,
  RotateCcw,
  Save,
  Sparkles,
  Table2,
  XCircle,
} from 'lucide-react';
import { api } from '../api';
import type { DraftValidationResponse, EditorFileInfo, PipelineRecord } from '../types';
import { DagGraph } from './DagGraph';
import { MatrixEditor } from './MatrixEditor';
import { SnippetAssistant, type AssistantContext } from './SnippetAssistant';
import { SplitResizer, usePersistedWidth } from './SplitResizer';
import { YamlCodeEditor, type YamlCodeEditorHandle } from './YamlCodeEditor';
import {
  appendChildBlock,
  blockAtOffset,
  findMatrixRowAtOffset,
  findMatrixRowRange,
  findYamlBlocks,
  insertYamlSibling,
  moveYamlSiblingBlock,
  replaceYamlBlock,
  type YamlBlock,
  type YamlBlockKind,
} from '../yamlBlocks';

interface PipelineEditorProps {
  pipelineId?: string;
  activePipeline?: PipelineRecord | null;
  initialJumpJobId?: string | null;
  onConsumedJumpJob?: () => void;
  onEditPipeline?: () => void;
  onSaved?: (msg: string) => void;
}

export const PipelineEditor: React.FC<PipelineEditorProps> = ({
  pipelineId,
  activePipeline,
  initialJumpJobId,
  onConsumedJumpJob,
  onEditPipeline,
  onSaved,
}) => {
  const [files, setFiles] = useState<EditorFileInfo[]>([]);
  const [activePath, setActivePath] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [content, setContent] = useState<string>('');
  const [mode, setMode] = useState<'yaml' | 'outline' | 'matrix'>('yaml');
  const [showAssistant, setShowAssistant] = useState(false);
  const [assistantCtx, setAssistantCtx] = useState<AssistantContext | null>(null);
  const [cursorOffset, setCursorOffset] = useState(0);
  const [dragBlockId, setDragBlockId] = useState<string | null>(null);
  const [dropState, setDropState] = useState<{ id: string; pos: 'above' | 'below' } | null>(null);
  const [sidebarW, setSidebarW, resetSidebarW] = usePersistedWidth(
    'deskci.width.editorSidebar',
    230,
    150,
    460
  );
  const [assistantW, setAssistantW, resetAssistantW] = usePersistedWidth(
    'deskci.width.assistantDrawer',
    320,
    240,
    620
  );
  const [previewW, setPreviewW, resetPreviewW] = usePersistedWidth(
    'deskci.width.editorPreview',
    460,
    160,
    2200
  );
  const [saving, setSaving] = useState(false);
  const [validation, setValidation] = useState<DraftValidationResponse | null>(null);
  const [selectedPreviewJob, setSelectedPreviewJob] = useState<string | null>(null);
  const [focusMatrixRow, setFocusMatrixRow] = useState<string | null>(null);
  const pendingJumpModeRef = useRef<'yaml' | 'outline' | 'matrix' | null>(null);
  const [creatingFile, setCreatingFile] = useState(false);
  const [newFilePath, setNewFilePath] = useState('pipelines/new-module.yml');
  const [showCommitModal, setShowCommitModal] = useState(false);
  const [commitMsg, setCommitMsg] = useState('');

  const editorRef = useRef<YamlCodeEditorHandle>(null);
  const pendingJumpJobRef = useRef<string | null>(null);
  const isDirty = content !== savedContent;
  const hasMatrix = content.includes('matrix:');

  const loadFiles = useCallback(async () => {
    const list = await api.listEditorFiles(pipelineId);
    setFiles(list);
    setActivePath((curr) => (curr && list.some((f) => f.path === curr) ? curr : list[0]?.path || ''));
  }, [pipelineId]);

  useEffect(() => {
    setActivePath('');
    setContent('');
    setSavedContent('');
    loadFiles().catch(console.error);
  }, [loadFiles]);

  // Load file contents when switching files
  useEffect(() => {
    if (!activePath) return;
    api
      .readEditorFile(activePath, pipelineId)
      .then((res) => {
        // Normalize CRLF -> LF so YAML AST offsets match browser <textarea> selection offsets 1:1
        const normalized = res.content.replace(/\r\n/g, '\n');
        setContent(normalized);
        setSavedContent(normalized);
        setMode((curr) => (pendingJumpJobRef.current && curr !== 'matrix' ? curr : res.hasMatrix ? 'matrix' : 'yaml'));
        const jumpId = pendingJumpJobRef.current;
        if (jumpId) {
          const desiredMode = pendingJumpModeRef.current;
          pendingJumpJobRef.current = null;
          pendingJumpModeRef.current = null;
          setTimeout(() => {
            const blocks = findYamlBlocks(normalized);
            const match = blocks.find(
              (b) => b.kind === 'job' && (String(b.data.job ?? '') === jumpId || b.label === jumpId)
            );
            const matrixRow = findMatrixRowRange(normalized, jumpId);
            if (desiredMode === 'matrix' && matrixRow) {
              setMode('matrix');
              setFocusMatrixRow(jumpId);
              return;
            }
            if (desiredMode === 'outline' && match) {
              setMode('outline');
              setCursorOffset(match.startOffset);
              requestAnimationFrame(() => {
                const card = document.querySelector(`[data-block-id="${CSS.escape(match.id)}"]`);
                card?.scrollIntoView({ behavior: 'smooth', block: 'center' });
              });
              return;
            }
            if (desiredMode === 'yaml' && (match || matrixRow)) {
              const target = match || matrixRow!;
              setMode('yaml');
              setCursorOffset(target.startOffset);
              setTimeout(() => {
                editorRef.current?.selectAndScroll(target.startOffset, target.endOffset);
              }, 30);
              return;
            }
            if (match) {
              setCursorOffset(match.startOffset);
              requestAnimationFrame(() => {
                const card = document.querySelector(`[data-block-id="${CSS.escape(match.id)}"]`);
                if (card) {
                  card.scrollIntoView({ behavior: 'smooth', block: 'center' });
                  return;
                }
                editorRef.current?.selectAndScroll(match.startOffset, match.endOffset);
              });
              return;
            }
            if (matrixRow) {
              setMode('yaml');
              setCursorOffset(matrixRow.startOffset);
              setTimeout(() => {
                editorRef.current?.selectAndScroll(matrixRow.startOffset, matrixRow.endOffset);
              }, 30);
            }
          }, 40);
        }
      })
      .catch(console.error);
  }, [activePath, pipelineId]);

  // Live debounced validation against the full multi-file pipeline!
  useEffect(() => {
    if (!activePath) return;
    const timer = setTimeout(() => {
      api
        .validateDraft(activePath, content, pipelineId)
        .then(setValidation)
        .catch((err) =>
          setValidation({ valid: false, error: err instanceof Error ? err.message : String(err) })
        );
    }, 280);
    return () => clearTimeout(timer);
  }, [activePath, content, pipelineId]);

  const requestSave = useCallback(() => {
    if (!activePath || !isDirty || saving) return;
    const defaultMsg = activePipeline
      ? `Update ${activePath} in ${activePipeline.name}`
      : `Update ${activePath}`;
    setCommitMsg(defaultMsg);
    setShowCommitModal(true);
  }, [activePath, isDirty, saving, activePipeline]);

  const performSave = useCallback(
    async (e?: React.FormEvent) => {
      if (e) e.preventDefault();
      if (!activePath || saving) return;
      setSaving(true);
      try {
        const res = await api.writeEditorFile(activePath, content, pipelineId, commitMsg.trim());
        setSavedContent(content);
        setShowCommitModal(false);
        await loadFiles();
        if (res.committed && res.commitSha) {
          onSaved?.(`Saved & committed ${activePath} (${res.commitSha})`);
        } else {
          onSaved?.(`Saved ${activePath}`);
        }
      } catch (err) {
        onSaved?.(`Save failed: ${err instanceof Error ? err.message : String(err)}`);
      } finally {
        setSaving(false);
      }
    },
    [activePath, content, saving, pipelineId, commitMsg, loadFiles, onSaved]
  );

  // Ctrl+S / Cmd+S shortcut
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        requestSave();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [requestSave]);

  const handleInsertSnippet = (snippet: string) => {
    // Two-way Assistant actions triggered by Settings / Insert above / Insert below / + Step / + Job
    if (assistantCtx) {
      let next = content;
      let targetCursor = cursorOffset;
      if (assistantCtx.mode === 'edit') {
        next = replaceYamlBlock(content, assistantCtx.block, snippet);
        targetCursor = assistantCtx.block.startOffset;
      } else if (assistantCtx.mode === 'insert-above') {
        const res = insertYamlSibling(content, assistantCtx.block, 'above', snippet);
        next = res.text;
        targetCursor = res.cursorOffset;
      } else if (assistantCtx.mode === 'insert-below') {
        const res = insertYamlSibling(content, assistantCtx.block, 'below', snippet);
        next = res.text;
        targetCursor = res.cursorOffset;
      } else if (assistantCtx.mode === 'append-child') {
        const res = appendChildBlock(content, assistantCtx.block, snippet);
        next = res.text;
        targetCursor = res.cursorOffset;
      }
      setContent(next);
      setAssistantCtx(null);
      setCursorOffset(targetCursor);
      setTimeout(() => {
        editorRef.current?.selectAndScroll(targetCursor, targetCursor);
      }, 30);
      return;
    }

    setMode('yaml');
    const sel = editorRef.current?.getSelection();
    const start = sel?.from ?? content.length;
    const end = sel?.to ?? content.length;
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
      editorRef.current?.focus();
    }, 30);
  };

  const handleSelectPreviewJob = async (jobId: string) => {
    setSelectedPreviewJob(jobId);
    const match = yamlBlocks.find(
      (b) =>
        b.kind === 'job' &&
        (String(b.data.job ?? '') === jobId || b.label === jobId)
    );
    if (!match) {
      // Check if it's a matrix row in the current file first!
      const localMatrixRow = findMatrixRowRange(content, jobId);
      if (localMatrixRow) {
        setMode('yaml');
        setCursorOffset(localMatrixRow.startOffset);
        setTimeout(() => {
          editorRef.current?.selectAndScroll(localMatrixRow.startOffset, localMatrixRow.endOffset);
        }, 30);
        return;
      }

      // Search other pipeline YAML files (both direct jobs AND matrix rows) and auto-switch!
      for (const f of files) {
        if (f.path === activePath) continue;
        try {
          const res = await api.readEditorFile(f.path, pipelineId);
          const norm = res.content.replace(/\r\n/g, '\n');
          const blocks = findYamlBlocks(norm);
          const found = blocks.find(
            (b) => b.kind === 'job' && (String(b.data.job ?? '') === jobId || b.label === jobId)
          );
          const foundMatrix = !found ? findMatrixRowRange(norm, jobId) : null;
          if (found || foundMatrix) {
            if (isDirty) {
              onSaved?.(`Job "${jobId}" is in ${f.path} (save or revert current edits before switching).`);
              return;
            }
            pendingJumpJobRef.current = jobId;
            if (foundMatrix) setMode('yaml');
            setActivePath(f.path);
            return;
          }
        } catch {
          // ignore unreadable file
        }
      }
      onSaved?.(`Could not locate YAML definition for "${jobId}".`);
      return;
    }

    if (mode === 'outline') {
      requestAnimationFrame(() => {
        const el = document.querySelector(`[data-block-id="${CSS.escape(match.id)}"]`);
        el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
      });
      return;
    }

    if (mode === 'yaml') {
      setCursorOffset(match.startOffset);
      requestAnimationFrame(() => {
        editorRef.current?.selectAndScroll(match.startOffset, match.endOffset);
      });
    }
  };

  useEffect(() => {
    if (!initialJumpJobId || files.length === 0 || !activePath) return;
    handleSelectPreviewJob(initialJumpJobId);
    onConsumedJumpJob?.();
  }, [initialJumpJobId, files.length, activePath]);

  const selectBlockRange = (b: YamlBlock) => {
    setCursorOffset(b.startOffset);
    editorRef.current?.selectAndScroll(b.startOffset, b.endOffset);
  };

  const openBlockAction = (
    actionMode: AssistantContext['mode'],
    block: YamlBlock,
    targetKind: YamlBlockKind
  ) => {
    setShowAssistant(true);
    setAssistantCtx({ mode: actionMode, block, targetKind });
    if (actionMode === 'edit') {
      selectBlockRange(block);
    } else if (actionMode === 'insert-above') {
      setCursorOffset(block.startOffset);
      editorRef.current?.selectAndScroll(block.startOffset, block.startOffset);
    } else {
      setCursorOffset(block.endOffset);
      editorRef.current?.selectAndScroll(block.endOffset, block.endOffset);
    }
  };

  const handleCreateFile = async (e: React.FormEvent) => {
    e.preventDefault();
    const p = newFilePath.trim();
    if (!p) return;
    const starter = p.includes('template')
      ? `job: "\${{ parameters.name }}"\ndisplayName: "\${{ parameters.name }}"\ndependsOn: "\${{ parameters.dependsOn }}"\nsteps:\n  - name: Build\n    pwsh: Write-Host "Building \${{ parameters.name }}"\n`
      : `stages:\n  - stage: NewStage\n    displayName: New Stage\n    jobs:\n      - job: NewJob\n        steps:\n          - name: Build\n            pwsh: Write-Host "Running NewJob"\n`;
    await api.writeEditorFile(p, starter, pipelineId);
    setCreatingFile(false);
    await loadFiles();
    setActivePath(p);
    onSaved?.(`Created ${p}`);
  };

  const yamlBlocks = useMemo(() => {
    try {
      return findYamlBlocks(content);
    } catch {
      return [];
    }
  }, [content]);
  const activeBlock = useMemo(
    () => blockAtOffset(yamlBlocks, cursorOffset),
    [yamlBlocks, cursorOffset]
  );
  const activeMatrixRow = useMemo(
    () => findMatrixRowAtOffset(content, cursorOffset),
    [content, cursorOffset]
  );
  const selectedPreviewInCurrent = useMemo(() => {
    if (!selectedPreviewJob) return { isRegular: false, isMatrix: false };
    const isRegular = yamlBlocks.some(
      (b) => b.kind === 'job' && (String(b.data.job ?? '') === selectedPreviewJob || b.label === selectedPreviewJob)
    );
    const isMatrix = !isRegular && findMatrixRowRange(content, selectedPreviewJob) !== null;
    return { isRegular, isMatrix };
  }, [selectedPreviewJob, yamlBlocks, content]);

  const openJobInMode = async (jobId: string, targetMode: 'yaml' | 'outline' | 'matrix') => {
    setSelectedPreviewJob(jobId);
    const match = yamlBlocks.find(
      (b) => b.kind === 'job' && (String(b.data.job ?? '') === jobId || b.label === jobId)
    );
    const matrixRow = !match ? findMatrixRowRange(content, jobId) : null;

    if (match || matrixRow) {
      setMode(targetMode);
      if (targetMode === 'matrix') {
        setFocusMatrixRow(jobId);
      } else if (targetMode === 'outline' && match) {
        setCursorOffset(match.startOffset);
        requestAnimationFrame(() => {
          const el = document.querySelector(`[data-block-id="${CSS.escape(match.id)}"]`);
          el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        });
      } else {
        const range = match || matrixRow!;
        setCursorOffset(range.startOffset);
        setTimeout(() => {
          editorRef.current?.selectAndScroll(range.startOffset, range.endOffset);
        }, 30);
      }
      return;
    }

    // Search across other pipeline files
    for (const f of files) {
      if (f.path === activePath) continue;
      try {
        const res = await api.readEditorFile(f.path, pipelineId);
        const norm = res.content.replace(/\r\n/g, '\n');
        const found = findYamlBlocks(norm).find(
          (b) => b.kind === 'job' && (String(b.data.job ?? '') === jobId || b.label === jobId)
        );
        const foundMatrix = !found ? findMatrixRowRange(norm, jobId) : null;
        if (found || foundMatrix) {
          if (isDirty) {
            onSaved?.(`Job "${jobId}" is in ${f.path} (save or revert current edits before switching).`);
            return;
          }
          pendingJumpJobRef.current = jobId;
          pendingJumpModeRef.current = targetMode;
          setActivePath(f.path);
          return;
        }
      } catch {
        // ignore unreadable file
      }
    }
    onSaved?.(`Could not locate YAML definition for "${jobId}".`);
  };
  const availableJobs = validation?.order || [];
  const availableStages = useMemo(
    () => (validation?.stages || []).map((s) => s.id),
    [validation]
  );
  const availableLocks = Object.keys(validation?.locks || {});

  return (
    <div className="editor-layout">
      {/* Left sidebar: workspace YAML files */}
      <aside className="editor-sidebar" style={{ width: sidebarW }}>
        <div className="sidebar-head">
          <span>Pipeline Files</span>
          <div style={{ display: 'flex', gap: 4 }}>
            {onEditPipeline && (
              <button
                className="icon-btn"
                title="Edit pipeline source code path & variable overrides"
                onClick={onEditPipeline}
              >
                <FolderCog size={14} />
              </button>
            )}
            <button
              className="icon-btn"
              title="Create new YAML file"
              onClick={() => setCreatingFile((v) => !v)}
            >
              <FilePlus size={14} />
            </button>
          </div>
        </div>

        {activePipeline && (
          <div
            className="storage-path-strip"
            title={`YAML Folder: ${activePipeline.pipelinesDir}\nSource Workspace: ${activePipeline.workspaceDir}`}
          >
            <div>
              <span className="muted">Src:</span> <code>{activePipeline.workspaceDir}</code>
            </div>
            <div>
              <span className="muted">YML:</span> <code>{activePipeline.pipelinesDir}</code>
            </div>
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

      <SplitResizer
        onResize={(dx) => setSidebarW((w) => w + dx)}
        onReset={resetSidebarW}
      />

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
                className={`mode-btn ${mode === 'outline' ? 'active' : ''}`}
                onClick={() => setMode('outline')}
                title="Azure DevOps-style visual outline with Settings, Insert above/below, and New Step/Job/Stage links"
              >
                <ListTree size={13} /> Outline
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
              onClick={requestSave}
              title="Save & Commit (Ctrl+S)"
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
                pipelineId={pipelineId}
                activePath={activePath}
                focusRowName={focusMatrixRow}
                onFocusedRow={() => setFocusMatrixRow(null)}
                onChange={setContent}
              />
            ) : mode === 'outline' ? (
              <div className="outline-pane">
                {yamlBlocks.length === 0 ? (
                  <div className="empty-state">
                    No stages, jobs, or steps found in this file. Switch to YAML or use the Assistant to add one.
                  </div>
                ) : (
                  yamlBlocks.map((b) => {
                    const isDragging = dragBlockId === b.id;
                    const dropClass =
                      dropState?.id === b.id
                        ? dropState.pos === 'above'
                          ? 'drop-above'
                          : 'drop-below'
                        : '';
                    const dragSrc = dragBlockId
                      ? yamlBlocks.find((x) => x.id === dragBlockId)
                      : null;
                    const canDropHere =
                      dragSrc != null &&
                      dragSrc.id !== b.id &&
                      dragSrc.kind === b.kind &&
                      dragSrc.parentId === b.parentId;
                    return (
                      <div
                        key={b.id}
                        data-block-id={b.id}
                        draggable
                        onDragStart={(e) => {
                          setDragBlockId(b.id);
                          e.dataTransfer.effectAllowed = 'move';
                          e.dataTransfer.setData('text/plain', b.id);
                        }}
                        onDragOver={(e) => {
                          if (!canDropHere) return;
                          e.preventDefault();
                          e.dataTransfer.dropEffect = 'move';
                          const rect = e.currentTarget.getBoundingClientRect();
                          const pos = e.clientY < rect.top + rect.height / 2 ? 'above' : 'below';
                          if (dropState?.id !== b.id || dropState?.pos !== pos) {
                            setDropState({ id: b.id, pos });
                          }
                        }}
                        onDragLeave={() => {
                          if (dropState?.id === b.id) setDropState(null);
                        }}
                        onDrop={(e) => {
                          e.preventDefault();
                          if (dragSrc && canDropHere && dropState) {
                            setContent((prev) =>
                              moveYamlSiblingBlock(prev, dragSrc, b, dropState.pos)
                            );
                          }
                          setDragBlockId(null);
                          setDropState(null);
                        }}
                        onDragEnd={() => {
                          setDragBlockId(null);
                          setDropState(null);
                        }}
                        className={`outline-card kind-${b.kind} ${isDragging ? 'dragging' : ''} ${dropClass} ${selectedPreviewJob && b.kind === 'job' && (String(b.data.job ?? '') === selectedPreviewJob || b.label === selectedPreviewJob) ? 'selected' : ''}`}
                      >
                        <div className="outline-codelens">
                          <span
                            className="drag-handle"
                            title={`Drag to reorder this ${b.kind}${b.kind !== 'step' ? ' (moves everything under it)' : ''}`}
                          >
                            <GripVertical size={13} />
                          </span>
                          <button
                            type="button"
                            className="lens-btn primary"
                            onClick={() => openBlockAction('edit', b, b.kind)}
                          >
                            Settings
                          </button>
                          <button
                            type="button"
                            className="lens-btn"
                            onClick={() => openBlockAction('insert-above', b, b.kind)}
                          >
                            Insert {b.kind} above
                          </button>
                          <button
                            type="button"
                            className="lens-btn"
                            onClick={() => openBlockAction('insert-below', b, b.kind)}
                          >
                            Insert {b.kind} below
                          </button>
                          {b.kind === 'job' && (
                            <button
                              type="button"
                              className="lens-btn accent"
                              onClick={() => openBlockAction('append-child', b, 'step')}
                            >
                              + New step
                            </button>
                          )}
                          {b.kind === 'stage' && (
                            <button
                              type="button"
                              className="lens-btn accent"
                              onClick={() => openBlockAction('append-child', b, 'job')}
                            >
                              + New job
                            </button>
                          )}
                        </div>
                        <div className="outline-row">
                          <span className={`outline-badge kind-${b.kind}`}>{b.kind}</span>
                          <strong className="outline-title">{b.label}</strong>
                          {b.detail && b.detail !== b.kind && (
                            <span className="step-kind">{b.detail}</span>
                          )}
                          <span className="outline-lines">
                            L{b.startLine}–{b.endLine}
                          </span>
                        </div>
                      </div>
                    );
                  })
                )}
              </div>
            ) : (
              <>
                <div className="editor-codelens-bar">
                  {activeMatrixRow ? (
                    <>
                      <span className="outline-badge kind-matrix">matrix row</span>
                      <span className="codelens-label" title={activeMatrixRow.name}>
                        {activeMatrixRow.name} (L{activeMatrixRow.startLine})
                      </span>
                      <button
                        type="button"
                        className="lens-btn primary"
                        onClick={() => {
                          setMode('matrix');
                          setFocusMatrixRow(activeMatrixRow.name);
                        }}
                      >
                        Edit in Matrix Table
                      </button>
                    </>
                  ) : activeBlock ? (
                    <>
                      <span className={`outline-badge kind-${activeBlock.kind}`}>
                        {activeBlock.kind}
                      </span>
                      <span className="codelens-label" title={activeBlock.label}>
                        {activeBlock.label} (L{activeBlock.startLine}–{activeBlock.endLine})
                      </span>
                      <button
                        type="button"
                        className="lens-btn primary"
                        onClick={() => openBlockAction('edit', activeBlock, activeBlock.kind)}
                      >
                        Settings
                      </button>
                      <button
                        type="button"
                        className="lens-btn"
                        onClick={() =>
                          openBlockAction('insert-above', activeBlock, activeBlock.kind)
                        }
                      >
                        Insert above
                      </button>
                      <button
                        type="button"
                        className="lens-btn"
                        onClick={() =>
                          openBlockAction('insert-below', activeBlock, activeBlock.kind)
                        }
                      >
                        Insert below
                      </button>
                      {activeBlock.kind === 'job' && (
                        <button
                          type="button"
                          className="lens-btn accent"
                          onClick={() => openBlockAction('append-child', activeBlock, 'step')}
                        >
                          + Step
                        </button>
                      )}
                      {activeBlock.kind === 'stage' && (
                        <button
                          type="button"
                          className="lens-btn accent"
                          onClick={() => openBlockAction('append-child', activeBlock, 'job')}
                        >
                          + Job
                        </button>
                      )}
                    </>
                  ) : (
                    <span className="muted small">
                      Move cursor inside any stage, job, or step for inline Settings / Insert links.
                    </span>
                  )}
                </div>
                <YamlCodeEditor
                  ref={editorRef}
                  value={content}
                  onChange={setContent}
                  onCursorChange={setCursorOffset}
                  onOpenMatrixRow={(jobName) => {
                    setMode('matrix');
                    setFocusMatrixRow(jobName);
                  }}
                />
              </>
            )}
          </div>

          {showAssistant && (
            <>
              <SplitResizer
                onResize={(dx) => setAssistantW((w) => w - dx)}
                onReset={resetAssistantW}
              />
              <div className="assistant-drawer-host" style={{ width: assistantW }}>
                <SnippetAssistant
                  yamlText={content}
                  availableJobs={availableJobs}
                  availableStages={availableStages}
                  availableLocks={availableLocks}
                  context={assistantCtx}
                  onClearContext={() => setAssistantCtx(null)}
                  onInsert={handleInsertSnippet}
                  onClose={() => {
                    setShowAssistant(false);
                    setAssistantCtx(null);
                  }}
                />
              </div>
            </>
          )}

          <SplitResizer
            onResize={(dx) => setPreviewW((w) => w - dx)}
            onReset={resetPreviewW}
          />

          {/* Live DAG Preview Pane */}
          <div className="editor-preview-pane" style={{ width: previewW, flex: 'none' }}>
            <div className="preview-head">
              <span>Live DAG Preview</span>
              <span className="muted small">Updates automatically as you edit</span>
            </div>
            {selectedPreviewJob && (
              <div className="preview-selected-bar">
                <span className="preview-sel-label" title={selectedPreviewJob}>
                  Selected: <strong>{selectedPreviewJob}</strong>
                </span>
                <div className="preview-sel-actions">
                  <button
                    type="button"
                    className="lens-btn primary"
                    onClick={() => openJobInMode(selectedPreviewJob, 'yaml')}
                    title="Jump to YAML line"
                  >
                    <Code2 size={12} /> YAML
                  </button>
                  <button
                    type="button"
                    className="lens-btn"
                    onClick={() => openJobInMode(selectedPreviewJob, 'outline')}
                    disabled={selectedPreviewInCurrent.isMatrix}
                    title={
                      selectedPreviewInCurrent.isMatrix
                        ? 'Matrix jobs are edited in YAML or Matrix Table'
                        : 'Jump to Outline card'
                    }
                  >
                    <ListTree size={12} /> Outline
                  </button>
                  <button
                    type="button"
                    className="lens-btn accent"
                    onClick={() => openJobInMode(selectedPreviewJob, 'matrix')}
                    disabled={selectedPreviewInCurrent.isRegular}
                    title={
                      selectedPreviewInCurrent.isRegular
                        ? 'Regular jobs are edited in YAML or Outline'
                        : 'Open row in Matrix Table'
                    }
                  >
                    <Table2 size={12} /> Matrix Table
                  </button>
                </div>
              </div>
            )}
            {validation?.valid && validation.stages && validation.jobs ? (
              <DagGraph
                stages={validation.stages}
                jobs={validation.jobs}
                selectedJobId={selectedPreviewJob}
                onSelectJob={handleSelectPreviewJob}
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

      {showCommitModal && (
        <div className="modal-backdrop" onClick={() => setShowCommitModal(false)}>
          <div className="modal-card" onClick={(e) => e.stopPropagation()}>
            <div className="modal-head">
              <h3>Save &amp; Commit Pipeline Change</h3>
            </div>
            <form onSubmit={performSave} className="modal-form">
              <div className="form-field">
                <label>Commit Message (recorded in ~/.deskci Git history)</label>
                <input
                  type="text"
                  value={commitMsg}
                  onChange={(e) => setCommitMsg(e.target.value)}
                  onFocus={(e) => e.currentTarget.select()}
                  autoFocus
                />
                <span className="muted small">
                  Press <strong>Enter</strong> to save and commit immediately.
                </span>
              </div>
              <div className="modal-actions">
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() => setShowCommitModal(false)}
                >
                  Cancel
                </button>
                <button type="submit" className="btn-primary" disabled={saving}>
                  <Save size={14} /> {saving ? 'Committing...' : 'Save & Commit'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
};
