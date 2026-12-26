// Inventory the actual core drivers separately from tests executed on moonrun.
// None can run through the WASI host alone. Flag any change to that assumption.
import { readFileSync, readdirSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { basename, join } from 'node:path'
import assert from 'node:assert/strict'

const target = process.argv[2]
const mode = process.argv[3] ?? 'full'
assert(['wasm', 'wasm-gc'].includes(target), 'expected wasm or wasm-gc')
assert(['fast', 'full'].includes(mode), 'expected fast or full')
console.log('kind\tdriver\tGoEngine\tmissing host interface\tsha256\timports')
for (const kind of mode === 'full' ? ['test', 'bench'] : ['test']) {
  const dir = join(process.env.MOON_HOME, 'lib/core/_build', target, 'release', kind)
  const files = readdirSync(dir, { recursive: true }).filter(
    file => file.endsWith('.wasm') && !basename(file).startsWith('.')
  )
  assert(files.length > 0, 'no ' + kind + ' drivers')
  for (const file of files.sort()) {
    const raw = readFileSync(join(dir, file))
    const sha256 = createHash('sha256').update(raw).digest('hex')
    const mod = new WebAssembly.Module(raw)
    const imports = WebAssembly.Module.imports(mod)
    const missing = imports.find(i => i.module === '__moonbit_fs_unstable' && i.name === 'begin_read_string')
    assert(missing, 'recheck GoEngine eligibility for ' + file)
    console.log([kind, file, 'disabled', missing.module + '.' + missing.name, sha256,
      JSON.stringify(imports)].join('\t'))
  }
}
