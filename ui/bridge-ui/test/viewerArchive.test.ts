import { BlobWriter, TextReader, ZipWriter } from '@zip.js/zip.js'
import { expect, it } from 'vitest'
import { readViewerArchive } from '../src/viewerArchive'

async function preview(...names: string[]) {
  const writer = new ZipWriter(new BlobWriter(), { useWebWorkers: false })
  for (const name of names) await writer.add(name, new TextReader('Contents of ' + name))
  return readViewerArchive(await writer.close(), new AbortController().signal)
}

it('reads the only page and skips licenses and Mac metadata', async () => {
  await expect(preview('license.txt', 'folder/Studio.HTML', '__MACOSX/._Studio.HTML')).resolves.toBe('Contents of folder/Studio.HTML')
})

it('refuses missing or ambiguous pages', async () => {
  await expect(preview('data.bin')).rejects.toThrow('no HTML')
  await expect(preview('a.html', 'b.htm')).rejects.toThrow('several HTML')
})
