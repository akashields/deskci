import { isMap, isSeq, parseDocument, type Node } from 'yaml';

export type YamlBlockKind = 'stage' | 'job' | 'step';

export interface YamlBlock {
  id: string;
  kind: YamlBlockKind;
  label: string;
  detail?: string;
  startOffset: number;
  endOffset: number;
  startLine: number; // 1-indexed
  endLine: number; // 1-indexed
  indent: string; // spaces before `- `
  childIndent: string; // spaces for nested list items inside this block
  data: Record<string, unknown>;
}

function offsetToLine(text: string, offset: number): number {
  let line = 1;
  const max = Math.min(Math.max(0, offset), text.length);
  for (let i = 0; i < max; i++) {
    if (text.charCodeAt(i) === 10) line++;
  }
  return line;
}

function lineStartOf(text: string, offset: number): number {
  const idx = text.lastIndexOf('\n', Math.max(0, offset - 1));
  return idx === -1 ? 0 : idx + 1;
}

function leadingSpaces(text: string, lineStart: number): string {
  let i = lineStart;
  while (i < text.length && text[i] === ' ') i++;
  return text.slice(lineStart, i);
}

/**
 * Find the full character range of a YAML sequence item line starting at its `- ` marker.
 */
function itemRange(text: string, rawStart: number, rawEnd: number): { start: number; end: number; indent: string } {
  let start = lineStartOf(text, rawStart);
  // If yaml node range began after `- `, walk backward to the line containing `- `
  if (rawStart > 0 && text.slice(start, rawStart).trim() === '') {
    // Already at the start of the line containing the node
  } else if (rawStart > 0) {
    // Check if `- ` is earlier on the same line
    const ls = lineStartOf(text, rawStart);
    const prefix = text.slice(ls, rawStart);
    if (/^\s*-\s*$/.test(prefix)) {
      start = ls;
    }
  }
  // Ensure we include the trailing newline of the block if present, trimming blank trailing lines
  let end = Math.min(text.length, rawEnd);
  while (end > start && (text[end - 1] === '\n' || text[end - 1] === '\r')) {
    end--;
  }
  const indent = leadingSpaces(text, start);
  return { start, end, indent };
}

function safeToJSON(node: Node): Record<string, unknown> {
  try {
    const val = (node as unknown as { toJSON?: () => unknown }).toJSON?.();
    if (val && typeof val === 'object' && !Array.isArray(val)) {
      return val as Record<string, unknown>;
    }
  } catch {
    // ignore
  }
  return {};
}

function describeStep(data: Record<string, unknown>): { label: string; detail: string } {
  const name = typeof data.name === 'string' && data.name.trim() ? data.name.trim() : '';
  const stepTypes = [
    'cake',
    'msbuild',
    'devenv',
    'docker',
    'helm',
    'kubectl',
    'publish',
    'download',
    'tool',
    'copy',
    'archive',
    'pwsh',
    'powershell',
    'cmd',
    'bash',
    'script',
  ];
  const foundType = stepTypes.find((k) => data[k] !== undefined && data[k] !== null) || 'step';
  return {
    label: name || `(${foundType})`,
    detail: foundType,
  };
}

/**
 * Parses a DeskCI YAML file into an ordered list of stage, job, and step blocks
 * with exact character and line ranges for two-way Assistant editing.
 */
export function findYamlBlocks(yamlText: string): YamlBlock[] {
  if (!yamlText.trim()) return [];
  const doc = parseDocument(yamlText, { keepSourceTokens: true });
  const root = doc.contents;
  if (!isMap(root)) return [];

  const blocks: YamlBlock[] = [];

  const pushBlock = (
    kind: YamlBlockKind,
    item: Node,
    label: string,
    detail: string,
    fallbackIdx: number
  ): YamlBlock | null => {
    const range = (item as { range?: [number, number, number] }).range;
    if (!range) return null;
    const { start, end, indent } = itemRange(yamlText, range[0], range[1]);
    const data = safeToJSON(item);
    const block: YamlBlock = {
      id: `${kind}:${start}:${fallbackIdx}`,
      kind,
      label,
      detail,
      startOffset: start,
      endOffset: end,
      startLine: offsetToLine(yamlText, start),
      endLine: offsetToLine(yamlText, end),
      indent,
      childIndent: indent + '    ',
      data,
    };
    blocks.push(block);
    return block;
  };

  const scanSteps = (stepsNode: unknown, prefix: string) => {
    if (!isSeq(stepsNode)) return;
    stepsNode.items.forEach((stepItem, si) => {
      if (!isMap(stepItem)) return;
      const data = safeToJSON(stepItem);
      const { label, detail } = describeStep(data);
      pushBlock('step', stepItem, label, detail, Number(`${prefix}${si}`) || si);
    });
  };

  const scanJobs = (jobsNode: unknown, stageIdx: number) => {
    if (!isSeq(jobsNode)) return;
    jobsNode.items.forEach((jobItem, ji) => {
      if (!isMap(jobItem)) return;
      const data = safeToJSON(jobItem);
      if (typeof data.template === 'string') return; // matrix template handled by MatrixEditor
      const jName =
        (typeof data.job === 'string' && data.job) ||
        (typeof data.displayName === 'string' && data.displayName) ||
        `Job ${ji + 1}`;
      const jb = pushBlock('job', jobItem, jName, 'job', stageIdx * 1000 + ji);
      const stepsNode = jobItem.get('steps', true);
      if (stepsNode) {
        scanSteps(stepsNode, `${stageIdx}${ji}`);
      }
      if (jb && isSeq(stepsNode) && stepsNode.items.length > 0) {
        const firstStepRange = (stepsNode.items[0] as { range?: [number, number, number] }).range;
        if (firstStepRange) {
          jb.childIndent = leadingSpaces(yamlText, lineStartOf(yamlText, firstStepRange[0]));
        }
      }
    });
  };

  // Root stages: [...]
  const stagesNode = root.get('stages', true);
  if (isSeq(stagesNode)) {
    stagesNode.items.forEach((stageItem, si) => {
      if (!isMap(stageItem)) return;
      const data = safeToJSON(stageItem);
      const sName =
        (typeof data.stage === 'string' && data.stage) ||
        (typeof data.displayName === 'string' && data.displayName) ||
        `Stage ${si + 1}`;
      const sb = pushBlock('stage', stageItem, sName, 'stage', si);
      const jobsNode = stageItem.get('jobs', true);
      if (jobsNode) {
        scanJobs(jobsNode, si);
      }
      if (sb && isSeq(jobsNode) && jobsNode.items.length > 0) {
        const firstJobRange = (jobsNode.items[0] as { range?: [number, number, number] }).range;
        if (firstJobRange) {
          sb.childIndent = leadingSpaces(yamlText, lineStartOf(yamlText, firstJobRange[0]));
        }
      }
    });
  }

  // Standalone template file with root `job:` and `steps:`
  if (root.has('job') && root.has('steps')) {
    const data = safeToJSON(root);
    const jName = typeof data.job === 'string' && data.job ? data.job : 'Template Job';
    blocks.push({
      id: `job:root:0`,
      kind: 'job',
      label: jName,
      detail: 'template job',
      startOffset: 0,
      endOffset: yamlText.length,
      startLine: 1,
      endLine: offsetToLine(yamlText, yamlText.length),
      indent: '',
      childIndent: '  ',
      data,
    });
    scanSteps(root.get('steps', true), '0');
  }

  return blocks;
}

/**
 * Indent every non-empty line of `snippet` with `indent`.
 */
export function indentYamlBlock(snippet: string, indent: string): string {
  return snippet
    .replace(/\r\n/g, '\n')
    .trimEnd()
    .split('\n')
    .map((line) => (line.length === 0 ? '' : indent + line))
    .join('\n');
}

/**
 * Extracts a nested `steps:` or `jobs:` raw YAML section from an existing block
 * so editing a job/stage header via the Assistant preserves all child items verbatim.
 */
export function extractNestedSection(yamlText: string, block: YamlBlock, key: 'steps' | 'jobs'): string {
  const raw = yamlText.slice(block.startOffset, block.endOffset);
  const lines = raw.split('\n');
  const keyRe = new RegExp(`^(\\s+)${key}:\\s*`);
  const keyIdx = lines.findIndex((l) => keyRe.test(l));
  if (keyIdx === -1) return '';
  const baseIndent = (lines[keyIdx].match(/^(\s*)/)?.[1] ?? '').length;
  const out: string[] = [];
  for (let i = keyIdx; i < lines.length; i++) {
    const line = lines[i];
    if (i > keyIdx && line.trim() !== '') {
      const ind = (line.match(/^(\s*)/)?.[1] ?? '').length;
      if (ind <= baseIndent) break;
    }
    // Strip the outer block's indent so SnippetAssistant output re-indents cleanly
    out.push(line.startsWith(block.indent) ? line.slice(block.indent.length) : line);
  }
  return out.join('\n').trimEnd();
}

/**
 * Replace an existing block range in YAML text while preserving its indentation.
 */
export function replaceYamlBlock(
  yamlText: string,
  block: YamlBlock,
  newSnippet: string
): string {
  const indented = indentYamlBlock(newSnippet, block.indent);
  return yamlText.slice(0, block.startOffset) + indented + yamlText.slice(block.endOffset);
}

/**
 * Insert a new block immediately above or below an existing sibling block.
 */
export function insertYamlSibling(
  yamlText: string,
  block: YamlBlock,
  position: 'above' | 'below',
  newSnippet: string
): { text: string; cursorOffset: number } {
  const indented = indentYamlBlock(newSnippet, block.indent);
  if (position === 'above') {
    const text =
      yamlText.slice(0, block.startOffset) +
      indented +
      '\n' +
      yamlText.slice(block.startOffset);
    return { text, cursorOffset: block.startOffset };
  }
  const insertAt = block.endOffset;
  const text =
    yamlText.slice(0, insertAt) +
    '\n' +
    indented +
    yamlText.slice(insertAt);
  return { text, cursorOffset: insertAt + 1 };
}

/**
 * Append a child item (`step` inside a `job`, or `job` inside a `stage`).
 */
export function appendChildBlock(
  yamlText: string,
  parent: YamlBlock,
  newSnippet: string
): { text: string; cursorOffset: number } {
  const indented = indentYamlBlock(newSnippet, parent.childIndent);
  const insertAt = parent.endOffset;
  const text =
    yamlText.slice(0, insertAt) +
    '\n' +
    indented +
    yamlText.slice(insertAt);
  return { text, cursorOffset: insertAt + 1 };
}

/**
 * Return the innermost YAML block containing the given character offset.
 */
export function blockAtOffset(blocks: YamlBlock[], offset: number): YamlBlock | null {
  let best: YamlBlock | null = null;
  for (const b of blocks) {
    if (offset >= b.startOffset && offset <= b.endOffset + 1) {
      if (!best || b.endOffset - b.startOffset <= best.endOffset - best.startOffset) {
        best = b;
      }
    }
  }
  return best;
}
