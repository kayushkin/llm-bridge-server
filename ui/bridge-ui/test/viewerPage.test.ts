import { gzipSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { joinRows, readArchivedFile } from '../src/viewerKit/archive'
import { hostMessage, isHostMessage, MAXIMUM_SNAPSHOT_BYTES, pageMessage, readPageMessage, VIEWER_PROTOCOL } from '../src/viewerKit/hostMessages'
import { backgroundReachedFromEdge } from '../src/viewerKit/pictureLayer'
import { describeSingleModel, FEATURE_NAMES, matchesPartName, STANDARD_VIEWS } from '../src/viewerKit/viewerDescription'

const base64 = (bytes: Uint8Array | number[]) => Buffer.from(bytes).toString('base64')

describe('the files in a page', () => {
  it('puts bytes split by position back into rows', () => {
    // Rows (1,10) (3,9) (250,8): first bytes together, then second bytes.
    expect([...joinRows(new Uint8Array([1, 3, 250, 10, 9, 8]), 2, false)]).toEqual([1, 10, 3, 9, 250, 8])
    expect([...joinRows(new Uint8Array([1, 2, 247, 10, 255, 255]), 2, true)]).toEqual([1, 10, 3, 9, 250, 8])
    expect(() => joinRows(new Uint8Array(5), 2, false)).toThrow('rows of 2')
  })
  it('reads a file from chunks another file shares', async () => {
    const archive = {
      chunks: [{ data: base64([7, 7]) }, { data: base64(gzipSync(new Uint8Array([1, 2, 247, 10, 255, 255]))), gzip: true, stride: 2, delta: true }],
      files: { 'a.glb': { size: 8, chunks: [0, 1] }, 'b.glb': { size: 4, chunks: [0, 0] }, 'cut.glb': { size: 9, chunks: [0, 1] }, 'long.glb': { size: 3, chunks: [0, 0] } },
    }
    expect([...(await readArchivedFile(archive, 'a.glb'))]).toEqual([7, 7, 1, 10, 3, 9, 250, 8])
    expect([...(await readArchivedFile(archive, 'b.glb'))]).toEqual([7, 7, 7, 7])
    await expect(readArchivedFile(archive, 'cut.glb')).rejects.toThrow('should be 9')
    await expect(readArchivedFile(archive, 'long.glb')).rejects.toThrow('longer than')
    await expect(readArchivedFile(archive, 'missing.glb')).rejects.toThrow('no file named')
  })
})

describe('what the chat accepts from a page', () => {
  const picture = new Blob([new Uint8Array(3)], { type: 'image/png' })
  it('reads the three messages a page can send', () => {
    expect(readPageMessage(pageMessage({ type: 'ready' }))).toEqual({ type: 'ready' })
    expect(readPageMessage(pageMessage({ type: 'close' }))).toEqual({ type: 'close' })
    const read = readPageMessage(pageMessage({ type: 'mark-up', picture, name: 'x'.repeat(400), showing: 'y'.repeat(9000) }))
    expect(read).toMatchObject({ type: 'mark-up', picture, name: 'x'.repeat(200), showing: 'y'.repeat(8000) })
  })
  it('drops anything else', () => {
    const base = { protocol: VIEWER_PROTOCOL, type: 'mark-up', picture, name: 'a.png', showing: '' }
    for (const bad of [
      null, 'ready', { type: 'ready' }, { protocol: 'other', type: 'ready' }, { protocol: VIEWER_PROTOCOL, type: 'send' },
      { ...base, picture: 'data:image/png;base64,' }, { ...base, picture: new Blob(['<svg/>'], { type: 'image/svg+xml' }) },
      { ...base, name: undefined }, { ...base, showing: 3 },
    ]) expect(readPageMessage(bad)).toBeNull()
    const huge = new Blob([], { type: 'image/png' })
    Object.defineProperty(huge, 'size', { value: MAXIMUM_SNAPSHOT_BYTES + 1 })
    expect(readPageMessage({ ...base, picture: huge })).toBeNull()
  })
  it('tells the page it is in a chat', () => {
    expect(isHostMessage(hostMessage())).toBe(true)
    expect(isHostMessage({ type: 'host' })).toBe(false)
  })
})

describe('clearing the paper round a drawing', () => {
  const paper = [252, 239, 225]
  const drawing = (width: number, height: number, colorAt: (x: number, y: number) => number[]) => {
    const pixels = new Uint8ClampedArray(width * height * 4)
    for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) pixels.set([...colorAt(x, y), 255], (y * width + x) * 4)
    return pixels
  }
  it('reaches the paper, not pale cloth or paper-colored patches inside the figure', () => {
    const pixels = drawing(9, 9, (x, y) => {
      const inside = x >= 2 && x <= 6 && y >= 2 && y <= 6
      if (!inside) return paper
      if (x === 4 && y === 4) return paper
      return [238, 226, 206]
    })
    const reached = backgroundReachedFromEdge(pixels, 9, 9)!
    expect(reached[0]).toBe(1)
    expect(reached[2 * 9 + 2]).toBe(0)
    expect(reached[4 * 9 + 4]).toBe(0)
    expect(reached.reduce((sum, value) => sum + value, 0)).toBe(81 - 25)
  })
  it('leaves a picture with transparency alone', () => {
    expect(backgroundReachedFromEdge(new Uint8ClampedArray(9 * 9 * 4), 9, 9)).toBeNull()
  })
})

describe('descriptions', () => {
  it('names parts whole or by how they start', () => {
    expect(matchesPartName('Hair', 'Hair')).toBe(true)
    expect(matchesPartName('Hair', 'Hair back')).toBe(false)
    expect(matchesPartName('Hair*', 'Hair back')).toBe(true)
  })
  it('gives a lone model no title, since the page round it has its name', () => {
    expect(describeSingleModel('Lamp post.glb')).toEqual({ title: '', subjects: [{ name: 'Lamp post', versions: [{ name: 'Lamp post', model: 'Lamp post.glb' }] }] })
  })
  it('offers a high and a top view, which flat sheets leave out', () => {
    expect(STANDARD_VIEWS.map((view) => view.pitch)).toEqual(expect.arrayContaining([42, 75]))
    expect(FEATURE_NAMES).toContain('notes')
  })
})
