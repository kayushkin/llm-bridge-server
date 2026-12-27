import { describe, expect, it } from 'vitest'
import {
  constrainedEnd, cropBetween, cropGripAt, dragCrop, EMPTY_MARKUP, exportScale, historyOf, markAt, markedUpName, markupIsEmpty, markupMessage,
  moveMark, nextMarkId, recordChange, redo, removeMark, replaceMark, strokeUnit, undo, withoutBlankWords,
  type Markup, type NoteMark, type SpanMark,
} from '../src/imageMarkup'

const size = { width: 1000, height: 600 }
const note = (id: number, text: string): NoteMark => ({ id, kind: 'note', at: { x: 100 * id, y: 100 }, text, color: '#f03e3e', weight: 1 })
const box: SpanMark = { id: 5, kind: 'box', from: { x: 200, y: 200 }, to: { x: 400, y: 300 }, color: '#f03e3e', weight: 1 }

describe('cropping', () => {
  it('takes either direction of drag, inside the picture', () => {
    expect(cropBetween({ x: 900, y: 500 }, { x: 700, y: 900 }, size)).toEqual({ x: 700, y: 500, width: 200, height: 100 })
    expect(cropBetween({ x: 10, y: 10 }, { x: 13, y: 300 }, size)).toBeNull()
  })
  it('takes hold of a corner, an edge or the middle', () => {
    const crop = { x: 100, y: 100, width: 200, height: 100 }
    expect(cropGripAt(crop, { x: 102, y: 98 }, 8)).toBe('nw')
    expect(cropGripAt(crop, { x: 200, y: 203 }, 8)).toBe('s')
    expect(cropGripAt(crop, { x: 200, y: 150 }, 8)).toBe('inside')
    expect(cropGripAt(crop, { x: 50, y: 150 }, 8)).toBeNull()
  })
  it('never turns inside out or leaves the picture', () => {
    const crop = { x: 100, y: 100, width: 200, height: 100 }
    expect(dragCrop(crop, 'inside', 5000, -5000, size)).toEqual({ x: 800, y: 0, width: 200, height: 100 })
    expect(dragCrop(crop, 'w', 900, 0, size)).toEqual({ x: 292, y: 100, width: 8, height: 100 })
    expect(dragCrop(crop, 'se', 5000, 5000, size)).toEqual({ x: 100, y: 100, width: 900, height: 500 })
  })
})

describe('marks', () => {
  const markup: Markup = { crop: null, marks: [note(1, 'one'), box] }
  it('finds the ink of a box and not its hollow middle', () => {
    expect(markAt(markup, { x: 202, y: 250 }, 6, 2)?.id).toBe(5)
    expect(markAt(markup, { x: 300, y: 250 }, 6, 2)).toBeNull()
    expect(markAt(markup, { x: 104, y: 100 }, 0, 2)?.id).toBe(1)
  })
  it('moves, replaces and removes by id', () => {
    const moved = replaceMark(markup, moveMark(box, 10, -5))
    expect(moved.marks[1]).toMatchObject({ from: { x: 210, y: 195 }, to: { x: 410, y: 295 } })
    expect(removeMark(moved, 1).marks.map((mark) => mark.id)).toEqual([5])
    expect(nextMarkId(markup)).toBe(6)
  })
  it('holds a line to 45° and a box to a square', () => {
    const end = constrainedEnd('arrow', { x: 0, y: 0 }, { x: 100, y: 8 })
    expect(end.y).toBeCloseTo(0)
    expect(constrainedEnd('box', { x: 0, y: 0 }, { x: -30, y: 80 })).toEqual({ x: -80, y: 80 })
  })
  it('draws thicker on a bigger picture', () => {
    expect(strokeUnit({ width: 4000, height: 3000 })).toBeGreaterThan(strokeUnit(size))
  })
})

it('undoes and does again one finished change at a time', () => {
  const first = { ...EMPTY_MARKUP, marks: [note(1, 'one')] }
  const second = { ...first, marks: [...first.marks, box] }
  let history = recordChange(recordChange(historyOf(EMPTY_MARKUP), first), second)
  history = undo(history)
  expect(history.present).toBe(first)
  expect(redo(history).present).toBe(second)
  expect(recordChange(history, EMPTY_MARKUP).future).toEqual([])
  expect(undo(historyOf(EMPTY_MARKUP)).present).toBe(EMPTY_MARKUP)
})

describe('the message', () => {
  it('numbers the notes as the picture does, leaving out pins with no words', () => {
    const markup: Markup = { crop: null, marks: [note(1, ' '), note(2, 'too\n bright'), note(3, 'good')] }
    expect(withoutBlankWords(markup).marks).toHaveLength(2)
    expect(markupMessage(markup, 'Fix these', 'file_000001')).toBe(
      'Fix these\n\nNotes on the picture (marked up from file_000001):\n1. too bright\n2. good')
  })
  it('says what it is when nothing was written', () => {
    expect(markupMessage(EMPTY_MARKUP, '', 'file_000001')).toBe('Picture from file_000001.')
    expect(markupMessage({ ...EMPTY_MARKUP, marks: [box] }, '', 'file_000001', 'Showing the front.')).toBe('Marked up from file_000001.\n\nShowing the front.')
    expect(markupIsEmpty({ crop: null, marks: [note(1, '')] })).toBe(true)
  })
  it('names a copy of a copy once', () => {
    expect(markedUpName('Lamp.webp', 'png')).toBe('Lamp marked up.png')
    expect(markedUpName('Lamp marked up.png', 'jpg')).toBe('Lamp marked up.jpg')
  })
})

it('exports a picture too big for a phone smaller', () => {
  expect(exportScale({ width: 1000, height: 1000 })).toBe(1)
  expect(exportScale({ width: 8000, height: 8000 })).toBe(0.5)
})
