// Inventory the actual core drivers separately from tests executed on moonrun.
// None can run through the WASI host alone. Flag any change to that assumption.
import { readFileSync, readdirSync } from 'node:fs'
import { basename, join } from 'node:path'
import assert from 'node:assert/strict'

const target = process.argv[2]
const mode = process.argv[3] ?? 'full'
assert(['fast', 'full'].includes(mode), 'expected fast or full')
console.log('kind\tdriver\tGoEngine\tmissing host interface')
for (const kind of mode === 'full' ? ['test', 'bench'] : ['test']) {
  const dir = join(process.env.MOON_HOME, 'lib/core/_build', target, 'release', kind)
  const files = readdirSync(dir, { recursive: true }).filter(
    file => file.endsWith('.wasm') && !basename(file).startsWith('.')
  )
  assert(files.length > 0, 'no ' + kind + ' drivers')
  for (const file of files.sort()) {
    const mod = new WebAssembly.Module(readFileSync(join(dir, file)))
    const imports = WebAssembly.Module.imports(mod)
    const missing = imports.find(i => i.module === '__moonbit_fs_unstable' && i.name === 'begin_read_string')
    assert(missing, 'recheck GoEngine eligibility for ' + file)
    console.log([kind, file, 'disabled', missing.module + '.' + missing.name].join('\t'))
  }
}
