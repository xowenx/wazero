// Binary equivalents of WebAssembly/spec/test/core/gc/struct.wast cases.
// See struct.csv for the full source file inventory and unsupported groups.
import fs from 'node:fs'
import assert from 'node:assert/strict'
const read = name => fs.readFileSync(new URL(name, import.meta.url))
for (const [line, reason] of [
  [36, /type/i],
  [40, /type/i],
  [58, /type|i32|i64/i],
  [132, /immutable|mutable/i],
]) {
  const bytes = read('invalid-' + line + '.wasm')
  assert.equal(WebAssembly.validate(bytes), false)
  try {
    new WebAssembly.Module(bytes)
    assert.fail('expected invalid input')
  } catch (e) {
    assert(e instanceof WebAssembly.CompileError)
    assert.match(e.message, reason)
    console.log(line, 'invalid', e.message)
  }
}
const a = new WebAssembly.Instance(new WebAssembly.Module(read('nulls.wasm'))).exports
for (const [line, name] of [
  [163, 'struct.get-null'],
  [164, 'struct.set-null'],
]) {
  assert.throws(a[name], e => e instanceof WebAssembly.RuntimeError && /null/i.test(e.message))
  console.log(line, name, 'null trap')
}
