import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  CheckCircle2,
  Copy,
  FileCode2,
  FolderOpen,
  Save,
  ShieldCheck,
  Terminal,
  XCircle,
} from 'lucide-react';
import { api } from '../api';

type WizardMode = 'up' | 'server' | 'agent' | 'broker';

interface ConfigWizardProps {
  standalone?: boolean;
}

export const ConfigWizard: React.FC<ConfigWizardProps> = ({ standalone = false }) => {
  const [targetDir, setTargetDir] = useState('');
  const [exists, setExists] = useState(false);
  const [loadedPath, setLoadedPath] = useState('');
  const [mode, setMode] = useState<WizardMode>('up');

  // Common
  const [stdoutLog, setStdoutLog] = useState('logs/stdout.log');
  const [stderrLog, setStderrLog] = useState('logs/stderr.log');

  // TLS
  const [tlsType, setTlsType] = useState<'none' | 'pfx' | 'pem' | 'thumbprint'>('none');
  const [pfxFile, setPfxFile] = useState('');
  const [pfxPassword, setPfxPassword] = useState('');
  const [certFile, setCertFile] = useState('');
  const [keyFile, setKeyFile] = useState('');
  const [thumbprint, setThumbprint] = useState('');
  const [tlsResult, setTlsResult] = useState<{ ok: boolean; message: string; dnsNames?: string[] } | null>(null);
  const [testingTls, setTestingTls] = useState(false);

  // Orchestrator / Server
  const [listen, setListen] = useState('0.0.0.0:5050');
  const [publicUrl, setPublicUrl] = useState('');
  const [dataDir, setDataDir] = useState('./data');
  const [pipelinesDir, setPipelinesDir] = useState('');
  const [workspaceDir, setWorkspaceDir] = useState('');
  const [workers, setWorkers] = useState('4');

  // Agent
  const [agentName, setAgentName] = useState('agent-1');
  const [agentConnectMode, setAgentConnectMode] = useState<'broker' | 'server'>('broker');
  const [agentServer, setAgentServer] = useState('http://localhost:5050');
  const [agentBroker, setAgentBroker] = useState('http://deskci-broker:5060');
  const [agentToken, setAgentToken] = useState('');
  const [agentSlots, setAgentSlots] = useState('2');
  const [agentTags, setAgentTags] = useState('windows,dotnet10');
  const [agentWorkDir, setAgentWorkDir] = useState('_work');
  const [agentMaxCpu, setAgentMaxCpu] = useState('70');
  const [agentMinRam, setAgentMinRam] = useState('2048');

  // Broker
  const [brokerListen, setBrokerListen] = useState('0.0.0.0:5060');
  const [brokerToken, setBrokerToken] = useState('');

  // Windows Service command generator
  const [serviceName, setServiceName] = useState('deskci-orchestrator');
  const [displayName, setDisplayName] = useState('DeskCI Orchestrator');
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [saveMsg, setSaveMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [saving, setSaving] = useState(false);

  const loadDir = useCallback(async (dir: string) => {
    if (!dir.trim()) return;
    setSaveMsg(null);
    try {
      const res = await api.initConfigLoad(dir.trim());
      setTargetDir(res.dir);
      setExists(res.exists);
      setLoadedPath(res.path);
      if (res.exists && res.config) {
        const c = res.config as Record<string, any>;
        if (c.stdoutLog) setStdoutLog(c.stdoutLog);
        if (c.stderrLog) setStderrLog(c.stderrLog);
        if (c.tls?.pfxFile) {
          setTlsType('pfx');
          setPfxFile(c.tls.pfxFile);
          if (c.tls.pfxPassword) setPfxPassword(c.tls.pfxPassword);
        } else if (c.tls?.certFile || c.tls?.keyFile) {
          setTlsType('pem');
          setCertFile(c.tls.certFile || '');
          setKeyFile(c.tls.keyFile || '');
        } else if (c.tls?.thumbprint) {
          setTlsType('thumbprint');
          setThumbprint(c.tls.thumbprint);
        }
        if (c.agent?.name || c.agent?.broker || c.agent?.server) {
          setMode('agent');
          if (c.agent.name) setAgentName(c.agent.name);
          if (c.agent.broker) {
            setAgentConnectMode('broker');
            setAgentBroker(c.agent.broker);
          } else if (c.agent.server) {
            setAgentConnectMode('server');
            setAgentServer(c.agent.server);
          }
          if (c.agent.token) setAgentToken(c.agent.token);
          if (c.agent.slots != null) setAgentSlots(String(c.agent.slots));
          if (Array.isArray(c.agent.tags)) setAgentTags(c.agent.tags.join(','));
          if (c.agent.workDir) setAgentWorkDir(c.agent.workDir);
        } else if (c.broker?.listen || c.broker?.token) {
          setMode('broker');
          if (c.broker.listen) setBrokerListen(c.broker.listen);
          if (c.broker.token) setBrokerToken(c.broker.token);
        } else if (c.server?.listen) {
          setMode('server');
          setListen(c.server.listen);
          if (c.server.publicUrl) setPublicUrl(c.server.publicUrl);
          if (c.server.dataDir) setDataDir(c.server.dataDir);
          if (c.server.pipelinesDir) setPipelinesDir(c.server.pipelinesDir);
          if (c.server.workspaceDir || c.server.workspace) setWorkspaceDir(c.server.workspaceDir || c.server.workspace);
        } else if (c.up?.listen || c.up?.workers != null) {
          setMode('up');
          if (c.up.listen) setListen(c.up.listen);
          if (c.up.publicUrl) setPublicUrl(c.up.publicUrl);
          if (c.up.dataDir) setDataDir(c.up.dataDir);
          if (c.up.pipelinesDir) setPipelinesDir(c.up.pipelinesDir);
          if (c.up.workspaceDir || c.up.workspace) setWorkspaceDir(c.up.workspaceDir || c.up.workspace);
          if (c.up.workers != null) setWorkers(String(c.up.workers));
        }
      }
    } catch (e) {
      setSaveMsg({ ok: false, text: e instanceof Error ? e.message : String(e) });
    }
  }, []);

  useEffect(() => {
    api
      .initConfigDefaults()
      .then((d) => {
        if (d.dir) {
          setTargetDir(d.dir);
          loadDir(d.dir);
        }
      })
      .catch(() => {});
  }, [loadDir]);

  const yamlText = useMemo(() => {
    const q = (s: string) => (s.includes(':') || s.includes('#') || s.includes('\\') || s.includes(' ') ? JSON.stringify(s) : s);
    const lines: string[] = [];
    if (stdoutLog.trim()) lines.push(`stdoutLog: ${q(stdoutLog.trim())}`);
    if (stderrLog.trim()) lines.push(`stderrLog: ${q(stderrLog.trim())}`);

    if (tlsType !== 'none') {
      lines.push('');
      lines.push('tls:');
      if (tlsType === 'pfx') {
        if (pfxFile.trim()) lines.push(`  pfxFile: ${q(pfxFile.trim())}`);
        if (pfxPassword.trim()) lines.push(`  pfxPassword: ${JSON.stringify(pfxPassword)}`);
      } else if (tlsType === 'pem') {
        if (certFile.trim()) lines.push(`  certFile: ${q(certFile.trim())}`);
        if (keyFile.trim()) lines.push(`  keyFile: ${q(keyFile.trim())}`);
      } else if (tlsType === 'thumbprint') {
        if (thumbprint.trim()) lines.push(`  thumbprint: ${JSON.stringify(thumbprint.trim())}`);
      }
    }

    lines.push('');
    if (mode === 'up' || mode === 'server') {
      lines.push(`${mode}:`);
      lines.push(`  listen: ${listen.trim() || '0.0.0.0:5050'}`);
      if (publicUrl.trim()) lines.push(`  publicUrl: ${publicUrl.trim()}`);
      if (dataDir.trim()) lines.push(`  dataDir: ${q(dataDir.trim())}`);
      if (pipelinesDir.trim()) lines.push(`  pipelinesDir: ${q(pipelinesDir.trim())}`);
      if (workspaceDir.trim()) lines.push(`  workspaceDir: ${q(workspaceDir.trim())}`);
      if (mode === 'up') {
        lines.push(`  workers: ${Math.max(0, parseInt(workers || '4', 10) || 4)}`);
      }
    } else if (mode === 'agent') {
      lines.push('agent:');
      lines.push(`  name: ${agentName.trim() || 'agent-1'}`);
      if (agentConnectMode === 'broker') {
        lines.push(`  broker: ${agentBroker.trim()}`);
        if (agentToken.trim()) lines.push(`  token: ${JSON.stringify(agentToken.trim())}`);
      } else {
        lines.push(`  server: ${agentServer.trim()}`);
      }
      lines.push(`  slots: ${Math.max(1, parseInt(agentSlots || '2', 10) || 2)}`);
      const tags = agentTags.split(',').map((t) => t.trim()).filter(Boolean);
      if (tags.length > 0) lines.push(`  tags: [${tags.join(', ')}]`);
      if (agentWorkDir.trim()) lines.push(`  workDir: ${q(agentWorkDir.trim())}`);
      if (agentConnectMode === 'broker') {
        if (agentMaxCpu.trim()) lines.push(`  maxCpu: ${agentMaxCpu.trim()}`);
        if (agentMinRam.trim()) lines.push(`  minFreeRamMb: ${agentMinRam.trim()}`);
      }
    } else if (mode === 'broker') {
      lines.push('broker:');
      lines.push(`  listen: ${brokerListen.trim() || '0.0.0.0:5060'}`);
      if (brokerToken.trim()) lines.push(`  token: ${JSON.stringify(brokerToken.trim())}`);
    }
    return lines.join('\n') + '\n';
  }, [
    stdoutLog, stderrLog, tlsType, pfxFile, pfxPassword, certFile, keyFile, thumbprint,
    mode, listen, publicUrl, dataDir, pipelinesDir, workspaceDir, workers,
    agentName, agentConnectMode, agentServer, agentBroker, agentToken, agentSlots, agentTags, agentWorkDir, agentMaxCpu, agentMinRam,
    brokerListen, brokerToken,
  ]);

  const handleBrowseFolder = async (setter: (v: string) => void, current: string, title: string, reload?: boolean) => {
    try {
      const res = await api.pickFolder(current, title);
      if (!res.cancelled && res.path) {
        setter(res.path);
        if (reload) loadDir(res.path);
      }
    } catch {}
  };

  const handleBrowseFile = async (setter: (v: string) => void, title: string, filter: string) => {
    try {
      const res = await api.pickFile('', title, filter);
      if (!res.cancelled && res.path) setter(res.path);
    } catch {}
  };

  const handleTestTLS = async () => {
    setTestingTls(true);
    setTlsResult(null);
    try {
      const res = await api.initConfigTestTLS({
        baseDir: targetDir,
        pfxFile: tlsType === 'pfx' ? pfxFile : '',
        pfxPassword: tlsType === 'pfx' ? pfxPassword : '',
        certFile: tlsType === 'pem' ? certFile : '',
        keyFile: tlsType === 'pem' ? keyFile : '',
        thumbprint: tlsType === 'thumbprint' ? thumbprint : '',
      });
      setTlsResult(res);
    } catch (e) {
      setTlsResult({ ok: false, message: e instanceof Error ? e.message : String(e) });
    } finally {
      setTestingTls(false);
    }
  };

  const handleSave = async () => {
    if (!targetDir.trim()) return;
    if (exists && !window.confirm(`Overwrite existing ${loadedPath || 'deskci.config.yml'}?`)) {
      return;
    }
    setSaving(true);
    setSaveMsg(null);
    try {
      const res = await api.initConfigSave(targetDir.trim(), yamlText, exists);
      setExists(true);
      setLoadedPath(res.path);
      setSaveMsg({ ok: true, text: `Saved ${res.path}` });
    } catch (e) {
      setSaveMsg({ ok: false, text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSaving(false);
    }
  };

  const svcName = serviceName.trim() || 'deskci-service';
  const svcDisplay = displayName.trim() || svcName;
  const wd = targetDir.trim() || 'C:\\deskci';

  const installCmd =
    mode === 'agent'
      ? `deskci.exe agent service install --service-name "${svcName}" --display-name "${svcDisplay}" --working-dir "${wd}"\ndeskci.exe agent service start --service-name "${svcName}"`
      : `# Run from an Administrator PowerShell window:\ndeskci.exe agent service install --service-name "${svcName}" --display-name "${svcDisplay}" --working-dir "${wd}"\n# Tip: inspect the generated service command:\nsc.exe qc "${svcName}"`;
  const verifyCmd = `sc.exe qc "${svcName}"\nGet-Service "${svcName}"`;
  const uninstallCmd = `deskci.exe agent service stop --service-name "${svcName}"\ndeskci.exe agent service uninstall --service-name "${svcName}"`;

  const copyText = (key: string, text: string) => {
    navigator.clipboard?.writeText(text).catch(() => {});
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(null), 1500);
  };

  const rowStyle: React.CSSProperties = {
    display: 'grid',
    gridTemplateColumns: '170px 1fr auto',
    gap: 8,
    alignItems: 'center',
    marginBottom: 8,
  };

  return (
    <div style={standalone ? { maxWidth: 1020, margin: '24px auto', padding: '0 20px 48px' } : undefined}>
      {standalone && (
        <div style={{ marginBottom: 18 }}>
          <h1 style={{ display: 'flex', alignItems: 'center', gap: 10, margin: '0 0 6px' }}>
            <FileCode2 size={22} /> DeskCI Startup Config Wizard (<code>deskci.config.yml</code>)
          </h1>
          <p className="muted" style={{ margin: 0 }}>
            Choose a startup folder, configure options (including optional HTTPS/TLS certificates), preview &amp; save <code>deskci.config.yml</code>, and copy Windows Service PowerShell commands.
          </p>
        </div>
      )}

      <div className="settings-group" style={{ padding: 16 }}>
        <div style={rowStyle}>
          <label className="small"><strong>Startup Folder</strong></label>
          <input
            type="text"
            className="setting-input"
            value={targetDir}
            placeholder="C:\desk-ci\orchestrator"
            onChange={(e) => setTargetDir(e.target.value)}
            onBlur={() => loadDir(targetDir)}
          />
          <div style={{ display: 'flex', gap: 6 }}>
            <button
              type="button"
              className="btn-ghost small"
              onClick={() => handleBrowseFolder(setTargetDir, targetDir, 'Select startup folder for deskci.config.yml', true)}
            >
              <FolderOpen size={13} /> Browse
            </button>
            <button type="button" className="btn-ghost small" onClick={() => loadDir(targetDir)}>
              Load
            </button>
          </div>
        </div>
        {exists && (
          <div className="muted small" style={{ marginBottom: 10 }}>
            Loaded existing <code>{loadedPath}</code> — saving will ask before overwriting.
          </div>
        )}

        <div style={{ display: 'flex', gap: 6, margin: '10px 0 14px' }}>
          {(
            [
              ['up', 'Orchestrator (up)'],
              ['server', 'Server only'],
              ['agent', 'Build Agent'],
              ['broker', 'Pool Broker'],
            ] as [WizardMode, string][]
          ).map(([m, label]) => (
            <button
              key={m}
              type="button"
              className={`btn-ghost small ${mode === m ? 'active-btn' : ''}`}
              onClick={() => {
                setMode(m);
                if (m === 'agent') {
                  setServiceName('deskci-agent-1');
                  setDisplayName('DeskCI Agent 1');
                } else if (m === 'broker') {
                  setServiceName('deskci-broker');
                  setDisplayName('DeskCI Broker');
                } else {
                  setServiceName('deskci-orchestrator');
                  setDisplayName('DeskCI Orchestrator');
                }
              }}
            >
              {label}
            </button>
          ))}
        </div>

        {(mode === 'up' || mode === 'server') && (
          <>
            <div style={rowStyle}>
              <label className="small">Listen Address</label>
              <input className="setting-input" value={listen} onChange={(e) => setListen(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Public URL</label>
              <input className="setting-input" value={publicUrl} placeholder="https://vm114.corp.local:5050" onChange={(e) => setPublicUrl(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Data Dir</label>
              <input className="setting-input" value={dataDir} onChange={(e) => setDataDir(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFolder(setDataDir, dataDir, 'Select dataDir')}>
                <FolderOpen size={13} />
              </button>
            </div>
            <div style={rowStyle}>
              <label className="small">Pipelines Root</label>
              <input className="setting-input" value={pipelinesDir} placeholder="(optional, defaults to dataDir/pipelines)" onChange={(e) => setPipelinesDir(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFolder(setPipelinesDir, pipelinesDir, 'Select pipelinesDir')}>
                <FolderOpen size={13} />
              </button>
            </div>
            <div style={rowStyle}>
              <label className="small">Workspace Dir</label>
              <input className="setting-input" value={workspaceDir} placeholder="C:\src" onChange={(e) => setWorkspaceDir(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFolder(setWorkspaceDir, workspaceDir, 'Select workspaceDir')}>
                <FolderOpen size={13} />
              </button>
            </div>
            {mode === 'up' && (
              <div style={rowStyle}>
                <label className="small">Local Worker Slots</label>
                <input className="setting-input" value={workers} onChange={(e) => setWorkers(e.target.value)} />
                <span />
              </div>
            )}
          </>
        )}

        {mode === 'agent' && (
          <>
            <div style={rowStyle}>
              <label className="small">Agent Name</label>
              <input className="setting-input" value={agentName} onChange={(e) => setAgentName(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Connect Via</label>
              <div style={{ display: 'flex', gap: 6 }}>
                <button type="button" className={`btn-ghost small ${agentConnectMode === 'broker' ? 'active-btn' : ''}`} onClick={() => setAgentConnectMode('broker')}>Shared Broker</button>
                <button type="button" className={`btn-ghost small ${agentConnectMode === 'server' ? 'active-btn' : ''}`} onClick={() => setAgentConnectMode('server')}>Direct Server</button>
              </div>
              <span />
            </div>
            {agentConnectMode === 'broker' ? (
              <>
                <div style={rowStyle}>
                  <label className="small">Broker URL</label>
                  <input className="setting-input" value={agentBroker} onChange={(e) => setAgentBroker(e.target.value)} />
                  <span />
                </div>
                <div style={rowStyle}>
                  <label className="small">Broker Token</label>
                  <input className="setting-input" type="password" value={agentToken} onChange={(e) => setAgentToken(e.target.value)} />
                  <span />
                </div>
              </>
            ) : (
              <div style={rowStyle}>
                <label className="small">Server URL</label>
                <input className="setting-input" value={agentServer} onChange={(e) => setAgentServer(e.target.value)} />
                <span />
              </div>
            )}
            <div style={rowStyle}>
              <label className="small">Slots</label>
              <input className="setting-input" value={agentSlots} onChange={(e) => setAgentSlots(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Tags (comma-sep)</label>
              <input className="setting-input" value={agentTags} onChange={(e) => setAgentTags(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Work Dir (optional)</label>
              <input className="setting-input" value={agentWorkDir} onChange={(e) => setAgentWorkDir(e.target.value)} />
              <span />
            </div>
          </>
        )}

        {mode === 'broker' && (
          <>
            <div style={rowStyle}>
              <label className="small">Listen Address</label>
              <input className="setting-input" value={brokerListen} onChange={(e) => setBrokerListen(e.target.value)} />
              <span />
            </div>
            <div style={rowStyle}>
              <label className="small">Shared Token</label>
              <input className="setting-input" type="password" value={brokerToken} onChange={(e) => setBrokerToken(e.target.value)} />
              <span />
            </div>
          </>
        )}

        <hr style={{ border: 'none', borderTop: '1px solid var(--border)', margin: '14px 0' }} />

        <div style={rowStyle}>
          <label className="small"><strong>HTTPS / TLS</strong></label>
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
            {(['none', 'pfx', 'pem', 'thumbprint'] as const).map((t) => (
              <button key={t} type="button" className={`btn-ghost small ${tlsType === t ? 'active-btn' : ''}`} onClick={() => { setTlsType(t); setTlsResult(null); }}>
                {t === 'none' ? 'Disabled (HTTP)' : t === 'pfx' ? 'PFX / P12' : t === 'pem' ? 'PEM (.crt/.key)' : 'Windows Thumbprint'}
              </button>
            ))}
          </div>
          {tlsType !== 'none' ? (
            <button type="button" className="btn-ghost small" disabled={testingTls} onClick={handleTestTLS}>
              <ShieldCheck size={13} /> {testingTls ? 'Testing...' : 'Test Cert'}
            </button>
          ) : (
            <span />
          )}
        </div>

        {tlsType === 'pfx' && (
          <>
            <div style={rowStyle}>
              <label className="small">PFX File Path</label>
              <input className="setting-input" value={pfxFile} placeholder="certs/wildcard.pfx" onChange={(e) => setPfxFile(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFile(setPfxFile, 'Select PFX/P12 certificate', 'PFX/P12 (*.pfx;*.p12)|*.pfx;*.p12|All files (*.*)|*.*')}>
                <FolderOpen size={13} /> Browse
              </button>
            </div>
            <div style={rowStyle}>
              <label className="small">PFX Password</label>
              <input className="setting-input" type="password" value={pfxPassword} placeholder="Optional (or DESKCI_TLS_PFX_PASSWORD)" onChange={(e) => setPfxPassword(e.target.value)} />
              <span />
            </div>
          </>
        )}
        {tlsType === 'pem' && (
          <>
            <div style={rowStyle}>
              <label className="small">Cert File (.crt/.pem)</label>
              <input className="setting-input" value={certFile} onChange={(e) => setCertFile(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFile(setCertFile, 'Select PEM certificate', 'PEM (*.crt;*.pem)|*.crt;*.pem|All files (*.*)|*.*')}>
                <FolderOpen size={13} /> Browse
              </button>
            </div>
            <div style={rowStyle}>
              <label className="small">Key File (.key)</label>
              <input className="setting-input" value={keyFile} onChange={(e) => setKeyFile(e.target.value)} />
              <button type="button" className="btn-ghost small" onClick={() => handleBrowseFile(setKeyFile, 'Select private key', 'Key (*.key;*.pem)|*.key;*.pem|All files (*.*)|*.*')}>
                <FolderOpen size={13} /> Browse
              </button>
            </div>
          </>
        )}
        {tlsType === 'thumbprint' && (
          <div style={rowStyle}>
            <label className="small">Cert Thumbprint</label>
            <input className="setting-input" value={thumbprint} placeholder="AB12CD34EF56..." onChange={(e) => setThumbprint(e.target.value)} />
            <span />
          </div>
        )}
        {tlsResult && (
          <div className={`settings-validation ${tlsResult.ok ? 'ok' : 'err'}`} style={{ marginTop: 6, marginBottom: 10, padding: '6px 10px', fontSize: 12 }}>
            {tlsResult.ok ? <CheckCircle2 size={14} /> : <XCircle size={14} />}
            <span>
              {tlsResult.message}
              {tlsResult.dnsNames?.length ? ` • SANs: ${tlsResult.dnsNames.join(', ')}` : ''}
            </span>
          </div>
        )}

        <hr style={{ border: 'none', borderTop: '1px solid var(--border)', margin: '14px 0' }} />

        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
          <strong className="small">Generated <code>deskci.config.yml</code> Preview</strong>
          <button type="button" className="btn-primary small" disabled={saving || !targetDir.trim()} onClick={handleSave}>
            <Save size={13} /> {saving ? 'Saving...' : exists ? 'Overwrite deskci.config.yml' : 'Save deskci.config.yml'}
          </button>
        </div>
        <pre style={{ background: '#0d1117', border: '1px solid var(--border)', borderRadius: 6, padding: 12, fontSize: 12, overflowX: 'auto', margin: 0 }}>
          {yamlText}
        </pre>
        {saveMsg && (
          <div className={`settings-validation ${saveMsg.ok ? 'ok' : 'err'}`} style={{ marginTop: 8, marginBottom: 0, padding: '6px 10px', fontSize: 12 }}>
            {saveMsg.ok ? <CheckCircle2 size={14} /> : <XCircle size={14} />}
            <span>{saveMsg.text}</span>
          </div>
        )}

        <hr style={{ border: 'none', borderTop: '1px solid var(--border)', margin: '16px 0' }} />

        <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 8 }}>
          <Terminal size={15} />
          <strong className="small">Windows Service Commands (Run in Administrator PowerShell)</strong>
        </div>
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8, marginBottom: 10 }}>
          <input className="setting-input" value={serviceName} placeholder="Service name" onChange={(e) => setServiceName(e.target.value)} />
          <input className="setting-input" value={displayName} placeholder="Display name" onChange={(e) => setDisplayName(e.target.value)} />
        </div>

        {(
          [
            ['install', 'Install & Start', installCmd],
            ['verify', 'Verify Service', verifyCmd],
            ['uninstall', 'Stop & Uninstall', uninstallCmd],
          ] as [string, string, string][]
        ).map(([k, label, cmd]) => (
          <div key={k} style={{ marginBottom: 10 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
              <span className="muted small">{label}</span>
              <button type="button" className="btn-ghost small" onClick={() => copyText(k, cmd)}>
                <Copy size={12} /> {copiedKey === k ? 'Copied!' : 'Copy'}
              </button>
            </div>
            <pre style={{ background: '#0d1117', border: '1px solid var(--border)', borderRadius: 6, padding: 10, fontSize: 12, overflowX: 'auto', margin: 0 }}>
              {cmd}
            </pre>
          </div>
        ))}
      </div>
    </div>
  );
};
