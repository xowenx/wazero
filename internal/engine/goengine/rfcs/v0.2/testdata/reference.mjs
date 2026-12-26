// Review-only oracle. No GoEngine code. Run with node --expose-gc reference.mjs.
import fs from 'node:fs'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'
const root = fileURLToPath(new URL('./fixtures/', import.meta.url))
assert.equal(typeof global.gc, 'function', 'pass --expose-gc')
const run = ['A', 'B', 'C', 'cell', 'equiv', 'flow', 'graph', 'index64', 'unwind']
const bad = [
  'bad-field',
  'bad-mutable-bit',
  'function-as-struct',
  'immutable-set',
  'layout-mismatch',
  'missing-type',
  'nullable-argument',
  'struct-as-func',
  'truncated-binary',
  'truncated-field',
  'truncated-subopcode',
  'wrong-initializer',
  'wrong-null-kind',
].map(n => 'invalid/' + n)
const out = [
  'i31',
  ...['array', 'dead-i31', 'export-ref', 'global-ref', 'import-ref', 'packed', 'self-ref', 'sub'].map(
    n => 'unsupported/' + n,
  ),
]
const expected = [...run, ...bad, ...out].map(n => n + '.wasm').sort()
assert.deepEqual(
  fs
    .readdirSync(root, { recursive: true })
    .filter(n => n.endsWith('.wasm') && !n.includes('/_build/'))
    .sort(),
  expected,
)
const modules = new Map()
const result = {
  runtime: process.version,
  v8: process.versions.v8,
  executable: run,
  invalid: [],
  unsupported: out,
  checks: [],
}
for (const id of [...run, ...bad, ...out]) {
  const bytes = fs.readFileSync(root + id + '.wasm')
  const valid = WebAssembly.validate(bytes)
  assert.equal(valid, !bad.includes(id), id)
  if (valid) modules.set(id, new WebAssembly.Module(bytes))
  else {
    assert.throws(() => new WebAssembly.Module(bytes), WebAssembly.CompileError)
    result.invalid.push(id)
  }
}
const load = (
  id,
  pause = () => {
    global.gc()
  },
) => new WebAssembly.Instance(modules.get(id), { env: { pause } }).exports
function check(label, actual, answer) {
  assert.deepEqual(actual, answer, label)
  result.checks.push([label, actual])
}
function trap(label, fn, re) {
  assert.throws(fn, e => e instanceof WebAssembly.RuntimeError && re.test(e.message), label)
  result.checks.push([label, 'trap', re.source])
}
for (const id of ['A', 'B', 'C']) {
  const inc = id === 'C' ? 26 : 25
  let pauses = 0
  const pause = () => {
    pauses++
    global.gc()
  }
  const a = load(id, pause),
    b = load(id, pause)
  trap(id + '.read.initial', a.read, /null/i)
  check(id + '.eval(17)', a.eval(17), 17 + inc)
  global.gc()
  if (id === 'A') trap(id + '.read.after', a.read, /null/i)
  else check(id + '.read.after', a.read(), 17)
  trap(id + '.second.read.initial', b.read, /null/i)
  check(id + '.second.eval(-40)', b.eval(-40), -40 + inc)
  if (id !== 'A') {
    check(id + '.second.read', b.read(), -40)
    check(id + '.first.unchanged', a.read(), 17)
  }
  check(id + '.eval(max_i32)', a.eval(2147483647), (2147483647 + inc) | 0)
  check(id + '.pauses', pauses, 3)
}
{
  const a = load('cell'),
    b = load('cell')
  check('cell.read.initial', a.read(), 0)
  check('cell.swap(17)', a.swap(17), 0)
  global.gc()
  check('cell.swap(-40)', a.swap(-40), 17)
  global.gc()
  check('cell.read.final', a.read(), -40)
  check('cell.second.read', b.read(), 0)
}
const tag = 0x1122334455667788n
{
  let pauses = 0
  const a = load('graph', () => {
    pauses++
    global.gc()
  })
  trap('graph.read.before', a.read, /null/i)
  a.init(7, tag)
  check('graph.read', a.read(), 7)
  check('graph.empty', a.empty(), 0)
  check('graph.alias', a.alias(-9), -9)
  global.gc()
  a.replace(84)
  global.gc()
  check('graph.replace.read', a.read(), 84)
  check('graph.tag', a.tag(), tag)
  a.clearChild()
  check('graph.empty.after', a.empty(), 1)
  trap('graph.cleared.get', a.read, /null/i)
  trap('graph.cleared.as_non_null', () => a.alias(8), /null/i)
  a.replace(23)
  check('graph.recovered', a.read(), 23)
  check('graph.pauses', pauses, 2)
  a.reset()
  trap('graph.reset.get', a.read, /null/i)
  trap('graph.reset.set', () => a.replace(99), /null/i)
  check('graph.no_callback_after_trap', pauses, 2)
}
{
  let pauses = 0
  const a = load('flow', () => {
    pauses++
    global.gc()
  })
  check('flow.choose.nonzero', a.choose(-8, tag, 1), [-8, tag])
  check('flow.choose.zero', a.choose(-8, -tag, 0), [99, -tag])
  check('flow.pauses', pauses, 2)
}
{
  let pauses = 0
  const a = load('unwind', () => {
    pauses++
    global.gc()
    a.finish()
  })
  check('unwind.walk(32,77)', a.walk(32, 77), 77)
  trap('unwind.fail', () => a.fail(8), /unreachable/i)
  check('unwind.recovered', a.walk(1, 9), 9)
  check('unwind.reenter', a.spin(1000, 17), 17)
  check('unwind.pauses', pauses, 2)
}
for (const id of ['equiv', 'index64']) check(id + '.run', load(id).run(), 42)
check('out-of-scope.i31.reference.only', load('i31').run(), 42)
console.log(JSON.stringify(result, (_, v) => (typeof v === 'bigint' ? v.toString() + 'n' : v), 2))
