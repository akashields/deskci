import React, { useMemo, useState } from 'react';
import { Plus, Trash2, X } from 'lucide-react';
import { parseDocument, isMap, isSeq, YAMLMap, YAMLSeq } from 'yaml';

interface MatrixEditorProps {
  yamlText: string;
  availableJobs: string[];
  availableLocks: string[];
  onChange: (nextYaml: string) => void;
}

interface MatrixBlock {
  stageName: string;
  templateName: string;
  stageIdx: number;
  jobIdx: number;
  columns: string[];
  rows: Record<string, unknown>[];
}

const LIST_COLS = new Set(['dependsOn', 'locks', 'demands']);

function toStringArray(v: unknown): string[] {
  if (Array.isArray(v)) return v.map(String).filter(Boolean);
  if (typeof v === 'string' && v.trim()) return [v.trim()];
  return [];
}

export const MatrixEditor: React.FC<MatrixEditorProps> = ({
  yamlText,
  availableJobs,
  availableLocks,
  onChange,
}) => {
  const [newColName, setNewColName] = useState('');

  const { blocks, parseError } = useMemo(() => {
    try {
      const doc = parseDocument(yamlText);
      if (doc.errors.length > 0) {
        return { blocks: [] as MatrixBlock[], parseError: doc.errors[0].message };
      }
      const root = doc.contents;
      if (!isMap(root)) return { blocks: [] as MatrixBlock[], parseError: null };
      const stages = root.get('stages', true);
      if (!isSeq(stages)) return { blocks: [] as MatrixBlock[], parseError: null };

      const found: MatrixBlock[] = [];
      stages.items.forEach((stNode, stageIdx) => {
        if (!isMap(stNode)) return;
        const stageName = String(stNode.get('stage') || `Stage ${stageIdx + 1}`);
        const jobs = stNode.get('jobs', true);
        if (!isSeq(jobs)) return;
        jobs.items.forEach((jNode, jobIdx) => {
          if (!isMap(jNode)) return;
          const withNode = jNode.get('with', true);
          if (!isMap(withNode)) return;
          const mat = withNode.get('matrix', true);
          if (!isSeq(mat)) return;

          const colSet = new Set<string>(['name']);
          const rows: Record<string, unknown>[] = [];
          mat.items.forEach((rowNode) => {
            if (!isMap(rowNode)) return;
            const obj = rowNode.toJSON() as Record<string, unknown>;
            Object.keys(obj).forEach((k) => colSet.add(k));
            rows.push(obj);
          });
          // Ensure common helpful columns always appear in clean order
          const ordered: string[] = [];
          for (const pref of ['name', 'project', 'dependsOn', 'locks', 'demands']) {
            if (colSet.has(pref) || pref === 'dependsOn' || pref === 'locks') {
              ordered.push(pref);
              colSet.delete(pref);
            }
          }
          for (const extra of colSet) ordered.push(extra);

          found.push({
            stageName,
            templateName: String(jNode.get('template') || 'template'),
            stageIdx,
            jobIdx,
            columns: ordered,
            rows,
          });
        });
      });

      return { blocks: found, parseError: null };
    } catch (e) {
      return {
        blocks: [] as MatrixBlock[],
        parseError: e instanceof Error ? e.message : String(e),
      };
    }
  }, [yamlText]);

  const mutateMatrix = (
    block: MatrixBlock,
    mutator: (doc: ReturnType<typeof parseDocument>, matSeq: YAMLSeq) => void
  ) => {
    const doc = parseDocument(yamlText);
    const stages = doc.getIn(['stages'], true);
    if (!isSeq(stages)) return;
    const matSeq = doc.getIn(['stages', block.stageIdx, 'jobs', block.jobIdx, 'with', 'matrix'], true);
    if (!isSeq(matSeq)) return;
    mutator(doc, matSeq);
    onChange(doc.toString({ lineWidth: 160 }));
  };

  const updateCell = (block: MatrixBlock, rowIdx: number, col: string, val: unknown) => {
    mutateMatrix(block, (doc, matSeq) => {
      const rowNode = matSeq.items[rowIdx];
      if (!isMap(rowNode)) return;
      const isEmptyList = Array.isArray(val) && val.length === 0;
      const isEmptyStr = typeof val === 'string' && val.trim() === '' && col !== 'name';
      if (isEmptyList || isEmptyStr) {
        rowNode.delete(col);
      } else if (Array.isArray(val)) {
        const seq = doc.createNode(val);
        if (isSeq(seq)) seq.flow = true;
        rowNode.set(col, seq);
      } else {
        rowNode.set(col, val);
      }
    });
  };

  const addRow = (block: MatrixBlock) => {
    mutateMatrix(block, (doc, matSeq) => {
      const m = new YAMLMap();
      m.flow = true;
      const baseName = block.rows.length > 0 ? `New_${block.stageName}_${block.rows.length + 1}` : 'New_Item';
      m.set('name', baseName);
      if (block.columns.includes('project')) {
        m.set('project', `src/${baseName}/${baseName}.csproj`);
      }
      const depsSeq = doc.createNode([]);
      if (isSeq(depsSeq)) depsSeq.flow = true;
      m.set('dependsOn', depsSeq);
      matSeq.items.push(m);
    });
  };

  const deleteRow = (block: MatrixBlock, rowIdx: number) => {
    mutateMatrix(block, (_doc, matSeq) => {
      matSeq.items.splice(rowIdx, 1);
    });
  };

  const addColumn = (block: MatrixBlock) => {
    const col = newColName.trim();
    if (!col) return;
    setNewColName('');
    mutateMatrix(block, (_doc, matSeq) => {
      if (matSeq.items.length > 0 && isMap(matSeq.items[0])) {
        if (!matSeq.items[0].has(col)) matSeq.items[0].set(col, '');
      }
    });
  };

  if (parseError) {
    return (
      <div className="matrix-empty">
        <div className="error-banner">YAML parse error: {parseError}</div>
        <p className="muted">Switch to Raw YAML view to fix syntax errors.</p>
      </div>
    );
  }

  if (blocks.length === 0) {
    return (
      <div className="matrix-empty">
        <p>This file does not contain a <code>with.matrix:</code> table.</p>
        <p className="muted small">
          Open a file with a <code>matrix:</code> block (like <code>pipelines/domains.yml</code> or{' '}
          <code>pipelines/apps.yml</code>) or switch back to Raw YAML.
        </p>
      </div>
    );
  }

  return (
    <div className="matrix-editor">
      {blocks.map((block, bIdx) => (
        <div key={`${block.stageIdx}-${block.jobIdx}-${bIdx}`} className="matrix-block">
          <div className="matrix-block-head">
            <div>
              <strong>Stage: {block.stageName}</strong>
              <span className="muted small"> • template: <code>{block.templateName}</code> • {block.rows.length} rows</span>
            </div>
            <div className="matrix-head-actions">
              <input
                type="text"
                className="mini-input"
                placeholder="+ custom column..."
                value={newColName}
                onChange={(e) => setNewColName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    addColumn(block);
                  }
                }}
              />
              <button className="btn-primary small" onClick={() => addRow(block)}>
                <Plus size={13} /> Add Row
              </button>
            </div>
          </div>

          <div className="matrix-table-wrap">
            <table className="matrix-table">
              <thead>
                <tr>
                  {block.columns.map((col) => (
                    <th key={col}>{col}</th>
                  ))}
                  <th style={{ width: 40 }} />
                </tr>
              </thead>
              <tbody>
                {block.rows.map((row, rIdx) => (
                  <tr key={rIdx}>
                    {block.columns.map((col) => {
                      if (LIST_COLS.has(col)) {
                        const vals = toStringArray(row[col]);
                        const options =
                          col === 'dependsOn'
                            ? availableJobs.filter((j) => j !== String(row.name || '') && !vals.includes(j))
                            : col === 'locks'
                              ? availableLocks.filter((l) => !vals.includes(l))
                              : [];
                        return (
                          <td key={col}>
                            <div className="chip-cell">
                              {vals.map((v) => (
                                <span key={v} className={`meta-chip ${col === 'locks' ? 'lock' : ''}`}>
                                  {v}
                                  <button
                                    type="button"
                                    className="chip-x"
                                    onClick={() =>
                                      updateCell(
                                        block,
                                        rIdx,
                                        col,
                                        vals.filter((x) => x !== v)
                                      )
                                    }
                                  >
                                    <X size={10} />
                                  </button>
                                </span>
                              ))}
                              {options.length > 0 ? (
                                <select
                                  className="chip-select"
                                  value=""
                                  onChange={(e) => {
                                    if (e.target.value) {
                                      updateCell(block, rIdx, col, [...vals, e.target.value]);
                                    }
                                  }}
                                >
                                  <option value="">+ add</option>
                                  {options.map((opt) => (
                                    <option key={opt} value={opt}>
                                      {opt}
                                    </option>
                                  ))}
                                </select>
                              ) : (
                                <input
                                  type="text"
                                  className="chip-input"
                                  placeholder="+ value + Enter"
                                  onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                      e.preventDefault();
                                      const v = (e.target as HTMLInputElement).value.trim();
                                      if (v && !vals.includes(v)) {
                                        updateCell(block, rIdx, col, [...vals, v]);
                                        (e.target as HTMLInputElement).value = '';
                                      }
                                    }
                                  }}
                                />
                              )}
                            </div>
                          </td>
                        );
                      }

                      return (
                        <td key={col}>
                          <input
                            type="text"
                            className="cell-input"
                            value={row[col] == null ? '' : String(row[col])}
                            onChange={(e) => updateCell(block, rIdx, col, e.target.value)}
                          />
                        </td>
                      );
                    })}
                    <td>
                      <button
                        className="icon-btn danger"
                        title="Delete row"
                        onClick={() => deleteRow(block, rIdx)}
                      >
                        <Trash2 size={14} />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      ))}
    </div>
  );
};
