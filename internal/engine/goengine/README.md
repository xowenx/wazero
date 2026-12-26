# GoEngine v0.1

[v0.1.1 · 编译预算与覆盖](SPEC-v0.1.1.md) · [v0.1.2 · 编译器复用与执行实验](SPEC-v0.1.2.md)

[里程碑规格](SPEC.md) · [v1.0 测试矩阵与复跑方法](COVERAGE.md) · [可运行示例](../../../examples/goengine/) · [三引擎对照](../../../goengine_test.go) · [原始测量数据](../../../examples/goengine/measurements.csv)

我们想验证一件事。保留 wazero 的校验、实例化、宿主接口和公开调用协议，能否把运行时收到的 Wasm 函数交给 Go 自己的编译器，生成受 Go 调度器管理的机器码？

**在 v0.1 的整数子集里，这条路径已经跑通。** 使用者传入新的 Wasm 字节，通过 `Runtime.CompileModule` 编译，随后通过通常的 `api.Function` 调用。引擎按模块提前编译所有函数。没有热点探测或分层编译，未支持的指令会在编译时返回错误。

## 先跑一次

使用 Linux/amd64、Go 1.27.5 完整工具链和源码、CGO、GCC，并确保临时目录允许执行程序。下列命令从这个 fork 的 `goengine-v0.1` 分支根目录运行。

```sh
export CGO_ENABLED=1 GOTOOLCHAIN=local
go run -tags=wazero_goengine ./examples/goengine
```

[示例](../../../examples/goengine/main.go)将一个 MoonBit 额度模块编译一次，实例化两次。两个实例各自申请 70、31、30。第二笔都会超限，最终各自使用 100。构建默认不启用新引擎，应用还需要显式选择配置。

```go
r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
defer r.Close(ctx)
```

**仅适用于可信的小型模块和可信的本地构建环境。** Go 插件拥有宿主进程权限，进程退出前无法卸载。首次编译需要外部工具和本地编译缓存。请限制同一进程接收的不同模块数量。插件与宿主必须使用匹配的 Go 版本和构建选项。生产环境运行不可信代码应使用 wazero 原有引擎。

## 从 Wasm 到 Go 机器码

| 阶段 | 发生了什么 | 代码 |
| --- | --- | --- |
| 接入 | 显式注册第三个引擎并隔离编译缓存。沿用现有 Engine 和 ModuleEngine 接口。 | [配置](../../../config_goengine.go) · [引擎](engine.go) |
| 解码和校验 | wazero 校验模块、分配类型 ID、处理导入、数据段和实例生命周期。 | [Runtime](../../../runtime.go) · [Store](../../wasm/store.go) |
| 函数翻译 | 把 Wasm 值栈解析成固定槽位，把结构化分支解析成标签和携带的值。覆盖正常路径和不可达指令的特性检查。 | [前端](lower.go) · [分支](lower_control.go) · [数据结构](plan.go) |
| Go 编译 | 在临时 overlay 中接入 Go 的 unified reader。用 `cmd/compile/internal/ir` 构造带类型的函数体，交给 Go 原有的优化、SSA、栈图和机器码生成流程。 | [IR 生成](compiler/ir.go) · [辅助函数](compiler/guest.go) |
| 链接加载 | 调用 Go linker 和 GCC，使用 `plugin.Open` 绑定函数入口，清理临时目录。单独的编译器进程隔离全局状态和致命错误。 | [编译和加载](native.go) |
| 执行 | 原生代码执行整数运算和跳转。直接调用、全局量、内存操作、取消轮询和陷阱通过 Go 回调访问当前实例。 | [模块](module.go) · [调用](call.go) · [内存](memory.go) |

编译器只从固定模板和数字序号生成 Go 函数声明。函数实现直接构造 Go IR，Wasm 的导出名称和文本不会拼接到 Go 源码里。编译器从临时数据文件读取函数计划。编译完成后，引擎只保留入口和栈帧大小等元数据，执行时无需遍历指令计划。

最多 64 个槽位的函数使用标量临时变量，让 Go SSA 自行做寄存器分配。跨回调只写出参数、读回结果。更宽的函数直接寻址帧切片，限制编译时生成的 IR 大小。公开函数句柄最多复用 32 KiB 槽位和 64 个帧描述符，调用结束后清除上下文和实例引用。并发调用和宿主重入各自持有调用状态。

同一个进程内，相同编译输入共用已加载的函数入口。实例拥有独立的内存、全局量和导入绑定。关闭编译句柄后，已实例化的模块和正在执行的调用仍可使用原代码。引擎关闭时释放自身缓存。插件代码的生命周期由 Go 运行时决定。v0.1 不读写 wazero 的持久化机器码缓存。

## v0.1.1 编译资源

[wazero 共享前端](../../../runtime.go)先完成解码和校验。进入 GoEngine 后，[预算检查](budget.go)限制每个模块的定义函数数（4,096）、函数体总量（1 MiB）、函数导入类型索引（8 MiB，最多 2,097,152 个）和编译输入（8 MiB）。两次 lowering 共用相同的控制流逻辑。第一遍计算实际生成的指令数和帧大小，第二遍按需要分配。每模块最多 65,536 条生成指令，每个函数最多 16,384 条生成指令和 16,384 个槽位。超限直接返回带资源名称和限额的错误。

[进程级并发控制](admission.go)允许 2 个任务同时编译、32 个任务排队。同一个模块在 lowering 前合并，同一编译计划在序列化前合并。调用方可以单独取消或关闭引擎。最后一个等待者离开时才取消共享构建，等待清理后返回。Go 的 `plugin.Open` 一旦开始便无法中断。

每个进程最多保留 256 个插件，文件大小累计最多 512 MiB。每次构建先预留单个插件上限 8 MiB。剩余额度不足 8 MiB 时会提前拒绝。加载前改按实际文件大小计费，启动加载后即使绑定失败也保留计数。关闭实例或编译句柄不会退回插件名额。宿主内存、共享解码阶段、外部工具和子进程峰值应分别评估，文件预算不能约束进程 RSS。

## v0.1 验收结果

基线来自 [wazero/wazero 的 403749ff](https://github.com/wazero/wazero/commit/403749ff39e0dfbbee107d16f784595c16dfcae2)。本分支保留上游的 Go 模块路径。完整的功能边界见 [SPEC.md](SPEC.md)。

- [整数差分测试](../../../goengine_integer_test.go)动态生成 66 个操作的导出函数。每个引擎执行相同的 13,256 组输入，比较 Wasm 结果位宽和陷阱类别。覆盖有符号溢出、除零、余数、大移位和旋转。
- [集成测试](../../../goengine_test.go)覆盖带值分支、递归、嵌套循环、跨实例导入、两种宿主函数、内存增长、非对齐访问、越界、取消和陷阱恢复。三种引擎共用相同的 Wasm 输入。
- [规范执行](../../integration_test/spectest/goengine_test.go)自动发现 Core V1、V2 和五组提案中的 253 份脚本。35 份通过并实例化模块，10 份通过输入拒绝检查。共执行 2,838 条返回值、66 条陷阱和 22 条栈耗尽断言。204 份脚本遇到已登记的编译限制，另有 4 份仅含 WAT 文本，单独记为跳过。使用上游 guest 和期望值。辅助模块保留所需的整数函数、全局变量及内存。
- [语料编译](lower_corpus_test.go)对 V1、V2 样本中可接受的 1,793 个函数检查分支目标和栈帧空间。按包含参数、结果和回调参数范围的最终计划去重，811 份计划在单个插件内编译、链接和加载。这项统计不计作规范执行。
- [生命周期](../../../goengine_runtime_test.go)在宿主回调暂停期间关闭编译句柄、扩大内存并触发 Go GC，恢复后验证原调用仍能写入新页并返回正确结果。[原生入口测试](native_test.go)核对插件函数符号、并发编译去重和错误 IR 的进程隔离。
- [MoonBit 模块](../../../examples/goengine/testdata/)使用线性内存。原始发布文件包含 `memory.fill`，GoEngine 会明确拒绝。用 Binaryen 125 在构建时展开这条指令后，三个引擎都通过同一组额度和状态断言。两个上游引擎另行核对原始文件的行为。

### 调度与性能

在单个 P 上，关闭终止轮询，执行 1.2 亿次纯整数乘加。另一个 goroutine 通过 5 ms 定时器启动并调用 `runtime.GC()`。六次观察中，定时器都在 Wasm 调用返回前开始执行，四次 GC 在返回前完成。该观察没有延迟保证，测试只断言计算正确。它也没有验证 WasmGC 对象根或写屏障。

五个新进程的中位数显示，GoEngine 编译 MoonBit 样本耗时约 1.19 秒，wazevo 约 5 毫秒。预热后，同样通过 `CallWithStack` 完成 4,096 次乘加分别约 5.61 和 5.80 微秒，测量区间重叠。单步调用分别约 45.35 和 26.46 纳秒。两种编译引擎在本次热调用中都没有堆分配。[方法与所有数据](../../../examples/goengine/README.md#measurements-on-the-same-module)列出了测量边界和硬件环境。

## 复跑

```sh
# 上游文件权限用例需要新文件保留组和其他用户的读权限。
umask 022
go test -count=1 -timeout=15m ./...
go test -count=1 -timeout=15m -tags=wazero_goengine ./...
CGO_ENABLED=0 go test -short -count=1 -tags=wazero_goengine ./...

go test -tags=wazero_goengine -race -count=1 -run 'TestGoEngine|TestNative|TestCompileNativeErrors|TestEngine|TestLower|TestMemoryAccess' ./internal/engine/goengine .
go vet -tags=wazero_goengine . ./internal/engine/goengine ./examples/goengine ./internal/integration_test/spectest
go test -tags=wazero_goengine -count=1 -v -run '^TestGoEngine' ./internal/integration_test/spectest
go test -tags=wazero_goengine -count=6 -v -run '^TestGoEngineScheduling$' .
sh examples/goengine/measure.sh
```

默认构建通过 69 个包的测试。从 GitHub 重新检出代码后，启用标签的完整测试通过 71 个包，包括示例和 GoEngine。关闭 CGO 时，69 个包的短测试通过。对改动包的 `go vet` 通过。全仓 `go vet -tags=wazero_goengine ./...` 仍报告 13 条诊断，与未修改的基线逐条相同，涉及既有的 ReadByte、WriteByte、Seek 方法签名及 amd64 汇编参数名。Go 官方对插件与竞态检测器的协作有[已知限制](https://pkg.go.dev/plugin#hdr-Warnings)，竞态测试只代表本次覆盖结果。

## 后续实验

[编译阶段测量](../../../examples/goengine/measure_builds.py)分开记录首个模块、第二个不同模块、已加载插件命中、首结果和各工具耗时。当前使用独立的编译进程，未在宿主中重置编译器全局状态。浮点、间接调用、表、SIMD、批量内存指令和 WasmGC 均在当前范围之外。验证 Go GC 管理 WasmGC 对象仍需要独立实验。
