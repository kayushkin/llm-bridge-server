// The files inside a page `bridge-viewer` built (cmd/bridge-viewer/archive.go writes them).
//
// Versions of one model share most of their bytes, so a file is a list of chunks and a
// chunk is stored once however many files hold it. A chunk of vertex data is stored one
// byte position after another, each byte as its difference from the one before, which
// gzip packs far better than the interleaved original. What comes out is the original
// file, byte for byte.

export interface ArchivedChunk {
  /** Base64 of the stored bytes. */
  data: string
  gzip?: boolean
  /** Bytes in one row; set when the chunk was split by byte position. */
  stride?: number
  /** True when each byte is stored as its difference from the row before. */
  delta?: boolean
}

export interface Archive {
  chunks: ArchivedChunk[]
  files: Record<string, { size: number; chunks: number[] }>
}

function bytesOfBase64(text: string): Uint8Array<ArrayBuffer> {
  const binary = atob(text)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  return bytes
}

async function gunzip(bytes: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
  const stream = new Blob([bytes]).stream().pipeThrough(new DecompressionStream('gzip'))
  return new Uint8Array(await new Response(stream).arrayBuffer())
}

/** Puts bytes split by position back into rows. */
export function joinRows(split: Uint8Array, stride: number, delta: boolean): Uint8Array {
  const rows = split.length / stride
  if (!Number.isInteger(rows)) throw new Error(`A chunk of ${split.length} bytes does not divide into rows of ${stride}.`)
  const bytes = new Uint8Array(split.length)
  for (let position = 0; position < stride; position++) {
    let previous = 0
    for (let row = 0; row < rows; row++) {
      const stored = split[position * rows + row]!
      previous = delta ? (stored + previous) & 255 : stored
      bytes[row * stride + position] = previous
    }
  }
  return bytes
}

async function readChunk(chunk: ArchivedChunk): Promise<Uint8Array> {
  const stored = bytesOfBase64(chunk.data)
  const bytes = chunk.gzip ? await gunzip(stored) : stored
  return chunk.stride ? joinRows(bytes, chunk.stride, chunk.delta ?? false) : bytes
}

/** Reads one file out of the archive. */
export async function readArchivedFile(archive: Archive, name: string): Promise<Uint8Array> {
  const file = archive.files[name]
  if (!file) throw new Error(`This page holds no file named ${name}.`)
  const bytes = new Uint8Array(file.size)
  let at = 0
  for (const part of await Promise.all(file.chunks.map((index) => readChunk(archive.chunks[index]!)))) {
    if (at + part.length > file.size) throw new Error(`${name} is longer than its recorded ${file.size} bytes.`)
    bytes.set(part, at)
    at += part.length
  }
  if (at !== file.size) throw new Error(`${name} came out as ${at} bytes and should be ${file.size}.`)
  return bytes
}
