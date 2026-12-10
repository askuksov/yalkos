import { readdir, readFile, writeFile } from 'node:fs/promises'
import { extname, join } from 'node:path'
import { brotliCompressSync, constants, gzipSync } from 'node:zlib'
import type { Plugin } from 'vite'

// Text assets worth compressing; the Go server picks a .br or .gz copy by Accept-Encoding.
// Source maps are left out: Go has no MIME type for .map and would sniff the compressed bytes.
const extensions = new Set(['.js', '.css', '.svg', '.json'])
const minSize = 1024

// precompressDir writes brotli (.br) and gzip (.gz) copies next to every text file under dir,
// keeping a copy only when it is smaller than the original. A missing dir is not an error.
export async function precompressDir(dir: string): Promise<void> {
  let entries
  try {
    entries = await readdir(dir, { recursive: true, withFileTypes: true })
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return
    throw err
  }
  for (const entry of entries) {
    if (!entry.isFile() || !extensions.has(extname(entry.name))) continue
    const path = join(entry.parentPath, entry.name)
    const data = await readFile(path)
    if (data.length < minSize) continue
    const variants: [string, Buffer][] = [
      [
        '.br',
        brotliCompressSync(data, {
          params: {
            [constants.BROTLI_PARAM_QUALITY]: 11,
            [constants.BROTLI_PARAM_MODE]: constants.BROTLI_MODE_TEXT,
            [constants.BROTLI_PARAM_SIZE_HINT]: data.length,
          },
        }),
      ],
      ['.gz', gzipSync(data, { level: 9 })],
    ]
    for (const [suffix, compressed] of variants) {
      if (compressed.length < data.length) await writeFile(path + suffix, compressed)
    }
  }
}

// precompress compresses dist/assets after a production build; the dev server is untouched.
export function precompress(): Plugin {
  return {
    name: 'precompress',
    apply: 'build',
    async writeBundle(options) {
      if (options.dir) await precompressDir(join(options.dir, 'assets'))
    },
  }
}
