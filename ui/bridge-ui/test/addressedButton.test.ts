import { createElement, type MouseEvent, type ReactElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it, vi } from 'vitest'
import { AddressedButton, type AddressedButtonProps } from '../src/components/AddressedButton'

const markup = (props: AddressedButtonProps) => renderToStaticMarkup(createElement(AddressedButton, props))

/** The click handler it puts on what it draws, called with a click held down with `keys`. */
function click(props: AddressedButtonProps, keys: Partial<Record<'ctrlKey' | 'metaKey' | 'shiftKey' | 'altKey', boolean>> = {}) {
  const event = { ctrlKey: false, metaKey: false, shiftKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...keys }
  const drawn = AddressedButton(props) as ReactElement<{ onClick: (event: MouseEvent<HTMLElement>) => void }>
  drawn.props.onClick(event as unknown as MouseEvent<HTMLElement>)
  return event
}

describe('AddressedButton', () => {
  it('is a link with the address, under the base the page is mounted at', () => {
    const html = renderToStaticMarkup(createElement(MemoryRouter, { basename: '/ui', initialEntries: ['/ui/'] },
      createElement(AddressedButton, { href: '/chat?session=br_1', onPress: () => {}, className: 'row' }, 'Port the parser')))
    expect(html).toContain('<a ')
    expect(html).toContain('href="/ui/chat?session=br_1"')
    expect(html).toContain('class="bc-addressed-button row"')
    expect(html).toContain('draggable="false"')
  })

  it('is a plain button with no address, and when it cannot be pressed', () => {
    expect(markup({ href: null, onPress: () => {} })).toMatch(/^<button type="button"/)
    expect(markup({ href: '/chat', onPress: () => {}, disabled: true })).toMatch(/^<button type="button".*disabled/)
  })

  it('opens in place on a plain click, and never follows the link too', () => {
    const onPress = vi.fn()
    const event = click({ href: '/chat', onPress })
    expect(onPress).toHaveBeenCalledOnce()
    expect(event.preventDefault).toHaveBeenCalledOnce()
  })

  it.each(['ctrlKey', 'metaKey', 'shiftKey', 'altKey'] as const)('leaves a click with %s to the browser, and to it alone', (key) => {
    const onPress = vi.fn()
    const event = click({ href: '/chat', onPress }, { [key]: true })
    expect(onPress).not.toHaveBeenCalled()
    expect(event.preventDefault).not.toHaveBeenCalled()
    expect(event.stopPropagation).toHaveBeenCalledOnce()
  })
})
