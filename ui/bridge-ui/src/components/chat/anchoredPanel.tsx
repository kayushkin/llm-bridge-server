// The pop-over a chip opens: where it sits beside the chip, when it shuts, and
// the portal it is drawn through. `useAnchoredPanel` is the pinned panel a click
// opens; `useAnchoredPlacement` places anything else anchored to a chip, such as
// the peek a hover shows.

import { useEffect, useLayoutEffect, useRef, useState, type JSX, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

/** Gap in px between the chip and its panel, and the margin the panel keeps
 *  from the viewport edge when it has to be nudged back inside. */
const PANEL_GAP = 4;
const VIEWPORT_MARGIN = 8;

/**
 * Open/close plus placement for the detail panel.
 *
 * ⚠️ The panel is rendered through a PORTAL onto document.body, and that is
 * load-bearing rather than stylistic. dash renders turns through `virtua`,
 * whose list-item wrapper carries `contain: layout style` — which creates a
 * stacking context. A panel positioned inside that item therefore has its
 * `z-index` scoped to the item, and the very next turn's prose paints straight
 * over it: measured, the element at the panel's own center point was a later
 * turn's `<p>`, so the buttons could be seen and not clicked. No z-index on the
 * panel can fix that from inside the containing block; escaping it can. The
 * portal also escapes the scroll container's `overflow`, which would otherwise
 * clip a panel opened on the last visible turn.
 *
 * The cost of the portal is that placement becomes manual: the panel is
 * `position: fixed` and anchored to the chip's measured rect, re-measured on
 * scroll and resize. `capture: true` on the scroll listener is required — the
 * turns list is an inner scroller and scroll events do not bubble to window.
 */
export function useAnchoredPanel(): {
  open: boolean;
  toggle: () => void;
  close: () => void;
  wrapRef: React.RefObject<HTMLSpanElement | null>;
  panelRef: React.RefObject<HTMLDivElement | null>;
  panelStyle: { top: number; left: number } | null;
} {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLSpanElement | null>(null);
  const panelRef = useRef<HTMLDivElement | null>(null);
  const panelStyle = useAnchoredPlacement(open, wrapRef, panelRef, { width: 280, height: 260 });

  useEffect(() => {
    if (!open) return;
    const onDocPointerDown = (e: MouseEvent): void => {
      const target = e.target as Node;
      // The panel is no longer a descendant of the wrapper, so "outside" has to
      // clear BOTH or every click inside the panel would close it.
      const insideChip = wrapRef.current?.contains(target) ?? false;
      // A chip inside this panel opens its own panel in another portal, which
      // the DOM does not place inside this one; React's events still pass
      // through this panel on the way up, and AnchoredPanel marks them.
      const insidePanel =
        (panelRef.current?.contains(target) ?? false) ||
        (panelRef.current !== null && (panelsAMouseDownPassedThrough.get(e)?.has(panelRef.current) ?? false));
      if (!insideChip && !insidePanel) setOpen(false);
    };
    const onKey = (e: KeyboardEvent): void => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onDocPointerDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDocPointerDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  return { open, toggle: () => setOpen((o) => !o), close: () => setOpen(false), wrapRef, panelRef, panelStyle };
}

/**
 * Where a pop-over anchored to a chip sits while it is shown: below the chip,
 * or above it when that would run off the bottom and there is more room above,
 * and nudged back inside the viewport. Null while hidden, and on the first pass
 * before anything is measured. `sizeBeforeMeasured` only has to be close
 * enough to avoid a visible jump.
 *
 * A chip that wraps over two lines is anchored by its last line's box, so the
 * pop-over sits under the words the eye ends on.
 */
export function useAnchoredPlacement(
  shown: boolean,
  anchorRef: React.RefObject<HTMLElement | null>,
  popoverRef: React.RefObject<HTMLElement | null>,
  sizeBeforeMeasured: { width: number; height: number },
): { top: number; left: number } | null {
  const [style, setStyle] = useState<{ top: number; left: number } | null>(null);

  useLayoutEffect(() => {
    if (!shown) {
      setStyle(null);
      return;
    }
    const place = (): void => {
      const anchor = anchorRef.current;
      if (!anchor) return;
      const whole = anchor.getBoundingClientRect();
      const lines = anchor.getClientRects();
      const lastLine = lines.length > 0 ? (lines[lines.length - 1] as DOMRect) : whole;
      const popoverHeight = popoverRef.current?.offsetHeight ?? sizeBeforeMeasured.height;
      const popoverWidth = popoverRef.current?.offsetWidth ?? sizeBeforeMeasured.width;

      // Below the chip, unless that would run off the bottom and there is more
      // room above — the usual dropdown flip.
      const roomBelow = window.innerHeight - whole.bottom;
      const roomAbove = whole.top;
      const placeAbove = roomBelow < popoverHeight + VIEWPORT_MARGIN && roomAbove > roomBelow;
      const rawTop = placeAbove ? whole.top - popoverHeight - PANEL_GAP : whole.bottom + PANEL_GAP;
      const rawLeft = placeAbove ? whole.left : lastLine.left;

      const maxTop = window.innerHeight - popoverHeight - VIEWPORT_MARGIN;
      const maxLeft = window.innerWidth - popoverWidth - VIEWPORT_MARGIN;
      setStyle({
        top: Math.max(VIEWPORT_MARGIN, Math.min(rawTop, Math.max(VIEWPORT_MARGIN, maxTop))),
        left: Math.max(VIEWPORT_MARGIN, Math.min(rawLeft, Math.max(VIEWPORT_MARGIN, maxLeft))),
      });
    };

    place();
    // capture:true — the turns list scrolls internally and its scroll events
    // never reach window on the bubble phase.
    window.addEventListener('scroll', place, true);
    window.addEventListener('resize', place);
    return () => {
      window.removeEventListener('scroll', place, true);
      window.removeEventListener('resize', place);
    };
    // The refs are stable objects, and the fallback size is only read before
    // the first measurement.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shown]);

  return style;
}

/** The panels a mousedown passed through in React's tree, which reaches a
 *  panel's own handler before the document's listener sees the event. A chip
 *  in a panel portals its own panel elsewhere in the DOM, so this is how a
 *  click in that inner panel keeps the outer one open. */
const panelsAMouseDownPassedThrough = new WeakMap<Event, Set<HTMLDivElement>>();

/** The portaled panel shell. Kept in one place so both chips share the
 *  placement, the ref wiring and the dialog semantics. */
export function AnchoredPanel({
  panelRef,
  panelStyle,
  label,
  refId,
  refKind,
  children,
}: {
  panelRef: React.RefObject<HTMLDivElement | null>;
  panelStyle: { top: number; left: number } | null;
  label: string;
  refId: string;
  refKind: string;
  children: ReactNode;
}): JSX.Element {
  return createPortal(
    <div
      ref={panelRef}
      className="ref-chip-panel"
      role="dialog"
      aria-label={label}
      // The portal puts this at the end of <body>, far from the chip it belongs
      // to, so it carries the same identifying attributes as the chip wrapper.
      // Without them the DOM cannot say which reference an open panel describes.
      data-ref-id={refId}
      data-ref-kind={refKind}
      onMouseDown={(event) => {
        const panel = panelRef.current;
        if (!panel) return;
        const passed = panelsAMouseDownPassedThrough.get(event.nativeEvent) ?? new Set<HTMLDivElement>();
        passed.add(panel);
        panelsAMouseDownPassedThrough.set(event.nativeEvent, passed);
      }}
      // Placement is inline because it is measured, not themeable. Everything
      // else about the panel's appearance stays in the host's stylesheet.
      // `visibility` hides the first, unmeasured paint rather than letting it
      // flash at the wrong place.
      style={{
        top: panelStyle?.top ?? 0,
        left: panelStyle?.left ?? 0,
        visibility: panelStyle ? 'visible' : 'hidden',
      }}
    >
      {children}
    </div>,
    document.body,
  );
}

