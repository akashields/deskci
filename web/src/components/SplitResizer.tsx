import React, { useCallback, useEffect, useState } from 'react';

export function usePersistedWidth(
  key: string,
  defaultWidth: number,
  min: number,
  max: number
): [number, React.Dispatch<React.SetStateAction<number>>, () => void] {
  const [width, setWidthState] = useState<number>(() => {
    try {
      const raw = localStorage.getItem(key);
      if (raw) {
        const parsed = Number(raw);
        if (Number.isFinite(parsed) && parsed >= min && parsed <= max) {
          return parsed;
        }
      }
    } catch {
      // ignore storage errors
    }
    return defaultWidth;
  });

  const setWidth: React.Dispatch<React.SetStateAction<number>> = useCallback(
    (action) => {
      setWidthState((prev) => {
        const next = typeof action === 'function' ? action(prev) : action;
        const clamped = Math.max(min, Math.min(max, Math.round(next)));
        try {
          localStorage.setItem(key, String(clamped));
        } catch {
          // ignore storage errors
        }
        return clamped;
      });
    },
    [key, min, max]
  );

  const reset = useCallback(() => setWidth(defaultWidth), [defaultWidth, setWidth]);
  return [width, setWidth, reset];
}

interface SplitResizerProps {
  /** Called with the incremental horizontal delta (px) on each mousemove. */
  onResize: (deltaX: number) => void;
  /** Optional double-click handler to reset the pane width to default. */
  onReset?: () => void;
  title?: string;
}

export const SplitResizer: React.FC<SplitResizerProps> = ({
  onResize,
  onReset,
  title = 'Drag to resize (double-click to reset)',
}) => {
  const [dragging, setDragging] = useState(false);

  const handleMouseDown = (e: React.MouseEvent) => {
    e.preventDefault();
    let lastX = e.clientX;
    setDragging(true);

    const onMove = (ev: MouseEvent) => {
      const dx = ev.clientX - lastX;
      lastX = ev.clientX;
      if (dx !== 0) onResize(dx);
    };
    const onUp = () => {
      setDragging(false);
      document.body.classList.remove('is-resizing');
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };

    document.body.classList.add('is-resizing');
    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  };

  useEffect(() => {
    return () => {
      document.body.classList.remove('is-resizing');
    };
  }, []);

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      className={`split-resizer ${dragging ? 'dragging' : ''}`}
      onMouseDown={handleMouseDown}
      onDoubleClick={onReset}
      title={title}
    />
  );
};
