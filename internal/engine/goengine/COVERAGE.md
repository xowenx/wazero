# GoEngine v1.0 测试矩阵

[GoEngine CI](../../../.github/workflows/goengine.yaml) 运行于 Ubuntu 24.04、amd64、Go 1.27.5。每项测试都使用本次确定的同一份代码。摘要与 artifact 名称标记实际测试的 commit。

## 触发方式

| 测试 | Push / PR | 每晚 / 手动 |
| --- | --- | --- |
| 默认与带标签单测、CGO 关闭检查、规范脚本、差分、race、vet | 运行 | 运行 |
| 五个独立进程的 GoEngine、wazevo、interpreter 性能中位数 | 运行 | 运行 |
| MoonBit core 的 wasm、wasm-gc 全量单测 | 运行 | 运行 |
| MoonBit 原始模块编译、独立小输入执行 | 运行 | 运行 |
| MoonBit 原始规模程序与 core benchmark | 略过 | 运行 |
| wazero 常规 benchmark、Zig、wasip1、libsodium | 略过 | 运行 |

- 日常检查针对 `goengine-*`、`goengine/**`、`main` 上的 push 和以这些分支为目标的 PR，前提是相应 ref 包含该 workflow。PR 测试合并结果。连续提交会取消同一 ref、同一事件下的过时日常检查。3–5 分钟是反馈目标，不作为硬阈值。
- [GoEngine Full](https://github.com/xowenx/wazero/actions/workflows/goengine-full.yaml) 由 fork 的默认分支 `main` 在每日 18:27 UTC 调度。手动运行时选择 `main`，或执行 `gh workflow run goengine-full.yaml --repo xowenx/wazero --ref main`。GitHub 可能延迟定时任务。
- 入口调用 `goengine-v0.1` 的可复用 workflow。全量任务用 GitHub 解析出的 `job.workflow_sha` 固定检出版本。缺少有效 SHA 时终止。Actions 列表中的触发提交属于 `main`，请以报告中的测试提交为准。全量和日常运行分开排队，新的提交不会取消正在执行的全量任务。

## MoonBit 输入与结果

[构建脚本](../../../.github/scripts/upstream/programs.sh) 先保留原始规模，再在另一份源码中[调整入口参数](../../../.github/scripts/upstream/smoke.py)。两套各生成 14 个模块和独立的 `modules.sha256`。V8 和三个 wazero Engine 使用同一批字节。

| 程序 | 冒烟输入 | 全量输入 |
| --- | --- | --- |
| fib | 20，期望 10946 | 40，期望 165580141 |
| loop | 100000 次 | 1000000000 次 |
| fft | 6 轮 | 16 轮 |
| quicksort | 两个排序函数各 8192 项 | 各 500000 项 |
| takc、taku | 各 2 次，期望 14 | 各 2000 次，期望 14000 |
| soli | 同一棋盘 | 同一棋盘 |

`smoke/tests.csv` 逐项记录原始输入编译与小输入执行，各有 42 个组合。两轮分别验证跳过原因。V8 必须编译全部原始模块并运行全部小输入。完整模式另以原始输入执行 benchmark，只有原始输入的结果进入 `benchmarks.csv`。小输入的耗时不参与性能对比。

## 里程碑

| 里程碑 | 目标 | 当前可核查的证据和缺口 |
| --- | --- | --- |
| v0.1 | 可运行的第三个 Engine，支持通用基础 Wasm 子集 | 整数差分、内存、导入、陷阱、调度、Core 脚本、WASI 及 MoonBit 程序 |
| v0.1.1 | 编译资源保护和覆盖证据 | [预算、队列、插件、原始回放、阶段探测](SPEC-v0.1.1.md) |
| v0.1.2 | 私有编译器复用，逐项验证执行优化 | [编译器复用为必选项](SPEC-v0.1.2.md)，其余以同机对照和语义回归为准 |
| v0.2 | [RFC Draft 1](https://github.com/xowenx/wazero/pull/1) 提议验证非递归 WasmGC struct | 仍待项目负责人和外部 reviewer 确认。内存动态链接另行研究 |
| v0.3 | 基础 WasmGC struct 和 array | 验证 MoonBit soli 产物含 struct 和 array 操作。共享解码器当前会拒绝 GC 类型 |
| v0.4 | 运行真实 MoonBit WasmGC 程序 | 在 V8 运行全部产物，三个 wazero Engine 各自尝试加载同一批字节 |
| v0.5 | 兼容性、性能、资源控制和跨平台验证 | 已有 race、关闭与取消测试和 Linux 基线。GoEngine 其他平台、完整资源压力验证待启用 |
| v1.0 | 达到上游集成条件的可选 Engine | 对照上游测试与每个跳过项复核，不改默认引擎 |

## 上游基线

- wazero 主模块运行完整的默认和带标签测试，以及关闭 CGO 的短测试。嵌套的 fuzz 模块用已有 MoonBit 额度模块回放两个 Go 测试。持续随机 fuzzing 不在本次单测内。
- [常规 benchmark](../../../.github/scripts/upstream/wazero.sh) 通过 Go 自己的发现机制运行所有常规包。当前有 28 个上游函数、102 个子项。另以 GoEngine 运行相同的 20 个 WASI 子项。新增 6 项 [WASI 对照](../../../imports/wasi_snapshot_preview1/goengine_guest_test.go)，三引擎使用同一份 guest，分别透传 args_sizes_get 和读取两项内存结果后执行减法。常规 128 项加外部 185 项，共 313 项，MoonBit 独立统计。
- 需要外部输入的三个上游 benchmark 分 job 执行。Zig 0.11.0 和 Binaryen 116 构建原版及优化版，Go 使用上游 Makefile 的 wasip1 标准库列表，libsodium 使用上游固定版本的 61 个已注册 case。沿用上游的 1x 冒烟口径和 guest 内部跳过规则。Zig 和 Go 对每个产物都检查 Compile 和 Run 结果。
- [MoonBit core](https://github.com/moonbitlang/core) 使用与 moonc 1.0.0-rc3+59b6157b9 配套的源码包。对 wasm、wasm-gc 分别运行完整的 release 测试，全量模式另跑 benchmark。保留 MoonBit 自己的 skipped 和 unsupported 分类。CI 逐个检查生成的 driver，将 GoEngine 缺少的 __moonbit_fs_unstable 宿主导入记入 drivers.tsv。测试结果只代表 moonrun。async/shell 依赖 moonx，async/http 包含真实的外网请求。
- [moonbitlang/benchmark](https://github.com/moonbitlang/benchmark/tree/6327bf882f1ca060e236727cd96b80e7f42627f2) 的 7 个 MoonBit 程序全部构建为两种 target。旧版 manifest、类型标注、保留字及入口在临时目录适配。完整 benchmark 保留输入、算法和原始断言。loop 原本无结果断言，只验证完成。V8 和各 Engine 调用相同的 run 导出，FFT 从宿主导入 sin、cos。每个组合执行一次，计时不含编译和实例化。长任务依赖 runner 负载，这些数值不作回归阈值。

## GoEngine 覆盖和跳过规则

[规范脚本](../../integration_test/spectest/goengine_test.go)默认执行新发现的脚本。按整个脚本计数，避免拆开依赖先前模块状态的命令。每条[编译限制](../../integration_test/spectest/testdata/goengine-skips.json)指定实际阻塞模块和错误类别。编译成功、拒绝原因变化或脚本消失都会让检查失败。移除对应项后重新运行整个脚本。只有 WAT 的脚本单独跳过。混合脚本沿用上游对文本命令的处理。

[通用 Engine 测试](../../integration_test/engine/goengine_test.go)复用上游 adhoc、hammer、DWARF 和 threads 测试表。对表、浮点、SIMD、共享内存、批量内存、监听器、源码位置以及海量插件的限制逐项登记。整数宿主参数仍执行原断言。功能变化时需复核这些手动跳过项。只针对某个原有后端内部实现的测试继续在对应后端运行。

[上游 benchmark 输入](../../integration_test/bench/goengine_test.go)使用实际 TinyGo 和宿主调用模块复核表与浮点限制。[MoonBit 对照](../../../.github/scripts/upstream/programs_test.go)也要求实际编译错误与记录吻合。线性内存的 fft、quicksort 分别需要 f64 和表。wasm-gc 下 6 个程序含 GC 类型，仅 loop 无需 GC。通过 loop 不能证明支持 WasmGC。

## v0.1.1 报告与漂移检查

- `tests.csv` 保留每条原始 Go 结果和跳过原因。顶层与子测试分开计数。`coverage.csv` 单列 253 份有状态脚本、51 个 Engine 用例、fuzz 回放和已核验的 benchmark 拒绝。含斜线的用例用测试端标记识别，部分通过的 numeric 仍保留 f32、f64 跳过项。
- 规范中 35 份脚本实际实例化模块，10 份只验证拒绝，204 份核验了指定模块的失败，4 份只有 WAT。执行的 module 命令为 129/2,574。独立探测另有 227 条 assert_unlinkable 和 55 条 assert_uninstantiable，能完成 lowering 不能证明有状态脚本通过。
- [fuzz 回放](../../integration_test/fuzzcases/goengine_test.go)复用 708、725、733、1812、2017、2070 的原断言。733 保留超过 2 GiB 的地址测试。2078 保持 nodiff 日志对照，单独核验 listener 阻塞。另有 [36 字节 SIMD 最小样本](simd_test.go)，两个标准指令应通过共享校验，Relaxed SIMD 被拒于校验阶段。原 driver 的报错来自 function[626]。
- `probes.csv` 按输入、引擎配置和阶段记录指纹、声明、宿主、首因、已知依赖和复查版本。用 `target + script + command_index` 定位规范命令。核心库和外部产物分别对照真实 CompileModule。上游 moonrun 的结果单列。外部 Go 和 Zig 的文件可能携带构建路径，校验同次任务内构建和探测的 SHA-256。其他固定输入校验登记指纹。
- [inventory.tsv](../../../.github/scripts/upstream/inventory.tsv) 保存按包排序的测试名、状态、规范化拒绝原因摘要。[probe-baseline.csv](../../../.github/scripts/upstream/probe-baseline.csv) 固定探测集合与阶段。漏项、重复、意外跳过或诊断漂移应先比较新旧产物明细。仅在审阅真实差异后更新对应行。运行 `python3 .github/scripts/upstream/inventory.py tests DIR/tests.csv` 可打印候选摘要，benchmark 以各 suite 名与 benchmarks.csv 代入。探测的候选摘要是 `probe-observed.csv`。
- 每次运行保留 5 个新进程的额度样本及 `inputs.csv`。全量任务另存 8 个独立进程的 `builds.csv` 和 12 个独立进程的 `scale.csv`。阶梯验证重复体、等长不同体和真实 MoonBit 模块，包括超限拒绝。原规模 huge 与 hammer 保留待独立验证。

## 复跑

从仓库根目录执行。每次使用新的结果目录。默认复跑日常检查中的带标签单测、性能基线和 MoonBit 对照。执行前设置 `export CI_MODE=full` 可加入完整 benchmark。Zig 与 Go 标准库的构建产物位于被 Git 忽略的 testdata 目录。

~~~bash
set -euo pipefail
umask 022
export CGO_ENABLED=1 GOMAXPROCS=4 GOTOOLCHAIN=local GOWORK=off
mode=${CI_MODE:-fast}
[[ $mode == fast || $mode == full ]] || exit 1
out=$(mktemp -d)
scripts=.github/scripts/upstream
python3 -B -m unittest discover -s "$scripts"
python3 "$scripts/probe.py" tests "$out/tests"
go test -json -count=1 -timeout=20m -tags=wazero_goengine ./... |
  python3 "$scripts/report.py" tests "$out/tests"
sh examples/goengine/measure.sh 2>&1 | tee "$out/measure.log"
python3 .github/scripts/goengine_report.py "$out"
export MOONBIT_PROGRAMS="$out/programs"
bash "$scripts/programs.sh" "$MOONBIT_PROGRAMS"
python3 "$scripts/probe.py" programs "$MOONBIT_PROGRAMS"
smoke="$MOONBIT_PROGRAMS/smoke"
node "$scripts/reference.mjs" "$smoke" "$MOONBIT_PROGRAMS" | tee "$smoke/node.log"
go test -json -tags=wazero_goengine -count=1 -timeout=10m -run '^TestMoonBitPrograms$' \
  ./.github/scripts/upstream > "$smoke/tests.jsonl"
python3 "$scripts/report.py" smoke "$smoke"
if [[ $mode == full ]]; then
  python3 examples/goengine/measure_builds.py "$out" --scale
  for suite in wazero zig wasip1 libsodium; do
    bash "$scripts/wazero.sh" "$suite" "$out/$suite"
    python3 "$scripts/report.py" "$suite" "$out/$suite"
  done
  node "$scripts/reference.mjs" "$MOONBIT_PROGRAMS" | tee "$MOONBIT_PROGRAMS/node.log"
  go test -tags=wazero_goengine -count=1 -timeout=90m -v -run '^$' -bench . \
    -benchtime=1x -benchmem ./.github/scripts/upstream | tee "$MOONBIT_PROGRAMS/bench.log"
  python3 "$scripts/report.py" programs "$MOONBIT_PROGRAMS"
fi
source "$scripts/setup.sh"
install_moonbit wasm,wasm-gc
for target in wasm wasm-gc; do
  mkdir -p "$out/$target"
  (
    cd "$MOON_HOME/lib/core"
    if [[ $target == wasm ]]; then moon update; fi
    moon test -v --frozen --release --target "$target" -j 4 >"$out/$target/test.log" 2>&1
    if [[ $mode == full ]]; then
      moon bench --frozen --release --target "$target" -j 4 >"$out/$target/bench.log" 2>&1
    fi
  )
  node "$scripts/drivers.mjs" "$target" "$mode" >"$out/$target/drivers.tsv"
  python3 "$scripts/probe.py" core "$out/$target" "$target" "$mode"
  python3 "$scripts/report.py" core "$out/$target" "$target" "$mode"
done
~~~

Actions 保留 30 天的逐项日志、CSV、输入指纹和摘要。单测的 tests.csv 包含父子测试，统计时按相同层级比较。应执行的 benchmark 缺项、测试失败和未登记的错误都应阻止相应 job 通过。
