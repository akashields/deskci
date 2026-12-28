import React, { useMemo } from 'react';
import { Flame } from 'lucide-react';
import type { JobRunRecord, RunRecord } from '../types';
import { formatDuration } from '../api';

interface GanttTimelineProps {
  run: RunRecord;
  jobs: JobRunRecord[];
  selectedJobId: string | null;
  onSelectJob: (jobId: string) => void;
}

export const GanttTimeline: React.FC<GanttTimelineProps> = ({
  run,
  jobs,
  selectedJobId,
  onSelectJob,
}) => {
  const { lanes, minT, totalMs, criticalSet, criticalMs } = useMemo(() => {
    const startedJobs = jobs.filter((j) => j.startedAt);
    const runStart = run.startedAt
      ? new Date(run.startedAt).getTime()
      : new Date(run.createdAt).getTime();
    let maxEnd = run.finishedAt ? new Date(run.finishedAt).getTime() : Date.now();

    const byLane = new Map<string, JobRunRecord[]>();
    for (const j of startedJobs) {
      const s = new Date(j.startedAt!).getTime();
      const e = j.finishedAt ? new Date(j.finishedAt).getTime() : Date.now();
      if (e > maxEnd) maxEnd = e;
      if (s < runStart) {
        // clamp
      }
      const laneKey = j.agentName ? `${j.agentName} (slot #${j.slotIndex})` : 'Unassigned';
      if (!byLane.has(laneKey)) byLane.set(laneKey, []);
      byLane.get(laneKey)!.push(j);
    }

    const sortedLanes = Array.from(byLane.entries())
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([name, list]) => ({
        name,
        jobs: list.sort(
          (a, b) => new Date(a.startedAt!).getTime() - new Date(b.startedAt!).getTime()
        ),
      }));

    // Compute critical path (longest chain by job duration along DAG)
    const jobMap = new Map<string, JobRunRecord>();
    const durMap = new Map<string, number>();
    for (const j of jobs) {
      jobMap.set(j.jobId, j);
      if (j.startedAt) {
        const s = new Date(j.startedAt).getTime();
        const e = j.finishedAt ? new Date(j.finishedAt).getTime() : Date.now();
        durMap.set(j.jobId, Math.max(1, e - s));
      } else {
        durMap.set(j.jobId, 0);
      }
    }

    const memo = new Map<string, { cost: number; prev: string | null }>();
    const longestTo = (id: string): { cost: number; prev: string | null } => {
      if (memo.has(id)) return memo.get(id)!;
      const j = jobMap.get(id);
      const self = durMap.get(id) || 0;
      let bestPrev: string | null = null;
      let bestDep = 0;
      for (const d of j?.dependsOn || []) {
        const res = longestTo(d);
        if (res.cost > bestDep) {
          bestDep = res.cost;
          bestPrev = d;
        }
      }
      const out = { cost: bestDep + self, prev: bestPrev };
      memo.set(id, out);
      return out;
    };

    let endNode: string | null = null;
    let maxCost = 0;
    for (const j of jobs) {
      const r = longestTo(j.jobId);
      if (r.cost > maxCost) {
        maxCost = r.cost;
        endNode = j.jobId;
      }
    }

    const crit = new Set<string>();
    let cur = endNode;
    while (cur) {
      crit.add(cur);
      cur = memo.get(cur)?.prev || null;
    }

    return {
      lanes: sortedLanes,
      minT: runStart,
      totalMs: Math.max(500, maxEnd - runStart),
      criticalSet: crit,
      criticalMs: maxCost,
    };
  }, [run, jobs]);

  const ticks = [0, 0.25, 0.5, 0.75, 1];

  return (
    <div className="gantt-container">
      <div className="gantt-header-bar">
        <div className="gantt-summary">
          <span className="crit-badge">
            <Flame size={14} /> Critical Path: {(criticalMs / 1000).toFixed(1)}s
          </span>
          <span className="muted">
            Wall Clock: {(totalMs / 1000).toFixed(1)}s • Lanes: {lanes.length}
          </span>
        </div>
        <span className="muted small">Gold border indicates jobs on the critical path</span>
      </div>

      {lanes.length === 0 ? (
        <div className="empty-state">No jobs have started executing yet.</div>
      ) : (
        <div className="gantt-grid">
          <div className="gantt-ruler-row">
            <div className="gantt-lane-label">Agent Slot</div>
            <div className="gantt-track ruler">
              {ticks.map((t) => (
                <span key={t} className="gantt-tick" style={{ left: `${t * 100}%` }}>
                  {((totalMs * t) / 1000).toFixed(1)}s
                </span>
              ))}
            </div>
          </div>

          {lanes.map((lane) => (
            <div key={lane.name} className="gantt-row">
              <div className="gantt-lane-label" title={lane.name}>
                {lane.name}
              </div>
              <div className="gantt-track">
                {lane.jobs.map((j) => {
                  const s = new Date(j.startedAt!).getTime();
                  const e = j.finishedAt ? new Date(j.finishedAt).getTime() : Date.now();
                  const leftPct = Math.max(0, ((s - minT) / totalMs) * 100);
                  const widthPct = Math.max(1.2, ((e - s) / totalMs) * 100);
                  const isCrit = criticalSet.has(j.jobId);
                  return (
                    <button
                      key={j.jobId}
                      className={`gantt-bar status-${j.status} ${isCrit ? 'critical' : ''} ${
                        selectedJobId === j.jobId ? 'selected' : ''
                      }`}
                      style={{ left: `${leftPct}%`, width: `${Math.min(100 - leftPct, widthPct)}%` }}
                      onClick={() => onSelectJob(j.jobId)}
                      title={`${j.displayName} (${j.status}) — ${formatDuration(j.startedAt, j.finishedAt)}`}
                    >
                      <span className="gantt-bar-label">{j.displayName}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
