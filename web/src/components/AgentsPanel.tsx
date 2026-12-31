import React, { useCallback, useEffect, useState } from 'react';
import { Cpu, Globe, Lock, Pause, Play, RefreshCw, Server, Tag, Trash2 } from 'lucide-react';
import type { AgentRecord, LockSnapshot } from '../types';

interface PoolWorkerItem {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  slots: number;
  busySlots: number;
  tags?: string[];
  paused: boolean;
  cpuPct?: number;
  freeRamMB?: number;
  online: boolean;
}

interface AgentsPanelProps {
  agents: AgentRecord[];
  locks: LockSnapshot[];
  onToggleDrain: (agentId: string, drained: boolean) => void;
  onRefreshAgents?: () => void;
}

export const AgentsPanel: React.FC<AgentsPanelProps> = ({ agents, locks, onToggleDrain, onRefreshAgents }) => {
  const offlineCount = agents.filter((a) => a.status === 'offline').length;

  const handleClearOffline = async () => {
    await fetch('/api/agents/clear-offline', { method: 'POST' });
    onRefreshAgents?.();
  };

  const handleDeleteAgent = async (id: string) => {
    await fetch(`/api/agents/${encodeURIComponent(id)}`, { method: 'DELETE' });
    onRefreshAgents?.();
  };
  const [poolConfigured, setPoolConfigured] = useState(false);
  const [brokerUrl, setBrokerUrl] = useState('');
  const [poolWorkers, setPoolWorkers] = useState<PoolWorkerItem[]>([]);
  const [poolError, setPoolError] = useState<string | null>(null);

  const loadPool = useCallback(async () => {
    try {
      const res = await fetch('/api/pool/workers');
      if (!res.ok) return;
      const body = await res.json();
      setPoolConfigured(Boolean(body.configured));
      setBrokerUrl(body.brokerUrl || '');
      setPoolWorkers(Array.isArray(body.workers) ? body.workers : []);
      setPoolError(body.error || null);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    loadPool();
    const id = setInterval(loadPool, 8000);
    return () => clearInterval(id);
  }, [loadPool]);

  const togglePoolPause = async (worker: PoolWorkerItem) => {
    try {
      await fetch(`/api/pool/workers/${encodeURIComponent(worker.id)}/pause`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ paused: !worker.paused, durationMinutes: worker.paused ? 0 : 60 }),
      });
      await loadPool();
    } catch {
      // ignore
    }
  };

  return (
    <div className="agents-view">
      <section>
        <div className="section-head">
          <h2>
            <Server size={18} /> Build Agents ({agents.filter((a) => a.status === 'online').length}{' '}
            online / {agents.length} total)
          </h2>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            {offlineCount > 0 && (
              <button className="btn-ghost small" onClick={handleClearOffline}>
                <Trash2 size={12} /> Clear Offline ({offlineCount})
              </button>
            )}
            <code className="hint-cmd">
              deskci agent run --server http://&lt;host&gt;:5050 --slots 2 --tags dotnet10
            </code>
          </div>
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
                    {ag.status === 'online' ? (
                      <button
                        className="btn-ghost small"
                        onClick={() => onToggleDrain(ag.id, !ag.drained)}
                      >
                        {ag.drained ? <Play size={13} /> : <Pause size={13} />}
                        {ag.drained ? 'Resume' : 'Drain'}
                      </button>
                    ) : (
                      <button
                        className="icon-btn"
                        title="Remove offline agent"
                        onClick={() => handleDeleteAgent(ag.id)}
                      >
                        <Trash2 size={14} />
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
            <Globe size={18} /> Shared Worker Pool ({poolWorkers.length})
          </h2>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            {poolConfigured ? (
              <>
                <code className="hint-cmd">{brokerUrl}</code>
                <button className="btn-ghost small" onClick={loadPool} title="Refresh pool">
                  <RefreshCw size={12} />
                </button>
              </>
            ) : (
              <code className="hint-cmd">
                deskci broker --listen 0.0.0.0:5060 --token &lt;secret&gt;
              </code>
            )}
          </div>
        </div>

        {!poolConfigured ? (
          <div className="empty-state">
            No pool broker configured. Run <code>deskci broker</code> (or deploy{' '}
            <code>deploy/broker/Dockerfile</code> to AKS), then register dev workers with{' '}
            <code>deskci agent run --broker http://&lt;broker&gt;:5060 --token &lt;secret&gt;</code>{' '}
            and set <strong>Broker URL</strong> in Settings.
          </div>
        ) : poolError ? (
          <div className="empty-state">Broker unreachable: {poolError}</div>
        ) : poolWorkers.length === 0 ? (
          <div className="empty-state">Broker connected, waiting for shared workers to register.</div>
        ) : (
          <div className="agent-grid">
            {poolWorkers.map((pw) => (
              <div key={pw.id} className={`agent-card ${pw.online ? 'online' : 'offline'}`}>
                <div className="agent-card-top">
                  <div>
                    <div className="agent-name-row">
                      <span className={`dot ${pw.paused ? 'offline' : 'online'}`} />
                      <strong>{pw.name}</strong>
                      {pw.paused && <span className="badge warn">Paused</span>}
                    </div>
                    <div className="agent-sub">
                      {pw.hostname} • {pw.os}/{pw.arch} • {pw.busySlots}/{pw.slots} busy
                    </div>
                  </div>
                  <button className="btn-ghost small" onClick={() => togglePoolPause(pw)}>
                    {pw.paused ? <Play size={13} /> : <Pause size={13} />}
                    {pw.paused ? 'Resume' : 'Pause 1h'}
                  </button>
                </div>
                <div className="agent-tags">
                  {(pw.tags || []).map((t) => (
                    <span key={t} className="meta-chip">
                      <Tag size={10} /> {t}
                    </span>
                  ))}
                </div>
              </div>
            ))}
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
