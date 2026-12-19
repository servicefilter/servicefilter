# ServiceFilter 简述

## 1 它是什么

servicefilter 是与应用伴生部署的流量管理 sidecar。入站，外部请求由它承接后转发给应用；出站，应用对数据库、消息队列、其他服务的访问由它统一转发。

应用默认只以 gRPC 交流，客户端驱动与外部地址配置全部收归 servicefilter，应用不为它编写任何代码。它做的是请求级管理：路由、处理、短路都落在单个请求上，而不是连接与字节流。能力四项：流量处理链（第 3 节）、协议归一（见下段）、配置外置（第 6 节）、运维管理（第 8 节）。

并非所有程序都对 gRPC 支持良好，例如浏览器、脚本与 wasm 里运行的程序往往只有 HTTP 能力。为此 servicefilter 支持 HTTP 协议监听外部请求，把 HTTP 请求转成等价的 gRPC 调用后进入流程处理。

## 2 概念图

先看全貌，再逐条解释。图中编号与下表一一对应。

![servicefilter 概念图](./images/servicefilter-concepts.svg)

| 编号 | 概念 | 是什么 |
|---|---|---|
| ①②③ | input / interceptor / output | 组件三种角色：入口、链上处理、出口/驱动。全局定义，装配区按实例 id 引用 |
| ④ | extension | servicefilter 自身功能模块（health_check、otlp），不属于任何管道；只有出现在启用清单里的才实例化 |
| ⑤ | 管道 | 一条流量路径的装配结构，共四条（构成见第 3 节） |
| ⑥ | admin | 管理面：gRPC 服务 + 内嵌 web 页面。既管 servicefilter 自身（配置/状态/调试/mock），本身也是一个开发工具（Postman、MySQL Workbench 的同类）。配置里只是个空节点，服务本体内建于 inner-inbound |
| ⑦ | service-2-output | 路由表：目标 app-id → output 实例；查不到时走兜底 output |
| ⑧ | 三个 header | `app-id` 只在应用→本机 servicefilter 这一段有效，是 outbound 的路由键；caller（= 本机 app.id）与 callee（= 路由命中的目标）由本机注入，此后跨机随行 |
| ⑨ | 就绪屏障 | 启动闸门：会自行产生流量的入口（定时任务、消息消费）推迟到应用首次探测通过后启动 |
| ⑩ | APP 与 app.id | 本机业务应用（默认 gRPC、无控制面集成）；app.id 是它的身份，也是 caller/callee 的取值来源 |

## 3 四条管道

全部管道同构：input 接收 → interceptor 链处理 → 末端交付。差异只在两端。

| 管道 | input | 末端 |
|---|---|---|
| inbound | 业务监听（gRPC 或 HTTP，外部/同机调用方）、`tool_lstn_in`（调试入口） | 转发本机 APP |
| outbound | `biz_lstn_out`（应用调用）、`tool_lstn_out`（调试入口） | 按 `service-2-output` 查表选择 output |
| inner-inbound | `admin_lstn`（管理入口） | 本地 handler：admin 内置 API + 页面扩展 |
| inner-outbound | 无 input，进程内门面触发 | 独立 output，是各管道对外访问的统一出口 |

上表只列流量管道。admin（图中 ⑥）在配置里只是个空节点，服务本体随 `admin_lstn` 内建于 inner-inbound，因此不作为独立管道出现。调试入口则装配在被调试的管道上，验证的始终是该管道的真实行为。各管道与扩展在总体图上的位置、以及配置条目如何落到图上的区域，见第 6 节。

inner-outbound 没有 input：健康探测、遥测上报、admin 调试等内部需求直接调用进程内门面（一组对外调用的内部 API），不开监听。

## 4 一次调用

1. 应用发起调用，metadata 带 `servicefilter-app-id: <目标 id>`（只声明目标，不做服务发现）；
2. 请求进入 outbound，链尾路由处理器按该值查 `service-2-output`，注入 caller（= 本机 app.id）与 callee（= 目标 id），交给对应 output；
3. caller/callee 随请求抵达对端，`servicefilter-app-id` 止步于发起方边界；
4. 对端 inbound 经链后原样交付应用——应用收到的身份头即 caller/callee 一对。

异常：header 缺失返回 `Internal`（gRPC 状态码，下同）；映射未命中走 `default-output`，`default-output` 也未配置则返回 `Internal`。裸 gRPC 客户端直连时不带任何 servicefilter header，应用不依赖它们即可正常工作。

## 5 组件

组件分两类：5.1 流量组件，参与管道；5.2 管理组件，挂在 admin 上。

### 5.1 流量组件

三类角色，生命周期：input / output 为 Init → Start → Close，interceptor 为 Init → Close（无 Start，执行时机由链上位置决定）。错误经返回值上报启动编排，组件内禁止 `log.Fatalf`。

`StreamHandler` 即 `func(*metadata.MD, grpc.ServerStream) error`，input 的 `h` 与 interceptor 的 `next` 都是它。注意其中的 `metadata.MD` 是请求头，与后文 `Metadata`（组件装配上下文）不是一回事。

```go
type ServicefilterInput interface {
	Init(ctx context.Context, md Metadata, h StreamHandler) error
	Start(ctx context.Context) error // Start 即开始接收；Start 前不得对外发流
	io.Closer
}

type ServicefilterInterceptor interface {
	Init(ctx context.Context, md Metadata) error
	Interceptor(md *metadata.MD, ss grpc.ServerStream, next StreamHandler) error
	io.Closer
}

type ServicefilterOutput interface {
	Init(ctx context.Context, md Metadata) error
	Start(ctx context.Context) error // 必须建立并验证连接
	Invoke(stream grpc.ServerStream) error
	io.Closer
}

type Metadata interface {
	Base() Base   // ID + Config
	Runtime() Runtime
}

type Runtime interface {
	Running() <-chan struct{} // 进入 Running 时 close，一次性、只读
	State() State             // Starting|Ready|Running|Reloading|Stopping|Stopped
}
```

三类组件各有一张工厂注册表，包经 `init()` 注册，builder 按定义区 id 实例化。

末端的两种形态：outbound 是纯路由（app-id → output，`default-output` 兜底）；inbound 是恒定转发（交付本管道装配的 APP 侧 output）。

### 5.2 管理组件

挂在 admin 上的后端服务与前端页面，承担两类事情：

1. **管 servicefilter 自身**：看配置、触发 Reload、看状态与探测结果、增删 mock 规则、给 interceptor 挂观察点；
2. **调试外部资源**：API 调用、数据库或缓存查询、消息投递——本身就是内建的 Postman / MySQL Workbench。

这两类事情都不另建通道：`Host().Outbound()` 是唯一出口，请求从 inner-outbound 出发，必要时再经 tool listener 走完被调试管道的完整链路——因此连接、路由、mock 命中与拦截器行为与业务流量完全一致，调的是什么，线上就是什么。

**后端扩展面**

```go
type AdminExtension interface {
	RegisterAdmin(reg Registry) error
}
```

`Registry` 提供三类能力：

| 能力 | 作用 |
|---|---|
| `RegisterService` | 注册后端服务（gRPC / connect）；服务名强制前缀 `sf.ext.<type>.<instance>.v1.*`，违规拒绝 |
| `RegisterPage` | 注册页面清单与 `go:embed` 静态资源，资源只提供给该页面 |
| `Host` | 受控宿主能力：只读配置、`Runtime`（与流量组件同源）、事件总线、`Outbound()`、`Logger` |

约束：扩展后端不具备任意网络与磁盘访问权限，一切对外请求经 `Host().Outbound()`（即 inner-outbound，同时被观测）；服务名、页面路由 `/p/<type>.<instance>/*`、静态资源 `/assets/<type>.<instance>/` 三重前缀隔离，core 只按前缀分发。

**前端扩展面**

页面以 manifest 声明 id、路由、类型与菜单位置，由 core 按清单挂载：

```yaml
page:
  id: mysql.main_db.detail
  route: /p/mysql.main_db/detail
  kind: schema          # schema = 通用渲染（给一份 JSON 即可）；static = 自定义元素
  schema: ui.schema.json
  menu: { parent: drivers, order: 10 }
```

**数据与观测**

- 取数：页面统一经最小契约 `ComponentAdmin`（GetState / Schema / Invoke），mock 规则 CRUD 也走它；`sf.admin.v1.MockService` 只是按组件 id 转发的便捷门面。
- 实时：后端 `EmitEvent` → connect server-streaming → 前端订阅，日志尾、观察点报文、mock 命中、状态变更共用这一条通道。
- 自服务：核心内置页（管道状态、配置视图、mock 管理、调试观察）走同一套注册机制，保证扩展接口始终有真实消费方。

## 6 配置与流程

配置分两区：定义区声明组件与参数，`service:` 装配区按 id 引用。总体图把运行时分成几个带（入站、出站、管理、内部、扩展），每个配置条目都落在某个带上——图在前，对照表在后。

![servicefilter 总体图](./images/servicefilter-overview.svg)

定义区的键名写作 `类型/id`（如 `nacos/registry`），装配区只引用 `id`（如 `registry`）。最小可跑骨架：

```yaml
app: { id: hello-world }

inputs:
  grpc_server/biz_lstn_in: { endpoint: "0.0.0.0:50050" }
outputs:
  grpc_client/default: { address: "unix:///var/run/sf/app.sock" }  # → 本机 APP
  grpc_client/egress:  {}                                          # → 外部

service:
  inbound:  { inputs: [ grpc_server/biz_lstn_in ], outputs: [ default ] }
  outbound: { outputs: [ egress ] }
```

完整配置在上面的基础上补齐拦截器、调试入口、路由表与扩展：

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
  task_local/report_cron:    { interval: 1m }            # active input

interceptors:
  log-servicefilter-app-id/log_appid: {}

outputs:
  grpc_client/default: { address: "unix:///var/run/sf/app.sock" }   # → 本机 APP
  echo/echo_1: {}
  nacos/registry: { server: "127.0.0.1:8848" }
  # 驱动型 output（如 mysql/main_db）同属出站带
  grpc_client/egress: {}                                 # 内部对外统一出口

extensions:
  health_check:
    path: /healthz
    app: { service: hello-world, interval: 2s, timeout: 2s }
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

配置条目与带、路径的对应：

| 带 | 配置里的入口 | 运行时路径 |
|---|---|---|
| 入站 | `inputs` 中的 `biz_lstn_in`、`tool_lstn_in`、`biz_http_in`（HTTP 转 gRPC）；`task_local/report_cron` 为 active | 链 → `inbound.outputs` 的 `default` → 本机 APP |
| 出站 | `biz_lstn_out`、`tool_lstn_out` | 链 → 查 `service-2-output` → `echo_1` 或 `registry` → 外部目标 |
| 管理 | `admin_lstn` | 链 → 本地 handler（admin 内置 API + 页面扩展），不经 output |
| 内部 | `inner_outbound` 无 inputs，由门面触发 | 链 → `egress` 送达；探测、上报与 admin 调试都由这里出发 |
| 扩展 | `extensions` 定义 + `service.extensions` 启用 | health_check 经内部带探 APP；otlp 带外直连 collector |

三处易混的地方：

- `report_cron` 与业务监听同属入站带，但它是 active input，Start 被推迟到应用首次探测通过之后（第 7 节）；
- 出站带的目标选择全在 `service-2-output`：未命中的 header 走 `default-output`，两者都缺才返回 `Internal`；
- 调试请求不直连 APP 或外部目标，而是由内部带送到 `tool_lstn_in` / `tool_lstn_out`，再沿被调试管道的完整路径走一遍——这是它能验证真实行为的原因。

规则：未知字段报错；引用必须命中定义区；`service:` 子节点白名单为四条管道 + `admin` + `service-2-output` + `extensions`；proxy 模式装配 active input 时必须启用 health_check 探测。

## 7 启动与就绪

应用侧零控制面集成：不装 SDK、不上报状态，servicefilter 靠主动探测获知应用状态（优先 `grpc.health.v1` Check，未实现则以 gRPC 握手成功为准）。

启动顺序内建，不提供配置项。四条规则：

1. 全部 output 一批并发 Start，先于任何监听打开（建连并验证）；
2. inner-inbound 监听在 input 中最先 Start；
3. 其余被动监听一批并发 Start；
4. active input（定时任务、消息消费者）在就绪屏障内延迟 Start。

![servicefilter 启动时序](./images/servicefilter-startup.svg)

屏障只延迟会自行产生流量的 active input，被动监听在 Ready 前已打开，所以应用的注册宣告可以照常经 outbound 发出，框架不做门控。`mode: gateway` 下屏障退化，active 随进程启动。

运行期：一次性的就绪判定与持续的健康采样出自同一条探测流；后者只上报不断流。状态机 `Starting → Ready → Running`，SIGHUP/Reload 进 `Reloading`，信号退出进 `Stopping/Stopped`（逆序 Close）。

## 8 管理与调试

**admin**：内建于 inner-inbound 的 gRPC 服务 + 内嵌 web 页面，默认环回监听。能力：配置查看与 Reload、状态与探测结果、调试（经 inner-outbound 向 tool listener 发请求，本身就是内建的 Postman / MySQL Workbench）、mock 规则 CRUD；页面与后端服务的可插拔扩展见 5.2。

**mock**：两类普通组件，框架无特殊处理。mock output 做目标级全量模拟（把 `service-output` 的条目换成 mock 实例即可）；mock interceptor 做条件短路（按 trace-id / app-id / method / 请求首帧匹配，命中写回并跳过 next）。规则内存态，admin 下发即生效，配置静态规则随 Reload 恢复。

**otlp**：生成并续传 `traceparent`，logs/traces/metrics 由自带 SDK 直连 collector。它不走 inner-outbound——导出通路若依赖被观测的通道会形成自环，这是统一出口规则的唯一例外。

## 9 从示例开始

`examples/helloworld` 是最小闭环：server 监听 50051，client 默认连接 50052，并在 metadata 里带 `servicefilter-app-id: hello-world`；一元、客户端流、服务端流、双向流四种形态都在其中。

把 client 的 `-addr` 指向 servicefilter 的出站监听（第 6 节配置里的 `biz_lstn_out`），调用即改为经 outbound 路由，server 不需要任何改动。管理面默认在 `admin_lstn` 的环回地址上。
