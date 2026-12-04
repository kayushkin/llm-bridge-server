import { describe, expect, it } from 'vitest'
import {
  TOOLTIP_ATTRIBUTE,
  TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS,
  TOOLTIP_WARM_MILLISECONDS,
  createTooltipTiming,
  tooltip,
  tooltipPlacement,
  type TooltipShown,
  type TooltipTimers,
} from '../src/tooltip'

/** A clock the test moves by hand. */
function handClock() {
  let now = 0
  let nextHandle = 1
  const pending = new Map<number, { at: number; callback: () => void }>()
  const timers: TooltipTimers = {
    set(callback, milliseconds) {
      const handle = nextHandle++
      pending.set(handle, { at: now + milliseconds, callback })
      return handle
    },
    clear(handle) {
      pending.delete(handle as number)
    },
  }
  const advance = (milliseconds: number) => {
    const until = now + milliseconds
    for (;;) {
      const due = [...pending.entries()].filter(([, timer]) => timer.at <= until).sort((a, b) => a[1].at - b[1].at)[0]
      if (!due) break
      pending.delete(due[0])
      now = due[1].at
      due[1].callback()
    }
    now = until
  }
  return { timers, advance, pendingCount: () => pending.size }
}

function timingUnderTest() {
  const clock = handClock()
  const changes: (TooltipShown<string> | null)[] = []
  const timing = createTooltipTiming<string>(clock.timers, shown => changes.push(shown))
  const shown = () => (changes.length ? changes[changes.length - 1] : null)
  return { ...clock, timing, changes, shown }
}

describe('the first hover label', () => {
  it('waits for the pointer to rest before it shows', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS - 1)
    expect(shown()).toBeNull()
    advance(1)
    expect(shown()).toEqual({ target: 'archive', cause: 'pointer', instant: false })
  })

  it('never shows for a pointer that only crosses the element', () => {
    const { timing, advance, changes, pendingCount } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(50)
    timing.pointerLeft()
    advance(5000)
    expect(changes).toEqual([])
    expect(pendingCount()).toBe(0)
  })

  it('shows nothing when the pointer sweeps across a row of elements', () => {
    const { timing, advance, changes } = timingUnderTest()
    for (const target of ['search', 'filters', 'work graph', 'projects']) {
      timing.pointerEntered(target)
      advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS - 100)
    }
    timing.pointerLeft()
    advance(5000)
    expect(changes).toEqual([])
  })

  it('does not start its wait again as the pointer crosses the element\'s children', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(300)
    timing.pointerEntered('archive')
    advance(100)
    expect(shown()?.target).toBe('archive')
  })
})

describe('the labels after the first', () => {
  it('show at once, and marked to be drawn with no entrance, while one is up', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('filters')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pointerEntered('work graph')
    expect(shown()).toEqual({ target: 'work graph', cause: 'pointer', instant: true })
  })

  it('show at once across a gap between two elements', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('filters')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pointerLeft()
    expect(shown()).toBeNull()
    advance(TOOLTIP_WARM_MILLISECONDS - 1)
    timing.pointerEntered('work graph')
    expect(shown()).toEqual({ target: 'work graph', cause: 'pointer', instant: true })
  })

  it('wait again once no label has been up for a while', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('filters')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pointerLeft()
    advance(TOOLTIP_WARM_MILLISECONDS)
    timing.pointerEntered('work graph')
    expect(shown()).toBeNull()
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    expect(shown()).toEqual({ target: 'work graph', cause: 'pointer', instant: false })
  })

  it('stay instant however long the person reads down the row', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('filters')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    for (const target of ['work graph', 'projects', 'collapse']) {
      advance(4000)
      timing.pointerLeft()
      advance(TOOLTIP_WARM_MILLISECONDS - 50)
      timing.pointerEntered(target)
      expect(shown()).toEqual({ target, cause: 'pointer', instant: true })
    }
  })
})

describe('a press', () => {
  it('takes the label down and keeps it down while the pointer stays on the element', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pressed()
    expect(shown()).toBeNull()
    timing.pointerEntered('archive')
    advance(5000)
    expect(shown()).toBeNull()
  })

  it('stops a label that was still waiting', () => {
    const { timing, advance, changes } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(100)
    timing.pressed()
    advance(5000)
    expect(changes).toEqual([])
  })

  it('lets the label back once the pointer has left and returned', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pressed()
    timing.pointerLeft()
    advance(TOOLTIP_WARM_MILLISECONDS)
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    expect(shown()?.target).toBe('archive')
  })

  it('does not silence the next element the pointer moves to', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pressed()
    timing.pointerEntered('rename')
    expect(shown()).toEqual({ target: 'rename', cause: 'pointer', instant: true })
  })
})

describe('a dismissal (Escape, or the element moved or went)', () => {
  it('takes the label down until the pointer leaves and returns', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.dismissed()
    expect(shown()).toBeNull()
    timing.pointerEntered('archive')
    advance(5000)
    expect(shown()).toBeNull()
  })
})

describe('keyboard focus', () => {
  it('shows the label at once', () => {
    const { timing, shown } = timingUnderTest()
    timing.keyboardFocused('filters')
    expect(shown()).toEqual({ target: 'filters', cause: 'keyboard', instant: true })
  })

  it('takes it down when focus moves on', () => {
    const { timing, shown } = timingUnderTest()
    timing.keyboardFocused('filters')
    timing.focusLeft()
    expect(shown()).toBeNull()
  })

  it('keeps its label when the pointer leaves some other element', () => {
    const { timing, shown } = timingUnderTest()
    timing.keyboardFocused('filters')
    timing.pointerLeft()
    expect(shown()?.target).toBe('filters')
  })

  it('does not take down a label the pointer put up', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.focusLeft()
    expect(shown()?.target).toBe('archive')
  })

  it('cancels a pointer label that was still waiting', () => {
    const { timing, advance, shown } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(100)
    timing.keyboardFocused('filters')
    advance(5000)
    expect(shown()?.target).toBe('filters')
  })
})

describe('dispose', () => {
  it('leaves no timer running', () => {
    const { timing, advance, pendingCount } = timingUnderTest()
    timing.pointerEntered('archive')
    advance(TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
    timing.pointerLeft()
    timing.pointerEntered('rename')
    timing.dispose()
    expect(pendingCount()).toBe(0)
  })
})

describe('the props that give an element a label', () => {
  it('carry the text in the attribute the layer reads', () => {
    expect(tooltip('Archive')).toEqual({ [TOOLTIP_ATTRIBUTE]: 'Archive' })
  })
  it('are empty when there is no text', () => {
    expect(tooltip(undefined)).toEqual({})
    expect(tooltip(null)).toEqual({})
    expect(tooltip('')).toEqual({})
  })
})

describe('where the label sits', () => {
  const viewport = { width: 1000, height: 800 }
  const label = { width: 100, height: 24 }

  it('is above its element and centered on it', () => {
    const placement = tooltipPlacement({ left: 400, top: 300, width: 20, height: 20 }, label, viewport, 405)
    expect(placement).toEqual({ left: 360, top: 270, side: 'top', originX: 50 })
  })

  it('goes below when there is no room above', () => {
    const placement = tooltipPlacement({ left: 400, top: 10, width: 20, height: 20 }, label, viewport, null)
    expect(placement.side).toBe('bottom')
    expect(placement.top).toBe(36)
  })

  it('stays above when neither side has room', () => {
    const placement = tooltipPlacement({ left: 400, top: 10, width: 20, height: 20 }, label, { width: 1000, height: 50 }, null)
    expect(placement.side).toBe('top')
  })

  it('stops at the left edge, and still grows from its element', () => {
    const placement = tooltipPlacement({ left: 4, top: 300, width: 20, height: 20 }, label, viewport, null)
    expect(placement.left).toBe(8)
    expect(placement.originX).toBe(6)
  })

  it('stops at the right edge', () => {
    const placement = tooltipPlacement({ left: 970, top: 300, width: 20, height: 20 }, label, viewport, null)
    expect(placement.left).toBe(892)
    expect(placement.originX).toBe(88)
  })

  it('sits at the pointer on a wide element, where the middle may be far away', () => {
    const placement = tooltipPlacement({ left: 100, top: 300, width: 600, height: 20 }, label, viewport, 150)
    expect(placement.left).toBe(100)
    expect(placement.originX).toBe(50)
  })

  it('sits at the middle of a wide element the keyboard focused', () => {
    const placement = tooltipPlacement({ left: 100, top: 300, width: 600, height: 20 }, label, viewport, null)
    expect(placement.left).toBe(350)
  })

  it('keeps to the left margin when the label is wider than the window', () => {
    const placement = tooltipPlacement({ left: 100, top: 300, width: 20, height: 20 }, { width: 400, height: 24 }, { width: 300, height: 800 }, null)
    expect(placement.left).toBe(8)
  })
})
