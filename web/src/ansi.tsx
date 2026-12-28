import React from 'react';

const ANSI_COLORS: Record<number, string> = {
  30: '#6e7681',
  31: '#f85149',
  32: '#3fb950',
  33: '#d29922',
  34: '#58a6ff',
  35: '#bc8cff',
  36: '#39c5cf',
  37: '#e6edf3',
  90: '#8b949e',
  91: '#ff7b72',
  92: '#56d364',
  93: '#e3b341',
  94: '#79c0ff',
  95: '#d2a8ff',
  96: '#56d4dd',
  97: '#ffffff',
};

const ANSI_RE = /\x1b\[([0-9;]*)m/g;

export function AnsiLine({ text }: { text: string }) {
  if (!text.includes('\x1b[')) {
    return <>{text}</>;
  }
  const parts: React.ReactNode[] = [];
  let lastIdx = 0;
  let color: string | undefined;
  let bold = false;
  let dim = false;
  let key = 0;

  let m: RegExpExecArray | null;
  ANSI_RE.lastIndex = 0;
  while ((m = ANSI_RE.exec(text)) !== null) {
    if (m.index > lastIdx) {
      const chunk = text.slice(lastIdx, m.index);
      parts.push(
        <span
          key={key++}
          style={{
            color,
            fontWeight: bold ? 600 : undefined,
            opacity: dim ? 0.7 : undefined,
          }}
        >
          {chunk}
        </span>
      );
    }
    const codes = (m[1] || '0').split(';').map(Number);
    for (const c of codes) {
      if (c === 0) {
        color = undefined;
        bold = false;
        dim = false;
      } else if (c === 1) {
        bold = true;
      } else if (c === 2) {
        dim = true;
      } else if (ANSI_COLORS[c]) {
        color = ANSI_COLORS[c];
      }
    }
    lastIdx = ANSI_RE.lastIndex;
  }

  if (lastIdx < text.length) {
    parts.push(
      <span
        key={key++}
        style={{
          color,
          fontWeight: bold ? 600 : undefined,
          opacity: dim ? 0.7 : undefined,
        }}
      >
        {text.slice(lastIdx)}
      </span>
    );
  }
  return <>{parts}</>;
}
