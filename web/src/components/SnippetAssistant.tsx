import React, { useEffect, useMemo, useState } from 'react';
import { FolderOpen, PlusCircle, RefreshCw, Sparkles, X } from 'lucide-react';
import { api } from '../api';
import { extractNestedSection, type YamlBlock } from '../yamlBlocks';

export interface AssistantContext {
  mode: 'edit' | 'insert-above' | 'insert-below' | 'append-child';
  block: YamlBlock;
  targetKind: 'stage' | 'job' | 'step';
}

interface SnippetAssistantProps {
  yamlText?: string;
  availableJobs: string[];
  availableStages?: string[];
  availableLocks: string[];
  context?: AssistantContext | null;
  onClearContext?: () => void;
  onInsert: (snippet: string) => void;
  onClose: () => void;
}

type SnippetKind =
  | 'wizard'
  | 'dotnet'
  | 'msbuild'
  | 'devenv'
  | 'cake'
  | 'pwsh'
  | 'docker'
  | 'helm'
  | 'kubectl'
  | 'publish'
  | 'download'
  | 'job'
  | 'stage';

const toStringList = (v: unknown): string[] => {
  if (Array.isArray(v)) return v.map((x) => String(x)).filter(Boolean);
  if (typeof v === 'string' && v.trim()) return [v.trim()];
  return [];
};

const toCsv = (v: unknown): string => toStringList(v).join(', ');

const toKvLines = (v: unknown): string => {
  if (!v || typeof v !== 'object' || Array.isArray(v)) return '';
  return Object.entries(v as Record<string, unknown>)
    .map(([k, val]) => `${k}=${String(val ?? '')}`)
    .join('\n');
};

const parseKvLines = (raw: string): Record<string, string> => {
  const out: Record<string, string> = {};
  for (const line of raw.split('\n')) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf('=');
    if (eq > 0) {
      out[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1).trim();
    }
  }
  return out;
};

const quoteIfNeeded = (s: string): string => {
  if (!s) return '""';
  if (/[:#{}[\],&*?|<>!%@`"]/.test(s) || s.startsWith(' ') || s.endsWith(' ')) {
    return `"${s.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`;
  }
  return s;
};

export const SnippetAssistant: React.FC<SnippetAssistantProps> = ({
  yamlText = '',
  availableJobs,
  availableStages = [],
  availableLocks,
  context,
  onClearContext,
  onInsert,
  onClose,
}) => {
  const [kind, setKind] = useState<SnippetKind>('cake');

  // Common step states
  const [stepName, setStepName] = useState('Build Target');
  const [condition, setCondition] = useState('');
  const [stepWorkDir, setStepWorkDir] = useState('');
  const [stepTimeout, setStepTimeout] = useState('');
  const [stepContinueOnError, setStepContinueOnError] = useState(false);

  // Cake states
  const [cakeMode, setCakeMode] = useState<'sdk-project' | 'sdk-file' | 'classic'>('sdk-project');
  const [cakeProject, setCakeProject] = useState('build/Build.csproj');
  const [cakeConfig, setCakeConfig] = useState('Release');
  const [cakeNoBuild, setCakeNoBuild] = useState(true);
  const [cakeTarget, setCakeTarget] = useState('Build-Domain');
  const [cakeScript, setCakeScript] = useState('build.cake');
  const [cakeExclusive, setCakeExclusive] = useState(true);
  const [cakeArgs, setCakeArgs] = useState('--version=$(Build.BuildNumber)');

  // Shell
  const [pwshScript, setPwshScript] = useState('dotnet build src/MyApp/MyApp.csproj -c Release --no-restore');

  // Artifact
  const [artName, setArtName] = useState('nupkg');
  const [artPath, setArtPath] = useState('artifacts/nupkg/*.nupkg');

  // Docker / Helm / Kubectl states
  const [dockerfile, setDockerfile] = useState('src/MyApi/Dockerfile');
  const [dockerContext, setDockerContext] = useState('.');
  const [dockerTag, setDockerTag] = useState('myacr.azurecr.io/myapi:$(Build.BuildNumber)');
  const [dockerWSL, setDockerWSL] = useState('Ubuntu');
  const [dockerPush, setDockerPush] = useState(false);

  const [helmRelease, setHelmRelease] = useState('suite-dev');
  const [helmChart, setHelmChart] = useState('charts/suite');
  const [kubeContext, setKubeContext] = useState('aks-dev');
  const [kubeNamespace, setKubeNamespace] = useState('dev');
  const [helmValues, setHelmValues] = useState('charts/values-dev.yaml');

  const [k8sMode, setK8sMode] = useState<'secret' | 'kustomize' | 'apply'>('secret');
  const [k8sSecretName, setK8sSecretName] = useState('acr-pull-secret');
  const [k8sAcrServer, setK8sAcrServer] = useState('myacr.azurecr.io');
  const [k8sPath, setK8sPath] = useState('deploy/overlays/dev');

  // Dotnet / .sln Wizard / MSBuild / devenv states
  const [slnPath, setSlnPath] = useState('Suite.slnx');
  const [wizardTool, setWizardTool] = useState<'dotnet' | 'msbuild' | 'devenv'>('dotnet');
  const [wizardConfig, setWizardConfig] = useState('Release');
  const [wizRestore, setWizRestore] = useState(true);
  const [wizBuild, setWizBuild] = useState(true);
  const [wizTest, setWizTest] = useState(true);
  const [wizPublish, setWizPublish] = useState(false);
  const [wizOutputDir, setWizOutputDir] = useState('$(DeskCI.ArtifactsDir)');
  const [wizPickerError, setWizPickerError] = useState<string | null>(null);

  const [dotnetCmd, setDotnetCmd] = useState<'restore' | 'build' | 'test' | 'publish' | 'pack'>('build');
  const [dotnetTarget, setDotnetTarget] = useState('src/MyApp/MyApp.csproj');
  const [dotnetConfig, setDotnetConfig] = useState('Release');
  const [dotnetNoRestore, setDotnetNoRestore] = useState(true);
  const [dotnetNoBuild, setDotnetNoBuild] = useState(false);
  const [dotnetOutput, setDotnetOutput] = useState('$(DeskCI.ArtifactsDir)');
  const [dotnetArgs, setDotnetArgs] = useState('');

  const [msbuildProject, setMsbuildProject] = useState('legacy/LegacySuite.sln');
  const [msbuildTargets, setMsbuildTargets] = useState('Restore, Build');
  const [msbuildConfig, setMsbuildConfig] = useState('Release');
  const [msbuildPlatform, setMsbuildPlatform] = useState('Any CPU');
  const [msbuildPath, setMsbuildPath] = useState('');
  const [msbuildProps, setMsbuildProps] = useState('');
  const [msbuildArgs, setMsbuildArgs] = useState('-m');

  const [devenvSolution, setDevenvSolution] = useState('legacy/LegacyApp.sln');
  const [devenvAction, setDevenvAction] = useState<'build' | 'rebuild' | 'clean' | 'deploy'>('build');
  const [devenvConfig, setDevenvConfig] = useState('Release|Any CPU');
  const [devenvProject, setDevenvProject] = useState('');
  const [devenvOut, setDevenvOut] = useState('');
  const [devenvPath, setDevenvPath] = useState('');

  // Job states (all documented properties)
  const [jobId, setJobId] = useState('App_NewService');
  const [jobDisplayName, setJobDisplayName] = useState('');
  const [jobDeps, setJobDeps] = useState<string[]>([]);
  const [jobLocks, setJobLocks] = useState<string[]>([]);
  const [jobDemands, setJobDemands] = useState('os=windows');
  const [jobSources, setJobSources] = useState<'local' | 'pre-synced' | 'sync'>('local');
  const [jobSyncPaths, setJobSyncPaths] = useState('');
  const [jobInputs, setJobInputs] = useState('');
  const [jobWorkDir, setJobWorkDir] = useState('');
  const [jobTimeout, setJobTimeout] = useState('');
  const [jobCondition, setJobCondition] = useState('');
  const [jobContinueOnError, setJobContinueOnError] = useState(false);
  const [jobVars, setJobVars] = useState('');

  // Stage states (all documented properties)
  const [stageId, setStageId] = useState('IntegrationTests');
  const [stageDisplay, setStageDisplay] = useState('Integration Tests');
  const [stageDeps, setStageDeps] = useState<string[]>([]);
  const [stageCondition, setStageCondition] = useState('');
  const [stageVars, setStageVars] = useState('');

  // Hydrate form when user clicks "Settings" / "Insert above" / "Insert below" / "+ Step" / "+ Job"
  useEffect(() => {
    if (!context) return;

    if (context.mode !== 'edit') {
      if (context.targetKind === 'stage') setKind('stage');
      else if (context.targetKind === 'job') setKind('job');
      else if (kind === 'job' || kind === 'stage') setKind('dotnet');
      return;
    }

    const d = context.block.data;
    if (context.block.kind === 'stage') {
      setKind('stage');
      setStageId(String(d.stage ?? ''));
      setStageDisplay(String(d.displayName ?? ''));
      setStageDeps(toStringList(d.dependsOn));
      setStageCondition(String(d.condition ?? ''));
      setStageVars(toKvLines(d.variables));
      return;
    }

    if (context.block.kind === 'job') {
      setKind('job');
      setJobId(String(d.job ?? ''));
      setJobDisplayName(String(d.displayName ?? ''));
      setJobDeps(toStringList(d.dependsOn));
      setJobLocks(toStringList(d.locks));
      setJobDemands(toCsv(d.demands));
      const srcMode = String(d.sources ?? 'local').toLowerCase();
      setJobSources(srcMode === 'pre-synced' || srcMode === 'sync' ? srcMode : 'local');
      setJobSyncPaths(toCsv(d.syncPaths));
      setJobInputs(toCsv(d.inputs));
      setJobWorkDir(String(d.workingDirectory ?? ''));
      setJobTimeout(d.timeoutMinutes != null ? String(d.timeoutMinutes) : '');
      setJobCondition(String(d.condition ?? ''));
      setJobContinueOnError(Boolean(d.continueOnError));
      setJobVars(toKvLines(d.variables));
      return;
    }

    // Step hydration
    setStepName(String(d.name ?? ''));
    setCondition(String(d.condition ?? ''));
    setStepWorkDir(String(d.workingDirectory ?? ''));
    setStepTimeout(d.timeoutMinutes != null ? String(d.timeoutMinutes) : '');
    setStepContinueOnError(Boolean(d.continueOnError));

    if (d.cake && typeof d.cake === 'object') {
      const c = d.cake as Record<string, unknown>;
      setKind('cake');
      if (c.project) {
        setCakeMode('sdk-project');
        setCakeProject(String(c.project));
        setCakeConfig(String(c.configuration ?? ''));
        setCakeNoBuild(Boolean(c.noBuild));
      } else if (typeof c.script === 'string' && c.script.toLowerCase().endsWith('.cs')) {
        setCakeMode('sdk-file');
        setCakeScript(c.script);
      } else {
        setCakeMode('classic');
        setCakeScript(String(c.script ?? 'build.cake'));
      }
      setCakeTarget(String(c.target ?? 'Default'));
      setCakeExclusive(Boolean(c.exclusive));
      setCakeArgs(String(c.args ?? ''));
    } else if (d.msbuild && typeof d.msbuild === 'object') {
      const m = d.msbuild as Record<string, unknown>;
      setKind('msbuild');
      setMsbuildProject(String(m.project ?? ''));
      setMsbuildTargets(toCsv(m.targets));
      setMsbuildConfig(String(m.configuration ?? ''));
      setMsbuildPlatform(String(m.platform ?? ''));
      setMsbuildPath(String(m.msbuildPath ?? ''));
      setMsbuildProps(toKvLines(m.properties));
      setMsbuildArgs(String(m.args ?? ''));
    } else if (d.devenv && typeof d.devenv === 'object') {
      const dv = d.devenv as Record<string, unknown>;
      setKind('devenv');
      setDevenvSolution(String(dv.solution ?? ''));
      const act = String(dv.action ?? 'build').toLowerCase();
      setDevenvAction(
        act === 'rebuild' || act === 'clean' || act === 'deploy' ? act : 'build'
      );
      setDevenvConfig(String(dv.configuration ?? ''));
      setDevenvProject(String(dv.project ?? ''));
      setDevenvOut(String(dv.out ?? ''));
      setDevenvPath(String(dv.devenvPath ?? ''));
    } else if (d.docker && typeof d.docker === 'object') {
      const dk = d.docker as Record<string, unknown>;
      setKind('docker');
      setDockerfile(String(dk.dockerfile ?? ''));
      setDockerContext(String(dk.context ?? '.'));
      setDockerTag(toStringList(dk.tags)[0] ?? '');
      setDockerWSL(String(dk.wslDistro ?? ''));
      setDockerPush(Boolean(dk.push));
    } else if (d.helm && typeof d.helm === 'object') {
      const h = d.helm as Record<string, unknown>;
      setKind('helm');
      setHelmRelease(String(h.release ?? ''));
      setHelmChart(String(h.chart ?? ''));
      setKubeContext(String(h.kubeContext ?? ''));
      setKubeNamespace(String(h.namespace ?? ''));
      setHelmValues(toStringList(h.valuesFiles)[0] ?? '');
    } else if (d.kubectl && typeof d.kubectl === 'object') {
      const k = d.kubectl as Record<string, unknown>;
      setKind('kubectl');
      setKubeContext(String(k.kubeContext ?? ''));
      setKubeNamespace(String(k.namespace ?? ''));
      if (k.secret && typeof k.secret === 'object') {
        const s = k.secret as Record<string, unknown>;
        setK8sMode('secret');
        setK8sSecretName(String(s.name ?? ''));
        setK8sAcrServer(String(s.server ?? ''));
      } else if (k.kustomize) {
        setK8sMode('kustomize');
        setK8sPath(String(k.kustomize));
      } else {
        setK8sMode('apply');
        setK8sPath(toStringList(k.files)[0] ?? '');
      }
    } else if (d.publish && typeof d.publish === 'object') {
      const a = d.publish as Record<string, unknown>;
      setKind('publish');
      setArtName(String(a.name ?? 'default'));
      setArtPath(String(a.path ?? ''));
    } else if (d.download && typeof d.download === 'object') {
      const a = d.download as Record<string, unknown>;
      setKind('download');
      setArtName(String(a.name ?? 'default'));
      setArtPath(String(a.path ?? ''));
    } else {
      setKind('pwsh');
      setPwshScript(String(d.pwsh ?? d.powershell ?? d.bash ?? d.cmd ?? d.script ?? ''));
    }
  }, [context]);

  const pickPath = async (title: string, filter: string, current: string, onSelect: (p: string) => void) => {
    setWizPickerError(null);
    try {
      const res = await api.pickFile(title, filter, current);
      if (res.path) onSelect(res.path);
    } catch (e) {
      setWizPickerError(e instanceof Error ? e.message : String(e));
    }
  };

  const appendCommonStepLines = (lines: string[]) => {
    if (condition.trim()) lines.push(`  condition: "${condition.trim()}"`);
    if (stepWorkDir.trim()) lines.push(`  workingDirectory: ${quoteIfNeeded(stepWorkDir.trim())}`);
    if (stepTimeout.trim() && Number(stepTimeout) > 0) lines.push(`  timeoutMinutes: ${Number(stepTimeout)}`);
    if (stepContinueOnError) lines.push(`  continueOnError: true`);
  };

  const snippet = useMemo(() => {
    switch (kind) {
      case 'wizard': {
        const target = (slnPath.trim() || 'Suite.slnx').replace(/\\/g, '/');
        const cfg = wizardConfig.trim() || 'Release';
        const outDir = wizOutputDir.trim() || '$(DeskCI.ArtifactsDir)';
        const blocks: string[] = [];

        if (wizardTool === 'dotnet') {
          if (wizRestore) {
            blocks.push([`- name: Restore Solution`, `  pwsh: dotnet restore "${target}"`].join('\n'));
          }
          if (wizBuild) {
            const noRest = wizRestore ? ' --no-restore' : '';
            blocks.push([`- name: Build Solution`, `  pwsh: dotnet build "${target}" -c ${cfg}${noRest}`].join('\n'));
          }
          if (wizTest) {
            const noBld = wizBuild ? ' --no-build' : '';
            blocks.push([`- name: Test Solution`, `  pwsh: dotnet test "${target}" -c ${cfg}${noBld}`].join('\n'));
          }
          if (wizPublish) {
            const noBld = wizBuild ? ' --no-build' : '';
            blocks.push(
              [`- name: Publish Solution`, `  pwsh: dotnet publish "${target}" -c ${cfg}${noBld} -o "${outDir}"`].join('\n')
            );
          }
        } else if (wizardTool === 'msbuild') {
          const targets: string[] = [];
          if (wizRestore) targets.push('Restore');
          if (wizBuild) targets.push('Build');
          if (targets.length === 0) targets.push('Build');
          const lines = [
            `- name: MSBuild (${targets.join(', ')})`,
            `  msbuild:`,
            `    project: "${target}"`,
            `    targets: [${targets.join(', ')}]`,
            `    configuration: "${cfg}"`,
          ];
          if (msbuildPath.trim()) lines.push(`    msbuildPath: "${msbuildPath.trim()}"`);
          blocks.push(lines.join('\n'));
          if (wizTest) {
            blocks.push([`- name: Test Solution`, `  pwsh: dotnet test "${target}" -c ${cfg} --no-build`].join('\n'));
          }
          if (wizPublish) {
            blocks.push(
              [
                `- name: Publish Solution`,
                `  msbuild:`,
                `    project: "${target}"`,
                `    targets: [Publish]`,
                `    configuration: "${cfg}"`,
                `    properties:`,
                `      PublishDir: "${outDir}"`,
                ...(msbuildPath.trim() ? [`    msbuildPath: "${msbuildPath.trim()}"`] : []),
              ].join('\n')
            );
          }
        } else {
          const lines = [
            `- name: Build with Visual Studio (devenv)`,
            `  devenv:`,
            `    solution: "${target}"`,
            `    action: ${devenvAction}`,
            `    configuration: "${cfg}"`,
          ];
          if (devenvPath.trim()) lines.push(`    devenvPath: "${devenvPath.trim()}"`);
          blocks.push(lines.join('\n'));
        }
        return blocks.length > 0 ? blocks.join('\n\n') : '# Select at least one step above';
      }
      case 'dotnet': {
        const tgt = dotnetTarget.trim() || 'src/MyApp/MyApp.csproj';
        const cfg = dotnetConfig.trim() || 'Release';
        const parts = [`dotnet ${dotnetCmd} "${tgt}"`];
        if (dotnetCmd !== 'restore') parts.push(`-c ${cfg}`);
        if (dotnetNoRestore && dotnetCmd !== 'restore') parts.push('--no-restore');
        if (dotnetNoBuild && (dotnetCmd === 'test' || dotnetCmd === 'publish' || dotnetCmd === 'pack')) {
          parts.push('--no-build');
        }
        if ((dotnetCmd === 'publish' || dotnetCmd === 'pack') && dotnetOutput.trim()) {
          parts.push(`-o "${dotnetOutput.trim()}"`);
        }
        if (dotnetArgs.trim()) parts.push(dotnetArgs.trim());
        const lines = [`- name: ${stepName || `dotnet ${dotnetCmd}`}`];
        appendCommonStepLines(lines);
        lines.push(`  pwsh: ${parts.join(' ')}`);
        return lines.join('\n');
      }
      case 'msbuild': {
        const lines = [`- name: ${stepName || 'MSBuild'}`];
        appendCommonStepLines(lines);
        lines.push(`  msbuild:`);
        lines.push(`    project: "${msbuildProject.trim() || 'Suite.sln'}"`);
        const tlist = msbuildTargets.split(',').map((s) => s.trim()).filter(Boolean);
        if (tlist.length > 0) lines.push(`    targets: [${tlist.join(', ')}]`);
        if (msbuildConfig.trim()) lines.push(`    configuration: "${msbuildConfig.trim()}"`);
        if (msbuildPlatform.trim()) lines.push(`    platform: "${msbuildPlatform.trim()}"`);
        const props = parseKvLines(msbuildProps);
        if (Object.keys(props).length > 0) {
          lines.push(`    properties:`);
          for (const [k, v] of Object.entries(props)) lines.push(`      ${k}: "${v}"`);
        }
        if (msbuildPath.trim()) lines.push(`    msbuildPath: "${msbuildPath.trim()}"`);
        if (msbuildArgs.trim()) lines.push(`    args: "${msbuildArgs.trim()}"`);
        return lines.join('\n');
      }
      case 'devenv': {
        const lines = [`- name: ${stepName || 'Visual Studio Build'}`];
        appendCommonStepLines(lines);
        lines.push(`  devenv:`);
        lines.push(`    solution: "${devenvSolution.trim() || 'Legacy.sln'}"`);
        lines.push(`    action: ${devenvAction}`);
        if (devenvConfig.trim()) lines.push(`    configuration: "${devenvConfig.trim()}"`);
        if (devenvProject.trim()) lines.push(`    project: "${devenvProject.trim()}"`);
        if (devenvOut.trim()) lines.push(`    out: "${devenvOut.trim()}"`);
        if (devenvPath.trim()) lines.push(`    devenvPath: "${devenvPath.trim()}"`);
        return lines.join('\n');
      }
      case 'cake': {
        const lines = [`- name: ${stepName || 'Cake Target'}`];
        appendCommonStepLines(lines);
        lines.push(`  cake:`);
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
        appendCommonStepLines(lines);
        const bodyLines = (pwshScript || 'Write-Host "Hello"').split('\n');
        if (bodyLines.length === 1) {
          lines.push(`  pwsh: ${bodyLines[0]}`);
        } else {
          lines.push(`  pwsh: |`);
          bodyLines.forEach((l) => lines.push(`    ${l}`));
        }
        return lines.join('\n');
      }
      case 'docker': {
        const lines = [`- name: ${stepName || 'Build Container Image'}`];
        appendCommonStepLines(lines);
        lines.push(`  docker:`);
        lines.push(`    dockerfile: ${dockerfile || 'Dockerfile'}`);
        lines.push(`    context: ${dockerContext || '.'}`);
        lines.push(`    tags: ["${dockerTag || 'myacr.azurecr.io/app:$(Build.BuildNumber)'}"]`);
        if (dockerWSL.trim()) lines.push(`    wslDistro: ${dockerWSL.trim()}`);
        if (dockerPush) lines.push(`    push: true`);
        return lines.join('\n');
      }
      case 'helm': {
        const lines = [`- name: ${stepName || 'Deploy Helm Chart'}`];
        appendCommonStepLines(lines);
        lines.push(`  helm:`);
        lines.push(`    action: upgrade`);
        lines.push(`    release: ${helmRelease || 'my-release'}`);
        lines.push(`    chart: ${helmChart || 'charts/suite'}`);
        if (kubeContext.trim()) lines.push(`    kubeContext: ${kubeContext.trim()}`);
        if (kubeNamespace.trim()) {
          lines.push(`    namespace: ${kubeNamespace.trim()}`);
          lines.push(`    createNamespace: true`);
        }
        if (helmValues.trim()) lines.push(`    valuesFiles: ["${helmValues.trim()}"]`);
        lines.push(`    set:`);
        lines.push(`      image.tag: "$(Build.BuildNumber)"`);
        lines.push(`    wait: true`);
        return lines.join('\n');
      }
      case 'kubectl': {
        const lines = [`- name: ${stepName || 'kubectl Step'}`];
        appendCommonStepLines(lines);
        lines.push(`  kubectl:`);
        if (kubeContext.trim()) lines.push(`    kubeContext: ${kubeContext.trim()}`);
        if (kubeNamespace.trim()) lines.push(`    namespace: ${kubeNamespace.trim()}`);
        if (k8sMode === 'secret') {
          lines.push(`    secret:`);
          lines.push(`      name: ${k8sSecretName || 'acr-pull-secret'}`);
          lines.push(`      type: docker-registry`);
          lines.push(`      server: ${k8sAcrServer || 'myacr.azurecr.io'}`);
          lines.push(`      username: "$(ACR_USER)"`);
          lines.push(`      password: "$(ACR_PASSWORD)"`);
        } else if (k8sMode === 'kustomize') {
          lines.push(`    kustomize: ${k8sPath || 'deploy/overlays/dev'}`);
        } else {
          lines.push(`    files: ["${k8sPath || 'deploy/manifest.yaml'}"]`);
        }
        return lines.join('\n');
      }
      case 'publish': {
        const lines = [`- name: ${stepName || `Publish ${artName || 'Artifact'}`}`];
        appendCommonStepLines(lines);
        lines.push(`  publish:`);
        lines.push(`    name: ${artName || 'default'}`);
        lines.push(`    path: "${artPath || 'artifacts/**/*'}"`);
        return lines.join('\n');
      }
      case 'download': {
        const lines = [`- name: ${stepName || `Download ${artName || 'Artifact'}`}`];
        appendCommonStepLines(lines);
        lines.push(`  download:`);
        lines.push(`    name: ${artName || 'default'}`);
        lines.push(`    path: "${artPath || 'artifacts/nupkg'}"`);
        return lines.join('\n');
      }
      case 'job': {
        const lines = [`- job: ${jobId.trim() || 'New_Job'}`];
        if (jobDisplayName.trim()) lines.push(`  displayName: ${quoteIfNeeded(jobDisplayName.trim())}`);
        if (jobDeps.length > 0) lines.push(`  dependsOn: [${jobDeps.join(', ')}]`);
        if (jobLocks.length > 0) lines.push(`  locks: [${jobLocks.join(', ')}]`);
        if (jobDemands.trim()) {
          const d = jobDemands.split(',').map((s) => s.trim()).filter(Boolean);
          if (d.length > 0) lines.push(`  demands: [${d.join(', ')}]`);
        }
        if (jobSources !== 'local') {
          lines.push(`  sources: ${jobSources}`);
          if (jobSources === 'sync' && jobSyncPaths.trim()) {
            const sp = jobSyncPaths.split(',').map((s) => s.trim()).filter(Boolean);
            if (sp.length > 0) lines.push(`  syncPaths: [${sp.map((x) => `"${x}"`).join(', ')}]`);
          }
        }
        if (jobInputs.trim()) {
          const inp = jobInputs.split(',').map((s) => s.trim()).filter(Boolean);
          if (inp.length > 0) lines.push(`  inputs: [${inp.map((x) => `"${x}"`).join(', ')}]`);
        }
        if (jobCondition.trim()) lines.push(`  condition: "${jobCondition.trim()}"`);
        if (jobWorkDir.trim()) lines.push(`  workingDirectory: ${quoteIfNeeded(jobWorkDir.trim())}`);
        if (jobTimeout.trim() && Number(jobTimeout) > 0) lines.push(`  timeoutMinutes: ${Number(jobTimeout)}`);
        if (jobContinueOnError) lines.push(`  continueOnError: true`);
        const vars = parseKvLines(jobVars);
        if (Object.keys(vars).length > 0) {
          lines.push(`  variables:`);
          for (const [k, v] of Object.entries(vars)) lines.push(`    ${k}: "${v}"`);
        }
        // When editing an existing job, keep its existing steps intact!
        if (context?.mode === 'edit' && context.block.kind === 'job') {
          const stepsText = extractSubSection(context.block, 'steps');
          if (stepsText) {
            lines.push(stepsText);
          } else {
            lines.push(`  steps:`);
            lines.push(`    - name: Build`);
            lines.push(`      pwsh: Write-Host "Building ${jobId || 'New_Job'}"`);
          }
        } else {
          lines.push(`  steps:`);
          lines.push(`    - name: Build`);
          lines.push(`      pwsh: Write-Host "Building ${jobId || 'New_Job'} ($(Build.BuildNumber))"`);
        }
        return lines.join('\n');
      }
      case 'stage': {
        const lines = [`- stage: ${stageId.trim() || 'NewStage'}`];
        if (stageDisplay.trim()) lines.push(`  displayName: ${quoteIfNeeded(stageDisplay.trim())}`);
        if (stageDeps.length > 0) lines.push(`  dependsOn: [${stageDeps.join(', ')}]`);
        if (stageCondition.trim()) lines.push(`  condition: "${stageCondition.trim()}"`);
        const vars = parseKvLines(stageVars);
        if (Object.keys(vars).length > 0) {
          lines.push(`  variables:`);
          for (const [k, v] of Object.entries(vars)) lines.push(`    ${k}: "${v}"`);
        }
        if (context?.mode === 'edit' && context.block.kind === 'stage') {
          const jobsText = extractSubSection(context.block, 'jobs');
          if (jobsText) {
            lines.push(jobsText);
          } else {
            lines.push(`  jobs: []`);
          }
        } else {
          lines.push(`  jobs:`);
          lines.push(`    - job: ${stageId.trim() || 'NewStage'}_Job`);
          lines.push(`      steps:`);
          lines.push(`        - name: Run`);
          lines.push(`          pwsh: Write-Host "Running ${stageId.trim() || 'NewStage'}"`);
        }
        return lines.join('\n');
      }
    }
  }, [
    kind, stepName, condition, stepWorkDir, stepTimeout, stepContinueOnError,
    slnPath, wizardTool, wizardConfig, wizRestore, wizBuild, wizTest, wizPublish, wizOutputDir,
    dotnetCmd, dotnetTarget, dotnetConfig, dotnetNoRestore, dotnetNoBuild, dotnetOutput, dotnetArgs,
    msbuildProject, msbuildTargets, msbuildConfig, msbuildPlatform, msbuildPath, msbuildProps, msbuildArgs,
    devenvSolution, devenvAction, devenvConfig, devenvProject, devenvOut, devenvPath,
    cakeMode, cakeProject, cakeConfig, cakeNoBuild, cakeTarget, cakeScript, cakeExclusive, cakeArgs,
    pwshScript, dockerfile, dockerContext, dockerTag, dockerWSL, dockerPush,
    helmRelease, helmChart, kubeContext, kubeNamespace, helmValues,
    k8sMode, k8sSecretName, k8sAcrServer, k8sPath,
    artName, artPath,
    jobId, jobDisplayName, jobDeps, jobLocks, jobDemands, jobSources, jobSyncPaths, jobInputs, jobWorkDir, jobTimeout, jobCondition, jobContinueOnError, jobVars,
    stageId, stageDisplay, stageDeps, stageCondition, stageVars,
    context,
  ]);

  // Preserve nested `steps:` or `jobs:` verbatim when editing a job/stage header via the assistant
  function extractSubSection(block: YamlBlock, key: 'steps' | 'jobs'): string {
    if (!yamlText) return '';
    return extractNestedSection(yamlText, block, key);
  }

  const toggleItem = (list: string[], setList: (v: string[]) => void, item: string) => {
    setList(list.includes(item) ? list.filter((x) => x !== item) : [...list, item]);
  };

  const isStepTab = kind !== 'job' && kind !== 'stage';

  const contextLabel = context
    ? context.mode === 'edit'
      ? `Editing ${context.block.kind}: ${context.block.label}`
      : context.mode === 'insert-above'
        ? `Insert ${context.targetKind} above: ${context.block.label}`
        : context.mode === 'insert-below'
          ? `Insert ${context.targetKind} below: ${context.block.label}`
          : `Add ${context.targetKind} inside: ${context.block.label}`
    : null;

  const submitLabel = context
    ? context.mode === 'edit'
      ? `Update ${context.block.kind[0].toUpperCase() + context.block.kind.slice(1)} in YAML`
      : context.mode === 'insert-above'
        ? `Insert Above`
        : context.mode === 'insert-below'
          ? `Insert Below`
          : `Add to ${context.block.label}`
    : 'Insert at Cursor';

  return (
    <div className="assistant-drawer">
      <div className="assistant-head">
        <div className="assistant-title">
          <Sparkles size={15} className="brand-icon" />
          <strong>YAML Assistant</strong>
        </div>
        <button className="icon-btn" onClick={onClose} title="Close assistant">
          <X size={16} />
        </button>
      </div>

      {contextLabel && (
        <div className={`assistant-context-banner mode-${context?.mode}`}>
          <span title={contextLabel}>{contextLabel}</span>
          {onClearContext && (
            <button type="button" className="link-btn" onClick={onClearContext}>
              Clear
            </button>
          )}
        </div>
      )}

      <div className="assistant-tabs">
        {(
          [
            ['wizard', '.sln Wizard'],
            ['dotnet', 'dotnet'],
            ['msbuild', 'MSBuild'],
            ['devenv', 'devenv'],
            ['cake', 'Cake'],
            ['pwsh', 'PowerShell'],
            ['docker', 'Docker'],
            ['helm', 'Helm'],
            ['kubectl', 'kubectl'],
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
        {wizPickerError && (
          <div className="alert-banner alert-error" style={{ marginBottom: 8 }}>
            {wizPickerError}
          </div>
        )}

        {kind === 'wizard' && (
          <>
            <div className="form-field">
              <label>Solution / Project (.sln, .slnx, .csproj, .vbproj)</label>
              <div className="path-input-row">
                <input value={slnPath} onChange={(e) => setSlnPath(e.target.value)} />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() =>
                    pickPath(
                      'Select Solution or Project',
                      'Solutions (*.sln;*.slnx)|*.sln;*.slnx|Projects (*.csproj;*.vbproj)|*.csproj;*.vbproj|All files (*.*)|*.*',
                      slnPath,
                      setSlnPath
                    )
                  }
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
            <div className="form-field">
              <label>Toolchain</label>
              <select
                value={wizardTool}
                onChange={(e) => setWizardTool(e.target.value as 'dotnet' | 'msbuild' | 'devenv')}
              >
                <option value="dotnet">dotnet CLI (modern .NET / SDK-style)</option>
                <option value="msbuild">MSBuild (step-level exe override)</option>
                <option value="devenv">Visual Studio devenv.exe (legacy .NET Framework)</option>
              </select>
            </div>
            <div className="form-field">
              <label>Configuration</label>
              <input value={wizardConfig} onChange={(e) => setWizardConfig(e.target.value)} placeholder="Release or Release|Any CPU" />
            </div>
            {wizardTool !== 'devenv' && (
              <>
                <div className="form-field">
                  <label>Steps to Generate</label>
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10 }}>
                    <label className="checkbox-inline"><input type="checkbox" checked={wizRestore} onChange={(e) => setWizRestore(e.target.checked)} /> Restore</label>
                    <label className="checkbox-inline"><input type="checkbox" checked={wizBuild} onChange={(e) => setWizBuild(e.target.checked)} /> Build</label>
                    <label className="checkbox-inline"><input type="checkbox" checked={wizTest} onChange={(e) => setWizTest(e.target.checked)} /> Test</label>
                    <label className="checkbox-inline"><input type="checkbox" checked={wizPublish} onChange={(e) => setWizPublish(e.target.checked)} /> Publish</label>
                  </div>
                </div>
                {wizPublish && (
                  <div className="form-field">
                    <label>Publish Output Folder</label>
                    <input value={wizOutputDir} onChange={(e) => setWizOutputDir(e.target.value)} />
                  </div>
                )}
              </>
            )}
          </>
        )}

        {kind === 'dotnet' && (
          <>
            <div className="form-field">
              <label>Command</label>
              <select value={dotnetCmd} onChange={(e) => setDotnetCmd(e.target.value as 'restore' | 'build' | 'test' | 'publish' | 'pack')}>
                <option value="restore">dotnet restore</option>
                <option value="build">dotnet build</option>
                <option value="test">dotnet test</option>
                <option value="publish">dotnet publish</option>
                <option value="pack">dotnet pack</option>
              </select>
            </div>
            <div className="form-field">
              <label>Step Name</label>
              <input value={stepName} onChange={(e) => setStepName(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Target (.sln, .slnx, .csproj)</label>
              <div className="path-input-row">
                <input value={dotnetTarget} onChange={(e) => setDotnetTarget(e.target.value)} />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() =>
                    pickPath(
                      'Select Solution or Project',
                      'Solutions & Projects (*.sln;*.slnx;*.csproj;*.vbproj)|*.sln;*.slnx;*.csproj;*.vbproj|All files (*.*)|*.*',
                      dotnetTarget,
                      setDotnetTarget
                    )
                  }
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
            {dotnetCmd !== 'restore' && (
              <div className="form-field">
                <label>Configuration</label>
                <input value={dotnetConfig} onChange={(e) => setDotnetConfig(e.target.value)} />
              </div>
            )}
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10 }}>
              {dotnetCmd !== 'restore' && (
                <label className="checkbox-inline"><input type="checkbox" checked={dotnetNoRestore} onChange={(e) => setDotnetNoRestore(e.target.checked)} /> --no-restore</label>
              )}
              {(dotnetCmd === 'test' || dotnetCmd === 'publish' || dotnetCmd === 'pack') && (
                <label className="checkbox-inline"><input type="checkbox" checked={dotnetNoBuild} onChange={(e) => setDotnetNoBuild(e.target.checked)} /> --no-build</label>
              )}
            </div>
            {(dotnetCmd === 'publish' || dotnetCmd === 'pack') && (
              <div className="form-field">
                <label>Output Folder (-o)</label>
                <input value={dotnetOutput} onChange={(e) => setDotnetOutput(e.target.value)} />
              </div>
            )}
            <div className="form-field">
              <label>Extra Arguments (optional)</label>
              <input value={dotnetArgs} onChange={(e) => setDotnetArgs(e.target.value)} />
            </div>
          </>
        )}

        {kind === 'msbuild' && (
          <>
            <div className="form-field">
              <label>Step Name</label>
              <input value={stepName} onChange={(e) => setStepName(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Project / Solution / MSBuild Script</label>
              <div className="path-input-row">
                <input value={msbuildProject} onChange={(e) => setMsbuildProject(e.target.value)} />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() =>
                    pickPath(
                      'Select Solution, Project, or MSBuild Script',
                      'MSBuild files (*.sln;*.slnx;*.csproj;*.vbproj;*.msbuildproj;*.proj;*.targets)|*.sln;*.slnx;*.csproj;*.vbproj;*.msbuildproj;*.proj;*.targets|All files (*.*)|*.*',
                      msbuildProject,
                      setMsbuildProject
                    )
                  }
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
            <div className="form-field">
              <label>Targets (comma-separated, optional)</label>
              <input value={msbuildTargets} onChange={(e) => setMsbuildTargets(e.target.value)} placeholder="Restore, Build" />
            </div>
            <div className="form-field">
              <label>Configuration</label>
              <input value={msbuildConfig} onChange={(e) => setMsbuildConfig(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Platform (optional)</label>
              <input value={msbuildPlatform} onChange={(e) => setMsbuildPlatform(e.target.value)} placeholder="Any CPU" />
            </div>
            <div className="form-field">
              <label>MSBuild Properties (KEY=VALUE, one per line)</label>
              <textarea rows={2} className="mono-textarea" placeholder="Version=$(Build.BuildNumber)" value={msbuildProps} onChange={(e) => setMsbuildProps(e.target.value)} />
            </div>
            <div className="form-field">
              <label>MSBuild.exe Override (optional, blank = default/PATH)</label>
              <div className="path-input-row">
                <input value={msbuildPath} onChange={(e) => setMsbuildPath(e.target.value)} placeholder="Default (Settings msbuildExe or PATH)" />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() => pickPath('Select MSBuild.exe', 'Executables (*.exe)|*.exe|All files (*.*)|*.*', msbuildPath, setMsbuildPath)}
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
            <div className="form-field">
              <label>Extra Arguments (optional)</label>
              <input value={msbuildArgs} onChange={(e) => setMsbuildArgs(e.target.value)} />
            </div>
          </>
        )}

        {kind === 'devenv' && (
          <>
            <div className="form-field">
              <label>Step Name</label>
              <input value={stepName} onChange={(e) => setStepName(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Solution / Project (.sln, .slnx, .csproj, .vbproj)</label>
              <div className="path-input-row">
                <input value={devenvSolution} onChange={(e) => setDevenvSolution(e.target.value)} />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() =>
                    pickPath(
                      'Select Solution or Project',
                      'Solutions & Projects (*.sln;*.slnx;*.csproj;*.vbproj)|*.sln;*.slnx;*.csproj;*.vbproj|All files (*.*)|*.*',
                      devenvSolution,
                      setDevenvSolution
                    )
                  }
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
            <div className="form-field">
              <label>Action</label>
              <select value={devenvAction} onChange={(e) => setDevenvAction(e.target.value as 'build' | 'rebuild' | 'clean' | 'deploy')}>
                <option value="build">/Build</option>
                <option value="rebuild">/Rebuild</option>
                <option value="clean">/Clean</option>
                <option value="deploy">/Deploy</option>
              </select>
            </div>
            <div className="form-field">
              <label>Configuration</label>
              <input value={devenvConfig} onChange={(e) => setDevenvConfig(e.target.value)} placeholder="Release|Any CPU" />
            </div>
            <div className="form-field">
              <label>Single Project (/Project, optional)</label>
              <input value={devenvProject} onChange={(e) => setDevenvProject(e.target.value)} />
            </div>
            <div className="form-field">
              <label>Log File (/Out, optional)</label>
              <input value={devenvOut} onChange={(e) => setDevenvOut(e.target.value)} placeholder="artifacts/devenv.log" />
            </div>
            <div className="form-field">
              <label>devenv.exe Override (optional, blank = Settings/PATH)</label>
              <div className="path-input-row">
                <input value={devenvPath} onChange={(e) => setDevenvPath(e.target.value)} placeholder="Default (Settings devenvExe or PATH)" />
                <button
                  type="button"
                  className="btn-ghost"
                  onClick={() => pickPath('Select devenv.exe', 'Executables (*.exe;*.com)|*.exe;*.com|All files (*.*)|*.*', devenvPath, setDevenvPath)}
                >
                  <FolderOpen size={13} /> Browse
                </button>
              </div>
            </div>
          </>
        )}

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
                  <input type="checkbox" checked={cakeNoBuild} onChange={(e) => setCakeNoBuild(e.target.checked)} />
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
              <input type="checkbox" checked={cakeExclusive} onChange={(e) => setCakeExclusive(e.target.checked)} />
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
              <textarea rows={4} className="mono-textarea" value={pwshScript} onChange={(e) => setPwshScript(e.target.value)} />
            </div>
          </>
        )}

        {kind === 'docker' && (
          <>
            <div className="form-field"><label>Step Name</label><input value={stepName} onChange={(e) => setStepName(e.target.value)} /></div>
            <div className="form-field"><label>Dockerfile</label><input value={dockerfile} onChange={(e) => setDockerfile(e.target.value)} /></div>
            <div className="form-field"><label>Build Context</label><input value={dockerContext} onChange={(e) => setDockerContext(e.target.value)} /></div>
            <div className="form-field"><label>Image Tag</label><input value={dockerTag} onChange={(e) => setDockerTag(e.target.value)} /></div>
            <div className="form-field"><label>WSL Distro (optional)</label><input placeholder="e.g. Ubuntu" value={dockerWSL} onChange={(e) => setDockerWSL(e.target.value)} /></div>
            <label className="checkbox-inline"><input type="checkbox" checked={dockerPush} onChange={(e) => setDockerPush(e.target.checked)} /> Push image after build</label>
          </>
        )}

        {kind === 'helm' && (
          <>
            <div className="form-field"><label>Step Name</label><input value={stepName} onChange={(e) => setStepName(e.target.value)} /></div>
            <div className="form-field"><label>Release Name</label><input value={helmRelease} onChange={(e) => setHelmRelease(e.target.value)} /></div>
            <div className="form-field"><label>Chart Path</label><input value={helmChart} onChange={(e) => setHelmChart(e.target.value)} /></div>
            <div className="form-field"><label>Kube Context Guardrail (--kube-context)</label><input value={kubeContext} onChange={(e) => setKubeContext(e.target.value)} /></div>
            <div className="form-field"><label>Namespace</label><input value={kubeNamespace} onChange={(e) => setKubeNamespace(e.target.value)} /></div>
            <div className="form-field"><label>Values Override File</label><input value={helmValues} onChange={(e) => setHelmValues(e.target.value)} /></div>
          </>
        )}

        {kind === 'kubectl' && (
          <>
            <div className="form-field">
              <label>Action</label>
              <select value={k8sMode} onChange={(e) => setK8sMode(e.target.value as 'secret' | 'kustomize' | 'apply')}>
                <option value="secret">ACR Image Pull Secret (idempotent)</option>
                <option value="kustomize">Apply Kustomize (-k)</option>
                <option value="apply">Apply Manifests (-f)</option>
              </select>
            </div>
            <div className="form-field"><label>Kube Context Guardrail (--context)</label><input value={kubeContext} onChange={(e) => setKubeContext(e.target.value)} /></div>
            <div className="form-field"><label>Namespace</label><input value={kubeNamespace} onChange={(e) => setKubeNamespace(e.target.value)} /></div>
            {k8sMode === 'secret' ? (
              <>
                <div className="form-field"><label>Secret Name</label><input value={k8sSecretName} onChange={(e) => setK8sSecretName(e.target.value)} /></div>
                <div className="form-field"><label>Registry Server</label><input value={k8sAcrServer} onChange={(e) => setK8sAcrServer(e.target.value)} /></div>
              </>
            ) : (
              <div className="form-field">
                <label>{k8sMode === 'kustomize' ? 'Kustomize Directory' : 'Manifest File'}</label>
                <input value={k8sPath} onChange={(e) => setK8sPath(e.target.value)} />
              </div>
            )}
          </>
        )}

        {(kind === 'publish' || kind === 'download') && (
          <>
            <div className="form-field"><label>Step Name</label><input value={stepName} onChange={(e) => setStepName(e.target.value)} /></div>
            <div className="form-field"><label>Artifact Name</label><input value={artName} onChange={(e) => setArtName(e.target.value)} /></div>
            <div className="form-field"><label>{kind === 'publish' ? 'Source Path / Glob' : 'Destination Folder'}</label><input value={artPath} onChange={(e) => setArtPath(e.target.value)} /></div>
          </>
        )}

        {isStepTab && kind !== 'wizard' && (
          <details className="assistant-details">
            <summary>Common Step Parameters (condition, workingDir, timeout)</summary>
            <div className="details-body">
              <div className="form-field"><label>Condition</label><input placeholder="e.g. always(), failed(), succeeded()" value={condition} onChange={(e) => setCondition(e.target.value)} /></div>
              <div className="form-field"><label>Working Directory</label><input placeholder="relative to workspaceDir" value={stepWorkDir} onChange={(e) => setStepWorkDir(e.target.value)} /></div>
              <div className="form-field"><label>Timeout (minutes)</label><input type="number" min={1} value={stepTimeout} onChange={(e) => setStepTimeout(e.target.value)} /></div>
              <label className="checkbox-inline"><input type="checkbox" checked={stepContinueOnError} onChange={(e) => setStepContinueOnError(e.target.checked)} /> Continue on error</label>
            </div>
          </details>
        )}

        {kind === 'job' && (
          <>
            <div className="form-field"><label>Job ID</label><input value={jobId} onChange={(e) => setJobId(e.target.value)} /></div>
            <div className="form-field"><label>Display Name (optional)</label><input value={jobDisplayName} onChange={(e) => setJobDisplayName(e.target.value)} placeholder="Friendly node title" /></div>
            <div className="form-field">
              <label>Depends On ({jobDeps.length} selected)</label>
              <div className="picker-chips">
                {availableJobs.slice(0, 24).map((j) => (
                  <button key={j} type="button" className={`pill ${jobDeps.includes(j) ? 'active' : ''}`} onClick={() => toggleItem(jobDeps, setJobDeps, j)}>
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
                    <button key={l} type="button" className={`pill ${jobLocks.includes(l) ? 'active' : ''}`} onClick={() => toggleItem(jobLocks, setJobLocks, l)}>
                      {l}
                    </button>
                  ))}
                </div>
              </div>
            )}
            <div className="form-field"><label>Agent Demands (comma-separated)</label><input placeholder="os=windows, tag=vs2022" value={jobDemands} onChange={(e) => setJobDemands(e.target.value)} /></div>
            <div className="form-field">
              <label>Sources Mode</label>
              <select
                value={jobSources}
                onChange={(e) => setJobSources(e.target.value as 'local' | 'pre-synced' | 'sync')}
              >
                <option value="local">local (default — same-host agents only)</option>
                <option value="pre-synced">pre-synced (any agent; checkout/--path-map)</option>
                <option value="sync">sync (any agent; auto-zip syncPaths)</option>
              </select>
            </div>
            {jobSources === 'sync' && (
              <div className="form-field">
                <label>Sync Paths (comma-separated folders/globs, blank = whole workspace)</label>
                <input
                  placeholder="src/MyApp/**, Directory.Build.props"
                  value={jobSyncPaths}
                  onChange={(e) => setJobSyncPaths(e.target.value)}
                />
              </div>
            )}
            <div className="form-field"><label>Inputs Cache Globs (comma-separated, optional)</label><input placeholder="src/MyApp/**, Directory.Build.props" value={jobInputs} onChange={(e) => setJobInputs(e.target.value)} /></div>
            <div className="form-field"><label>Working Directory (optional)</label><input value={jobWorkDir} onChange={(e) => setJobWorkDir(e.target.value)} placeholder="relative to workspaceDir" /></div>
            <div className="form-field"><label>Condition (optional)</label><input value={jobCondition} onChange={(e) => setJobCondition(e.target.value)} placeholder="e.g. eq(variables.foo, 'bar')" /></div>
            <div className="form-field"><label>Timeout Minutes (optional)</label><input type="number" min={1} value={jobTimeout} onChange={(e) => setJobTimeout(e.target.value)} /></div>
            <label className="checkbox-inline"><input type="checkbox" checked={jobContinueOnError} onChange={(e) => setJobContinueOnError(e.target.checked)} /> Continue on error</label>
            <div className="form-field"><label>Job Variables (KEY=VALUE, one per line)</label><textarea rows={2} className="mono-textarea" placeholder="CONFIG=Release" value={jobVars} onChange={(e) => setJobVars(e.target.value)} /></div>
          </>
        )}

        {kind === 'stage' && (
          <>
            <div className="form-field"><label>Stage ID</label><input value={stageId} onChange={(e) => setStageId(e.target.value)} /></div>
            <div className="form-field"><label>Display Name (optional)</label><input value={stageDisplay} onChange={(e) => setStageDisplay(e.target.value)} /></div>
            <div className="form-field">
              <label>Depends On Stages ({stageDeps.length} selected)</label>
              <div className="picker-chips">
                {availableStages.map((s) => (
                  <button key={s} type="button" className={`pill ${stageDeps.includes(s) ? 'active' : ''}`} onClick={() => toggleItem(stageDeps, setStageDeps, s)}>
                    {s}
                  </button>
                ))}
              </div>
              <input
                style={{ marginTop: 4 }}
                placeholder="Or comma-separated stage IDs"
                value={stageDeps.join(', ')}
                onChange={(e) => setStageDeps(e.target.value.split(',').map((s) => s.trim()).filter(Boolean))}
              />
            </div>
            <div className="form-field"><label>Condition (optional)</label><input value={stageCondition} onChange={(e) => setStageCondition(e.target.value)} placeholder="e.g. true, eq(a, b)" /></div>
            <div className="form-field"><label>Stage Variables (KEY=VALUE, one per line)</label><textarea rows={2} className="mono-textarea" placeholder="ENV=dev" value={stageVars} onChange={(e) => setStageVars(e.target.value)} /></div>
          </>
        )}

        <div className="form-field">
          <label>YAML Preview</label>
          <pre className="snippet-preview">{snippet}</pre>
        </div>

        <button className="btn-primary full-width" onClick={() => onInsert(snippet)}>
          {context?.mode === 'edit' ? <RefreshCw size={14} /> : <PlusCircle size={14} />}
          {submitLabel}
        </button>
      </div>
    </div>
  );
};
