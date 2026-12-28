import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

/** The full-window frame of the picture viewer and the side-by-side view: a modal dialog,
 *  so it stands above the chat and above another viewer that opened it. The button marked
 *  `data-first-focus` has the focus when it opens. */
export function ViewerDialog({ label, onBack, children }: {
  label: string
  /** Escape or a phone's Back, when nothing inside took it. */
  onBack: () => void
  children: ReactNode
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  // The page under the viewer must not scroll while it is open.
  useLayoutEffect(() => {
    const element = dialog.current!
    element.showModal()
    element.querySelector<HTMLElement>('[data-first-focus]')?.focus()
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      element.close()
      document.body.style.overflow = previous
    }
  }, [])
  return createPortal(
    <dialog className="bc-gallery bc-image-viewer" ref={dialog} aria-label={label}
      onCancel={event => {
        event.preventDefault()
        onBack()
      }}>
      {children}
    </dialog>,
    document.body,
  )
}
