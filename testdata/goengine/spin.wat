;; Rebuild with WABT 1.0.39
;; wat2wasm spin.wat -o spin.wasm
(module
  (import "host" "ready" (func $ready))
  (func (export "spin") (local $signaled i32)
    loop $forever
      local.get $signaled i32.eqz
      if
        i32.const 1 local.set $signaled
        call $ready
      end
      br $forever
    end))
