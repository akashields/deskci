import React, { useEffect, useState } from 'react';
import { Download, FileCode, Layers, Package, X } from 'lucide-react';

interface NuGetDep {
  id: string;
  version: string;
}

interface NuGetDepGroup {
  targetFramework: string;
  dependencies: NuGetDep[];
}

interface NuGetPackageDetails {
  id: string;
  version: string;
  authors?: string;
  description?: string;
  fileName: string;
  size: number;
  sha256: string;
  dependencyGroups: NuGetDepGroup[];
  files: string[];
}

interface NugetPackageExplorerProps {
  runId: string;
  artifactName: string;
  artifactPath: string;
  onClose: () => void;
}

export const NugetPackageExplorer: React.FC<NugetPackageExplorerProps> = ({
  runId,
  artifactName,
  artifactPath,
  onClose,
}) => {
  const [details, setDetails] = useState<NuGetPackageDetails | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let active = true;
    setLoading(true);
    setErr(null);
    const url = `/api/runs/${encodeURIComponent(runId)}/nuget/inspect?name=${encodeURIComponent(
      artifactName || 'nupkg'
    )}&path=${encodeURIComponent(artifactPath)}`;
    fetch(url)
      .then(async (r) => {
        if (!r.ok) throw new Error((await r.text()) || `HTTP ${r.status}`);
        return (await r.json()) as NuGetPackageDetails;
      })
      .then((d) => {
        if (active) setDetails(d);
      })
      .catch((ex) => {
        if (active) setErr(ex instanceof Error ? ex.message : String(ex));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [runId, artifactName, artifactPath]);

  return (
    <div
      style={{
        marginTop: 12,
        border: '1px solid var(--border)',
        borderRadius: 8,
        background: '#0d1117',
        padding: 14,
      }}
    >
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <Package size={16} color="var(--accent)" />
          <strong>NuGet Package Explorer</strong>
          <span className="muted small">{artifactPath}</span>
        </div>
        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          <a
            className="btn-ghost small"
            href={`/api/runs/${encodeURIComponent(runId)}/artifacts/${encodeURIComponent(artifactName || 'nupkg')}/${artifactPath}`}
            target="_blank"
            rel="noreferrer"
          >
            <Download size={12} /> Download
          </a>
          <button type="button" className="icon-btn" onClick={onClose} title="Close explorer">
            <X size={16} />
          </button>
        </div>
      </div>

      {loading && <div className="muted small">Inspecting .nupkg metadata...</div>}
      {err && <div className="error-banner">{err}</div>}
      {details && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'baseline' }}>
            <span style={{ fontSize: 16, fontWeight: 700 }}>{details.id}</span>
            <span className="meta-chip lock">{details.version}</span>
            <span className="muted small">{(details.size / 1024).toFixed(1)} KB</span>
            {details.authors && <span className="muted small">by {details.authors}</span>}
          </div>

          {details.description && (
            <div style={{ fontSize: 12.5, color: 'var(--text)', lineHeight: 1.45 }}>{details.description}</div>
          )}

          <div className="muted small" style={{ fontFamily: 'var(--font-mono)', wordBreak: 'break-all' }}>
            SHA-256: {details.sha256}
          </div>

          <div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12, fontWeight: 600, marginBottom: 6 }}>
              <Layers size={13} /> Dependencies ({details.dependencyGroups.reduce((s, g) => s + (g.dependencies?.length || 0), 0)})
            </div>
            {details.dependencyGroups.length === 0 ? (
              <div className="muted small">No package dependencies declared.</div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                {details.dependencyGroups.map((g) => (
                  <div
                    key={g.targetFramework || 'any'}
                    style={{ border: '1px solid var(--border)', borderRadius: 6, padding: 8, background: 'rgba(255,255,255,0.02)' }}
                  >
                    <div style={{ fontSize: 11.5, fontWeight: 600, marginBottom: 4, color: 'var(--accent)' }}>
                      {g.targetFramework || 'Any Target Framework'}
                    </div>
                    {!g.dependencies || g.dependencies.length === 0 ? (
                      <div className="muted small">No dependencies</div>
                    ) : (
                      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                        {g.dependencies.map((d) => (
                          <span key={`${g.targetFramework}:${d.id}`} className="meta-chip">
                            {d.id} <span className="muted">{d.version}</span>
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          <div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12, fontWeight: 600, marginBottom: 6 }}>
              <FileCode size={13} /> Package Contents ({details.files.length})
            </div>
            <div
              style={{
                maxHeight: 160,
                overflowY: 'auto',
                fontFamily: 'var(--font-mono)',
                fontSize: 11.5,
                padding: 8,
                borderRadius: 6,
                border: '1px solid var(--border)',
                background: '#090d12',
              }}
            >
              {details.files.map((fp) => (
                <div key={fp}>{fp}</div>
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
