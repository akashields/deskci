import React, { useMemo, useState } from 'react';
import {
  CheckCircle2,
  XCircle,
  Loader2,
  Clock,
  SkipForward,
  Ban,
  Lock,
  AlertTriangle,
  Search,
  Cpu,
  Pencil,
} from 'lucide-react';
import type { JobRunRecord, StageInfo } from '../types';
import { formatDuration } from '../api';

interface DagGraphProps {
  stages: StageInfo[];
  jobs: JobRunRecord[];
  selectedJobId: string | null;
  onSelectJob: (jobId: string) => void;
  onEditJob?: (jobId: string) => void;
}

const NODE_W = 244;
const NODE_H = 82;
const COL_GAP = 86;
const ROW_GAP = 16;
const PAD_X = 28;
const PAD_Y = 58;

export function StatusIcon({ status, size = 15 }: { status: string; size?: number }) {
  switch (status) {
    case 'succeeded':
      return <CheckCircle2 size={size} className="st-icon st-succeeded" />;
    case 'cached':
      return <CheckCircle2 size={size} className="st-icon st-cached" />;
    case 'failed':
      return <XCircle size={size} className="st-icon st-failed" />;
    case 'running':
    case 'leased':
      return <Loader2 size={size} className="st-icon st-running spin" />;
    case 'queued':
      return <Clock size={size} className="st-icon st-queued" />;
    case 'skipped':
      return <SkipForward size={size} className="st-icon st-skipped" />;
    case 'cancelled':
      return <Ban size={size} className="st-icon st-cancelled" />;
    default:
      return <Clock size={size} className="st-icon st-pending" />;
  }
}

export const DagGraph: React.FC<DagGraphProps> = ({
  stages,
  jobs,
  selectedJobId,
  onSelectJob,
  onEditJob,
}) => {
  const [filter, setFilter] = useState<string>('all');
  const [query, setQuery] = useState('');
  const [hoveredJob, setHoveredJob] = useState<string | null>(null);
  const [layoutMode, setLayoutMode] = useState<'stage' | 'dependency'>(() =>
    stages.length <= 1 && jobs.some((j) => (j.dependsOn?.length || 0) > 0) ? 'dependency' : 'stage'
  );

  const jobMap = useMemo(() => {
    const m = new Map<string, JobRunRecord>();
    for (const j of jobs) m.set(j.jobId, j);
    return m;
  }, [jobs]);

  const filteredSet = useMemo(() => {
    const q = query.trim().toLowerCase();
    const out = new Set<string>();
    for (const j of jobs) {
      const matchStatus =
        filter === 'all' ||
        (filter === 'running' && (j.status === 'running' || j.status === 'leased' || j.status === 'queued')) ||
        j.status === filter;
      const matchQuery =
        !q ||
        j.jobId.toLowerCase().includes(q) ||
        j.displayName.toLowerCase().includes(q) ||
        j.stageId.toLowerCase().includes(q) ||
        (j.agentName || '').toLowerCase().includes(q);
      if (matchStatus && matchQuery) out.add(j.jobId);
    }
    return out;
  }, [jobs, filter, query]);

  // Compute node positions either by Stage column or by topological dependency depth
  const layout = useMemo(() => {
    const positions = new Map<string, { x: number; y: number }>();
    const stageCols: { key: string; title: string; x: number; jobIds: string[] }[] = [];
    let maxY = 260;

    if (layoutMode === 'dependency') {
      // Compute longest-path topological depth for every job
      const depthCache = new Map<string, number>();
      const visiting = new Set<string>();
      const getDepth = (jid: string): number => {
        const cached = depthCache.get(jid);
        if (cached !== undefined) return cached;
        if (visiting.has(jid)) return 0;
        visiting.add(jid);
        const j = jobMap.get(jid);
        let d = 0;
        if (j) {
          for (const depId of j.dependsOn || []) {
            if (jobMap.has(depId)) {
              const dd = getDepth(depId) + 1;
              if (dd > d) d = dd;
            }
          }
        }
        visiting.delete(jid);
        depthCache.set(jid, d);
        return d;
      };

      const buckets = new Map<number, string[]>();
      let maxDepth = 0;
      for (const j of jobs) {
        if (!filteredSet.has(j.jobId)) continue;
        const d = getDepth(j.jobId);
        if (d > maxDepth) maxDepth = d;
        if (!buckets.has(d)) buckets.set(d, []);
        buckets.get(d)!.push(j.jobId);
      }

      const colCount = maxDepth + 1;
      for (let d = 0; d < colCount; d++) {
        const visibleIds = buckets.get(d) || [];
        const x = PAD_X + d * (NODE_W + COL_GAP);
        stageCols.push({
          key: `depth-${d}`,
          title: d === 0 ? 'Layer 1 (Roots)' : `Layer ${d + 1}`,
          x,
          jobIds: visibleIds,
        });
        visibleIds.forEach((jid, rowIdx) => {
          const y = PAD_Y + rowIdx * (NODE_H + ROW_GAP);
          positions.set(jid, { x, y });
          if (y + NODE_H + 40 > maxY) maxY = y + NODE_H + 40;
        });
      }

      const width = Math.max(820, PAD_X * 2 + colCount * NODE_W + Math.max(0, colCount - 1) * COL_GAP);
      return { positions, stageCols, width, height: maxY };
    }

    stages.forEach((st, colIdx) => {
      const x = PAD_X + colIdx * (NODE_W + COL_GAP);
      const visibleIds = st.jobIds.filter((id) => filteredSet.has(id));
      stageCols.push({ key: st.id, title: st.displayName, x, jobIds: visibleIds });
      visibleIds.forEach((jid, rowIdx) => {
        const y = PAD_Y + rowIdx * (NODE_H + ROW_GAP);
        positions.set(jid, { x, y });
        if (y + NODE_H + 40 > maxY) maxY = y + NODE_H + 40;
      });
    });

    const width = Math.max(820, PAD_X * 2 + stages.length * NODE_W + Math.max(0, stages.length - 1) * COL_GAP);
    return { positions, stageCols, width, height: maxY };
  }, [stages, jobs, jobMap, filteredSet, layoutMode]);

  // Highlight direct dependencies/dependents of hovered or selected node
  const focusId = hoveredJob || selectedJobId;
  const relatedEdges = useMemo(() => {
    const related = new Set<string>();
    if (!focusId) return related;
    related.add(focusId);
    const j = jobMap.get(focusId);
    if (j) {
      for (const d of j.dependsOn || []) related.add(d);
    }
    for (const other of jobs) {
      if ((other.dependsOn || []).includes(focusId)) related.add(other.jobId);
    }
    return related;
  }, [focusId, jobMap, jobs]);

  const edges = useMemo(() => {
    const list: { from: string; to: string; path: string; highlight: boolean; failed: boolean }[] = [];
    for (const j of jobs) {
      const toPos = layout.positions.get(j.jobId);
      if (!toPos) continue;
      for (const depId of j.dependsOn || []) {
        const fromPos = layout.positions.get(depId);
        if (!fromPos) continue;
        const x1 = fromPos.x + NODE_W;
        const y1 = fromPos.y + NODE_H / 2;
        const x2 = toPos.x;
        const y2 = toPos.y + NODE_H / 2;
        const sameCol = Math.abs(fromPos.x - toPos.x) < 10;
        let path: string;
        if (sameCol) {
          // Vertical arc on the left side for same-stage dependencies
          const lx = fromPos.x - 14;
          path = `M ${fromPos.x} ${y1} C ${lx} ${y1}, ${lx} ${y2}, ${toPos.x} ${y2}`;
        } else {
          const dx = Math.max(36, (x2 - x1) * 0.45);
          path = `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
        }
        const highlight = !!focusId && (depId === focusId || j.jobId === focusId);
        const depStatus = jobMap.get(depId)?.status;
        list.push({
          from: depId,
          to: j.jobId,
          path,
          highlight,
          failed: depStatus === 'failed',
        });
      }
    }
    return list;
  }, [jobs, layout, focusId, jobMap]);

  return (
    <div className="dag-container">
      <div className="dag-toolbar">
        <div className="filter-pills">
          {['all', 'running', 'failed', 'succeeded', 'skipped'].map((f) => (
            <button
              key={f}
              className={`pill ${filter === f ? 'active' : ''}`}
              onClick={() => setFilter(f)}
            >
              {f === 'all' ? `All (${jobs.length})` : f.charAt(0).toUpperCase() + f.slice(1)}
            </button>
          ))}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
          <div className="mode-toggle" title="Switch between Stage columns and topological dependency layers">
            <button
              type="button"
              className={`mode-btn ${layoutMode === 'stage' ? 'active' : ''}`}
              onClick={() => setLayoutMode('stage')}
            >
              By Stage
            </button>
            <button
              type="button"
              className={`mode-btn ${layoutMode === 'dependency' ? 'active' : ''}`}
              onClick={() => setLayoutMode('dependency')}
            >
              By Dependency
            </button>
          </div>
          <div className="search-box">
            <Search size={14} />
            <input
              type="text"
              placeholder="Filter jobs, stages, agents..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
        </div>
      </div>

      <div className="dag-scroll">
        <div className="dag-canvas" style={{ width: layout.width, height: layout.height }}>
          {/* Column headers (Stages or Dependency Layers) */}
          {layout.stageCols.map((col) => (
            <div
              key={col.key}
              className="stage-header"
              style={{ left: col.x, top: 14, width: NODE_W }}
            >
              <span className="stage-title">{col.title}</span>
              <span className="stage-count">{col.jobIds.length}</span>
            </div>
          ))}

          {/* SVG edges */}
          <svg className="dag-svg" width={layout.width} height={layout.height}>
            {edges.map((e) => (
              <path
                key={`${e.from}->${e.to}`}
                d={e.path}
                className={`dag-edge ${e.highlight ? 'highlight' : ''} ${e.failed ? 'failed' : ''}`}
              />
            ))}
          </svg>

          {/* Job nodes */}
          {jobs.map((j) => {
            const pos = layout.positions.get(j.jobId);
            if (!pos) return null;
            const isSelected = selectedJobId === j.jobId;
            const isDimmed = !!focusId && !relatedEdges.has(j.jobId);
            const issueCount = j.issues?.length || 0;

            return (
              <div
                key={j.jobId}
                className={`job-node status-${j.status} ${isSelected ? 'selected' : ''} ${isDimmed ? 'dimmed' : ''}`}
                style={{ left: pos.x, top: pos.y, width: NODE_W, height: NODE_H }}
                onClick={() => onSelectJob(j.jobId)}
                onMouseEnter={() => setHoveredJob(j.jobId)}
                onMouseLeave={() => setHoveredJob(null)}
              >
                <div className="job-node-top">
                  <div className="job-node-title">
                    <StatusIcon status={j.status} size={15} />
                    <span title={j.displayName}>{j.displayName}</span>
                  </div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                    <span className="job-duration">{formatDuration(j.startedAt, j.finishedAt)}</span>
                    {onEditJob && (
                      <button
                        type="button"
                        className="icon-btn"
                        title={`Edit ${j.jobId} in Editor`}
                        style={{ padding: 2, opacity: 0.8 }}
                        onClick={(e) => {
                          e.stopPropagation();
                          onEditJob(j.jobId);
                        }}
                      >
                        <Pencil size={11} />
                      </button>
                    )}
                  </div>
                </div>
                <div className="job-node-meta">
                  {j.agentName ? (
                    <span className="meta-chip">
                      <Cpu size={11} /> {j.agentName}#{j.slotIndex}
                    </span>
                  ) : (
                    <span className="meta-chip muted">{j.status}</span>
                  )}
                  {j.attempt > 1 && <span className="meta-chip attempt">#{j.attempt}</span>}
                  {j.locks && j.locks.length > 0 && (
                    <span className="meta-chip lock" title={`Locks: ${j.locks.join(', ')}`}>
                      <Lock size={10} /> {j.locks[0]}
                    </span>
                  )}
                  {issueCount > 0 && (
                    <span className="meta-chip warn" title={`${issueCount} issue(s)`}>
                      <AlertTriangle size={10} /> {issueCount}
                    </span>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
};
