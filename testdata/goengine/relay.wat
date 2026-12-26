;; Rebuild with WABT 1.0.39
;; wat2wasm relay.wat -o relay.wasm
(module
  (import "a" "update" (func $update (param i64) (result i64 i32)))
  (import "a" "memory" (memory 1 2))
  (import "a" "counter" (global $counter (mut i64)))
  (export "reexport" (func $update))
  (func (export "relay") (result i64 i32 i64 i64)
    i64.const 4 call $update
    global.get $counter
    i32.const 64 i64.load))
