import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react';
import { EditorState, RangeSetBuilder, StateField } from '@codemirror/state';
import {
  Decoration,
  type DecorationSet,
  EditorView,
  WidgetType,
  drawSelection,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
} from '@codemirror/view';
import {
  defaultKeymap,
  history,
  historyKeymap,
  indentWithTab,
} from '@codemirror/commands';
import {
  HighlightStyle,
  bracketMatching,
  foldGutter,
  foldKeymap,
  indentOnInput,
  syntaxHighlighting,
} from '@codemirror/language';
import { yaml } from '@codemirror/lang-yaml';
import { highlightSelectionMatches, searchKeymap } from '@codemirror/search';
import { tags as t } from '@lezer/highlight';
import { findMatrixRowAtOffset } from '../yamlBlocks';

export interface YamlCodeEditorHandle {
  focus: () => void;
  selectAndScroll: (from: number, to: number) => void;
  getSelection: () => { from: number; to: number };
}

interface YamlCodeEditorProps {
  value: string;
  onChange: (next: string) => void;
  onCursorChange?: (offset: number) => void;
  onOpenMatrixRow?: (jobName: string) => void;
}

class MatrixRowWidget extends WidgetType {
  constructor(
    readonly jobName: string,
    readonly onOpen: () => void
  ) {
    super();
  }
  eq(other: MatrixRowWidget) {
    return other.jobName === this.jobName;
  }
  toDOM() {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'cm-matrix-widget';
    btn.textContent = '⊞ Matrix Table';
    btn.title = `Edit "${this.jobName}" in Matrix Table`;
    btn.onmousedown = (e) => {
      e.preventDefault();
      e.stopPropagation();
      this.onOpen();
    };
    return btn;
  }
  ignoreEvent() {
    return true;
  }
}

const deskciHighlight = HighlightStyle.define([
  { tag: t.propertyName, color: '#79c0ff' },
  { tag: [t.string, t.special(t.string)], color: '#a5d6ff' },
  { tag: [t.number, t.integer, t.float], color: '#f2cc60' },
  { tag: [t.bool, t.null, t.atom], color: '#ff7b72' },
  { tag: [t.comment, t.lineComment], color: '#6e7681', fontStyle: 'italic' },
  { tag: [t.keyword, t.operator, t.punctuation], color: '#8b949e' },
  { tag: [t.labelName, t.typeName, t.className], color: '#d2a8ff' },
]);

const deskciTheme = EditorView.theme(
  {
    '&': {
      height: '100%',
      width: '100%',
      backgroundColor: '#0a0e14',
      color: '#e6edf3',
      fontSize: '12.5px',
      fontFamily: "var(--font-mono, 'Cascadia Code', 'JetBrains Mono', Consolas, monospace)",
    },
    '.cm-scroller': {
      overflow: 'auto',
      lineHeight: '1.55',
      fontFamily: 'inherit',
    },
    '.cm-content': {
      padding: '10px 0',
      caretColor: '#58a6ff',
    },
    '.cm-gutters': {
      backgroundColor: '#0d1117',
      color: '#484f58',
      borderRight: '1px solid #30363d',
      userSelect: 'none',
    },
    '.cm-lineNumbers .cm-gutterElement': {
      padding: '0 8px 0 10px',
      minWidth: '38px',
    },
    '.cm-foldGutter .cm-gutterElement': {
      padding: '0 4px',
      color: '#6e7681',
      cursor: 'pointer',
    },
    '.cm-foldGutter .cm-gutterElement:hover': {
      color: '#e6edf3',
    },
    '.cm-activeLine': {
      backgroundColor: 'rgba(88, 166, 255, 0.06)',
    },
    '.cm-activeLineGutter': {
      backgroundColor: 'rgba(88, 166, 255, 0.1)',
      color: '#c9d1d9',
    },
    '.cm-selectionBackground, ::selection': {
      backgroundColor: 'rgba(56, 139, 253, 0.35) !important',
    },
    '&.cm-focused .cm-selectionBackground': {
      backgroundColor: 'rgba(56, 139, 253, 0.42) !important',
    },
    '.cm-cursor': {
      borderLeftColor: '#58a6ff',
    },
    '.cm-foldPlaceholder': {
      backgroundColor: '#1f2937',
      border: '1px solid #30363d',
      color: '#8b949e',
      padding: '0 5px',
      borderRadius: '4px',
      marginLeft: '4px',
    },
    '.cm-panels': {
      backgroundColor: '#161b22',
      color: '#e6edf3',
      borderTop: '1px solid #30363d',
    },
    '.cm-searchMatch': {
      backgroundColor: 'rgba(210, 153, 34, 0.35)',
    },
    '.cm-searchMatch.cm-searchMatch-selected': {
      backgroundColor: 'rgba(210, 153, 34, 0.65)',
    },
  },
  { dark: true }
);

export const YamlCodeEditor = forwardRef<YamlCodeEditorHandle, YamlCodeEditorProps>(
  ({ value, onChange, onCursorChange, onOpenMatrixRow }, ref) => {
    const hostRef = useRef<HTMLDivElement>(null);
    const viewRef = useRef<EditorView | null>(null);
    const onChangeRef = useRef(onChange);
    const onCursorRef = useRef(onCursorChange);
    const onOpenMatrixRef = useRef(onOpenMatrixRow);
    onChangeRef.current = onChange;
    onCursorRef.current = onCursorChange;
    onOpenMatrixRef.current = onOpenMatrixRow;

    useEffect(() => {
      if (!hostRef.current) return;

      const buildMatrixDeco = (state: EditorState): DecorationSet => {
        const builder = new RangeSetBuilder<Decoration>();
        const head = state.selection.main.head;
        const row = findMatrixRowAtOffset(state.doc.toString(), head);
        if (row && onOpenMatrixRef.current) {
          const line = state.doc.lineAt(head);
          builder.add(
            line.to,
            line.to,
            Decoration.widget({
              widget: new MatrixRowWidget(row.name, () => onOpenMatrixRef.current?.(row.name)),
              side: 1,
            })
          );
        }
        return builder.finish();
      };

      const matrixRowField = StateField.define<DecorationSet>({
        create: (state) => buildMatrixDeco(state),
        update: (deco, tr) =>
          tr.docChanged || tr.selection ? buildMatrixDeco(tr.state) : deco,
        provide: (f) => EditorView.decorations.from(f),
      });

      const state = EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(),
          highlightActiveLineGutter(),
          highlightActiveLine(),
          history(),
          foldGutter({
            openText: '▾',
            closedText: '▸',
          }),
          drawSelection(),
          indentOnInput(),
          bracketMatching(),
          highlightSelectionMatches(),
          yaml(),
          syntaxHighlighting(deskciHighlight),
          deskciTheme,
          matrixRowField,
          keymap.of([
            ...foldKeymap,
            ...searchKeymap,
            ...historyKeymap,
            ...defaultKeymap,
            indentWithTab,
          ]),
          EditorView.updateListener.of((update) => {
            if (update.docChanged) {
              onChangeRef.current(update.state.doc.toString());
            }
            if (update.selectionSet || update.docChanged) {
              onCursorRef.current?.(update.state.selection.main.head);
            }
          }),
        ],
      });

      const view = new EditorView({
        state,
        parent: hostRef.current,
      });
      viewRef.current = view;

      return () => {
        view.destroy();
        viewRef.current = null;
      };
      // Mount once; external value changes are synced in the effect below
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    // Sync external value updates (switching files, Assistant edits, Outline drag-and-drop)
    useEffect(() => {
      const view = viewRef.current;
      if (!view) return;
      const current = view.state.doc.toString();
      if (current === value) return;
      view.dispatch({
        changes: { from: 0, to: current.length, insert: value },
      });
    }, [value]);

    useImperativeHandle(ref, () => ({
      focus: () => viewRef.current?.focus(),
      selectAndScroll: (from: number, to: number) => {
        const view = viewRef.current;
        if (!view) return;
        const max = view.state.doc.length;
        const safeFrom = Math.max(0, Math.min(from, max));
        const safeTo = Math.max(safeFrom, Math.min(to, max));
        view.dispatch({
          selection: { anchor: safeFrom, head: safeTo },
          effects: EditorView.scrollIntoView(safeFrom, { y: 'center' }),
        });
        view.focus();
      },
      getSelection: () => {
        const view = viewRef.current;
        if (!view) return { from: 0, to: 0 };
        const main = view.state.selection.main;
        return { from: main.from, to: main.to };
      },
    }));

    return <div ref={hostRef} className="cm-editor-host" />;
  }
);

YamlCodeEditor.displayName = 'YamlCodeEditor';
