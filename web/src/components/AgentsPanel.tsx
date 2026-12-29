import React from 'react';
import { Cpu, Lock, Pause, Play, Server, Tag } from 'lucide-react';
import type { AgentRecord, LockSnapshot } from '../types';

interface AgentsPanelProps {
  agents: AgentRecord[];
  locks: LockSnapshot[];
  onToggleDrain: (agentId: string, drained: boolean) => void;
}

export const AgentsPanel: React.FC<AgentsPanelProps> = ({ agents, locks, onToggleDrain }) => {
  return (
    <div className="agents-view">
      <section>
        <div className="section-head">
          <h2>
            <Server size={18} /> Build Agents ({agents.filter((a) => a.status === 'online').length}{' '}
            online / {agents.length} total)
          </h2>
          <code className="hint-cmd">
            deskci agent run --server http://&lt;host&gt;:5050 --slots 2 --tags dotnet10
          </code>
        </div>

        {agents.length === 0 ? (
          <div className="empty-state">
            No agents connected. Start one with <code>deskci agent run</code> or run{' '}
            <code>deskci up --workers 4</code>.
          </div>
        ) : (
          <div className="agent-grid">
            {agents.map((ag) => {
              const pct = ag.slots > 0 ? Math.round((ag.busySlots / ag.slots) * 100) : 0;
              return (
                <div key={ag.id} className={`agent-card ${ag.status}`}>
                  <div className="agent-card-top">
                    <div>
                      <div className="agent-name-row">
                        <span className={`dot ${ag.status}`} />
                        <strong>{ag.name}</strong>
                        {ag.drained && <span className="badge warn">Draining</span>}
                      </div>
                      <div className="agent-sub">
                        {ag.hostname} • {ag.os}/{ag.arch} • {ag.cpuCount} cores
                      </div>
                    </div>
                    {ag.status === 'online' && (
                      <button
                        className="btn-ghost small"
                        onClick={() => onToggleDrain(ag.id, !ag.drained)}
                      >
                        {ag.drained ? <Play size={13} /> : <Pause size={13} />}
                        {ag.drained ? 'Resume' : 'Drain'}
                      </button>
                    )}
                  </div>

                  <div className="slot-meter">
                    <div className="slot-meter-label">
                      <span>
                        <Cpu size={12} /> Worker Slots
                      </span>
                      <span>
                        {ag.busySlots} / {ag.slots} busy
                      </span>
                    </div>
                    <div className="progress-track">
                      <div className="progress-fill" style={{ width: `${pct}%` }} />
                    </div>
                  </div>

                  <div className="agent-tags">
                    {(ag.tags || []).map((t) => (
                      <span key={t} className="meta-chip">
                        <Tag size={10} /> {t}
                      </span>
                    ))}
                    {ag.capabilities?.dotnet && (
                      <span className="meta-chip output">dotnet {ag.capabilities.dotnet}</span>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      <section>
        <div className="section-head">
          <h2>
            <Lock size={18} /> Resource Locks ({locks.length})
          </h2>
          <span className="muted small">
            Prevents concurrent bin/obj or DB collisions across parallel agents
          </span>
        </div>

        {locks.length === 0 ? (
          <div className="empty-state">No resource locks registered yet.</div>
        ) : (
          <div className="lock-grid">
            {locks.map((lk) => (
              <div key={lk.name} className={`lock-card ${lk.inUse > 0 ? 'busy' : ''}`}>
                <div className="lock-card-top">
                  <strong>{lk.name}</strong>
                  <span className="badge">
                    {lk.inUse} / {lk.capacity} in use
                  </span>
                </div>
                <div className="lock-holders">
                  {lk.holders.length === 0 ? (
                    <span className="muted small">Idle</span>
                  ) : (
                    lk.holders.map((h) => (
                      <span key={h} className="meta-chip lock">
                        {h}
                      </span>
                    ))
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
};
