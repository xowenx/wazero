# 复核 GoEngine v0.2 Draft 1

请先看 [RFC 第 1 节的四项决策与第 5 节的八组验收条件](README.md)。反馈时注明所评 commit 和 D/G 编号。项目负责人和第三方 reviewer 都认可同一版后才开始实现。

## 从仓库根目录复跑

```sh
rfc=internal/engine/goengine/rfcs/v0.2
python3 "$rfc/verify.py"
```

最简复核使用 Python 3.11+ 和 Node.js 24，无需网络、Go 或 MoonBit。脚本将输入复制到临时目录，重建派生样本，验证 36 份 SHA-256、V8 参考行为、规范对照与编译耗时统计。Node 复核环境是 v24.22.3 和 V8 13.6.233.17-node.63。

```sh
python3 "$rfc/verify.py" --rebuild --baseline .
```

- `--rebuild` 额外用 SDK 的 Binaryen 125 重建 7 份 WAT，并用 moon 0.1.20261218、moonc 1.0.0-rc3+59b6157b9 及对应 core 编译 [Cell](testdata/fixtures/moonbit/cell.mbt) 的 wasm-gc release 产物。版本漂移可能导致字节不同。
- `--baseline .` 在当前目录使用 Go 1.27.5，通过临时 overlay 加载[诊断测试](testdata/baseline/inspect_test.go)。比较原始 Core V2 解码器与校验器的 [31 条诊断](testdata/baseline/decoder.tsv)。预期对应 [v0.1 的 3347e688](https://github.com/xowenx/wazero/commit/3347e6882dcd6bb5bde168e6b99fe40a3fc73da7)。也可传入这个 commit 的 checkout 路径。

## 证据范围

| 材料 | 覆盖范围 |
| --- | --- |
| [输入清单与指纹](testdata/expected.csv) | 9 份要执行的输入，13 份非法输入，9 份合法但范围外输入。另有 5 份官方用例的二进制等价输入 |
| [V8 对照](testdata/reference.mjs) · [原始观察](testdata/reference.json) | 54 项范围内的结果、trap 和副作用，以及 1 项合法 i31 对照。i64 使用带 n 后缀的十进制字符串 |
| [种子文件](testdata/fixtures/) · [用例生成](testdata/vectors.py) | 8 个种子和 28 个派生输入。A/B/C 来自[原型仓库](https://github.com/xowenx/wasm-go-jit/tree/0fb3ddb/experiments/compiler/fixtures)。直接编码可保留同形但不同编号的类型和非法立即数 |
| [struct.wast 全部条目](testdata/official/struct.csv) · [核验脚本](testdata/official/verify.mjs) | [固定版本的官方文件](https://github.com/WebAssembly/spec/blob/7296ef2a49f97948933a429d754ef3beb4a132ac/test/core/gc/struct.wast) 含 31 条顶层指令。4 份非法输入、1 个有效模块和 2 条空引用 trap 属于本期。其余逐条登记。未运行完整官方 testsuite |
| [MoonBit 指令统计](testdata/baseline/wasm-gc-ops.csv) · [产物指纹](testdata/baseline/modules.sha256) | [基线 CI](https://github.com/xowenx/wazero/actions/runs/51980347609) 使用的 7 个 wasm-gc 程序。统计来自反汇编文本，不代表动态执行次数 |
| [编译实验逐次计时](testdata/baseline/compiler.csv) | Linux/amd64、Go 1.27.5、GCC 14.2、GOMAXPROCS=4。所有时长以 ns 计，复核脚本重算中位数。未将临时编译器缓存原型纳入引擎 |

如果已有 [programs.sh](../../../../../.github/scripts/upstream/programs.sh) 的产物目录，可运行 `python3 "$rfc/testdata/baseline/inspect_moonbit.py" "$MOONBIT_PROGRAMS"` 核对指令统计。输入缺失或内容变化会导致检查失败。

编译实验使用预热的 Go 构建缓存，预热试验 0 不计入结果。试验 1–8 交替安排 stock 和 reuse 的先后顺序。每个新进程依次在三个 runtime 中编译 `testdata/fac.wasm`、`examples/goengine/testdata/limit.mvp.wasm` 和相同的额度模块。两组均计时 `CompileModule`，在计时外实例化并核对输出。reuse 在同一进程中复用私有编译器二进制，仍为每个新计划启动编译进程。重复输入都命中原版入口缓存。标准结果不承诺部署时延。

以上只验证评审材料。当前 PR 不启用 GC 功能，不改变运行时、工作流或 v0.1 的通过标准。
