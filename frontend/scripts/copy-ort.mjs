import { copyFileSync, existsSync, mkdirSync, rmSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

// ort.bundle.min.mjs (default ESM entry of onnxruntime-web) only loads these
// two JSEP runtime assets from ort.env.wasm.wasmPaths ('/ort/').
const REQUIRED_FILES = [
  'ort-wasm-simd-threaded.jsep.mjs',
  'ort-wasm-simd-threaded.jsep.wasm',
]

const root = dirname(dirname(fileURLToPath(import.meta.url)))
const src = join(root, 'node_modules', 'onnxruntime-web', 'dist')
const dst = join(root, 'public', 'ort')

rmSync(dst, { recursive: true, force: true })
mkdirSync(dst, { recursive: true })
for (const f of REQUIRED_FILES) {
  const from = join(src, f)
  if (!existsSync(from)) {
    throw new Error(`Missing required onnxruntime-web asset: ${from}`)
  }
  copyFileSync(from, join(dst, f))
}
