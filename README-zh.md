# Servicefilter

> 与应用伴生部署的流量管理 sidecar。入站，外部请求由它承接后转发给应用；出站，应用对数据库、消息队列、其他服务的访问由它统一转发。

Servicefilter 做的是**请求级**的流量管理：路由、处理、短路都落在单个请求上，而不是连接与字节流。它类似于把流量管理从连接路由升级为服务路由。

## 能力

- **流量处理链**：请求沿可配置的处理链逐级处理（日志、鉴权、mock 等），处理逻辑以组件形式装配，应用无需参与。
- **协议归一**：应用默认只以 gRPC 交流，客户端驱动与外部地址配置全部收归 Servicefilter。对 gRPC 支持不佳的程序（浏览器、脚本、wasm），Servicefilter 支持以 HTTP 监听外部请求，并转成等价的 gRPC 调用后进入流程处理。
- **配置外置**：外部资源的地址、连接参数等配置全部从应用内部收归 Servicefilter，应用不为它编写任何代码。
- **运维管理**：内置管理面（gRPC 服务 + web 页面），既管 Servicefilter 自身，本身也是一个开发工具（Postman、MySQL Workbench 的同类）。

## 使用场景

两种部署形态复用同一套管道机制，差别只在配置。

**proxy（伴生 sidecar）**：与业务应用 1:1 部署在同一 Pod，承接应用全部出入流量，是最常用的形态。应用保持纯 gRPC、零控制面集成，流量治理与协议转换都交给 sidecar。

![proxy 模式](./docs/images/servicefilter.svg)

集成到其他应用中的 wasm 程序，本身往往只有 HTTP/gRPC 能力；接入 Servicefilter 后，数据库、消息等访问由它代劳，wasm 侧专注业务逻辑，也无需把这些驱动打包进 wasm 二进制。

![Wasm 生态支持](./docs/images/wasm-ecosystem-support.svg)

**gateway（集群入口 / 集群间）**：Servicefilter 也可部署为集群入口或集群间转发节点，与各 Pod 内的 sidecar 协同组成服务网格拓扑。此形态下 `mode: gateway`，就绪屏障退化，组件随进程直接启动。

![gateway 与集群拓扑](./docs/images/servicefilter-env.svg)

## 概念总览

先看全貌，再逐条解释。图中编号与下表一一对应。

![Servicefilter 概念图](./docs/images/zh/servicefilter-concepts.svg)

| 编号 | 概念 | 是什么 |
|---|---|---|
| ①②③ | input / interceptor / output | 组件三种角色：入口、链上处理、出口/驱动。全局定义，装配区按实例 id 引用 |
| ④ | extension | Servicefilter 自身功能模块（health_check、otlp），不属于任何管道；只有出现在启用清单里的才实例化 |
| ⑤ | 管道 | 一条流量路径的装配结构，共四条（见下文） |
| ⑥ | admin | 管理面：gRPC 服务 + 内嵌 web 页面。配置里只是个空节点，服务本体内建于 inner-inbound |
| ⑦ | service-2-output | 路由表：目标 app-id → output 实例；查不到时走兜底 output |
| ⑧ | 三个 header | `app-id` 只在应用→本机 Servicefilter 这一段有效，是 outbound 的路由键；caller（= 本机 app.id）与 callee（= 路由命中的目标）由本机注入，此后跨机随行 |
| ⑨ | 就绪屏障 | 启动闸门：应用首次探测通过前监听不开、请求不接、定时任务与消息消费不触发；探测通过后才 Start |
| ⑩ | APP 与 app.id | 本机业务应用（默认 gRPC、无控制面集成）；app.id 是它的身份，也是 caller/callee 的取值来源 |

把这些概念串起来，就是 Servicefilter 的工作原理全貌：

![Servicefilter 总体图](./docs/images/servicefilter-overview.svg)

图中 `grpc_server/biz_lstn_in`、`echo/echo_1` 等是组件实例名（`类型/实例`），具体在「配置与流程」展开。

## 四条管道

全部管道同构：input 接收 → interceptor 链处理 → 末端交付。差异只在两端。

| 管道 | input | 末端 |
|---|---|---|
| inbound | 业务监听：以 gRPC 或 HTTP 承接外部/同机调用方 | 转发本机 APP |
| outbound | 应用调用入口：承接本机应用发出的对外调用 | 按 `service-2-output` 查表选择 output |
| inner-inbound | 管理入口：承接浏览器或 gRPC 客户端的管理请求 | admin 内置 API + 功能扩展（管理&调试） |
| inner-outbound | 无 input，由内部模块直接触发 | 独立 output，是各管道对外访问的统一出口 |

admin 是管理面：既管 Servicefilter 自身（查看与更新自身配置、动态刷新生效等），也控制扩展组件（如下发 mock 数据的返回规则）。服务内建于 inner-inbound，因此不作为独立管道。

inner-outbound 没有 input：它不开监听，而是由内部代码直接调用——健康探测、遥测上报、admin 调试等内部操作，在进程内直接触发这条管道。

## 一次调用怎么走

1. 应用发起调用，metadata 带 `servicefilter-app-id: <目标 id>`（只声明目标，不做服务发现）；
2. 请求进入 outbound，链尾路由处理器按该值查 `service-2-output`，注入 caller（= 本机 app.id）与 callee（= 目标 id），交给对应 output；
3. caller/callee 随请求抵达对端，`servicefilter-app-id` 止步于发起方边界；
4. 对端 inbound 经链后原样交付应用——应用收到的身份头即 caller/callee 一对。

异常处理：header 缺失返回 `Internal`；映射未命中走 `default-output`，`default-output` 也未配置则返回 `Internal`。裸 gRPC 客户端直连时不带任何 Servicefilter header，应用不依赖它们即可正常工作。

## 组件模型

组件分两类：流量组件（参与管道）与管理组件（挂在 admin 上）。

### 流量组件

三类角色，生命周期：input / output 为 `Init → Start → Close`，interceptor 为 `Init → Close`（无 Start，执行时机由链上位置决定）。错误经返回值上报启动编排，组件内禁止 `log.Fatalf`。

```go
type ServicefilterInput interface {
	Init(ctx context.Context, md Metadata, h StreamHandler) error
	Start(ctx context.Context) error // Start 才开始工作：被动监听打开接收、主动触发开始产生流量；Start 前不得产生流量
	io.Closer
}

type ServicefilterInterceptor interface {
	Init(ctx context.Context, md Metadata) error
	Interceptor(md *metadata.MD, ss grpc.ServerStream, next StreamHandler) error
	io.Closer
}

type ServicefilterOutput interface {
	Init(ctx context.Context, md Metadata) error
	Start(ctx context.Context) error // 通知本组件开始运行
	Invoke(stream grpc.ServerStream) error
	io.Closer
}
```

`StreamHandler` 即 `func(*metadata.MD, grpc.ServerStream) error`，input 的 `h` 与 interceptor 的 `next` 都是它。注意其中的 `metadata.MD` 是请求头，与组件装配上下文 `Metadata` 不是一回事。

三类组件各有一张工厂注册表，组件包通过 `init()` 注册自身，builder 按定义区 id 实例化。

### 管理组件

挂在 admin 上的后端服务与前端页面，承担两类事情：

1. **管 Servicefilter 自身**：看配置、触发 Reload、看状态与探测结果、增删 mock 规则等；
2. **调试外部资源**：API 调用、数据库或缓存查询、消息投递——本身就是内建的 Postman / MySQL Workbench。

这两类事情都不另建通道：`Host().Outbound()` 是唯一出口，请求从 inner-outbound 出发，必要时再经调试入口走完被调试管道的完整链路——因此连接、路由、mock 命中与拦截器行为与业务流量完全一致，调的是什么，线上就是什么。

扩展组件可以注册后端服务与前端页面：后端提供数据与操作，前端负责呈现，两者配合即可完成一个完整的管理功能。

## 配置与流程

配置分两区：定义区按组件角色分组（inputs / interceptors / outputs / extensions），`service:` 装配区按管道分组、只引用 id。定义区的键名写作 `类型/id`（如 `grpc_server/biz_lstn_in`），装配区只引用 `id`（如 `biz_lstn_in`）。上文总体图的几个带，对应装配区 `service:` 下的键：入站 → `inbound`、出站 → `outbound`、管理 → `inner_inbound`、内部 → `inner_outbound`、扩展 → `extensions` 启用清单。

一个完整配置的例子：

```yaml
app:
  id: hello-world

mode: proxy                                              # proxy | gateway

inputs:                                                  # 定义区
  grpc_server/biz_lstn_in:   { endpoint: "0.0.0.0:50050" }
  grpc_server/biz_lstn_out:  { endpoint: "unix:///var/run/sf/biz-out.sock" }
  grpc_server/tool_lstn_in:  { endpoint: "127.0.0.1:50053" }
  grpc_server/tool_lstn_out: { endpoint: "127.0.0.1:50054" }
  grpc_server/admin_lstn:    { endpoint: "127.0.0.1:9606" }
  http_server/biz_http_in:   { endpoint: "0.0.0.0:8080" } # HTTP 入口，转 gRPC 后进同一链
  task_local/report_cron:    { interval: 1m }            # 定时触发（自行产生流量）

interceptors:
  log-servicefilter-app-id/log_appid: {}

outputs:
  grpc_client/default: { address: "unix:///var/run/sf/app.sock" }   # → 本机 APP
  echo/echo_1: {}
  nacos/registry: { server: "127.0.0.1:8848" }
  grpc_client/egress: {}                                 # 内部对外统一出口

extensions:
  health_check:
    path: /healthz
    app: { service: default, interval: 2s, timeout: 2s }
  otlp:
    endpoint: "http://127.0.0.1:4318"

service:                                                 # 装配区
  extensions: [ health_check, otlp ]                     # 仅此处列出的才实例化
  inbound:
    inputs:       [ grpc_server/biz_lstn_in, grpc_server/tool_lstn_in, http_server/biz_http_in, task_local/report_cron ]
    interceptors: [ log_appid ]
    outputs:      [ default ]
  outbound:
    inputs:       [ grpc_server/biz_lstn_out, grpc_server/tool_lstn_out ]
    interceptors: [ log_appid ]
    outputs:      [ echo_1, registry ]
  inner_inbound:
    inputs:       [ grpc_server/admin_lstn ]
    interceptors: []
  inner_outbound:
    interceptors: []
    outputs:      [ egress, default ]
  admin: {}
  service-2-output:
    default-output: registry                             # 兜底：未命中的目标
    service-output:
      hello-world: default
      echo: echo_1
```

三处易混的地方：

- `report_cron` 与业务监听同属入站带，但它会自行产生流量（定时触发），要等应用首次探测通过之后才 Start；
- 出站带的目标选择全在 `service-2-output`：未命中的 header 走 `default-output`，两者都缺才返回 `Internal`；
- 调试请求可以不直连 APP 或外部目标，而是由内部带送到 `tool_lstn_in` / `tool_lstn_out`，再沿被调试管道的完整路径走一遍。

## 启动与就绪

应用侧零控制面集成：不装 SDK、不上报状态，Servicefilter 靠主动探测获知应用状态（优先 `grpc.health.v1` Check，未实现则以 gRPC 握手成功为准）。

启动顺序内建，不提供配置项。核心是把“依赖业务应用就绪”的工作推迟到应用就绪之后：

1. **Init**：全部组件初始化——建立连接、拉取配置。这些不依赖业务应用是否就绪；
2. **探测**：health_check 持续探测应用，首次通过即视为应用就绪；
3. **Start**：应用就绪后各组件才开始工作——打开监听接收请求、对外注册、定时任务与消息消费开始产生流量。

![Servicefilter 启动时序](./docs/images/zh/servicefilter-startup.svg)

就绪屏障拦住的正是 Start：探测通过之前，监听不开、请求不接、定时任务与消息消费不触发，避免业务应用尚未就绪时收到无法处理的请求。`mode: gateway` 下没有业务应用可等，跳过探测直接 Start。

运行期：一次性的就绪判定与持续的健康采样出自同一条探测流；后者只上报不断流。状态机 `Starting → Ready → Running`，SIGHUP/Reload 进 `Reloading`，信号退出进 `Stopping/Stopped`（逆序 Close）。

## 管理与调试

- **admin**：内建于 inner-inbound 的 gRPC 服务 + 内嵌 web 页面，默认环回监听。能力：配置查看与 Reload、状态与探测结果、调试、mock 规则 CRUD。
- **mock**：两类普通组件，框架无特殊处理。mock output 做目标级全量模拟（把 `service-output` 的条目换成 mock 实例即可）；mock interceptor 做条件短路（按 trace-id / app-id / method / 请求首帧匹配，命中写回并跳过 next）。
- **otlp**：生成并续传 `traceparent`，logs/traces/metrics 由自带 SDK 直连 collector。它不走 inner-outbound——导出通路若依赖被观测的通道会形成自环，这是统一出口规则的唯一例外。

## 更多文档

- 示例：[`examples/helloworld`](./examples/helloworld)
- 想法： [`idea`](ai-assist/idea.md)
- 来自 spring service client 的想法: [`service-client-spring`](https://github.com/seal90/service-client-spring)