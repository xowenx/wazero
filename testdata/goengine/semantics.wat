;; Rebuild with WABT 1.0.39
;; wat2wasm semantics.wat -o semantics.wasm
(module
  (import "host" "inc" (func $inc (param i64) (result i64)))
  (import "host" "write" (func $write (param i64) (result i64 i32)))
  (memory (export "memory") 1 2)
  (data (i32.const 3) "\81\82\83\84\85\86\87\88")
  (global $counter (export "counter") (mut i64) (i64.const 40))
  (func $init (global.set $counter (i64.add (global.get $counter) (i64.const 1))))
  (start $init)

  (func $update (export "update") (param i64) (result i64 i32)
    global.get $counter local.get 0 i64.add call $inc global.set $counter
    global.get $counter call $write)

  (func (export "triangle") (param $n i32) (result i32)
    (local $sum i32) (local $i i32)
    block $done
      loop $outer
        local.get $n i32.eqz br_if $done
        local.get $n local.set $i
        loop $inner
          local.get $sum i32.const 1 i32.add local.set $sum
          local.get $i i32.const 1 i32.sub local.tee $i br_if $inner
        end
        local.get $n i32.const 1 i32.sub local.set $n
        br $outer
      end
    end
    local.get $sum)

  (func $fac (export "fac") (param i64) (result i64)
    local.get 0 i64.eqz
    if
      i64.const 1 return
    else
      local.get 0 local.get 0 i64.const 1 i64.sub call $fac i64.mul return
    end
    unreachable)

  ;; A taken branch slides the result pair one slot down. On fallthrough
  ;; br_if leaves both arguments in place and both are consumed by add.
  (func (export "pair") (param i32) (result i64 i64)
    block $out (result i64 i64)
      i64.const 10 i64.const 20 i64.const 30
      local.get 0 br_if $out
      i64.add
    end)

  (func (export "switch") (param i32) (result i32)
    block $done (result i32)
      block $one (result i32)
        block $zero (result i32)
          i32.const 1 local.get 0 br_table $zero $one $done
        end
        i32.const 2 i32.add
      end
      i32.const 4 i32.add
    end)
  (func (export "choose") (param i32) (result i64)
    i64.const -9223372036854775808 i64.const -1 local.get 0 select)
  ;; An omitted else passes the if parameter through unchanged.
  (func (export "maybe") (param i32 i32) (result i64)
    i64.const 70 local.get 0
    if (param i64) (result i64)
      nop
      i64.const 1 i64.add
    end
    i64.const -1 local.get 1 select (result i64))
  (func (export "trap") unreachable)
  (func $dive (export "dive") (call $dive))

  ;; Read all integer extensions of the same unaligned active data.
  (func (export "loads") (result i32 i32 i32 i32 i32 i64 i64 i64 i64 i64 i64 i64)
    i32.const 3 i32.load8_s
    i32.const 3 i32.load8_u
    i32.const 3 i32.load16_s align=1
    i32.const 3 i32.load16_u align=1
    i32.const 3 i32.load align=1
    i32.const 3 i64.load8_s
    i32.const 3 i64.load8_u
    i32.const 3 i64.load16_s align=1
    i32.const 3 i64.load16_u align=1
    i32.const 3 i64.load32_s align=1
    i32.const 3 i64.load32_u align=1
    i32.const 3 i64.load align=1)
  (func (export "stores") (param i32 i64)
    i32.const 13 local.get 0 i32.store8
    i32.const 14 local.get 0 i32.store16 align=1
    i32.const 16 local.get 0 i32.store align=1
    i32.const 20 local.get 1 i64.store8
    i32.const 21 local.get 1 i64.store16 align=1
    i32.const 23 local.get 1 i64.store32 align=1
    i32.const 27 local.get 1 i64.store align=1)
  (func (export "load") (param i32) (result i64)
    local.get 0 i64.load offset=2 align=1)
  (func (export "store") (param i32 i64)
    local.get 0 local.get 1 i64.store offset=2 align=1)
  (func (export "grow") (param i32) (result i32 i32)
    local.get 0 memory.grow memory.size)
)
