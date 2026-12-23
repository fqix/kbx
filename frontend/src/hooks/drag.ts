// Dragging with pointer events, so that it does not depend on how each
// platform's webview supports HTML drag and drop.
import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";

const THRESHOLD = 5; // pixels before a press becomes a drag

/** An item being dragged and the pointer's position. */
export interface Dragging<T> {
  item: T;
  x: number;
  y: number;
}

/**
 * Lets items be dragged. start goes on their onPointerDown; onDrop gets the
 * item and the pointer's position where it was let go. Escape cancels a drag,
 * and the click that ends one is swallowed.
 */
export function useDrag<T>(onDrop: (d: Dragging<T>) => void) {
  const [dragging, setDragging] = useState<Dragging<T> | null>(null);
  const drop = useRef(onDrop);
  drop.current = onDrop;
  const stop = useRef(() => {});
  useEffect(() => () => stop.current(), []);

  const start = (e: ReactPointerEvent, item: T) => {
    if (e.button !== 0 || e.ctrlKey) return; // ctrl+click opens the context menu on macOS
    const from = { x: e.clientX, y: e.clientY };
    let last: Dragging<T> | null = null;
    let canceled = false;
    const cancel = () => {
      canceled = true;
      setDragging(null);
    };
    const move = (ev: PointerEvent) => {
      if (canceled || (!last && Math.hypot(ev.clientX - from.x, ev.clientY - from.y) < THRESHOLD)) return;
      last = { item, x: ev.clientX, y: ev.clientY };
      setDragging(last);
    };
    const up = () => {
      const d = last;
      if (d) {
        const swallow = (c: MouseEvent) => c.stopPropagation();
        window.addEventListener("click", swallow, { capture: true, once: true });
        window.setTimeout(() => window.removeEventListener("click", swallow, true));
      }
      const dropped = d && !canceled;
      end();
      if (dropped) drop.current(d);
    };
    const key = (k: KeyboardEvent) => {
      if (k.key !== "Escape" || !last) return;
      k.stopPropagation();
      cancel();
    };
    const end = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", end);
      window.removeEventListener("pointerdown", end, true);
      window.removeEventListener("keydown", key, true);
      setDragging(null);
    };
    stop.current = end;
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", end);
    window.addEventListener("pointerdown", end, true); // the release was missed; this press is not part of the drag
    window.addEventListener("keydown", key, true);
  };
  return { dragging, start };
}
