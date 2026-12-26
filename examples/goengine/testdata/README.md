# MoonBit workload

This is the account limit example from
[wasm-go-jit](https://github.com/xowenx/wasm-go-jit/tree/0fb3ddb/experiments/syscall/wasm).
It uses MoonBit's linear-memory backend. The release module contains one
`memory.fill` in its allocator. GoEngine v0.1 must reject that module.
Binaryen lowers this instruction to the supported subset in a second file.
The test runs both files on the two stock engines and the lowered file on
GoEngine. No transformation occurs inside wazero.

Rebuild here with MoonBit CLI 0.1.20261218 and Binaryen 125 from its SDK.

```sh
moon build --target wasm --release
cp _build/wasm/release/build/limit.wasm .
moon-wasm-opt limit.wasm --enable-bulk-memory --llvm-memory-copy-fill-lowering -o limit.mvp.wasm
```

The tests use the checked-in binaries and require no MoonBit installation.
