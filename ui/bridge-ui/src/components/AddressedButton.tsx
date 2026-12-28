import type { HTMLAttributes, JSX, KeyboardEvent, MouseEvent, ReactNode } from 'react'
import { asksForANewTabOrWindow } from '../newTabClicks'
import { PageLink } from './PageLink'

export type AddressedButtonProps = {
  /** The address of what the control opens or is about, as this library's routes are
   *  written. Null when it has none, which draws a plain `<button>`. */
  href: string | null
  /** What a plain click does, in place. */
  onPress: (event: MouseEvent<HTMLElement>) => void
  disabled?: boolean
  children?: ReactNode
} & Omit<HTMLAttributes<HTMLElement>, 'onClick' | 'children'>

/**
 * A button that opens something in place, and has that thing's address.
 *
 * A plain click runs `onPress`. A middle click, Ctrl or Cmd click, Shift click and
 * the browser's link menu are the browser's, as on any link: a new tab, a new
 * window, copy the address. So **a control that opens a record or a page is one of
 * these, not a `<button>`**, which gives the browser nothing to open.
 *
 * It is announced as a link. A control whose plain click does something else, such
 * as unfolding a card about the chat it links to, passes `role="button"`, and Space
 * then presses it as it presses a button.
 *
 * `.bc-addressed-button` gives the link what the browser gives a button, at no
 * specificity, so a class written for a button draws the same on either.
 */
export function AddressedButton({ href, onPress, disabled = false, className, children, ...props }: AddressedButtonProps): JSX.Element {
  // A link cannot be disabled, so a control that cannot be pressed is a button.
  if (href === null || disabled) {
    return (
      <button type="button" className={className} disabled={disabled} onClick={onPress} {...props}>
        {children}
      </button>
    )
  }
  const onClick = (event: MouseEvent<HTMLAnchorElement>): void => {
    if (asksForANewTabOrWindow(event)) {
      // The browser's click. A row around this link must not also open in place.
      event.stopPropagation()
      return
    }
    event.preventDefault()
    onPress(event)
  }
  const onKeyDown = (event: KeyboardEvent<HTMLAnchorElement>): void => {
    props.onKeyDown?.(event)
    // Only from the link itself: a space typed into a field inside it is text.
    if (props.role !== 'button' || event.key !== ' ' || event.defaultPrevented || event.target !== event.currentTarget) return
    event.preventDefault()
    event.currentTarget.click()
  }
  return (
    // Never draggable: a link that leaves the page in the middle of a drag gets no
    // `dragend`, and Chrome on Windows then takes no clicks (see the prompt's Traps).
    <PageLink draggable={false} {...props} href={href} className={['bc-addressed-button', className].filter(Boolean).join(' ')} onClick={onClick} onKeyDown={onKeyDown}>
      {children}
    </PageLink>
  )
}
