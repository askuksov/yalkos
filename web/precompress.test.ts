import { randomBytes } from 'node:crypto'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { brotliDecompressSync, gunzipSync } from 'node:zlib'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { precompressDir } from './precompress.ts'

const text = (size: number) => 'export const value = "compress me";\n'.repeat(Math.ceil(size / 36)).slice(0, size)

describe('precompressDir', () => {
  let dir: string

  beforeEach(async () => {
    dir = await mkdtemp(join(tmpdir(), 'precompress-'))
  })

  afterEach(async () => {
    await rm(dir, { recursive: true, force: true })
  })

  it('writes .br and .gz that decompress to the original', async () => {
    const original = text(4096)
    await writeFile(join(dir, 'big.js'), original)

    await precompressDir(dir)

    expect(brotliDecompressSync(await readFile(join(dir, 'big.js.br'))).toString()).toBe(original)
    expect(gunzipSync(await readFile(join(dir, 'big.js.gz'))).toString()).toBe(original)
  })

  it('skips small, non-text and incompressible files', async () => {
    await writeFile(join(dir, 'small.css'), text(100))
    await writeFile(join(dir, 'image.png'), text(4096))
    await writeFile(join(dir, 'random.json'), randomBytes(4096))

    await precompressDir(dir)

    for (const name of ['small.css', 'image.png', 'random.json']) {
      expect(existsSync(join(dir, `${name}.br`)), `${name}.br`).toBe(false)
      expect(existsSync(join(dir, `${name}.gz`)), `${name}.gz`).toBe(false)
    }
  })

  it('skips source maps', async () => {
    await writeFile(join(dir, 'big.js.map'), text(4096))

    await precompressDir(dir)

    expect(existsSync(join(dir, 'big.js.map.br'))).toBe(false)
    expect(existsSync(join(dir, 'big.js.map.gz'))).toBe(false)
  })

  it('walks nested directories', async () => {
    await mkdir(join(dir, 'sub'))
    await writeFile(join(dir, 'sub', 'deep.css'), text(4096))

    await precompressDir(dir)

    expect(existsSync(join(dir, 'sub', 'deep.css.gz'))).toBe(true)
  })

  it('does not compress its own output twice', async () => {
    await writeFile(join(dir, 'big.js'), text(4096))

    await precompressDir(dir)
    await precompressDir(dir)

    for (const name of ['big.js.br.gz', 'big.js.br.br', 'big.js.gz.br', 'big.js.gz.gz']) {
      expect(existsSync(join(dir, name)), name).toBe(false)
    }
  })

  it('treats a missing directory as nothing to do', async () => {
    await expect(precompressDir(join(dir, 'nope'))).resolves.toBeUndefined()
  })
})
