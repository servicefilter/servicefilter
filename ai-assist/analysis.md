# ServiceFilter 现状分析（2026-09）

> 基于对当前代码的完整走读（`go build ./...`、`go vet` 均通过）。
> ⚠️ 设计已定稿：权威设计见 [design.md](./design.md)，本文第四节为过程稿（与 design.md 冲突处以定稿为准）；疑问全部关闭，见 [question.md](./question.md)。

## 一、目录结构分析

| 现状 | 结论 | 建议 |
|---|---|---|
| `cmd/servicefilter/components/` 仅做组件注册（wire），实现全在 `internal/components/` | 注册与实现分离的意图正确，但边界模糊 | 保留分层，修正命名（见下）；`cmd` 下目录建议改名 `registry/` 或 `wire/`，与"组件"字眼区分 |
| [cmd/servicefilter/components/inputs/grpc-client.go](../cmd/servicefilter/components/inputs/grpc-client.go) 文件名是 grpc-client，实际注册的是 `grpc-server` input | 命名错误，易误导 | 重命名为 `grpc-server.go` |
| [internal/listeners.go](../internal/listeners.go)（220 行）只被 [main.go.bak](../cmd/servicefilter/main.go.bak) 引用，与新的 pipeline 架构重复 | 旧原型死代码 | 连同 `main.go.bak` 一并删除；其中 bufconn、proxy 思路可迁移到 inner 设计 |
| 顶层 [ai.md](../ai.md) 承担"需求 + 任务指令"双职责 | 混在一起不利于迭代 | 需求沉淀到 `ai-assist/` 下的正式设计文档，`ai.md` 只保留任务指令 |
| `pkg/` 只含组件接口 + registry | 符合"供外部扩展"定位 | 后续 admin proto、pipeline 抽象也应下沉到 `pkg/api` |
| `ai-assist/` 目前为空 | — | 按规划存放设计与 question 文档 ✓ |

其余（`docs/`、`examples/`、`scripts/`、`vendor/`）无需调整。

## 二、程序设计（ai.md 描述）层面的优化点

1. **配置格式两套并存**：ai.md 给出的是 OTel Collector 风格（全局定义 `inputs/interceptors/outputs` + pipeline 按 id 引用），而当前 [config.yaml](../config.yaml) 与 [internal/app.go](../internal/app.go) 实现的是"组件内联到 pipeline"风格。→ **已由 ai.md 修订版定稿**：采用引用风格，`service.<pipeline>` 直挂（去掉 `pipelines` 层），详见 question.md Q4。
2. **五管道模型不完整**：admin 只有名字，没有定义其组件模型是否复用 input/interceptor/output；inner-inbound/inner-outbound 的对端语义模糊（见 question.md Q1）。
3. **outbound 路由键**：→ **已定稿（question.md Q5 回答）**：维持 `service-2-output`，以 `servicefilter-app-id`（= 目标资源标识，service/db/mq 均有 app-id）匹配 output，不另设 full-method router；非 gRPC 流量入口形态待 Q12。
4. **代理模式启动编排**：→ 基本定稿（Q3/ai.md 修订）：应用就绪后主动通知，全局 order 分批启动；通知通道与超时策略待 Q14 确认。
5. **trace 数据 mock**：只有功能描述，无挂载点设计，建议作为 outbound 的 interceptor + admin 调试接口协同实现（详见下文设计草案第 5 点）。

## 三、代码实现层面的问题清单

### P0（正确性）

| 位置 | 问题 |
|---|---|
| [internal/app.go](../internal/app.go) `BuildInbound`/`BuildOutbound` | 多处 `if err != nil {}` 空吞错误（L111、L125、L160、L173、L184），失败后继续使用 nil 实例 → 运行时 panic |
| [internal/app.go](../internal/app.go) `BuildOutbound` L166-168 | `Service2Output` 是指针，配置缺 `service-2-output` 时直接 nil 解引用 panic |
| [chain-interceptor.go](../internal/components/interceptors/chain-interceptor/chain-interceptor.go) L18-19 | `Service2Input`/`Service2Output` 为**包级全局变量**，inbound 与 outbound 共享同一份状态；一旦两条 pipeline 都挂 chain-interceptor 即互相覆盖，配置热更新也无法进行。应改为每 pipeline 独立的 handler 实例（闭包捕获） |
| [grpc-client/client.go](../internal/components/outputs/grpc-client/client.go) L27 | 目标地址硬编码 `localhost:50051`，完全忽略 `metadata.Config` 中的 `address`（config.yaml 里的配置无效） |
| [log interceptor](../internal/components/interceptors/log-servicefilter-app-id/interceptor.go) L22 | `(*md)[consts.AppIDKey][0]` 未判 key 存在，单独使用即 panic |
| [internal/app.go](../internal/app.go) L122-133 | `make([]ServicefilterInput, len(inputsConfig))` 后又 `append`，切片前半段全是 nil 元素 |
| [internal/app.go](../internal/app.go) L58 | 配置路径硬编码 `"../../config.yaml"`，依赖进程工作目录；ai.md 要求的 `-c` 参数未实现 |

### P1（生命周期与健壮性）

1. **无优雅停机编排**：所有组件实现了 `io.Closer` 但没有任何地方调用 `Close()`；`Run()` 收到信号后直接退出。需要 Pipeline 级 Start/Shutdown 状态机。
2. **组件内 `log.Fatalf`**（grpc-server Init/Serve、grpc-client、listeners.go）：库代码不应杀进程，应通过 error channel / return err 上报给编排层。
3. **配置解析未用 strict 模式**：config.yaml 中 `healthCheck/xds/otel/app` 等段落当前被静默忽略，拼写错误无法发现；建议 `yaml.Decoder.KnownFields(true)`。
4. **registry**：`version`、`logName` 参数是死代码；map 无并发保护、重复注册静默覆盖。三个 registry 的 `createFullName` 前缀大小写不一致（`inputs.` / `Interceptors.` / `Outputs.`，靠 ToLower 兜底）。
5. **grpc-client 仅支持 TCP**：ai.md 建议 UDS，input 侧已支持 `unix://`，output 侧需补（`grpc.NewClient("unix:///...")`）。
6. **无任何测试**。

### P2（细节）

- `listeners.go` 命名 typo：`StrartOutboundServer`、`RegisteChannelConn`、`"not defign connection"`（若保留该文件）。
- [pkg/components/inputs/input.go](../pkg/components/inputs/input.go) 中被注释的 `Read/Handler` 死代码应清理。
- `internal.Metadata` 空 struct 未使用。
- registry 前缀 "inputs." 等对用户不可见，配置里写 `grpc-server` 即可，保持现状但需文档化。

## 四、inner-inbound / inner-outbound 设计（已结合 servicefilter.svg / servicefilter-env.svg 修正）

核心原则：**五条管道复用同一组件模型**（input → interceptor[] → output），差别只在装配的角色与连接方向。

### 图解依据（docs/excalidraw/servicefilter.excalidraw，2026-09-21 版）

- inbound：`service call` → `biz/lstn` → interceptor 链 → APP；底部另有 `tool/lstn`；
- outbound：APP → `biz/lstn`/`tool/lstn` → interceptor 链 → `mock service/db/...` → 外部 `db`/`mq`；
- admin 箭头分别指向 inbound/outbound 的 **interceptor** 与 **tool/lstn**；`web admin` → **inner-inbound** 的 biz/lstn，inner-inbound 与 admin 有回连线；
- **inbound/outbound 的 interceptor 各有一条箭头指向 inner-outbound**；inner-outbound 内含 `db`、`cache` 组件，连到外部 db/cache/mq；
- 图中**没有** APP → inner-inbound 的箭头。

```
                      ┌────────────────── servicefilter ──────────────────┐
外部 service call ──▶ │ inbound   biz/lstn + tool/lstn → interceptor[] ─▶ APP │
                      │                                                   │
APP 出口流量 ───────▶ │ outbound  biz/lstn + tool/lstn → interceptor[]   │
                      │            → mock(service/db/...) → 外部 service/DB/MQ │
                      │                ▲                        │          │
web admin/本地工具 ──▶│ inner-inbound（admin 后端 API）           │ 运行期依赖 │
                      │                ⇄ admin（内嵌 web）        ▼          │
                      │        inner-outbound（含 db/cache 输出件）──▶ 外部 db/cache/mq、
                      │        remote_config 拉取 / 健康探测 / OTLP 导出  配置中心、OTLP
                      └───────────────────────────────────────────────────┘
```

1. **双监听模型（图新增信息）**：inbound/outbound 各有 `biz/lstn`（业务流量）与 `tool/lstn`（工具/调试流量）两类 input；业务面与调试面在入口层面即分离。
2. **inner-inbound**：对端 = **admin（web admin / 本地工具）**（图中仅画 web admin → inner-inbound），承载：
   - admin 后端 API：配置加载/刷新、pipeline 与组件状态查询、调试控制；
   - 业务应用的"就绪通知"图中未画，通道待定（Q2 仍开放）；
   - 组件扩展注册：预留动态扩展点。
3. **inner-outbound**：servicefilter 自身对外访问的统一出口，图的增量信息：
   - **管道内 interceptor 处理期间的对外依赖**（鉴权、规则拉取、mock 数据加载等）也走 inner-outbound，不只是 admin 的对外请求；
   - 自带 `db`、`cache` 输出件——servicefilter 有自身的持久化/缓存依赖（配置快照、mock 数据、调试录制等）；
   - remote_config、健康探测、OTLP 导出复用同一管道与组件（grpc-client/http-client/otlp-exporter）。
4. **admin**：= inner-inbound 上的内置服务 + 内嵌 web 静态资源；**调试模型修正**：admin 不是"向 pipeline 注入合成请求"，而是直接操控各管道的 interceptor 与 tool/lstn（挂载观察点、经 tool/lstn 发调试请求）。
5. **trace mock 挂载点（已定稿，Q7）**：outbound 的 interceptor 链末端为内建 `mock` 组件；规则由 admin 下发、内存存储，匹配键 = `(trace-id, servicefilter-app-id, full-method, md5(req)) → 响应字节流`；md5 直接对 ByteCodec 透传字节计算。
6. **部署角色**（servicefilter-env.svg）：proxy（Pod 内 sidecar，1 servicefilter : 1 应用）、gateway servicefilter（集群入口）、inner servicefilter（集群间）——三种角色复用同一套管道机制，仅配置不同；Q10 据此确认。
7. **启动编排（ai.md 修订版 L12）**：代理模式下应用就绪后主动通知 servicefilter（通道拟定为 inner-inbound UDS，待 Q2 确认）；listener input 配置全局 `order`，同序号批量启动，硬约束：全部 inbound input（含定时任务）必须在应用经 outbound 向注册中心宣告可用之前完成启动；网关模式忽略 order。
8. **健康检查（已定稿，Q9）**：`extensions.health_check` 主动探测应用，状态仅经 admin 暴露，**不自动断流**；自身健康路径由 extension 配置提供。
9. **管道形状约束（ai.md 修订版 yaml）**：`inner_inbound` 只有 inputs+interceptors（**无 outputs**，终结于本地 handler，即 admin API 服务本身）；`inner_outbound` 只有 interceptors+outputs（**无 inputs**，由内部模块通过 SDK 门面发起）；`admin` 空节（内置装配）。配置 schema 定稿为引用风格：全局 `inputs/interceptors/outputs/extensions` + `service.<五管道>` 按 id 引用。
10. **装配改造**：`app.go` 重构为 `Pipeline{Inputs, Interceptors, Outputs, Router}` 的通用构建器，五条管道同一代码路径；消灭 chain-interceptor 全局变量。

## 五、建议的目标目录结构

```
cmd/servicefilter/          # 仅 main + flag 解析（-c）
internal/
  builder/                  # 配置 → pipeline 装配（现 app.go 重构）
  pipeline/                 # pipeline 生命周期：Start/Shutdown/Reload
  components/...            # 各组件实现（现状保留，去掉 fatal 语义）
  extensions/               # health_check / otlp 等 extension
pkg/
  api/                      # consts、proto（admin/inner 协议）
  components/               # 对外扩展接口（现状）
  config/                   # 配置 schema（Collector 引用风格）
ai-assist/                  # 设计与上下文文档
```
