import { BlobReader, ZipReader, type FileEntry } from '@zip.js/zip.js'

// Bound both the directory scan and the bytes we pass to srcDoc. The upload
// limit applies to the compressed archive, which can be much smaller.
const maximumPageBytes = 64 * 1024 * 1024
const maximumEntries = 1024

export async function readViewerArchive(archive: Blob, signal: AbortSignal): Promise<string> {
  const reader = new ZipReader(new BlobReader(archive))
  try {
    let page: FileEntry | undefined
    let count = 0
    for await (const entry of reader.getEntriesGenerator()) {
      signal.throwIfAborted()
      if (++count > maximumEntries) throw new Error('Too many files to preview this archive.')
      if (entry.directory || entry.filename.startsWith('__MACOSX/') || !/\.html?$/i.test(entry.filename)) continue
      if (page) throw new Error('This archive has several HTML pages. Share one self-contained page to view it here.')
      page = entry
    }
    if (!page) throw new Error('This archive contains no HTML viewer.')
    if (page.encrypted) throw new Error('The viewer is password protected.')
    const limitError = 'The viewer exceeds the 64 MiB preview limit.'
    if (page.uncompressedSize > maximumPageBytes) throw new Error(limitError)
    let bytes = 0
    const decoder = new TextDecoder()
    const parts: string[] = []
    await page.getData(new WritableStream<Uint8Array>({
      write(chunk) {
        bytes += chunk.length
        if (bytes > maximumPageBytes) throw new Error(limitError)
        parts.push(decoder.decode(chunk, { stream: true }))
      },
    }), { signal, checkSignature: true })
    parts.push(decoder.decode())
    return parts.join('')
  } finally {
    await reader.close()
  }
}
