// The original FFT imports math.sin and math.cos. Supply those exact imports
// on V8, including for the WasmGC modules the wazero decoder cannot load yet.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import assert from 'node:assert/strict'

const programs = ['fft', 'fib', 'loop', 'quicksort', 'soli', 'takc', 'taku']
console.log('Node', process.version, 'V8', process.versions.v8)
for (const target of ['wasm', 'wasm-gc']) {
  const dir = join(process.argv[2], target)
  const files = readdirSync(dir).filter(name => name.endsWith('.wasm')).sort()
  assert.deepEqual(files, programs.map(name => name + '.wasm'))
  for (const file of files) {
    // The smoke job also compiles the original input without executing it.
    if (process.argv[3]) {
      await WebAssembly.compile(readFileSync(join(process.argv[3], target, file)))
      console.log(target, file, 'COMPILED')
    }
    const { instance } = await WebAssembly.instantiate(readFileSync(join(dir, file)), { math: Math })
    const start = performance.now()
    instance.exports.run()
    console.log(target, file, 'PASS', (performance.now() - start).toFixed(3), 'ms')
  }
}
