# GoEngine v1.0 测试矩阵

[GoEngine CI](../../../.github/workflows/goengine.yaml) 在 push 和 PR 上运行下列测试。当前验证环境为 Ubuntu 24.04、amd64、Go 1.27.5。各 job 独立报告失败。原有的五进程中位数测量只在 push 上执行。

| 里程碑 | 目标 | 当前可核查的证据和缺口 |
| --- | --- | --- |
| v0.1 | 可运行的第三个 Engine，支持通用基础 Wasm 子集 | 整数差分、内存、导入、陷阱、调度、Core 脚本、WASI 及 MoonBit 程序 |
| v0.2 | 内存动态链接，降低编译和加载开销 | 记录编译和首次结果基线。外部链接与 plugin 仍在使用，海量插件压力测试暂缓 |
| v0.3 | 基础 WasmGC struct 和 array | 验证 MoonBit soli 产物含 struct 和 array 操作。共享解码器当前会拒绝 GC 类型 |
| v0.4 | 运行真实 MoonBit WasmGC 程序 | 在 V8 运行全部产物，三个 wazero Engine 各自尝试加载同一批字节 |
| v0.5 | 兼容性、性能、资源控制和跨平台验证 | 已有 race、关闭与取消测试和 Linux 基线。GoEngine 其他平台、完整资源压力验证待启用 |
| v1.0 | 达到上游集成条件的可选 Engine | 对照上游测试与每个跳过项复核，不改默认引擎 |

## 上游基线

- wazero 主模块运行完整的默认和带标签测试，以及关闭 CGO 的短测试。嵌套的 fuzz 模块用已有 MoonBit 额度模块回放两个 Go 测试。持续随机 fuzzing 不在本次单测内。
- [常规 benchmark](../../../.github/scripts/upstream/wazero.sh) 通过 Go 自己的发现机制运行所有常规包。当前有 28 个上游函数、102 个子项。另以 GoEngine 运行相同的 20 个 WASI 子项。校验两边的子项名称和各组实测结果。
- 需要外部输入的三个上游 benchmark 分 job 执行。Zig 0.11.0 和 Binaryen 116 构建原版及优化版，Go 使用上游 Makefile 的 wasip1 标准库列表，libsodium 使用上游固定版本的 61 个已注册 case。沿用上游的 1x 冒烟口径和 guest 内部跳过规则。Zig 和 Go 对每个产物都检查 Compile 和 Run 结果。
- [MoonBit core](https://github.com/moonbitlang/core) 使用与 moonc 1.0.0-rc3+59b6157b9 配套的源码包。对 wasm、wasm-gc 分别运行完整的 release 测试与 benchmark。保留 MoonBit 自己的 skipped 和 unsupported 分类。CI 逐个检查生成的 driver，将 GoEngine 缺少的 __moonbit_fs_unstable 宿主导入记入 drivers.tsv。测试结果只代表 moonrun。async/shell 依赖 moonx，async/http 包含真实的外网请求。
- [moonbitlang/benchmark](https://github.com/moonbitlang/benchmark/tree/6327bf882f1ca060e236727cd96b80e7f42627f2) 的 7 个 MoonBit 程序全部构建为两种 target。旧版 manifest、类型标注、保留字及入口在临时目录适配。保留输入、算法和原始断言。loop 原本无结果断言，只验证完成。V8 和各 Engine 调用相同的 run 导出，FFT 从宿主导入 sin、cos。每个组合执行一次，计时不含编译和实例化。长任务依赖 runner 负载，这些数值不作回归阈值。

## GoEngine 覆盖和跳过规则

[规范脚本](../../integration_test/spectest/goengine_test.go)默认执行新发现的脚本。按整个脚本计数，避免拆开依赖先前模块状态的命令。每条[编译限制](../../integration_test/spectest/testdata/goengine-skips.json)指定实际阻塞模块和错误类别。编译成功、拒绝原因变化或脚本消失都会让检查失败。移除对应项后重新运行整个脚本。只有 WAT 的脚本单独跳过。混合脚本沿用上游对文本命令的处理。

[通用 Engine 测试](../../integration_test/engine/goengine_test.go)复用上游 adhoc、hammer、DWARF 和 threads 测试表。对表、浮点、SIMD、共享内存、批量内存、监听器、源码位置以及海量插件的限制逐项登记。整数宿主参数仍执行原断言。功能变化时需复核这些手动跳过项。只针对某个原有后端内部实现的测试继续在对应后端运行。

[上游 benchmark 输入](../../integration_test/bench/goengine_test.go)使用实际 TinyGo 和宿主调用模块复核表与浮点限制。[MoonBit 对照](../../../.github/scripts/upstream/programs_test.go)也要求实际编译错误与记录吻合。线性内存的 fft、quicksort 分别需要 f64 和表。wasm-gc 下 6 个程序含 GC 类型，仅 loop 无需 GC。通过 loop 不能证明支持 WasmGC。

## 复跑

从仓库根目录执行。每次使用新的结果目录。完整 benchmark 会下载固定版本的工具和输入，长耗时程序需要预留足够时间。Zig 与 Go 标准库的构建产物位于被 Git 忽略的 testdata 目录。

~~~bash
set -euo pipefail
umask 022
export CGO_ENABLED=1 GOMAXPROCS=4 GOTOOLCHAIN=local GOWORK=off
out=$(mktemp -d)
scripts=.github/scripts/upstream
go test -json -count=1 -timeout=20m -tags=wazero_goengine ./... |
  python3 "$scripts/report.py" tests "$out/tests"
for suite in wazero zig wasip1 libsodium; do
  bash "$scripts/wazero.sh" "$suite" "$out/$suite"
  python3 "$scripts/report.py" "$suite" "$out/$suite"
done
export MOONBIT_PROGRAMS="$out/programs"
bash "$scripts/programs.sh" "$MOONBIT_PROGRAMS"
node "$scripts/reference.mjs" "$MOONBIT_PROGRAMS" | tee "$MOONBIT_PROGRAMS/node.log"
go test -tags=wazero_goengine -count=1 -timeout=90m -v -run '^$' -bench . \
  -benchtime=1x -benchmem ./.github/scripts/upstream | tee "$MOONBIT_PROGRAMS/bench.log"
python3 "$scripts/report.py" programs "$MOONBIT_PROGRAMS"
source "$scripts/setup.sh"
install_moonbit wasm,wasm-gc
for target in wasm wasm-gc; do
  mkdir -p "$out/$target"
  (
    cd "$MOON_HOME/lib/core"
    if [[ $target == wasm ]]; then moon update; fi
    moon test -v --frozen --release --target "$target" -j 4 >"$out/$target/test.log" 2>&1
    moon bench --frozen --release --target "$target" -j 4 >"$out/$target/bench.log" 2>&1
  )
  node "$scripts/drivers.mjs" "$target" >"$out/$target/drivers.tsv"\n  python3 "$scripts/report.py" core "$out/$target" "$target"
done
~~~

Actions 保留 30 天的逐项日志、CSV、输入指纹和摘要。tests.csv 包含父子测试，统计时按相同层级比较。benchmark 缺项、测试失败和未登记的错误都应阻止相应 job 通过。
