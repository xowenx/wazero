# GoEngine v0.2 技术路线与验收条件

**Draft 1 · 2026-12-26 UTC · 待项目负责人和第三方 reviewer 分别确认**

基于 [xowenx/wazero@3347e688](https://github.com/xowenx/wazero/tree/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7) 和 [v0.1 SPEC](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/engine/goengine/SPEC.md)。这份草案只定义拟议范围。GitHub 上的路线图、代码和 CI 仍以 v0.1 为准。

## 1. 需要决定什么

**建议把 v0.2 的交付物改成一个由 Go GC 管理、通过 wazero 正常入口执行的 WasmGC struct 子集。** 用户显式开启实验能力后，能够直接运行原始 MoonBit `cell.wasm`，在不同实例读写状态。局部引用、父对象中的引用和全局引用都能跨宿主回调与 Go GC 保持正确。调用退出后，调用帧不会继续持有已经失效的对象。

| 决策 | 建议 | 接受的代价 |
| --- | --- | --- |
| D1 先验证哪件事 | 先验证端到端类型和对象生命周期。沿用独立编译进程、Go linker、`plugin.Open` | 首次编译和不同插件常驻的成本暂时保留。内存动态链接作为独立性能实验后移 |
| D2 支持到哪里 | 支持非递归 struct、整数、可变引用字段和模块内传参。用一份真实 MoonBit 原始产物验收 | 数组留在 v0.3，完整应用与更复杂的类型按 v0.4 工作负载扩展 |
| D3 如何隔离 | 新增一个实验性 feature bit，保留两个已有 Engine、整数 ABI 和公共调用接口。插件内使用有类型的 Go 指针 | 新增私有引用调用约定。跨调用的接口槽可能导致对象逃逸，需测量 |
| D4 怎样算通过 | 固定输入、独立 V8 对照、官方规范用例、Go GC 压力、异常清理、回归和性能记录同时通过 | 不设 220 ms、零分配、零拷贝或动态卸载等缺乏依据的承诺 |

**批准规则**　两位评审人分别确认同一版 D1–D4 及第 5 节全部验收项，才进入实现。若改变可接受字节码、公开开关、对象所有权或通过标准，更新草案并重审。当前双方均待确认，尚未为 v0.2 安排 sub-agent。

## 2. 为什么这样排序

1. **共享前端先挡住了输入。** 以当前 Core V2 配置逐个调用 [DecodeModule 和 Validate](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/runtime.go#L229-L262)，9 个应执行样本全部在类型解码失败。A/B/C 和 Cell 遇到 `0x5f`，6 个使用 GC 的 MoonBit benchmark 遇到 `0x5e`。单独的 `i31` 模块能解码，在校验时遇到 `0xfb`。更换链接器无法改变这些结果。
2. **Go 编译器已经能处理有类型的引用。** [早期 A/B/C 原型](https://github.com/xowenx/wasm-go-jit/tree/0fb3ddb/experiments/compiler)验证过固定布局、逃逸分析和写屏障。当前分支的 [帧、回调和全局量](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/engine/goengine/call.go#L57-L207)仍按整数传递。现在要验证的是任意合规输入在这些边界上的引用可达性。
3. **性能问题可以独立测量。** 在本地 Linux/amd64、Go 1.27.5、Go 构建缓存已预热的 8 对交替实验中，复用私有编译器可执行文件后，第二个不同模块的编译中位数从 1,013 ms 降至 313 ms，其中链接约 197 ms。每个新进程的首模块为 1,002 和 1,025 ms。同输入重载已命中入口缓存。该实验只用了临时 overlay，未合入分支。复用编译器可单独推进，直接调用优化也需单独验证递归深度、取消和栈追踪。

## 3. 拟议支持范围

| 层面 | v0.2 承诺 | 本期明确拒绝或暂缓 |
| --- | --- | --- |
| 环境 | 沿用 Go 1.27.5 源码、Linux/amd64、CGO、GCC、`wazero_goengine`，仅限可信模块与构建环境 | 不可信多租户、跨平台承诺、每实例硬堆隔离 |
| 类型 | 隐式单成员、final、无父类型的 `struct`，可空和非空具体结构引用，字段为 i32、i64 或对先前结构类型的可空引用。每个字段独立声明可变性 | 显式 `rec/sub` 结构组、自引用、互递归、packed 字段、数组、`i31`、抽象对象层次和一般 cast |
| 新指令 | `struct.new/get/set`、`ref.null $T`、`ref.null none`、`ref.is_null`、`ref.as_non_null`。支持可空局部量和模块私有可空全局量，初值为类型兼容的 null | `struct.new_default`、非空引用局部量的确定赋值、非空引用全局常量、`ref.eq`、`call_ref` |
| 组合语义 | 在 v0.1 上支持引用的 local、global、drop、结构化分支传值、同模块直接调用、递归、混合多返回值、start 函数。非空引用可用于参数、结果和操作数 | 通过宿主、导入导出函数、导入导出全局量、表或其他模块传递对象引用。引用版 typed select 暂缓 |
| 原有行为 | 保留 v0.1 整数、内存、跨模块整数调用、关闭和取消语义。所有通过公共 API 的值仍为整数 | 浮点、表、共享内存、SIMD、被动数据段等既有限制沿用 v0.1 |

范围外特性必须在启动私有编译器前明确拒绝，包括不可达代码中的指令。合法但未实现的特性与格式错误、类型错误分开报告。对 null 执行字段读写或强制非空转换时产生 Wasm trap。

## 4. 技术路线

### 4.1 显式选择与共享前端

拟议调用方式如下，常量尚未实现。

```go
cfg := wazero.NewRuntimeConfigGoCompiler().
    WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesGoEngineGCStruct)
```

- 新增实验常量，沿用现有 [WithCoreFeatures](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/config.go#L39-L53)。保持默认配置、`api.CoreFeaturesV2`、`wasm.Engine`、`ModuleEngine`、`api.Function` 不变。默认 GoEngine 也保持 v0.1 行为。
- 仅当实际 Engine 是 GoEngine 且所需位集完整时开放。用 `(features & required) == required`，其中 `required` 为上面两项的按位或。现有 [IsEnabled](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/api/features.go#L157-L170) 对组合掩码命中任一位就返回 true。单独启用 Typed Function References 不授予 GC 能力。
- 能力按 runtime 判定，不能从同种 Engine 的第一次 cache 初始化继承。编译和 [跨 Store 实例化](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/runtime.go#L307-L345) 都要检查。禁止通过共享缓存或已有 compiled handle 绕开开关。
- 沿用共享二进制解码和校验。保留模块原始类型索引，在 [TypeSection](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/wasm/module.go#L27-L35) 旁新增可选、按索引对齐的种类与字段描述。函数类型读取先核对种类，禁止占位 struct 被当成空签名。审计函数、导入、块签名、标签、引用、函数定义和 Store 的所有相关入口。原有纯函数路径不分配结构描述。
- [现有具体引用](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/wasm/module.go#L1237-L1255)以 funcref 为基类。新增独立的结构引用种类和空底类型，避免借用函数引用的宽松匹配。按结构、字段顺序、可变性及已规范化的子类型键判定此非递归子集中的类型等价。允许同一类型的非空值赋给可空槽，禁止逆向隐式转换。
- 统一处理类型段、函数体、块类型和常量表达式中的 [heap type 编码](https://github.com/WebAssembly/spec/blob/7296ef2a49f97948933a429d754ef3beb4a132ac/document/core/binary/types.rst#L41-L59)。heap type 使用 s33，GC 指令的类型和字段索引使用 u32。A/B/C 的 null 初值编码是 `d0 71`，Cell 为 `d0 00`，反汇编文本可能把两者都显示成 none。
- 在 [Store 类型 ID](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/wasm/store.go#L608-L681) 分配中，只有函数参与函数签名注册。结构类型无有效函数 ID，不能用有效 ID 0 冒充无效值。含结构引用的内部签名采用模块内规范化键，不能把同号的异构结构混为一类。编译和实例化走相同的类型映射。

### 4.2 私有 ABI 与 Go GC

```text
Wasm bytes → DecodeModule → Validate → 带类型的 plan → Go IR → SSA → plugin.Open
                                             ↓
                 每实例引用全局量 ← 每调用引用帧 ↔ 插件内部 *object
```

1. **编译计划。** 为 [plan.go](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/engine/goengine/plan.go) 增加 ABI 版本、类型布局、引用槽和每个移动点的值种类。单独编码 `0xfb` 的子操作码和立即数。同一操作数槽可先后保存整数与引用，不能只在函数级给槽永久贴标签。并行移动须先保全所有来源再覆盖，未采用的引用要清除。
2. **两条私有入口。** 纯整数模块沿用原生入口。含 GC 的模块使用独立入口表，建议签名为 `func(words []uint64, refs []any, dispatch func(uint32,uint64,uint32))`。两种切片按同一逻辑槽编号，引用区只接受 nil 或该插件的真实对象指针。禁止有动态类型的 nil 指针充当 null，禁止把 Go 指针转成整数、编码进线性内存或放进永久强引用表。
3. **对象布局。** 首版在插件内部使用统一的 `object`，含规范化布局号、整数存储 `[]uint64` 和引用存储 `[]*object`。把分配和字段存取降为带类型的 Go IR 或固定的有类型辅助函数。由 Go 生成栈图和写屏障。不注入 guest 源码或未校验的标识符。保留字段别名和引用身份。模块和类型元数据进入缓存键，实例、可变对象和回调不得进入进程级代码缓存。
4. **根的所有权。** 帧持有活动参数、局部量和操作数。模块实例私有的引用全局量由 `moduleEngine` 持有，按全局索引寻址，初始值为 nil，绕开仅能保存数字的 `GlobalInstance.Val/ValHi`。宿主只能观察整数和副作用。进入回调前，所有活引用必须在 Go 可追踪的局部变量或槽位中。返回时先交接结果，再清空被调帧。保留 [invoke](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/internal/engine/goengine/call.go#L118-L207) 的深度、trap 栈和取消语义。
5. **生命周期。** 重入使用独立调用状态。正常返回、panic、trap、取消和关闭都要清空不再使用的引用，含复用切片旧容量内的槽位。清理时保留原来的 trap 栈信息。关闭 compiled handle 不得破坏活动实例或调用。关闭实例后拒绝新调用，待在途调用安全退出后解除不再使用的根。插件代码存活到进程退出，不改写 `moduledata`，不依赖强制两轮 GC 后卸载。[Go plugin](https://pkg.go.dev/plugin) 没有受支持的卸载协议。

## 5. 发布验收

下列 G1–G8 必须全部通过。新范围内的用例不允许 skip、fallback 或根据样本名称、哈希、字节序列返回特定结果。每项提交原始日志、输入 SHA-256、工具链版本与代码 commit。现有 CI 通过只说明 v0.1 的状态。

### G1　配置与兼容

- 验证 Auto、Interpreter、wazevo、未开 GC 的 GoEngine、V1 加实验位、完整 V2 加实验位的 GoEngine。仅最后一种可执行本期结构模块。其他配置必须正常拒绝，不得 panic。整数基线全保留。
- 共用同一 CompilationCache，交换创建顺序。将启用配置下编译的 GC 模块交给未启用的 runtime 实例化，必须被拒绝。另一个启用相同能力的 runtime 在受支持的共享缓存路径中可独立实例化。
- 无标签、启用标签、关闭 CGO 三类构建和 v0.1 现有 CI 全部通过。保持已纳入的所有单测与 benchmark，既有 skip 消失或原因改变必须逐项核查，不能放宽匹配。

### G2　可重复的字节码分组

评审包中 `fixtures/` 共有 31 份输入。先用 V8 独立核对合法性，再将完全相同的 bytes 交给公开的 `CompileModule`。测试报告须区分解码、校验、能力拒绝、编译、运行和 trap。

| 分类 | 数量 | 硬性判据 |
| --- | ---: | --- |
| 可执行 | 9 | 全部编译、实例化并执行 G3，覆盖 `Call` 和 `CallWithStack` |
| 非法输入 | 13 | `invalid/` 全部在解码或校验时按原因拒绝。含越界、错误种类、不可变字段、错误 null 类型、错误参数、截断与超长编码 |
| 合法但范围外 | 9 | `i31.wasm` 加 `unsupported/` 的 8 份文件在启动编译器前明确指出受限特性。含死代码 i31、引用参数导入、引用结果导出、引用全局导出等 |

对后两组使用计数或追踪证明私有编译器、链接和插件加载次数均为 0。不能把所有失败统一解释为“不支持 struct”。再用固定种子生成至少 16 个未列入清单的有效变体，改变字段顺序、类型编号、常量、可变性和调用关系，逐个与 V8 比对并保留种子。限制每次测试的不同插件数量。

### G3　结果、身份和 trap

| 输入 | 最低可观察行为 |
| --- | --- |
| `A/B/C` | `eval(17)` 依次为 42、42、43。暂停在 `env.pause` 内触发 Go GC。A 的局部引用在恢复后有效，随后 `read` 触发空引用 trap。B/C 各自保留 17。第二实例写入 -40 不影响第一实例。再核对 i32 溢出 |
| `cell` | MoonBit 原始 release 产物共 230 字节。由 start 创建对象。`read()`、`swap(17)`、`swap(-40)`、`read()` 依次为 0、0、17、-40。第二实例仍为 0。每次写入之间强制 Go GC |
| `graph` | `init(7, tag)` 后别名写入 -9，原路径读到 -9。先 GC，再替换为新子对象 84，回调内及返回后 GC，仍能读出 84 和完整 i64 tag。清空后读和强制解引用均 trap，再写 23 可恢复。清空父对象后 get/set 都 trap，set 不触发后续回调 |
| `flow` | 超过 64 个槽位、`br_if` 携带引用、混合多返回值。传入 `(-8, tag, 1)` 得 `(-8, tag)`，传入 `(-8, -tag, 0)` 得 `(99, -tag)`，其中 `tag = 0x1122334455667788` |
| `unwind` | `walk(32,77)=77`。带引用的 `fail` 产生 unreachable，下一次 `walk(1,9)=9`。宿主重入 `finish` 后 `spin(1000,17)=17`。另按 G5 验证 Go 特有的资源和取消路径 |
| `equiv / index64` | 二者的 `run()` 均为 42。分别验证同形结构类型在不同索引处的等价性，以及类型索引 64 在 s33 与 u32 下的不同编码 |

V8 的 `reference.json` 含 55 项观察，其中 54 项属于上述正例，另 1 项证明 `i31` 在 V8 返回 42。GoEngine 对这份 i31 输入应明确拒绝。对 trap 比较类别和副作用，空引用使用 `wasmruntime.ErrRuntimeNullReference`，不能用 Go nil panic、进程退出或碰巧相似的错误字符串代替。

### G4　引用存活与写屏障

- 宿主与 guest 用通道同步。分别在仅有局部引用的 A、实例全局引用的 B、仅从父对象可达的新子对象三个位置暂停，执行 `runtime.GC()`，恢复并断言值。测试宿主不得另存该对象的强引用。另测引用作为待消费的操作数跨回调存活。
- 执行 `GOMAXPROCS=1` 和 `GOMAXPROCS=4` 两组。每组至少 4 个独立实例，每实例 1,000 次替换、读取、清空、再写入，使用不同序列。编译完成后在隔离测试进程将 GC 百分比调至 10。每组设置至少 10 个同步 GC 检查点，另有并发分配压力。记录实际完成轮次、GC 次数和所有结果。不得用睡眠猜测 GC 阶段。
- 留下插件原生入口、逃逸分析、栈图及有类型指针写入的编译证据，检查 `graph.replace` 对已有堆对象的子引用写入。接受编译器的条件屏障或等价 runtime 路径。须能定位到目标操作，不能把初始化时无关的写屏障当作证据。优化掉的分配和实际运行时是否进入慢路径分别记录。

### G5　异常清理与生命周期

- 成功、空引用、unreachable、超过 2,000 层调用限制、宿主 panic 和上下文取消均检查清理。保留原始 Wasm 错误栈。可恢复 trap 后再次使用同一导出句柄，关闭或取消的实例则拒绝后续调用。
- 用 `WithCloseOnContextDone(true)` 对 `spin` 的长循环发起取消。先同步确认已进入循环，取消信号发出后须在 5 秒测试保护时限内以对应的上下文退出，正常返回和测试超时都算失败。该时限用于检测卡死，不构成延迟承诺。关闭 compiled handle 时已有实例及暂停调用仍可用，关闭实例不能损坏其他实例。
- 白盒检查回收后的帧和复用缓冲区，包括历史最大容量范围。无失效指针、失效参数或实例根。对未再缓存的大帧检查没有逃逸到长生命周期容器。GC 后的堆趋势只作补充，不能用固定轮数、终结器触发或 RSS 下降判断回收成功。

### G6　官方规范覆盖

以 [WebAssembly/spec 的 struct.wast](https://github.com/WebAssembly/spec/blob/7296ef2a49f97948933a429d754ef3beb4a132ac/test/core/gc/struct.wast) 为独立来源。`official/struct.csv` 列出这版文件全部 31 条顶层指令。第 36、40、58、132 行的 4 个非法模块须按正确原因拒绝。第 153 行模块须可执行，第 163、164 行的空结构读写必须 trap。共 5 个二进制等价输入、6 条断言，独立于 G2 的 31 个文件。

其余 22 条涉及当前范围之外的类型或依赖模块，2 条为 WAT 文本解析。按行号和原因登记。固定来源版本并检查文件指纹，升级时重新盘点。禁止把暂缓项统计为通过，也不能声称已跑通整个 WasmGC testsuite。

### G7　编译路径和缓存安全

- 由 wazero 的共享前端验证原字节，经 Go IR 生成原生函数。禁止把 guest 转写成另一份 Wasm、按 fixture 特判、逐条解释、回退到其他 Engine 或启用进程级保活表。测试验证真实插件符号与结果。新 GC 输入也要验证工具链失败时错误向调用方传播。
- 同一编译输入并发编译只产生一份不可变入口表。布局、引用槽、ABI 版本或语义不同的计划不得误共享代码。相同模块多实例、宿主重入以及 B 暂停期间加载 C 必须保持各自状态。缓存中不得出现实例根或可变 guest 对象。

### G8　CI 及性能证据

- 在现有 [Actions](https://github.com/xowenx/wazero/blob/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7/.github/workflows/goengine.yaml) 上新增专项结果，保留全量基线。V8 的同字节结果、GoEngine 实测、上游 moonrun 和跳过项分别报告。G1–G7 零失败、零范围内跳过。专项 race 和现有 vet 检查通过。Go 插件的 race 覆盖有[官方限制](https://pkg.go.dev/plugin#hdr-Warnings)，须与 GC 压力和结构检查结合。
- 记录 5 次新进程的编译阶段、首结果、第二个不同模块和同输入命中。另测热调用的整数基线、A/B、Cell 和 graph 的 `ns/op`、`B/op`、`allocs/op`。基准计时区间不包含正确性实验的强制 GC。保留每次样本和中位数，记录环境，缺失数据视为未通过。首版无绝对时延或分配阈值。

## 6. 双方认可后的执行顺序

| 顺序 | 工作 | 进入下一步的条件 |
| --- | --- | --- |
| 1 | 固定输入、参考结果和失败分类，建立 G1、G2、G6 的基线 | 每个待实现项都能明确指出当前阻塞阶段 |
| 2 | 共享解码、校验、类型映射与开关 | 正例通过前端，非法和范围外输入按原因停止，默认引擎回归通过 |
| 3 | 私有引用 ABI、原生 IR、实例根与清理 | A/B/C、Cell 和实际引用字段更新通过，能够检查代码生成 |
| 4 | 完整差分、压力、生命周期、全量 CI 和性能报告 | G1–G8 的证据完整，例外逐条可核查 |

若整个范围必须修改公共对象 ABI、要求私有 runtime 符号、无法可靠清理帧根，或必须依赖自制加载器，先暂停并带最小复现重新评审。v0.3 以数组和 `taku → soli` 为主要验收，v0.4 扩展真实 MoonBit 程序，v0.5 验证资源、平台和性能，v1.0 保留可选 Engine 达到上游集成条件的目标。内存链接何时进入主线，依据分阶段基准、加载安全和明确的热加载需求另行决定。
