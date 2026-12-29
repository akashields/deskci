import React, { useEffect, useMemo, useState } from 'react';
import {
  BookOpen,
  Bot,
  Check,
  Copy,
  ExternalLink,
  Search,
  Terminal,
} from 'lucide-react';

interface Section {
  id: string;
  title: string;
  body: string;
}

function parseMarkdownSections(md: string): Section[] {
  const lines = md.split(/\r?\n/);
  const sections: Section[] = [];
  let current: Section | null = null;
  let buf: string[] = [];

  const flush = () => {
    if (current) {
      current.body = buf.join('\n').trim();
      sections.push(current);
    }
    buf = [];
  };

  for (const line of lines) {
    if (line.startsWith('## ')) {
      flush();
      const title = line.slice(3).trim();
      const id = title
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-|-$/g, '');
      current = { id, title, body: '' };
    } else if (current) {
      buf.push(line);
    }
  }
  flush();
  return sections;
}

function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      className="btn-ghost small"
      onClick={() => {
        navigator.clipboard.writeText(text).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 1600);
        });
      }}
    >
      {copied ? <Check size={12} /> : <Copy size={12} />} {copied ? 'Copied' : label}
    </button>
  );
}

// Lightweight clean Markdown block renderer tailored for our YAML Reference
function MarkdownBlocks({ markdown }: { markdown: string }) {
  const blocks = useMemo(() => {
    const out: Array<
      | { type: 'code'; lang: string; code: string }
      | { type: 'table'; headers: string[]; rows: string[][] }
      | { type: 'h3'; text: string }
      | { type: 'list'; items: string[] }
      | { type: 'para'; text: string }
    > = [];

    const lines = markdown.split('\n');
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim() || line.trim() === '---') {
        i++;
        continue;
      }
      if (line.startsWith('```')) {
        const lang = line.slice(3).trim();
        const codeLines: string[] = [];
        i++;
        while (i < lines.length && !lines[i].startsWith('```')) {
          codeLines.push(lines[i]);
          i++;
        }
        i++;
        out.push({ type: 'code', lang, code: codeLines.join('\n') });
        continue;
      }
      if (line.startsWith('### ')) {
        out.push({ type: 'h3', text: line.slice(4).trim() });
        i++;
        continue;
      }
      if (line.trim().startsWith('|') && i + 1 < lines.length && lines[i + 1].includes('---')) {
        const splitRow = (r: string) =>
          r
            .trim()
            .replace(/^\|/, '')
            .replace(/\|$/, '')
            .split('|')
            .map((c) => c.trim());
        const headers = splitRow(line);
        i += 2;
        const rows: string[][] = [];
        while (i < lines.length && lines[i].trim().startsWith('|')) {
          rows.push(splitRow(lines[i]));
          i++;
        }
        out.push({ type: 'table', headers, rows });
        continue;
      }
      if (/^(\s*[-*]|\s*\d+\.)\s+/.test(line)) {
        const items: string[] = [];
        while (i < lines.length && /^(\s*[-*]|\s*\d+\.)\s+/.test(lines[i])) {
          items.push(lines[i].replace(/^(\s*[-*]|\s*\d+\.)\s+/, ''));
          i++;
        }
        out.push({ type: 'list', items });
        continue;
      }
      const pLines: string[] = [line];
      i++;
      while (
        i < lines.length &&
        lines[i].trim() &&
        !lines[i].startsWith('```') &&
        !lines[i].startsWith('### ') &&
        !lines[i].trim().startsWith('|') &&
        !/^(\s*[-*]|\s*\d+\.)\s+/.test(lines[i])
      ) {
        pLines.push(lines[i]);
        i++;
      }
      out.push({ type: 'para', text: pLines.join(' ') });
    }
    return out;
  }, [markdown]);

  return (
    <div className="md-blocks">
      {blocks.map((b, idx) => {
        if (b.type === 'h3') {
          return (
            <h3 key={idx} className="doc-h3">
              {b.text}
            </h3>
          );
        }
        if (b.type === 'code') {
          return (
            <div key={idx} className="doc-code-wrap">
              <div className="doc-code-bar">
                <span className="doc-code-lang">{b.lang || 'text'}</span>
                <CopyButton text={b.code} />
              </div>
              <pre className="doc-pre">
                <code>{b.code}</code>
              </pre>
            </div>
          );
        }
        if (b.type === 'table') {
          return (
            <div key={idx} className="doc-table-wrap">
              <table className="doc-table">
                <thead>
                  <tr>
                    {b.headers.map((h, hi) => (
                      <th key={hi}>{renderInline(h)}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {b.rows.map((r, ri) => (
                    <tr key={ri}>
                      {r.map((c, ci) => (
                        <td key={ci}>{renderInline(c)}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }
        if (b.type === 'list') {
          return (
            <ul key={idx} className="doc-list">
              {b.items.map((it, ii) => (
                <li key={ii}>{renderInline(it)}</li>
              ))}
            </ul>
          );
        }
        return (
          <p key={idx} className="doc-p">
            {renderInline(b.text)}
          </p>
        );
      })}
    </div>
  );
}

function renderInline(text: string): React.ReactNode {
  // Handle `code` and **bold** inline spans cleanly
  const parts = text.split(/(`[^`]+`|\*\*[^*]+\*\*)/g);
  return parts.map((part, i) => {
    if (part.startsWith('`') && part.endsWith('`')) {
      return (
        <code key={i} className="doc-inline-code">
          {part.slice(1, -1)}
        </code>
      );
    }
    if (part.startsWith('**') && part.endsWith('**')) {
      return <strong key={i}>{part.slice(2, -2)}</strong>;
    }
    return <React.Fragment key={i}>{part}</React.Fragment>;
  });
}

export const DocsPortal: React.FC = () => {
  const [rawMd, setRawMd] = useState('');
  const [query, setQuery] = useState('');
  const [activeId, setActiveId] = useState('');
  const [copiedAI, setCopiedAI] = useState(false);

  useEffect(() => {
    fetch('/api/docs/markdown')
      .then((r) => r.text())
      .then((t) => {
        setRawMd(t);
        const secs = parseMarkdownSections(t);
        if (secs.length > 0) setActiveId(secs[0].id);
      })
      .catch(console.error);
  }, []);

  const sections = useMemo(() => parseMarkdownSections(rawMd), [rawMd]);
  const filteredSections = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return sections;
    return sections.filter(
      (s) => s.title.toLowerCase().includes(q) || s.body.toLowerCase().includes(q)
    );
  }, [sections, query]);

  const copyForAI = () => {
    const prompt =
      `You are helping configure a DeskCI local build pipeline (deskci.yml).\n` +
      `Follow the exact YAML syntax, built-in variables, templates/matrices, locks, and Cake step rules below:\n\n` +
      rawMd;
    navigator.clipboard.writeText(prompt).then(() => {
      setCopiedAI(true);
      setTimeout(() => setCopiedAI(false), 2000);
    });
  };

  return (
    <div className="docs-layout">
      <aside className="docs-sidebar">
        <div className="sidebar-head">
          <span>YAML Reference</span>
          <BookOpen size={14} />
        </div>
        <div className="docs-search-wrap">
          <div className="search-box">
            <Search size={13} />
            <input
              type="text"
              placeholder="Search syntax, vars, cake..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
        </div>
        <nav className="docs-toc">
          {filteredSections.map((s) => (
            <a
              key={s.id}
              href={`#doc-${s.id}`}
              className={`toc-link ${activeId === s.id ? 'active' : ''}`}
              onClick={(e) => {
                e.preventDefault();
                setActiveId(s.id);
                document.getElementById(`doc-${s.id}`)?.scrollIntoView({ behavior: 'smooth' });
              }}
            >
              {s.title}
            </a>
          ))}
        </nav>

        <div className="docs-ai-box">
          <div className="docs-ai-head">
            <Bot size={15} className="brand-icon" />
            <strong>AI Assistant &amp; MCP</strong>
          </div>
          <p className="muted small">
            Built-in Streamable HTTP MCP server runs right inside DeskCI:
          </p>
          <code className="mcp-url-pill">{window.location.origin}/mcp</code>
          <button className="btn-primary small full-width" onClick={copyForAI}>
            {copiedAI ? <Check size={13} /> : <Copy size={13} />}{' '}
            {copiedAI ? 'Copied Full AI Spec!' : 'Copy Full Spec for AI'}
          </button>
          <div className="docs-ai-links">
            <a href="/llms.txt" target="_blank" rel="noreferrer">
              /llms.txt <ExternalLink size={11} />
            </a>
            <a href="/api/schema" target="_blank" rel="noreferrer">
              /api/schema <ExternalLink size={11} />
            </a>
            <a href="/mcp" target="_blank" rel="noreferrer">
              /mcp <ExternalLink size={11} />
            </a>
          </div>
        </div>
      </aside>

      <main className="docs-content">
        <div className="docs-inner">
          <div className="docs-hero">
            <div>
              <h1>DeskCI YAML Pipeline Reference</h1>
              <p className="muted">
                Complete syntax guide for developers and AI assistants authoring{' '}
                <code>deskci.yml</code>, modular <code>include:</code> files, and{' '}
                <code>template:</code>/<code>matrix:</code> builds.
              </p>
            </div>
            <div className="docs-hero-actions">
              <button className="btn-primary" onClick={copyForAI}>
                <Bot size={14} /> {copiedAI ? 'Copied!' : 'Copy for AI Assistant'}
              </button>
              <a href="/llms.txt" target="_blank" rel="noreferrer" className="btn-ghost">
                <Terminal size={14} /> Raw Markdown (/llms.txt)
              </a>
            </div>
          </div>

          {filteredSections.length === 0 ? (
            <div className="empty-state">No documentation sections match "{query}".</div>
          ) : (
            filteredSections.map((sec) => (
              <section key={sec.id} id={`doc-${sec.id}`} className="doc-section">
                <h2 className="doc-h2">{sec.title}</h2>
                <MarkdownBlocks markdown={sec.body} />
              </section>
            ))
          )}
        </div>
      </main>
    </div>
  );
};
