import React, { useMemo, useState } from 'react';
import { PlusCircle, Sparkles, X } from 'lucide-react';

interface SnippetAssistantProps {
  availableJobs: string[];
  availableLocks: string[];
  onInsert: (snippet: string) => void;
  onClose: () => void;
}

type SnippetKind = 'cake' | 'pwsh' | 'publish' | 'download' | 'job' | 'stage';

export const SnippetAssistant: React.FC<SnippetAssistantProps> = ({
  availableJobs,
  availableLocks,
  onInsert,
  onClose,
}) => {
  const [kind, setKind] = useState<SnippetKind>('cake');

  // Form states
  const [stepName, setStepName] = useState('Build Target');
  const [cakeMode, setCakeMode] = useState<'sdk-project' | 'sdk-file' | 'classic'>('sdk-project');
  const [cakeProject, setCakeProject] = useState('build/Build.csproj');
  const [cakeConfig, setCakeConfig] = useState('Release');
  const [cakeNoBuild, setCakeNoBuild] = useState(true);
  const [cakeTarget, setCakeTarget] = useState('Build-Domain');
  const [cakeScript, setCakeScript] = useState('build.cake');
  const [cakeExclusive, setCakeExclusive] = useState(true);
  const [cakeArgs, setCakeArgs] = useState('--version=$(Build.BuildNumber)');

  const [pwshScript, setPwshScript] = useState('dotnet build src/MyApp/MyApp.csproj -c Release --no-restore');
  const [condition, setCondition] = useState('');

  const [artName, setArtName] = useState('nupkg');
  const [artPath, setArtPath] = useState('artifacts/nupkg/*.nupkg');

  const [jobId, setJobId] = useState('App_NewService');
  const [jobDeps, setJobDeps] = useState<string[]>([]);
  const [jobLocks, setJobLocks] = useState<string[]>([]);
  const [jobDemands, setJobDemands] = useState('os=windows');

  const [stageId, setStageId] = useState('IntegrationTests');
  const [stageDisplay, setStageDisplay] = useState('Integration Tests');
  const [stageDep, setStageDep] = useState('');

  const snippet = useMemo(() => {
    switch (kind) {
      case 'cake': {
        const lines = [
          `- name: ${stepName || 'Cake Target'}`,
          `  cake:`,
        ];
        if (cakeMode === 'sdk-project') {
          lines.push(`    project: ${cakeProject.trim() || 'build/Build.csproj'}`);
          if (cakeConfig.trim()) lines.push(`    configuration: ${cakeConfig.trim()}`);
          if (cakeNoBuild) lines.push(`    noBuild: true`);
        } else if (cakeMode === 'sdk-file') {
          lines.push(`    script: ${cakeScript.trim() || 'build.cs'}`);
        } else if (cakeScript.trim()) {
          lines.push(`    script: ${cakeScript.trim()}`);
        }
        lines.push(`    target: ${cakeTarget || 'Default'}`);
        if (cakeExclusive) lines.push(`    exclusive: true`);
        if (cakeArgs.trim()) lines.push(`    args: "${cakeArgs.trim()}"`);
        return lines.join('\n');
      }
      case 'pwsh': {
        const lines = [`- name: ${stepName || 'PowerShell Step'}`];
        if (condition.trim()) lines.push(`  condition: "${condition.trim()}"`);
        const bodyLines = (pwshScript || 'Write-Host "Hello"').split('\n');
        if (bodyLines.length === 1) {
          lines.push(`  pwsh: ${bodyLines[0]}`);
        } else {
          lines.push(`  pwsh: |`);
          bodyLines.forEach((l) => lines.push(`    ${l}`));
        }
        return lines.join('\n');
      }
      case 'publish':
        return [
          `- name: Publish ${artName || 'Artifact'}`,
          `  publish:`,
          `    name: ${artName || 'default'}`,
          `    path: "${artPath || 'artifacts/**/*'}"`,
        ].join('\n');
      case 'download':
        return [
          `- name: Download ${artName || 'Artifact'}`,
          `  download:`,
          `    name: ${artName || 'default'}`,
          `    path: "${artPath || 'artifacts/nupkg'}"`,
        ].join('\n');
      case 'job': {
        const lines = [
          `- job: ${jobId || 'New_Job'}`,
          `  displayName: ${jobId || 'New Job'}`,
        ];
        if (jobDeps.length > 0) lines.push(`  dependsOn: [${jobDeps.join(', ')}]`);
        if (jobLocks.length > 0) lines.push(`  locks: [${jobLocks.join(', ')}]`);
        if (jobDemands.trim()) {
          const d = jobDemands.split(',').map((s) => s.trim()).filter(Boolean);
          if (d.length > 0) lines.push(`  demands: [${d.join(', ')}]`);
        }
        lines.push(`  steps:`);
        lines.push(`    - name: Build`);
        lines.push(`      pwsh: Write-Host "Building ${jobId || 'New_Job'} ($(Build.BuildNumber))"`);
        return lines.join('\n');
      }
      case 'stage': {
        const lines = [
          `- stage: ${stageId || 'NewStage'}`,
          `  displayName: ${stageDisplay || stageId || 'New Stage'}`,
        ];
        if (stageDep.trim()) lines.push(`  dependsOn: [${stageDep.trim()}]`);
        lines.push(`  jobs:`);
        lines.push(`    - job: ${stageId || 'NewStage'}_Job`);
        lines.push(`      steps:`);
        lines.push(`        - name: Run`);
        lines.push(`          pwsh: Write-Host "Running ${stageId || 'NewStage'}"`);
        return lines.join('\n');
      }
    }
  }, [
    kind, stepName, cakeMode, cakeProject, cakeConfig, cakeNoBuild, cakeTarget, cakeScript, cakeExclusive, cakeArgs,
    pwshScript, condition, artName, artPath, jobId, jobDeps, jobLocks, jobDemands,
    stageId, stageDisplay, stageDep,
  ]);

  const toggleItem = (list: string[], setList: (v: string[]) => void, item: string) => {
    setList(list.includes(item) ? list.filter((x) => x !== item) : [...list, item]);
  };

  return (
    <div className="assistant-drawer">
      <div className="assistant-head">
        <div className="assistant-title">
          <Sparkles size={15} className="brand-icon" />
          <strong>Step &amp; Block Assistant</strong>
        </div>
        <button className="icon-btn" onClick={onClose} title="Close assistant">
          <X size={16} />
        </button>
      </div>

      <div className="assistant-tabs">
        {(
          [
            ['cake', 'Cake'],
            ['pwsh', 'PowerShell'],
            ['publish', 'Publish'],
            ['download', 'Download'],
            ['job', 'Job'],
            ['stage', 'Stage'],
          ] as [SnippetKind, string][]
        ).map(([k, label]) => (
          <button
            key={k}
            className={`pill ${kind === k ? 'active' : ''}`}
            onClick={() => setKind(k)}
          >
            {label}
          </button>
        ))}
      </div>

      <div className="assistant-body">
        {kind === 'cake' && (
          <>
            <div className="form-field">
              <label>Cake Style</label>
              <select
                value={cakeMode}
                onChange={(e) => {
                  const m = e.target.value as 'sdk-project' | 'sdk-file' | 'classic';
                  setCakeMode(m);
                  if (m === 'sdk-file' && cakeScript === 'build.cake') setCakeScript('build.cs');
                  if (m === 'classic' && cakeScript === 'build.cs') setCakeScript('build.cake');
                }}
              >
                <option value="sdk-project">Cake v6 Cake.Sdk Project (.csproj)</option>
                <option value="sdk-file">Cake v6 File-Based (.cs)</option>
                <option value="classic">Classic Cake Script (.cake)</option>
              </select>
            </div>
            <div className="form-field">
              <label>Step Name</label>
              <input value={stepName} onChange={(e) => setStepName(e.target.value)} />
            </div>
            {cakeMode === 'sdk-project' ? (
              <>
                <div className="form-field">
                  <label>Cake.Sdk Project (.csproj)</label>
                  <input value={cakeProject} onChange={(e) => setCakeProject(e.target.value)} />
                </div>
                <div className="form-field">
                  <label>Runner Configuration (optional)</label>
                  <input value={cakeConfig} onChange={(e) => setCakeConfig(e.target.value)} />
                </div>
                <label className="checkbox-inline">
                  <input
                    type="checkbox"
                    checked={cakeNoBuild}
                    onChange={(e) => setCakeNoBuild(e.target.checked)}
                  />
                  Pass --no-build (pre-build once in Stage 1 to avoid parallel bin/obj locks)
                </label>
              </>
            ) : (
              <div className="form-field">
                <label>{cakeMode === 'sdk-file' ? 'Cake.Sdk File (.cs)' : 'Script File (optional)'}</label>
                <input value={cakeScript} onChange={(e) => setCakeScript(e.target.value)} />
              </div>
            )}
            <div className="form-field">
              <label>Cake Target (--target)</label>
              <input value={cakeTarget} onChange={(e) => setCakeTarget(e.target.value)} />
            </div>
            <label className="checkbox-inline">
              <input
                type="checkbox"
                checked={cakeExclusive}
                onChange={(e) => setCakeExclusive(e.target.checked)}
              />
              Pass --exclusive (DeskCI orchestrates dependencies)
            </label>
            <div className="form-field">
              <label>Extra Arguments</label>
              <input value={cakeArgs} onChange={(e) => setCakeArgs(e.target.value)} />
            </div>
          </>
        )}

        {kind === 'pwsh' && (
          <>
            <div className="form-field">
              <label>Step Name</label>
              <input value={stepName} onChange={(e) => setStepName(e.target.value)} />
            </div>
            <div className="form-field">
              <label>PowerShell Script</label>
              <textarea
                rows={4}
                className="mono-textarea"
                value={pwshScript}
                onChange={(e) => setPwshScript(e.target.value)}
              />
            </div>
            <div className="form-field">
              <label>Condition (optional)</label>
              <input
                placeholder="e.g. always() or ${{ parameters.runTests }}"
                value={condition}
                onChange={(e) => setCondition(e.target.value)}
              />
            </div>
          </>
        )}

        {(kind === 'publish' || kind === 'download') && (
          <>
            <div className="form-field">
              <label>Artifact Name</label>
              <input value={artName} onChange={(e) => setArtName(e.target.value)} />
            </div>
            <div className="form-field">
              <label>{kind === 'publish' ? 'Source Path / Glob' : 'Destination Folder'}</label>
              <input value={artPath} onChange={(e) => setArtPath(e.target.value)} />
            </div>
          </>
        )}

        {kind === 'job' && (
          <>
            <div className="form-field">
              <label>Job ID</label>
              <input value={jobId} onChange={(e) => setJobId(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Depends On ({jobDeps.length} selected)</label>
              <div className="picker-chips">
                {availableJobs.slice(0, 24).map((j) => (
                  <button
                    key={j}
                    type="button"
                    className={`pill ${jobDeps.includes(j) ? 'active' : ''}`}
                    onClick={() => toggleItem(jobDeps, setJobDeps, j)}
                  >
                    {j}
                  </button>
                ))}
              </div>
            </div>
            {availableLocks.length > 0 && (
              <div className="form-field">
                <label>Resource Locks</label>
                <div className="picker-chips">
                  {availableLocks.map((l) => (
                    <button
                      key={l}
                      type="button"
                      className={`pill ${jobLocks.includes(l) ? 'active' : ''}`}
                      onClick={() => toggleItem(jobLocks, setJobLocks, l)}
                    >
                      {l}
                    </button>
                  ))}
                </div>
              </div>
            )}
            <div className="form-field">
              <label>Agent Demands (comma-separated)</label>
              <input
                placeholder="os=windows, tag=vs2022"
                value={jobDemands}
                onChange={(e) => setJobDemands(e.target.value)}
              />
            </div>
          </>
        )}

        {kind === 'stage' && (
          <>
            <div className="form-field">
              <label>Stage ID</label>
              <input value={stageId} onChange={(e) => setStageId(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Display Name</label>
              <input value={stageDisplay} onChange={(e) => setStageDisplay(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Depends On Stage</label>
              <input
                placeholder="e.g. Applications"
                value={stageDep}
                onChange={(e) => setStageDep(e.target.value)}
              />
            </div>
          </>
        )}

        <div className="form-field">
          <label>YAML Preview</label>
          <pre className="snippet-preview">{snippet}</pre>
        </div>

        <button className="btn-primary full-width" onClick={() => onInsert(snippet)}>
          <PlusCircle size={14} /> Insert at Cursor
        </button>
      </div>
    </div>
  );
};
