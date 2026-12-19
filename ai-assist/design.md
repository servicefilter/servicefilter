# ServiceFilter 设计文档 v1.0

> servicefilter v1.0 的最终设计，按四部分组织：**1 总览、2 流量与组件模型（静态结构）、3 生命周期（动态过程）、4 管理与测试**，实现路线与开放项见第 5、6 节。
> 正文仅描述最终设计；被放弃的方案、已废除的机制及措辞沿革见附录 B，历次决议的原始编号与快照见附录 A。
> [analysis.md](./analysis.md) 为现状分析存档；与本文冲突之处以本文为准。

## 1. 总览

### 1.1 系统定位

servicefilter 是与应用伴生部署的流量管理 sidecar 进程，负责管理应用的出入流量：入站，外部请求由它承接后转发给应用；出站，应用对外部组件（数据库、消息队列、其他服务）的访问由它统一转发。这类似于将四层网络管理升级为七层服务管理、将连接路由管理升级为服务路由管理。提供以下能力：

- **流量处理**：业务请求沿可配置的处理链逐级处理（日志、鉴权、mock 等），处理逻辑以组件形式装配，无需应用参与；
- **协议归一**：应用侧默认仅以 gRPC 交流（出入两个方向皆然），与外部组件原生协议之间的相互转换由 servicefilter 完成；应用不集成客户端驱动，也不暴露 servicefilter 之外的服务入口，出入流量皆经由它。应用也可工作在 HTTP 模式：应用的 HTTP 报文与 servicefilter 内的 gRPC 报文之间的互转，由协议转换组件完成；
- **配置外置**：外部资源的地址、连接参数等配置全部从应用内部收归 servicefilter 配置（2.5），应用不再持有任何外部依赖的配置项；配置调整经 Reload 动态生效（3.5），无需修改或重启应用；
- **运维管理**：内置管理页面与管理接口，支持配置、状态、调试等管理操作（4.1）。

### 1.2 概念速查

| 名词 | 含义 |
|---|---|
| servicefilter | 与应用伴生的流量管理 sidecar 进程；应用层协议默认 gRPC，HTTP 应用经转换组件支持（1.1） |
| APP | 本机业务应用，默认普通 gRPC server（HTTP 应用经转换组件接入，1.1）；应用无需为 servicefilter 编写任何专门代码（该限定的边界见 3.3） |
| app.id（配置） | 应用自身的身份标识；caller/callee 两个身份 header 的值来源 |
| servicefilter-app-id（header） | 本次访问的目标资源标识，outbound 路由键；仅存在于应用→本机 servicefilter 一跳（2.2） |
| servicefilter-caller-app-id（header） | 发起方应用 id，本机 servicefilter 路由时注入，跨机随行（2.2） |
| servicefilter-callee-app-id（header） | 目标应用 id，与 caller 同跳注入；应用收到的身份头即 caller/callee 一对（2.2） |
| 组件 | input / interceptor / output 三种角色；全局定义，装配域按 id 引用（2.5） |
| 管道 | 一条流量路径的装配结构，共四条（2.1），每条由组件实例串联 |
| extension | servicefilter 自身功能模块（health_check / otlp），不属于任何管道；配置方法见 2.5。以裸词出现时专指此类；admin 页面与服务的可插拔扩展称**管理面扩展**（`AdminExtension`，4.1.1），二者无关 |
| 就绪屏障 | 启动闸门：推迟定时任务、消息消费者这类自行产生流量的入口（active input，与被动监听相对，3.2）的启动，直至应用首次探测通过 |

## 2. 流量与组件模型

本部分描述系统的静态结构，先宏观后微观：总体结构（2.1）、路由语义（2.2）、inner 管道与带外规则（2.3），再到组件接口契约（2.4）与声明式配置 schema（2.5）。

### 2.1 总体结构

servicefilter 进程的总体结构如下（入站/出站/管理/内部为四条路向；图中标注的传输协议为推荐值，见本节末"传输拓扑约定"）：

![servicefilter 总体图](./images/servicefilter-overview.svg)

与上图逐带对应的配置文件实例（注释中的 ①–⑤ 为图带号；正式 schema 与校验规则见 2.5）：

```yaml
app:
  id: hello-world

mode: proxy

inputs:                                                                    # 定义区：组件全局定义，装配区按 id 引用
  grpc_server/biz_lstn_in:   { endpoint: "0.0.0.0:50050" }                   # ① 业务监听：外部调用方经 TCP 进入
  grpc_server/tool_lstn_in:  { endpoint: "127.0.0.1:50053" }                  # ① 调试入口：admin 经 inner-outbound 发出 → 完整 inbound 路径 → 本机 APP
  grpc_server/biz_lstn_out:  { endpoint: "unix:///var/run/sf/biz-out.sock" }  # ② 业务监听：本机 APP 经 UDS 进入
  grpc_server/tool_lstn_out: { endpoint: "127.0.0.1:50054" }                  # ② 调试入口：admin 经 inner-outbound 发出 → 完整 outbound 路径 → 外部目标
  grpc_server/admin_lstn:    { endpoint: "127.0.0.1:9606" }                   # ③ 管理入口（环回 TCP，浏览器 / gRPC 客户端直连）
  task_local/report_cron:    { interval: 1m }                                 # ① active input：定时触发（3.2 就绪屏障内启动）

interceptors:
  log-servicefilter-app-id/log_appid: {}
  mock/trace_debug: {}                                                       # ② 链上 mock 实例（4.2）

outputs:
  grpc_client/default: { address: "unix:///var/run/sf/app.sock" }            # ① → 本机 APP（UDS）
  echo/echo_1: {}                                                            # ② → 外部服务
  nacos/registry: { server: "127.0.0.1:8848" }                               # ② → 注册中心通道
  mysql/main_db: {}                                                          # ② → DB（驱动型）
  grpc_client/egress: {}                                                     # ④ inner-outbound 统一出口（通用通道）

extensions:
  health_check:                                                              # ⑤ 探测本机 APP，经 ④ 出发（目标以 app-id 标识，连接地址由路由目标 output 持有）
    path: /healthz
    app: { service: hello-world, interval: 2s, timeout: 2s }
  otlp:                                                                      # ⑤ 带外直连 collector（2.3，不经 ④）
    endpoint: "http://127.0.0.1:4318"

service:                                                                     # 装配区：四条流量管道 + admin 占位节
  extensions: [ health_check, otlp ]                                         # ⑤ 启用清单
  inbound:                                                                   # ①
    inputs:       [ grpc_server/biz_lstn_in, grpc_server/tool_lstn_in, task_local/report_cron ]
    interceptors: [ log_appid ]
    outputs:      [ default ]
  outbound:                                                                  # ②
    inputs:       [ grpc_server/biz_lstn_out, grpc_server/tool_lstn_out ]
    interceptors: [ log_appid, trace_debug ]
    outputs:      [ echo_1, main_db, registry ]
  inner_inbound:                                                             # ③
    inputs:       [ grpc_server/admin_lstn ]
    interceptors: []
  inner_outbound:                                                            # ④ 无 inputs：进程内门面触发
    interceptors: []
    outputs:      [ egress, default ]                                         # default = 就绪探测的路由目标
  admin: {}                                                                  # 页面扩展装配占位节
  service-2-output:                                                          # final handler 路由表（②④ 共用）
    default-output: registry
    service-output:
      hello-world: default                                                   # 就绪探测的目的地
      echo: echo_1
      order-service: registry
```

图中业务管道由三类组件串联而成（接口的正式定义见 2.4）：

- **input**（流量入口）：从某类传输通道接收请求；
- **interceptor**（链上处理环节）：对请求逐级处理；
- **output**（流量出口/驱动）：将请求发往目标资源。

每条业务管道的 interceptor 链末端固定有一个**路由处理器（final handler）**：outbound 的 final handler 以请求头中的 `servicefilter-app-id` 查询 `service-2-output` 映射表，注入 caller/callee 身份头（2.2）后将请求分派给对应的 output 实例；inbound 的目标恒为本机应用，统一路由至 `grpc_client/default` 并原样交付身份头（路由语义详见 2.2）。

按功能划分，系统共有四条流量管道：

| 管道 | input | interceptor 链 | final handler / 末端 |
|---|---|---|---|
| inbound | `grpc_server/biz_lstn_in`（监听外部调用方的请求）、`grpc_server/tool_lstn_in`（调试请求入口：admin 经 inner-outbound 发出请求，走完整 inbound 路径访问本机业务应用） | 配置拦截器 | 路由到 `grpc_client/default` 转发本机应用 |
| outbound | `grpc_server/biz_lstn_out`（监听本机 APP 发起的调用）、`grpc_server/tool_lstn_out`（调试请求入口：admin 经 inner-outbound 发出请求，走完整 outbound 路径访问外部目标） | 配置拦截器 | 查 `service-2-output` 映射表选择 output |
| inner-inbound | `grpc_server/admin_lstn`（管理请求入口） | 配置拦截器 | 本地 handler：admin 注册表（内置 API + 页面扩展） |
| inner-outbound | **无 input**——由内部模块及其余管道经进程内门面触发 | 配置拦截器 | 独立 output 对外访问：各管道对外访问的统一出口（承载 health_check 等发起的探测与结果上报，探测语义归发起方组件，output 只是通道） |

此外，配置装配域中的 `admin` 节不是流量管道：它是页面扩展的装配占位节，admin 服务本体经 `admin_lstn` 内建于 inner-inbound（4.1）。

**封闭盒原则**：全部管道共享同一套"input 接收 → interceptor 处理 → final handler 调度 output"的装配结构，差异仅在两端组件的选择，不存在特殊路径；final handler 只消费配置产物（映射表），不存在针对特定目标的硬编码分支。

**传输拓扑约定**：servicefilter 与本机 APP 之间推荐 UDS，servicefilter 与外部之间推荐 TCP；全部 endpoint/address 均为配置项，约定不是强制。推荐形态下：

- 入站：外部 service call 经 TCP 进入 `biz_lstn_in`，由 inbound 管道经 UDS 转发至 APP；
- 出站：APP 经 UDS 进入 `biz_lstn_out`，由 outbound 管道经 TCP 连至外部目标；
- APP 仅监听 UDS 时，外部流量在物理上无法绕过 servicefilter（共享网络命名空间下无 TCP 入口、不占用端口）。servicefilter 主动连接 APP 的流量仅有两个来源：inbound 转发（`grpc_client/default` 将外部请求送达 APP）与就绪探测（health_check，目标以 app-id 标识，经 ④ 查 `service-2-output` 路由至同一 output 实例，连接地址由其配置持有，不重复配置）；
- admin 管理入口（admin_lstn）：admin 是唯一管理入口，由 gRPC 服务与内嵌 web 页面构成（服务本体见 4.1）；访问方式仅有两种：浏览器访问页面，或由任意 gRPC 客户端直接调用接口。endpoint 由配置决定，默认地址为 TCP 127.0.0.1。

### 2.2 Header 体系与路由语义

系统中有三个标识：配置 `app.id` 标识应用自身（1 servicefilter : 1 应用，该值恒定）；header `servicefilter-app-id` 标识本次访问的目标资源（outbound 路由键）；header `servicefilter-caller-app-id` / `servicefilter-callee-app-id` 标识一次调用的发起方与目标应用。`app-id` 仅存在于"应用 → 本机 servicefilter"一跳；caller/callee 由本机 servicefilter 路由时注入后跨机随行，应用收到的身份 header 即 caller/callee 一对。

header 体系在一次跨应用调用中的传播（三个 header、两跳注入）：

![header 传播](./images/servicefilter-headers.svg)

规则五条，按一次调用的时间线排列：

1. 注入（应用侧）：业务应用发起调用时注入 metadata `servicefilter-app-id: <目标资源 id>`，应用只需要声明目标（见 `examples/helloworld/client/main.go`）；
2. 路由与身份注入（outbound）：final handler 以该 header 查询 `service-2-output` 选择 output，并在分派前注入 caller（= 本机 `app.id`）与 callee（= 本次路由的目标 app-id）；header 缺失返回 `Internal` 错误；映射无匹配时使用 `default-output` 兜底，`default-output` 亦未配置时返回 `Internal` 错误；
3. 随行（传输）：caller/callee 随请求抵达对端 servicefilter，`app-id` 止步于发起方边界；
4. 交付（inbound）：grpc-server input 经链后原样交付应用——应用收到的身份 header 即 caller/callee 一对；裸 gRPC 客户端直连时无任何 servicefilter header，应用侧不依赖之即可正常处理；
5. 适用范围与派生访问：caller/callee 只对端侧可见，非 gRPC 资源（DB/MQ）无 header 语义；组件新发起的派生访问（鉴权回源、配置拉取、探测）是另一次调用，发起组件作为调用方按规则 1 注入新目标 id。

**路由配置**：`service-2-output`（header 值 → output 引用，`default-output` 兜底）位于装配域 `service:` 下，与四条管道及 `admin` 占位节平级；映射值统一为 output 实例，最终目标实例的选择与请求执行由该 output 完成（地址固定或经注册中心获取全在其内部，框架不区分），应用全程不做服务发现。完整示例见 2.5：

```yaml
service:
  service-2-output:
    default-output: registry             # 兜底 = nacos 通道（与 2.5 完整示例一致）
    service-output:
      echo: echo_1                       # 目标服务 id → output 实例
      my-user-db: mysql/main_db          # db/mq 同属 app-id 目标空间
```

**流程示例**：本机应用 `hello-world` 调用服务 `echo`（综合验证上述规则与配置）：

1. client 发起 gRPC 调用，metadata 携带 `servicefilter-app-id: echo`，声明目标资源标识（规则 1）；
2. 请求进入 servicefilter 的 outbound 监听（`biz_lstn_out`，2.5 示例中装配于 outbound 管道）；
3. interceptor 链处理完毕后，位于链尾的路由处理器（final handler）以 header 值查询 `service-2-output` 映射：`echo` 命中条目，注入 `caller-app-id: hello-world` 与 `callee-app-id: echo` 后，请求交由 `echo/echo_1` 实例对外转发（规则 2）；
4. echo 侧 servicefilter 的 inbound 将请求原样交付应用——应用收到 caller/callee 一对身份 header（规则 4）；
5. 分支条件：header 缺失，返回 `Internal` 错误；header 存在但映射表无对应键，使用 `default-output` 兜底；`default-output` 亦未配置，返回 `Internal` 错误（规则 2）。

### 2.3 inner 管道与 OTLP 带外规则

#### inner-inbound

inner-inbound 是管理面管道：承载本机管理使用者（浏览器或 gRPC 客户端）与 servicefilter 之间的管理流量。用途：承接配置、状态、调试、mock 管理等 Admin API 调用（4.1）与管理面扩展服务（4.1.1），经 interceptor 链后终结于本地 handler，不涉及 output。默认配置：入口 `admin_lstn` 监听 TCP 环回 `127.0.0.1:9606`（v1 admin 无认证，环回监听将管理权限限定于本机），可另配 UDS 实例。

#### inner-outbound

inner-outbound 没有 input，是 servicefilter 对外访问的**统一出口**：其余管道（inbound / outbound / inner-inbound）的非业务性对外需求（就绪/健康探测、结果上报、规则拉取）一律经本管道发出。常规调用由内部模块通过进程内 SDK 门面发起：

```go
// internal/inneroutbound
func Invoke(ctx context.Context, targetRef string, fullMethod string, body any) error
```

targetRef 为装配于 inner_outbound 的 output 实例 id；调用经过该管道的 interceptor 链后交由对应 output 执行。使用方：remote_config 拉取（配置远程来源，2.5）、health_check 探测、管道内 interceptor 的运行期对外依赖（鉴权回源、规则/配置拉取）、admin 的调试请求。调试请求同样经本管道发出：admin 经门面将请求发往 `tool_lstn_in`（装配于 inbound 管道）或 `tool_lstn_out`（装配于 outbound 管道），由统一出口送达后，经完整管道路径（拦截器链 → final handler → output）到达本机 APP 或外部目标——调试验证的始终是所经管道的真实行为，调试请求自身也经过 inner-outbound 链的观测（4.1 能力 3）。

**例外：OTLP 导出不使用 inner_outbound，由扩展自带 SDK 与连接直连 collector**。inner_outbound 自身是被 instrumentation 的对象（日志/链路/指标），exporter 若依赖它，每次导出都会产生新的导出遥测，"观测自身的遥测"自环无收敛点。"对外访问一律经 inner-outbound"的约束对象是业务性/依赖性出流量，即需被观测、拦截、受宿主控制的流量，观测性带外通路不在其中；第三方扩展组件的外部请求统一经 `Host().Outbound()`（4.1.1）发起。

### 2.4 组件三类型与接口

组件包含三种角色：input（流量入口）、interceptor（链上处理）、output（流量出口/驱动）。生命周期统一为 **Init（解析配置、建立资源）→ Start（开始接收或建立连接）→ Close（释放）**；错误经返回值或 `Component.Error() <-chan error` 上报编排层，**组件内禁止调用 `log.Fatalf`**。

```go
// pkg/components
// Component 公共观察面：三类组件均以此向编排层异步上报错误
type Component interface { Error() <-chan error }

// pkg/components/metadata
type Base struct { ID string; Config map[string]any }   // any：容纳列表/嵌套结构（如地址列表、驱动参数），经 cast 助手访问
func (b Base) GetProperty(names ...string) (string, bool)   // 保持现状

// Metadata = 组件装配上下文：配置 + 运行时观察面（builder 注入）
type Metadata interface {
    Base() Base
    Runtime() Runtime
}

// Runtime 编排层事实的组件侧观察口（只读，不得回流状态机）
type Runtime interface {
    Running() <-chan struct{}   // servicefilter 进入 Running 的瞬间 close；一次性、不可逆、幂等；不消费的组件无成本
    State() State               // 只读快照：Starting|Ready|Running|Reloading|Stopping|Stopped（供上报/诊断类组件）
}

// pkg/components/inputs
type ServicefilterInput interface {
    Init(ctx context.Context, md Metadata, h interceptors.ServicefilterStreamHandler) error
    Start(ctx context.Context) error   // Start 时机即就绪信号：Start 前不得对外发流，Start 后全速运行（启动契约见 3.1）
    io.Closer
}

// pkg/components/interceptors
type ServicefilterInterceptor interface {
    Init(ctx context.Context, md Metadata) error   // 配置与实例元数据注入口，与 input/output 对齐；无 next 注入，下游 handler 逐调用传入
    Interceptor(md *metadata.MD, ss grpc.ServerStream, next ServicefilterStreamHandler) error
    io.Closer
}

// pkg/components/outputs
type ServicefilterOutput interface {
    Init(ctx context.Context, md Metadata) error
    Start(ctx context.Context) error   // 必须建立并验证底层连接（握手/Ping），失败即返回错误；先于任何 input 监听打开
    Invoke(stream grpc.ServerStream) error
    io.Closer
}
```

**final handler 形态**（builder 按管道装配，无包级共享状态）：

```go
// FinalRouter 纯路由，不含 mock 职责（app-id → output，default-output 兜底）
type FinalRouter struct { service2Output map[string]outputs.ServicefilterOutput; defaultOutput outputs.ServicefilterOutput }
func (r *FinalRouter) OutboundHandler(md *metadata.MD, s grpc.ServerStream) error
type AppForwarder struct { app outputs.ServicefilterOutput }
func (a *AppForwarder) InboundHandler(md *metadata.MD, s grpc.ServerStream) error
```

每管道构建独立实例，闭包捕获；interceptor 链由 builder 组合，组件不导入任何全局路由状态。

**组件注册表（Registry）**：三类组件各持一张工厂注册表，组件包经 `init()` 注册自身，builder 按定义区实例 id 实例化。规范：工厂签名 `Create(name string)`；注册表读写锁保护；重复注册返回 error；注册仅允许 init 阶段进行，并记录注册来源（包路径）。

**驱动 output 的契约**：代理型 output（grpc-client）透传原始 method 与字节；驱动型 output（mysql/kafka 等）自带公开 proto 定义（如 `sf.driver.mysql.v1.Query/Exec`），method 前缀即组件能力声明，app-id 决定目标实例，full-method 决定操作类型。各驱动 proto 在实现对应组件时单独设计，不属于框架层。

### 2.5 配置 Schema

```yaml
app:
  id: hello-world
  instance-id: hello-world-1
  tags: {}                     # 应用自身的自由标签，保留字段（框架与组件均不消费）

mode: proxy                    # proxy | gateway，决定启动编排（3.2）

remote_config:
  address:                     # 与本地文件二选一；拉取失败则启动报错退出；不支持 xds

inputs:
  grpc_server/biz_lstn_in:  { endpoint: "0.0.0.0:50050" }                   # inbound 业务监听：外部调用经 TCP 进入（2.1 推荐拓扑；可配 unix:// 以服务同机调用方）
  grpc_server/biz_lstn_out: { endpoint: "unix:///var/run/sf/biz-out.sock" }   # outbound 业务监听：APP 经 UDS 进入（2.1 推荐拓扑；可配 TCP）
  grpc_server/tool_lstn_in:  { endpoint: "127.0.0.1:50053" }
  grpc_server/tool_lstn_out: { endpoint: "127.0.0.1:50054" }
  grpc_server/admin_lstn: { endpoint: "127.0.0.1:9606" }   # 管理入口；浏览器访问要求 TCP；默认仅环回（v1 无认证）；对外开放须先实现认证；gRPC 直连可另配 UDS 实例
  task_local/report_cron: { interval: 1m }   # active 层示例：定时触发，组件自声明 ActiveTrigger()=true（3.2）
  # mqtt5_consumer 等后续组件同区定义

interceptors:
  log-servicefilter-app-id/log_appid: {}
  mock/trace_debug: {}          # 普通 interceptor 实例：条件短路 mock（4.2.2）
  # auth/tenant/... 后续以 interceptor 实例扩展

outputs:
  grpc_client/default:     { address: "unix:///var/run/sf/app.sock" }   # inbound 转发本机 APP 与就绪探测的共同路由目标（2.1 推荐 UDS；APP 若配置 TCP 监听则 address 相应调整）；outbound 直连代理目标需各自建立 grpc_client 实例（TCP）
  echo/echo_1: {}
  mock/user_db: {}              # 普通 output 实例：目标级全量 mock（4.2.1）
  nacos/registry: { server: "127.0.0.1:8848" }   # 注册中心通道（nacos 驱动自带 proto 契约）
  grpc_client/egress: {}       # inner-outbound 统一出口（通用通道，2.3）
  # 驱动型：mysql/main_db、kafka_producer/main_mq、cache/main_cache 等（各组件自带 proto 契约）

extensions:
  health_check:
    path: /healthz               # servicefilter 自身健康检查路径
    app:                         # 探测应用：首次探测通过 = 应用就绪（触发 3.2 就绪屏障，唯一就绪源）；持续探测结果为运行期健康态（仅上报不断流）
      service: hello-world       # 探测目标以 app-id 标识；连接地址经 service-2-output 路由由目标 output 持有（2.1），不重复配置
      interval: 2s               # 就绪由轮询判定，取较短间隔以压缩启动延迟窗口
      timeout: 2s
  otlp:
    endpoint: ...                # 经 OTLP 自带 SDK 直连导出，不使用 inner_outbound（避免遥测自循环，2.3）

service:
  extensions: [ health_check, otlp ]   # 启用清单：仅此处列出的定义区扩展才被实例化（按 type 单实例）
  inbound:
    inputs:       [ grpc_server/biz_lstn_in, grpc_server/tool_lstn_in, task_local/report_cron ]   # 引用一律为纯字符串；tool_lstn_in 为入站调试入口（admin 经 inner-outbound 发出，经完整 inbound 路径送达 APP，4.1 能力 3）；cron 属 active 层，其 Start 在就绪屏障内执行
    interceptors: [ log_appid ]
    outputs:      [ default ]                 # 目标 = 本机 APP
  outbound:
    inputs:       [ grpc_server/biz_lstn_out, grpc_server/tool_lstn_out ]   # tool_lstn_out 为出站调试入口（经完整 outbound 路径访问外部目标）
    interceptors: [ log_appid, trace_debug ]   # mock interceptor 的位置由用户编排（调试 mock 通常置于链尾）
    outputs:      [ echo_1, user_db, registry ]   # 挂载于本管道的实例；grpc_client/default 为 inbound 专用（转发至 APP）兼作就绪探测的路由目标（经 inner_outbound），不挂 outbound
  inner_inbound:
    inputs:       [ grpc_server/admin_lstn ]  # 管理入口，按框架规则最先 Start（3.2）；无 outputs，终结于本地 handler
    interceptors: []
  inner_outbound:
    interceptors: []                          # 无 inputs：由内部模块及其余管道经进程内门面触发（2.3）
    outputs:      [ egress, default ]         # default = 就绪探测查表的路由目标（2.1）
  admin: {}                                   # 配置占位节（页面扩展装配），服务内建于 inner_inbound
  service-2-output:
    default-output: registry        # 默认指向 nacos 通道（发现转发）；若指向 default 会将未匹配流量送回本机 APP，形成自环
    service-output:
      hello-world: default          # 就绪探测的目的地（health_check 经 ④ 查表路由，2.1）；应用对自身的 outbound 调用命中该条目即正常送达本机
      echo: echo_1
      order-service: registry       # 注册类服务：目标 app-id 指向 nacos 通道实例
      # my-user-db: user_db         # 指向 mock/user_db 即将该目标切换为目标级 mock（4.2.1）
```

**解析与校验规则**：

1. **strict 模式**：未知字段报错；
2. **引用必须命中定义区**：组件采用类型/实例两级 id（`type/instance`，instance 缺省等于 type）；
3. `service:` 子节点白名单 = 四条流量管道 + `admin` 占位节 + `service-2-output` + `extensions`；
4. **service-2-output 交叉校验**：其引用的全部 output 实例（含 default-output）必须在 outputs 定义区中定义；定义区 output 全部先于任何监听完成连接验证并 Start（3.2 ①），查表命中即可用；
5. **extensions 定义与启用相互独立**：仅在 `service.extensions` 清单中列出的扩展才被实例化（按 type 单实例，清单书写 type 名）；
6. **就绪依赖校验**：`mode: proxy` 下装配了 active input 而未启用 health_check.app 探测时，启动报错（唯一就绪源缺失，3.2）。

**启动次序**：配置域不存在任何次序字段；四条框架规则及由本示例推导的时序图统一见 3.2。

## 3. 生命周期

本部分描述系统的动态过程：编排层与组件之间的启动契约（3.1）、启动编排与就绪屏障（3.2）、就绪判定依据（3.3、3.4）、状态机与失败策略（3.5）、就绪与健康的职责划分及 gateway 模式（3.6）。

### 3.1 启动契约：编排层与组件间的信息传递规则

**就绪闸门是同步屏障**：时序由启动顺序保证，运行时无任何就绪检查。本节定义组件侧契约；屏障编排见 3.2，就绪判定见 3.3，应用注册宣告不经框架门控（3.4）。

- **编排决策类**：Start 调用的时机本身即就绪信号，组件不查询启动资格、不接收编排决策事件或回调，组件内部不存在任何就绪状态判断代码；
- **全局事实类（Runtime 观察面，接口见 2.4）**：`md.Runtime().Running()` 将"servicefilter 进入 Running"这一事实广播给全部组件，**属于事实通知，不属于权限查询**。适用于 Start 时机无法表达的两类场景：interceptor（无 Start 方法），以及已启动组件的就绪后置任务（预热、批量补报、规则回填）：
  - 约束边界：信号只读，消费方**不得回流**屏障判定，因为屏障不依赖任何组件的接收确认，不存在反馈环与死锁；
  - gateway 模式下属自然退化（3.6），组件无需模式分支；
  - 典型用法：`select { case <-rt.Running(): … case <-ctx.Done(): }`；
- **Input 契约**：Start 前不得对外发流，Start 后全速运行。passive 实现为打开监听；active 实现（`ActiveTrigger()=true`）为启动触发循环，首个触发时刻必然不早于应用就绪；
- **Output 契约**：Start 必须建立并验证底层连接（失败即返回 error，计入屏障的失败组件集合），不允许以纯懒连接方式掩盖故障；因此屏障的就绪判定范围覆盖 output；
- **Interceptor 具有 Init/Close、无 Start**：Init 接收定义区配置（与 input/output 相同的 Metadata），失败上抛参与启动拦截；执行时机完全由链上位置表达，可经 `md.Runtime()` 观察就绪事实（预热、上报类）；Close 释放资源。

### 3.2 启动编排：四条规则与就绪屏障

**四条启动规则**（全系统不存在启动次序配置项，次序仅由这四条规则决定）：

① 全部 **output** 一批并发 Start，**先于任何监听打开**（建立连接并验证，失败即报错，见 3.1 契约），确保请求不会到达尚未初始化的驱动；
② inner-inbound 监听在所有 input 中最先 Start；
③ 其余 passive input（网络监听）**一批并发** Start，监听之间无真实依赖（提前打开监听无副作用，调用方以重试保障连通）；
④ active input（组件自声明 ActiveTrigger）在就绪屏障内延迟 Start（一批并发），唯一触发源为 health_check 首次探测通过（3.3）。

`mode: gateway` 下屏障退化，④并入③随进程启动。唯一保留的隐式顺序为管道 `interceptors:` 数组序（即链执行序）。

以 2.5 示例配置推导的启动时序：

```
Init(全部组件) ─▶ Start outputs 一批并发（连接建立+验证，失败即报错）
─▶ inner-inbound(admin_lstn)                          ← input 中最先
─▶ passive inputs 一批并发: biz_lstn_in ∥ tool_lstn_in ∥ biz_lstn_out ∥ tool_lstn_out
─▶ Ready ──── health_check 首次探测通过 → 就绪屏障（active 延迟 Start，汇总 inputs+outputs 全部就绪）────
─▶ active inputs（屏障内并发延迟 Start）: report_cron
─▶ Running
```

**input 按触发性质分层**（组件自声明，非用户配置项）：

| 层 | 性质 | Start 时机 | 示例 | 失败可重试性 |
|---|---|---|---|---|
| passive | 被动接收外部或应用请求 | 进程启动即一批并发 | inbound/outbound 网络监听、inner-inbound | 调用方重试，提前打开监听无副作用 |
| active | 自身定时/消费触发，主动向应用发送流量 | **就绪屏障内延迟 Start** | 定时任务、消息消费者 | 无上游重试机制，必须等待应用就绪 |

声明机制：`type ActiveTriggerInput interface { ServicefilterInput; ActiveTrigger() bool }`，builder 据此分层。**output 不参与分层**：全部先于 input 监听 Start（3.1 契约），不存在主动发流问题。

组件侧的对应义务（3.1 契约的三个实例）：grpc_server 在 Start 中执行 `go Serve(lis)`（Init 不启动监听）；cron/consumer 将 ticker/Subscribe 循环置于 Start（Start 前不存在触发时刻，天然不早于应用就绪）；mysql 等驱动 output 在 Start 中执行 `Open+PingContext`，失败上抛并计入屏障的失败集合。

### 3.3 就绪判定

**应用侧零控制面集成**：应用无需为 servicefilter 编写任何专门代码，即无 SDK 依赖、无状态上报或就绪通知 RPC，servicefilter 对应用状态的获知完全通过主动探测。免除范围仅限**控制面**（生命周期、就绪、健康上报）；**数据面**约定仍然存在：outbound 调用携带 `servicefilter-app-id` header、驱动调用遵循接口契约（2.2/2.4），这些属于业务语义，不构成控制耦合。应用可选择的唯一配合项：实现标准 gRPC health 服务，以提高就绪判定精度（见下表）。servicefilter 按 `health_check.app.service` 周期探测应用（`interval: 2s`），**首次探测通过即判定应用就绪**并触发屏障（执行流程见 3.2 时序）。探测动作：优先调用标准 `grpc.health.v1` 的 Check；服务未实现时，以完成 gRPC 连接层握手（HTTP/2 会话建立）作为通过判据——这正是应用实现 health 服务与否的精度差异所在。

探测方案的代价与对策：

| 代价 | 内容 | 对策/说明 |
|---|---|---|
| ① 轮询窗口 | active 层晚于应用真实就绪至多一个 `interval` | interval 取 2s；宣告流量本身必经已打开的监听（结构性保障，见 3.4） |
| ② 探测误通过 | 监听打开不等于初始化完成 | 应用侧可自行消除：将 health 服务实现为反映初始化完成语义；探测实现必须完成 **gRPC 层握手**，不得止于 `connect()`（防止 socket 文件残留导致的瞬时误判） |
| ③ 无反馈通道 | servicefilter 不向应用反馈整体就绪结果，应用不知晓自身生效时刻 | 进程内组件可经 `Runtime` 观察（2.4） |

### 3.4 注册宣告时机

宣告时机由应用自身节奏决定，框架不干预：应用初始化完成后，照常经 servicefilter 的 outbound 发送注册请求。outbound 监听在 Ready 前已打开（3.2 ③），宣告请求经 nacos 通道正常转发；宣告发出时刻，servicefilter 对外提供流量的能力已就位（outputs 已连接验证、passive 监听已打开）。唯一尚未启动的是 active 组件（定时/消费者），其延迟至多一个探测周期，与外部流量承接无关。**框架层不存在任何宣告门控**（无保留键、无路由层状态检查）。

### 3.5 状态机与失败策略

```
Starting ──(outputs 全部就绪 → passive inputs 一批并发 Start 完成)──▶ Ready ──health_check 首次探测通过(屏障：Start active inputs + 汇总全部组件状态)──▶ Running
   ▲ mode: gateway 不等待首次探测通过，passive+active 随进程启动即并发，直接置 Running
Running ──SIGHUP/admin Reload──▶ Reloading ──(构建新组件集→原子切换→关闭旧集)──▶ Running
任意态 ──SIGINT/SIGTERM──▶ Stopping（逆序 Close）──▶ Stopped
```

失败策略：

- 就绪屏障内任一 Start 失败：告警，并经 admin 暴露失败组件集合；失败的 active 组件按退避策略重试；servicefilter 不回滚已启动的输入；
- 应用探测持续不通过：active 层保持未启动状态，仅告警（与运行期健康"只上报不干预"同一理念，3.6）；
- servicefilter 不向应用侧传递 fail-fast 信号（无反馈通道）；启动期从严判定由持续就绪探测与部署系统承担。

### 3.6 就绪与健康的职责划分、gateway 模式

**职责划分**：一次性的**就绪判定**（首次探测通过触发屏障，3.2）与运行期**健康态**（持续采样，形成 health 状态机，只上报不断流）是两类不同的判定，由同一条探测流同时提供数据。servicefilter 不维护第二条就绪通知通道。

**gateway 模式**：`mode: gateway` 不等待首次探测通过，active 并入 passive 一批随进程并发 Start，屏障退化为立即满足。

## 4. 管理与测试

本部分覆盖流量主体之外的两类能力：管理接口（4.1）与测试支撑（4.2）。

### 4.1 admin

admin 为内建于 inner-inbound 的 gRPC 服务（`sf.admin.v1.*`）与内嵌静态 web 页面（connect-rpc，默认仅监听本机）。能力清单：

1. **配置**：查看当前生效配置、触发 Reload、（可选）下发新配置；
2. **状态**：各管道与组件状态机、错误计数、health_check 探测结果（只暴露不干预）；
3. **调试**：经 inner-outbound 向指定 tool listener 发送请求（`tool_lstn_in` 经完整 inbound 路径送达业务应用，`tool_lstn_out` 经完整 outbound 路径送达外部目标）；为指定 interceptor 挂载观察点（录制或打印最近 N 条流经报文）；
4. **Mock 规则 CRUD**（4.2）；
5. **可扩展前后端接口**：见 4.1.1–4.1.4。

#### 4.1.1 后端扩展面：`AdminExtension`（pkg/api/adminext）

组件可选实现该接口，builder 在 Init 完成后进行类型断言并调用。不建立中心式扩展 registry：页面与服务跟随**组件实例**注册（同类型两个实例可拥有不同管理面），Reload 时注销后重新注册：

```go
type AdminExtension interface {
    RegisterAdmin(reg Registry) error
}

type Registry interface {
    // 注册 gRPC/connect 服务；服务名强制前缀 sf.ext.<type>.<instance>.v1.*，违规拒绝
    RegisterService(desc *grpc.ServiceDesc, impl any) error
    // 注册页面清单与 go:embed 静态资源（assets 仅提供给该页面）
    RegisterPage(page Page, assets fs.FS) error
    // 受控宿主能力（capability model）
    Host() Host
}

type Host interface {
    Config() map[string]any          // 只读本实例配置（与 Base.Config 同型）
    Runtime() Runtime                // 与组件侧同一信号源（2.4）：Running()/State()，只读且不回流
    EmitEvent(topic string, payload []byte) // 事件总线，core 转发给前端订阅者
    Outbound() inneroutbound.Handle      // 一切对外请求必须经 inner_outbound
    Logger() *slog.Logger
}
```

命名空间三重隔离：gRPC 服务名、前端路由 `/p/<type>.<instance>/*`、静态资源 `/assets/<type>.<instance>/`，core 仅按前缀分发，不依赖对组件清单的感知。入口：本机 TCP localhost（浏览器，connect-rpc over h2c，仅环回）与 UDS 实例（gRPC 直连，可选另配）共享同一服务集与资源路由。安全边界：扩展后端无任意网络与磁盘访问权限，外部请求必须经 `Host().Outbound()`；admin 对外开放须先实现认证方案。

#### 4.1.2 页面清单（Page Manifest）

```yaml
page:
  id: mysql.main_db.detail
  title: MySQL 主库
  route: /p/mysql.main_db/detail
  kind: schema | static          # L1 通用渲染 / L2 自定义 web component
  schema: ui.schema.json         # kind=schema：声明式页面描述符（form/table/stat/tabs）
  element: sf-mysql-detail       # kind=static：custom element 名（entry.js 注册）
  menu: { parent: drivers, order: 10 }
```

CatalogService（`sf.admin.v1`）聚合全部 manifest 与服务清单，含版本号；前端 bootstrap 阶段拉取，Reload 后增量刷新。扩展组件建议实现最小契约 `sf.ext.*.v1.ComponentAdmin`（GetState/Schema/Invoke），L1 页面必需，L2 页面可选（至少实现 GetState 以供通用列表页展示）。

#### 4.1.3 前端三层协议（递进关系，绝大多数组件止步于 L1）

| 层 | 构建方式 | 适用 | 约束 |
|---|---|---|---|
| **L1 Schema 驱动**（默认，零前端代码） | core 内置 RemoteUI 渲染器解释 JSON 描述符（表单/表格/统计卡/标签页），数据经 `ComponentAdmin` 获取 | 连接池状态、消费 lag、慢查询、规则 CRUD | 组件仅提供 proto 与一份 JSON |
| **L2 Web Component** | 组件自带编译产物 custom element（lit 或原生 TS，构建独立），embed.FS 分发，shell 按 manifest 动态挂载 | 交互式调试、拓扑、图表联动 | 仅通过 attributes/events 与 shell 注入的 connect client 通信，禁止访问 shell 内部状态 |
| **L3 深度集成** | 与 shell 同源构建（MF） | 官方组件 | 第三方仅限 L1/L2，规避版本耦合风险 |

shell 技术栈：Vite + TS 极薄壳（菜单/路由/connect 客户端/事件订阅），不引入重型全家桶框架；实时数据统一经事件总线：后端 `EmitEvent` → connect server-streaming → 前端订阅（日志尾、观察点报文、mock 命中、状态变更共用同一通道）。L2 产物使用 shell 注入的 `SF` 全局对象提供的三类 API：connect client、事件订阅、主题样式。

#### 4.1.4 自服务原则（dogfooding）

核心内置页（管道状态、配置视图、mock 管理、调试观察）同样通过 `Registry` 机制注册（内置前缀 `sf.admin.v1`），确保扩展接口的演进始终由真实消费方驱动；tool listener 与 interceptor 观察点属 core 服务，扩展组件以客户端身份订阅，不得另建通道。

### 4.2 mock：两类普通组件

mock 由两类普通组件实例实现，框架与 builder 对其无特殊处理，位置与组合完全由配置决定：

#### 4.2.1 mock output（outputs 类实例）—— 目标级全量 mock

- 仅需实例定义加 `service-output` 映射：将目标资源替换为 mock 实例，与真实 mysql/kafka/服务 output 地位对称，切换只修改映射条目；
- 实现层次：v1 为通用**字节回放**（规则 `(full-method, md5(请求首帧) 或帧序号) → 响应字节序列[]`，依托 ByteCodec 保持零协议依赖）；理解驱动语义的 mock（结构化结果集、任意 SQL 应答）由专用组件实现（如 `mock_mysql` 自带 sf.driver.mysql.v1 契约）；
- mq/推送型：在同一 server 端流内主动发送多帧即可表达；
- 适用场景：离线开发与集成测试环境的常驻模拟资源；静态规则由配置提供，数据可经 admin 动态修改。

#### 4.2.2 mock interceptor（interceptors 类实例）—— 条件短路 mock

- 普通 interceptor：命中 `(trace-id, servicefilter-app-id, full-method, md5(请求首帧字节)) → 响应字节序列[]` 即写回响应并短路（不调用 next），未命中则调用 next；trace-id 取自 `traceparent`；
- 可挂载于任意管道、任意位置（由用户编排；调试场景通常置于 outbound 链尾，保证观测类 interceptor 先行执行）；
- 适用场景：在线 trace/流量粒度的动态 mock，admin 下发即生效，无需配置变更，不影响路由表；
- trace-id 支持 `*` 通配（按目标/方法维度的动态全量拦截）；与 4.2.1 的区别在于：仍按请求条件判定，可临时开关，不修改配置。

两类组件**正交且可叠加**：典型链路为 `interceptor mock（trace 命中则短路）→ 路由 → output（可为 mock output）`。

- 存储：规则均为内存态；经 admin 下发的重启后失效，配置提供的静态规则随 Reload 从配置恢复；未命中即透传，不设默认拦截；
- 管控：规则属于具体 mock 组件实例的数据，经 adminext 通用 Invoke 管理；`sf.admin.v1.MockService` 仅是按组件 id 转发的便捷门面，不享有框架特权；
- 观测：命中情况经 otlp extension 记录 metric 与 log。

### 4.3 otlp：观测导出

- 职责：生成与续传 W3C `traceparent` header（跨组件调用串接同一 trace，供 mock 匹配、日志归因）；logs / traces / metrics 经 OTLP 自带 SDK 直连 collector 导出（配置见 2.5 `extensions.otlp`）。
- 带外通道：导出不经 ④ inner-outbound，为 2.3 例外规则的唯一适用对象（论证见彼处）。
- 消费方：mock 命中记录（4.2）、管道日志与指标；trace-id 的 mock 匹配语义见 4.2.2。

## 5. 实现路线（按里程碑）

**M1 地基修复**（现状缺陷修复，依据 [analysis.md](./analysis.md)）
1. 删除 `internal/listeners.go`、`cmd/servicefilter/main.go.bak`；`cmd/.../inputs/grpc-client.go` 更名 `grpc-server.go`；
2. `-c` flag（默认 `./config.yaml`）；strict yaml 解析；
3. builder 重构：Pipeline 抽象 + Init/Start/Close 四段编排（3.2 规则与时序直译）+ Metadata.Runtime 注入与进入 Running 时 close 广播（2.4）+ 错误上抛（消除 log.Fatalf）+ 逆序优雅停机；
4. chain-interceptor 消除包级全局变量（2.4）；`ServicefilterInterceptor` 接口补充 `Init(ctx, md)`（现实现无配置注入口）；修复被吞掉的错误分支、切片缺陷、`Service2Output` nil 防护、log interceptor 在 `servicefilter-app-id` 键缺失时应报错而非静默放行；final handler 补 caller/callee 注入（2.2 规则 2，现实现仅有 app-id 透传）；
5. grpc-client 读取 `address` 配置并支持 `unix://`；
6. Registry 改造（规范见 2.4）：删除 `version/logName` 未使用参数及其注释死代码，签名简化为 `Create(name string)`；补读写锁；重复注册返回 error；`Register` 限制仅 init 阶段调用并记录来源。

**M2 配置 schema 与状态机**
7. 新 config 结构（2.5，含 mode/service-2-output/extensions 启用）+ 旧 config.yaml 重写；
8. 启动编排状态机（3.2/3.5）：outputs 连接验证前置 → passive 一批并发 → 就绪屏障（health_check 首次探测通过触发，active 延迟 Start，汇总 inputs+outputs 全部就绪）+ 逆序停机；含最小轮询探测实现（首次探测通过触发屏障，M4 扩展为完整扩展）。

**M3 内部管道与管理面**
9. inner-inbound：admin 装配（无 Control 服务，就绪唯一源为 health_check 首次探测通过，3.3/2.3）；
10. inner-outbound SDK 门面；
11. admin 服务 v1（配置/状态/mock CRUD/调试观察点）+ connect-rpc；`adminext.Registry` 扩展接口与 CatalogService（4.1.1/4.1.2），核心内置页按同一机制注册；L1 Schema 渲染器随 L1 mock 页一并落地。

**M4 观测与策略**
12. otlp extension（职责见 4.3；logs/traces/metrics 经 OTLP 自带 SDK 直连导出，不使用 inner_outbound，2.3 带外例外）；
13. health_check extension 完整版（连续探测供运行期健康态；就绪判定已在 M2 以最小探测落地）；
14. remote_config 拉取；组件级 admin/web 扩展接口；
15. mock 双组件（4.2）：`mock` output（字节回放）+ `mock` interceptor（条件短路），含 admin 门面。

（驱动型 output 的各组件契约——mysql/kafka/http 等——按需在 M4 之后逐个立项，不属框架层。）

## 6. 遗留开放项（不阻塞实现）

1. 各驱动 output 的 proto 契约（逐组件设计）；
2. 前端构建流水线与 scripts/proto_gen.sh 整合、L1 渲染器组件库选型（ProComponents 风格自研薄集或直接引入）（技术栈本身已在 4.1.3 定稿）；
3. 组件多版本查找（registry.version）；
4. 远程 admin 的认证方案（预留 interceptor 扩展）；
5. mock/db 持久化输出件的落地方式；
6. gateway 角色间 servicefilter 互信与流量回放细节；
7. input 间启动依赖机制（若出现该需求）：最小开关（如 `after: [<组件id>]`），不重新引入全局序号；
8. 就绪精度演进，典型诉求三类：向应用反馈 servicefilter 整体就绪（反馈通道）、应用就绪后立即启动 active 组件而不等待轮询周期（即时触发）、排除"监听已打开但初始化未完成"（探测误通过）→ 届时以**扩展**形式重新引入推送源（NotifyReady/Heartbeat 类控制服务），屏障机制不变；应用侧亦可通过"health 服务反映初始化完成语义"自行消除误判；
9. Runtime 信号的对外网络镜像：实现标准 `grpc.health.v1.Health`（SERVING 等价于 Running，Watch 流即推送），挂载于 inner-inbound 面，服务"应用宣告前同步等待就绪结果"、gRPC 客户端与基础设施兼容等场景，仅封装既有信号源，**不新增任何驱动输入**；待真实外部订阅者出现再实现。

---

## 附录 A. 核心决策与决议快照

### A.1 核心决策（D1–D6）

六项核心决策，正文即其展开陈述（括号内为展开位置）；编号仅供阅读附录与决议记录时使用：

| # | 决策 | 来源 |
|---|---|---|
| D1 | **驱动全部外置**：所有客户端驱动（db/mq/http/注册中心等）由业务应用迁移至 servicefilter，成为 output 组件；业务应用默认仅以 gRPC 交流，HTTP 应用模式经协议转换组件支持（1.1） | Q12 |
| D2 | **`servicefilter-app-id` 即目标标识**：outbound 上的路由键（目标 service/db/mq 的 id），仅流通于应用→本机 servicefilter 一跳；跨机身份由 caller/callee 一对 header 承载（2.2） | Q5/Q13 |
| D3 | **sidecar 单应用**：1 servicefilter : 1 应用进程。发起方身份等于本地配置 `app.id`，对特定 servicefilter 恒定、不随请求变化；该恒定身份仍按请求随行携带（`servicefilter-caller-app-id`，本机 servicefilter 路由时注入），供对端与观测面归因，无需调用方自证 | Q10 |
| D4 | **Collector 引用式配置**：全局定义组件，`service` 装配域按 id 引用挂载（四条流量管道 + `admin` 占位节 + `service-2-output` + `extensions` 启用清单，无 `pipelines` 层）（2.5） | Q4 |
| D5 | 部署三角色：proxy sidecar、gateway servicefilter、inner servicefilter（集群间），复用同一套管道机制，仅配置不同 | env 图 |
| D6 | 字节透传：`ByteCodec` 将 proto 字节原样转发，**不解码报文**（gRPC codec 协商中 `Name()` 返回空串即透传语义），因此 servicefilter 不依赖业务 proto | 现实现 |

### A.2 决议快照（question.md 两轮问答）

原始决议记录，凡与正文不一致处，以正文为准（多数"后续变化"由附录 B 对应条目解释）：

Q1=C（admin/工具+应用通知；通知部分已废除）· Q2=A，通道 inner-inbound UDS（Control 面已废除）· Q3 全局 order（已废除，order 删除）· Q4=引用式+service 直挂 · Q5=app-id 路由含 db/mq · Q6=connect-rpc 本机 · Q7=四元组内存规则 · Q8=xds 删除、remote_config 失败即退出 · Q9=只上报不断流 · Q10=sidecar 单应用 · Q11=v1 定稿不版本化 · Q12=驱动全部外置、仅 gRPC · Q13=app-id 即目标标识 · Q14=永久等待可配超时仅告警（ready_timeout 已废除）· Q15=inner-inbound 普通管道装配、远程管理后置 · Q16=多 input 实例表达双监听。

### A.3 被否决方案存档

**宣告时机门控**（问题背景 ai.md L12：应用向注册中心宣告自身必须发生在 servicefilter 具备完整流量服务能力之后，否则其他节点将访问到尚未装配完成的实例；同时 servicefilter 与应用的相互等待不得构成死锁）：

- 被否决方案：Starting 状态下不启动 outbound，待应用就绪后再开启。否决理由：应用启动过程本身依赖 outbound（拉取配置、连接 DB、注册宣告），outbound 不启动则应用永远无法到达就绪——构成死锁。
- 现行设计（正文 3.1/3.2/3.4）：同步屏障只延迟 active input，passive 监听（含 outbound）Ready 前即开启；宣告作为普通流量经 outbound 发出，框架层无任何门控。

## 附录 B. 修订时间线

> 说明：附录为历史存档，保留修订当时的原始措辞与用语（含口语化表述），不适用正文的书面语规范；条目书写于 2026-10-17 正文重排**之前**，其中的 § 编号指旧版章节（旧 §0 速查 / §1 决策 / §2 管道 / §3 app-id / §4 接口 / §5 配置 / §6 启动 / §7 inner / §8 admin / §9 mock / §10 路线 / §11 遗留）；新旧对应关系见本部分最后一条"正文重排"。

### 2026-09-27（初版定稿日）

- **启动编排定形**：否决"Starting 态门控 outbound"（死锁，§6），改为同步屏障 + input passive/active 分层；
- **mock 二次修订**：撤除"框架内建链尾 mock"特殊性，改为 mock output + mock interceptor 两类普通组件实例（§9）；
- **§5 布局**：`service-2-output` 移入装配域 `service:`（与五管道平级）；新增 `service.extensions` 启用清单（定义 ≠ 启用）；
- **注册中心语义定稿**：`nacos/registry` 为通道型驱动 output（宣告+发现转发双流）；`service-output` key 仅具体目标 app-id、精确匹配（§3）；
- **Q3 再修订（order 删除）**：启动次序收敛为四条框架规则（§5），管道引用回归纯字符串，全系统零启动次序配置；
- **input/output 对称性补全**：全部 outputs 先于任何监听 Start（建连+验证，fail-fast）；屏障"全绿"范围 = inputs+outputs 全体；就绪信息传递 = Start 调用时机本身（"时序即信息"契约）；
- **interceptor 生命周期补全**：`ServicefilterInterceptor` 增加 `Init(ctx, md)`（现实现缺配置注入口），定型为"有 Init/Close、无 Start"（§4）；
- 本日曾定形：软门控标记 `tags: [announce]`（框架保留键）——后于 09-28 废除；`AppControl/NotifyReady` 作为屏障触发源——后于 09-28 移除。

### 2026-09-28

- **就绪源三步收敛（本日内反复，最终定稿）**：NotifyReady 唯一触发源 → 双源先到先触发（NotifyReady 可选 + 探测兜底）→ **`AppControl/NotifyReady` 整体移除，health_check 首次绿 = 唯一就绪源**。随之删除：`app_control` 扩展、`ready_timeout`、`ServicefilterAppControl` 接口、UDS 通知通道、`Heartbeat` 预留。确立账单三项（轮询窗口/假绿/无回程，§6.4）；探测 interval 10s→2s；新增就绪依赖校验（§5-6）；
- **announce 软门控删除**：`tags: [announce]` 保留键与 `announce_policy` 预留一并废除——框架内最后一处特殊概念清零；观测需求降级为普通 interceptor 选项（基于 `Runtime.State()`，§6.5）；
- **组件就绪观察面新增**：`Metadata.Runtime()`（`Running()` channel + `State()`），定性**事实通知非权限查询**、只读不回流屏障；admin `Host()` 同源透传（§8.1）；对外标准 `grpc.health.v1` 镜像后置（§11-9）；
- **传输拓扑约定（D1 补充）**：sf↔本机 APP 推荐 UDS、sf↔外部推荐 TCP（当时表述为"恒"，10-17 校准）；APP 的 UDS-only 监听带来不可绕过/不占端口红利；
- **admin 监听修正**：admin 被浏览器访问，必须 TCP localhost（仅环回）；UDS 为 CLI 可选加配（§2/§7）。

### 2026-10-17

- **拓扑措辞校准（两步）**："sf↔本机 APP 恒 UDS"与"sf↔外部恒 TCP"均降级为**推荐/约定**——所有 endpoint/address 均为配置项，框架不绑定传输协议（"外部"≠"跨机"，同机外部目标可配 UDS；唯一物理约束是 UDS 跨不了主机）。定稿原则：**框架绑定流量方向，传输协议纯随配置**；保留的硬表述均为能力/物理事实（浏览器访问 admin 需 TCP；跨机必 TCP）。同日两处口径同步降级：admin"必须仅环回"降为默认值+安全建议（认证为开放前置条件）；"回程转发"等内部黑话清出正文。
- **角色修正**：删除"本地工具"这一虚构角色——admin 是唯一管理入口（浏览器或任何 gRPC 客户端直连）；tool_lstn 定位为调试请求入口（§2）。
- **正文重排**：全文收敛为四部分结构——**1 总览**（1.1 系统定位与典型调用流程〔原 §3 场景走查上移〕、1.2 决策摘要〔原 §1〕、1.3 概念速查〔原 §0 后移〕）；**2 流量与组件模型**（2.1 五管道与总体图〔原 §2+§1 图〕、2.2 app-id 路由语义〔原 §3+§2 拓扑〕、2.3 组件接口〔原 §4 去启动契约〕、2.4 配置 Schema〔原 §5〕、2.5 inner 管道〔原 §7 去分界段〕）；**3 生命周期**（3.1 启动契约〔原 §4 迁出〕、3.2 编排与屏障、3.3 就绪判定、3.4 宣告时机、3.5 状态机与失败、3.6 分界与 gateway〔原 §6 全章+§7 分界段〕）；**4 管理与测试**（4.1 admin〔原 §8〕、4.2 mock〔原 §9〕）；另 §10→5 路线、§11→6 遗留。重排动机：消除"启动契约先于启动编排"的前向引用，开篇改为叙事而非术语表，决策表归位为摘要。
- **文体转换**：正文全部改为正式说明文体，口语化比喻与对话语气清除；比喻性术语统一为规范表述：首次绿→首次探测通过、全绿→全部就绪、假绿→探测误通过、点亮/点火→启动、无回程→无反馈通道、账单→已知代价、红利→收益、屏障差集→失败组件集合。附录 保留原始措辞，不适用该规范。
- **1.1 连续精简**：调用流程示例移至 2.2 末（示例不先于概念出现）、删除指引句与框架约束句（与 2.2 及定位句重复）、"核心决策摘要"整节移至附录 A.1（概念速查升为 1.2）；能力清单补"配置外置"条目——1.1 收敛为"一句定位 + 四条能力"。
- **2.1 重排与装配口径统一**：2.1 改为"总体图 → 三类角色 → 五管道表"顺序；清除重排时混入的旧版 2.1 残留。裁决 tool_lstn 归属：**inner-outbound 的调试请求 input**（此前"挂 inbound 走完整链"与"inner-inbound 复用 outbound 链"两版口径均作废）；inner-inbound 唯一 input 为 admin_lstn，admin 维持配置占位节、服务内建于 inner-inbound。命名统一：`biz_lstn` → `biz_lstn_in`、`tool/lstn` → `tool_lstn`（2.2/2.4/3.2/4.1 同步）。
- **管道计数定准**：admin 从管道表移出——它是配置占位节而非流量管道，"五管道"口径作废，定稿为**四条流量管道 + admin 占位节**（2.1 表、速查表、2.2、2.4 白名单、4.1 同步）；inner 两管道 interceptor 链由"无"更正为"可配置、默认为空"（与 2.5"调用经过该管道 interceptor 链"及封闭盒原则一致）。2.1 总体图改由 SVG 承载（ai-assist/images/servicefilter-overview.svg），消除 ASCII 图字体对齐问题。
- **inner-outbound 语义与 tool_lstn 归属再修正**：inner-outbound **无 input**，定位从"servicefilter 自身的对外访问"扩展为**各管道（inbound / outbound / inner-inbound / admin）对外访问的统一出口**，有独立 output（探测、上报、规则拉取）；`tool_lstn` 改挂 **inner-inbound**（inputs = admin_lstn + tool_lstn），调试请求路径 = 调试客户端 → tool_lstn → 本地 handler → 经 inner-outbound 转发至目标（上一条目中"tool_lstn 为 inner-outbound 的 input"的表述作废）。SVG 重绘：调用方与外部目标置左列、本机 APP 置右列。
- **tool_lstn 终定**：装配于 **inbound 管道**（与 biz_lstn_in 并列为本管道两个 input）。调试语义定准：tool_lstn 供 admin 侧访问业务应用做调试——请求经**完整 inbound 路径**（inbound 链 → final handler → grpc_client/default）送达本机 APP，验证入站路径真实行为；上一条目中"挂 inner-inbound、经 inner-outbound 转发"的表述作废。inner-inbound 恢复唯一 input = admin_lstn；inner-outbound 使用方不再含"调试转发"。四条管道图上均画出 interceptor 链框（结构同构，封闭盒原则）。
- **调试入口对称化（tool_lstn 更名并成对）**：`tool_lstn` 更名为 `tool_lstn_in`（inbound 管道，调试入站路径 → 本机 APP），新增 `tool_lstn_out`（outbound 管道，调试出站路径 → 外部目标，经完整 outbound 链：拦截器 → service-2-output 查表 → output）。原则定准：**调试验证的始终是所经管道的真实行为**，故两类调试入口分别装配于被调试管道本身，inner-outbound 的使用方中删除"admin 的对外调试请求"。监听地址：tool_lstn_in `127.0.0.1:50053`、tool_lstn_out `127.0.0.1:50054`；启动时序 passive inputs 批次补 tool_lstn_out。总览图 ② 带增加 debug input 框与 admin → tool_lstn_out 蓝色回环。
- **第 2 部分目录重排**：按"先宏观结构、后微观契约"的认知序重排——2.1 管道与总体图、2.2 路由语义、**2.3 inner 管道与 OTLP 带外规则（原 2.5 前移，与 2.1/2.2 的管道结构叙述相邻）**、2.4 组件三类型与接口（原 2.3）、2.5 配置 Schema（原 2.4，声明式装配作为落点）。正文全部交叉引用同步改号；附录归档条目保留当时编号，不回改。
- **透传判定标准定准（2.2 规则 4）**：针对"output 若新起调用、携带新服务 id 还算不算透传"的质疑，裁决：判定标准是**目标资源是否改变**，而非是否新起连接。同一访问的转发（含 nacos 通道发现后重新建连）目标不变→透传保留原 header；组件新发起的派生调用（回源/拉配置/探测）目标已变→不是透传，发起组件即调用方，按规则 1 注入新目标 id，禁止沿用当前 header；非 gRPC 资源无 header 概念，规则不适用。原句"output（含驱动组件）转发时保留原 metadata"的压缩表述展开为三分支。
- **inner-inbound handler 描述修正（2.3）**：用户指出"实现与否与它是什么是两回事"。核查发现旧句"扩展注册：预留 service 声明，v1 不实现"不仅混入排期语气，且与 4.1.1（AdminExtension/Registry 机制已完整定义）、M3-10（Registry 随 admin v1 落地）、4.1.4（内置页同机制注册）矛盾，属早期轮次残留。改写为职责描述：Admin API = 内置管理接口四类能力；扩展注册 = 组件实例注册页面与后端服务的通道；"v1 实现一类，预留一类"改为"职责两类"。排期信息统一由第 5 节承载，正文不复述。
- **设计与操作分离（2.4 / M1）**：用户指出 2.4 中"Registry 改造"段混排设计（行为规范）与操作（现状 diff）。拆分：2.4 新增"组件注册表（Registry）"规范句（工厂签名 `Create(name string)`、读写锁、重复注册 error、仅 init 阶段注册并记来源——全部以描述态书写）；现状 diff（删除 version/logName 及注释死代码等）落为 M1 新条目 6，引用 2.4。同法处理"chain-interceptor 重构"标题——改题"final handler 形态（builder 按管道装配，无包级共享状态）"，操作侧 M1-4 原有表述不动。M2–M4 条目号顺延（现全列 1–15）。
- **3.1 决策史迁附录**：用户指示"思考过的方案放后面，这里只放现在的设计"。3.1 开头三段（待解决的问题 ai.md L12 / 被否决的朴素方案 / 采用方案）压缩为一句描述态引导（"就绪闸门是同步屏障……宣告不经框架门控（3.4）"），问题背景与否决理由原文迁入新增 **附录 A.3（被否决方案存档）**，并附现行设计与正文指路。全文同类决策腔（被否决/采用方案/待解决的问题）清零核查通过。
- **正文决策腔/排期混入清理（全文扫描）**：延续"只放现在的设计"原则批量处理六处——① 2.2 UDS 推论删重复辩护（"而非框架强制"，段首已声明）；② 2.3 cache/db 句删"v1 提供""可接受"辩护括号，后置项改指 6-5；③ 3.2 删"若未来出现启动依赖……不提前引入通用序号机制"句（6-7 完整承接，正文不复述假设性决策）；④ 3.2 组件义务"由 Init 移入 Start"（操作态）改"在 Start 中执行（Init 不启动监听）"（描述态）；⑤ 4.1 能力 3 删"（机制模型：……而非合成请求注入）"辩护括号；⑥ 4.1.3 L3 行删"（预留，v1 不做）"——做不做由第 5 节里程碑存在与否表达，协议表只描述层级形态。保留项判定：3.1"属于事实通知不属于权限查询"、2.4"不存在启动次序配置项"、OTLP 例外的理由段等属核心语义界定或约束 rationale，非历史叙事，不动。
- **1.1 能力条目"协议转换"改"协议归一"**：用户指出该条只写了出站方向，而框架对入站同样处理——目标口径是**业务应用仅以 gRPC 对外交流**（双向）。改写后条目先立总述（仅以 gRPC 对外交流），再分列出站（gRPC 发起、sf 转原生协议）与入站（仅以 gRPC 承接），推论并列"不集成客户端驱动、不暴露非 gRPC 端点"。
- **2.2 超纲内容归位**：用户指出 2.2（路由语义）中描述的东西超出主题——"传输拓扑约定（D1 补充）"整块（UDS/TCP 推荐、四推论含 admin 监听形态）与 app-id 路由无关，解释的是总体图上的协议标注。移入 2.1 末尾（封闭盒原则之后）；admin 条目补"服务本体见 4.1"指向。级联更新：2.1 导语与第 2 部分导语的对应措辞、2.5 schema 四处注释引用 2.2→2.1（biz_lstn_in/out、grpc_client/default、health_check endpoint）。2.2 现仅含：两标识区分、规则五条、注册中心语义、路由配置形态、流程示例。核查通过（127–159 行无 UDS/TCP/拓扑字样）。
- **2.4 孤立 mock 定位段删除**："mock 不是框架概念……builder 对其无任何特殊处理"一句夹在 final handler 代码块与链组合讨论之间，回答的是读者此刻不存在的问题（早期"mock 是否框架内建"讨论的辩护残留），且与 4.2 首句完全重复。mock 定位只在 4.2 出现一次（该处紧随标题、表述自然）。FinalRouter 代码注释"不含 mock 职责"保留——4.2.2 提供其展开。
- **第 3 节冗余压缩（117→87 行）**：用户指出全节啰嗦。冗余根源为同一事实多处复述——屏障流程在 3.1 导语/3.2 规则/3.2 伪码/3.3 末句/3.5 状态图各写一遍，gateway 退化写四遍。处理：① 3.2 builder 伪码块（startUp+classify，30 行）删除——规则列表与 ASCII 时序图已完整承载，分流机制由 ActiveTriggerInput 声明段表达，M1 第 3 项引用同步改"3.2 规则与时序直译"；② 3.1 导语删屏障流程复述（归 3.2/3.3 指针），编排决策类删"即："同义重述，gateway 要点收敛为一句指 3.6；③ 3.3 末句屏障流程改指针"（执行流程见 3.2 时序）"，"准确含义/该限定的边界"措辞收紧；④ 3.4 删绕述（"能够发出请求这一事实本身即说明"→直陈"监听在 Ready 前已打开（3.2 ③）"）与假设性观测方案句（"若需观测宣告早于就绪…不需要任何框架级特权"）；⑤ 3.6 删与 6-8 重复的推送源复述、gateway 段去与 3.2 重复的措辞并补"屏障退化为立即满足"定性。3.1 契约五条、代价表、状态机、时序图均未动。
- **1.1 协议归一补充 HTTP 暴露形态**：用户要求补充 gRPC-Gateway 例外。定稿口径：HTTP 对外暴露是 **servicefilter 层的形态、非应用侧例外**——gRPC-Gateway 类网关组件接收外部 HTTP/JSON，转换为 gRPC 后经 inbound 管道进入应用，应用内仍无 HTTP 代码，"应用仅以 gRPC"的约束不被破坏（装配形态上即 input 类组件的一种变体，走封闭盒管线，无特殊槽位）。
- **HTTP 工作形态口径修正**（修正上一条）：用户指出经转换后**服务整体即可工作在 HTTP**——收与发都是，不是需要辩证否认的"例外"。定稿："经转换组件，服务整体也可以工作在 HTTP 上"，双向给出：入站 gRPC-Gateway 类组件（HTTP/JSON→gRPC 注入应用）、出站 HTTP 输出件（应用的 gRPC 调用→对外 HTTP 请求）。两句尾注其装配性质（转换两端仍走普通管道装配）与应用侧不变量（始终只有 gRPC），替代原"而非应用侧例外"的辩护式表述。
- **HTTP 例外方向二次修正**（修正上两条）：此前两稿都把 HTTP 写成"只在 sf 外层、应用必须 gRPC"，方向反了。用户定稿口径：**业务应用本身可以工作在 HTTP 协议上**（不必写 gRPC 代码），servicefilter 经 grpc-gateway 类组件处理应用对外请求，在应用的 HTTP 端点与管道的 gRPC 形态之间相互转换。措辞：主句加"默认"（默认仅以 gRPC），例外句直陈 HTTP 应用模式，并注明 D1 的驱动外置/配置外置约束在该模式下同样成立（例外只改应用端协议，不改框架原则）。
- **速查表去除 sf 简写与"唯一协议"绝对化**：用户指出 gRPC 已非唯一（HTTP 应用模式成立）。1.2 三处：servicefilter 行删"(sf)"、释义改"应用层协议默认 gRPC，HTTP 应用经网关转换支持（1.1）"；APP 行同步软化为"默认普通 gRPC server（HTTP 应用经网关转换接入，1.1）"；2.1 拓扑段两处独立"sf"还原为 servicefilter（`sf.admin.v1`/`sf.ext.*`/路径 `/var/run/sf/` 属技术标识符不动）。
- **HTTP 例外措辞去库名**：用户要求不提 grpc-gateway（具体库/组件名），只说"经协议转换组件"相互转换。1.1 例外句与 1.2 速查表两行（"网关转换"→"转换组件"）同步。
- **2.1 拓扑删常识论证句**："唯一的物理约束是 UDS 不可跨主机（……同机外部目标仍可配置 UDS）"删除——读者已知常识，功能仅为"外部推荐 TCP"做论证、括号预防假想追问；推荐句以"全部 endpoint/address 均为配置项"收住即完整。
- **1.1 协议归一条目压缩**：约 160→110 字。消除三处重复——出站/入站分写"以 gRPC"合并为"对外访问与入站承接皆为 gRPC"；句尾"HTTP 模式下同样不集成驱动、配置外置"复读主句 D1 约束，删（配置外置本属下一条）；口号尾"专注于业务本身"删。信息元素保留完整：默认 gRPC、双向、原生协议转换归 sf、无驱动无端点（D1）、HTTP 模式互转。
- **"无非 gRPC 端点"改写**：用户询问该短语含义——否定套否定（"无"+"非 gRPC"）需两步解码，且其本意（无旁路）没有被说出来。改为直陈三连："不集成任何客户端驱动，除 servicefilter 承接的端点外不暴露任何其他服务入口，出入流量均无绕过 servicefilter 的旁路（D1）"。措辞用"承接的端点"而非"承接的 gRPC 端点"，保证 HTTP 模式下该句仍成立（无旁路是两种模式共同的保证）。
- **1.1 协议归一按"先入后出"重写**：用户仍感拗口且要求入站先于出站。结构改为五句四拍：主句（默认仅 gRPC）→"入站，……承接、转发给应用；出站，……发起、转换转发"对仗分述 → 无旁路收束（不集成驱动/不暴露 sf 之外的入口/两方向都无法绕过）→ HTTP 模式例外句（互转由转换组件完成）。默认模式描述由主句"默认"限定，HTTP 例外自洽。
- **2.1 节名改"总体结构"**：原标题"管道与总体图"以未定义词"管道"入题、且与呈现手段"总体图"并列不当；本节实义为总体图+管道构成+封闭盒+传输拓扑，统称总体结构。导语"servicefilter 进程的总体结构如下"与节名自然呼应；第 2 部分导语按内容列举（总体图、管道构成与传输拓扑）不改。
- **1.1 导语去三重奏**："出入流量"信息原在一段内出现三次（导语"负责管理应用的出入流量"、流量处理条"出入的业务请求"、协议归一条"入站/出站"详述），仅协议归一是实质内容。导语删"负责管理应用的出入流量"（"流量管理 sidecar"已含），流量处理条删"出入的"；方向与协议的陈述唯一落在协议归一条。
- **1.1 导语总起恢复（修正上一条）**：用户复议后定稿——"负责管理应用的出入流量"是段落的总起（纲），协议归一条的"入站/出站"是分述（目），总—分结构不构成重复；恢复导语。上一条唯一站得住的删除是流量处理条的"出入的"（该条主题为处理链与装配，方向词是顺嘴重复），维持删除。协议归一条不再承担介绍方向的职责，专注协议规则本身。
- **1.1 出入方向描述上移导语（三轮迭代定稿）**：入站/出站的流量图景移入导语总起（"入站，外部请求由它承接后转发给应用；出站，应用对外部组件……由它统一转发"），协议归一条瘦身为纯协议规则（应用侧默认仅 gRPC、转换归 sf、无驱动无入口无绕过、HTTP 模式互转）。纲完整（方向定义在总起），目纯粹（条目只讲协议）。导语避免"经管道处理"前置未定义词。
- **1.1 导语加 L4→L7 定位句**：用户要求在综述中点明类比——"这是从四层网络协议升级到七层服务协议的流量管理：不做对字节流透明的转发，而是理解服务协议语义（方法、消息头），按单个请求路由与处理"。位置在两个方向描述之后、能力清单之前；与后续设计自洽（app-id header 路由 2.2、请求级 mock 4.2、拦截器链皆为 L7 语义能力的展开）。
- **2.3 inner-inbound 段压缩为装配一句**：原文复述了 2.1 拓扑段的监听形态/端口/访问者类型（那是正式出处），并夹带排期句。定稿只留管道装配职责："按普通管道装配；入口监听形态见 2.1 传输拓扑约定；终结于本地 handler：Admin API 与管理面扩展注册"。具体端口值唯一落点 2.5 schema admin_lstn 行；"远程集群管理后置"删（6-4 承载远程方向，Q15 决议在附录归档）。
- **删"按普通管道装配"**：用户追问"哪个管道不普通"——该短语以 inner-outbound（唯一无 input、门面触发接链的管道）为参照做消极对比，读者需先找例外才能解"普通"；且 inner-inbound 的三段装配 2.1 表已列明。改为直陈两端："入口 admin_lstn（监听形态见 2.1）；终结于本地 handler"。inner-outbound 之特殊性仍由其自身段落正面说明。
- **2.3 inner-inbound 按"是什么→干啥→默认配置"三拍重写**：用户指定描写顺序。第一拍定位句（管理面管道，承载本机管理使用者与 servicefilter 之间的管理流量）；第二拍用途（承接 Admin API 与管理面扩展服务，经链终结于本地 handler、不涉及 output）；第三拍默认配置（admin_lstn 监听 TCP 环回 127.0.0.1:9606、v1 无认证故权限限本机、UDS 可另配）。此前两轮删掉的端口与默认形态信息按用户要求回归本段（叙述主体=这条管道的默认值；2.1 拓扑条侧重入口构成与物理约束，2.5 schema 侧重配置实例，三处值一致）。
- **全文去对话坐标系（整篇风格手术，用户诊断："像在逐条回答问题，而不是介绍这个东西"）**：① 正文 Qn/Dn/ai.md L n/6-x 编号引用全部清除（约 40 处）——标题去"（D2 细化）（D4 细化）（Q11）（Q1/Q15）"括注，行文去（D1）（D3）（Q6）（Q9）等，"L12 软保证"改直陈；决议编号只活在附录 A（A.1 导语改为"编号仅供阅读附录与决议记录时使用"）。② 辩驳/澄清句式改直陈：删"注意：""理由：""无豁免""准确边界""该原则有两级含义""与现实现一致""框架收益""设计阶段明确接受""唯一例外→例外""后续日志转储类导出遵循同一规则"等；设计理由本体（如 OTLP 自环论证）保留。③ 文档头由"两轮问答收敛产物"声明改为设计文档自述。④ 排期词再清："后置专用组件形式""持久化后置（6-5）""远程集群入口后置""对外镜像后置（6-9）""演进路径见 6-8"删，第 6 节条目改名词短语。⑤ 遗留 6-x 引用改为不指向编号（"对外开放须先实现认证方案"事实自足）。验证：正文 Q/D/Ln/ai.md/6-x 残留=0（L1/L2/L3 前端层级号为合法技术词，保留）。
- **1.1 导语出站清单删"注册中心"（语义修正）**：按设计，注册中心不是应用的访问目标——应用不做服务发现，注册宣告是经 servicefilter 的 nacos 通道（驱动契约 Register* 方法）由 servicefilter 代为完成，registry 落址在 servicefilter 侧。把它与 db/mq/其他服务并列会推出"应用可经 sf 查询注册中心"的误读。注册语义的正式位置在 2.2。
- **L4→L7 表述改为类比**："这是从四层网络协议升级到七层服务协议的流量管理"→"这类似于将四层网络管理升级为七层服务管理"。定位句是帮助理解的类比，不是对系统的 OSI 层级断言。
- **L4 对比句修正（netfilter 也做处理）**：原句"不做对字节流透明的转发"把 L4 漫画化——netfilter/LVS 同样过滤/NAT/调度。区分点改为**管理粒度与对象**："管理粒度不再是连接与报文（地址、端口、字节流），而是解析服务协议语义（方法、消息头）后的单个请求——路由、处理、短路都落在请求上"。"短路"即 mock 命中写回（4.2.2），L7 优势落到后文可验证的具体动作。
- **导语破折号改冒号**："出入流量——入站，…"→"出入流量：入站，…"。破折号使总起与分述的承接断裂；冒号标记"后文解释前文"，读来连贯。
- **全文破折号清扫（"流量——入站"同类问题排查）**：正文 24 处"——"逐条审定，约 20 处属误用——引出列举、同位解释、因果续写的位置应使用冒号/逗号/逗号（"仅有两个来源——"→"："、"取值相同——"→"："、"约定仍然存在——"→"："、"流程示例——"→"："、成对插入语"对外需求——…——"改括号、启动规则①③④的续写改逗号等）。合法保留四类：句尾收束补语（"单个请求——路由、处理、短路都落在请求上"、"送达外部目标——调试验证的始终是…"）、表格单元格紧凑连接（"**无 input**——由…门面触发"）、小节标题命名（"mock output（outputs 类实例）—— 目标级全量 mock"）、成对插入（5 节末括号行）。另消除两处冒号连用（nacos 注释第二冒号前改逗号、4.1 调试句列举改括号）。
- **L4/L7 对比句再修（"而是解析……后的单个请求"不通顺）**：原句定语套动宾（"解析服务协议语义后的单个请求"似指请求被解析所生），且"粒度不再是 A，而是 B"的 B 侧塞进三层意思。改为单一动词骨架："管理粒度从连接与报文（地址、端口、字节流）下沉到单个请求——方法、消息头等协议语义皆可解析，路由、处理、短路都落在请求上。"破折号回归本职（引出补述）。
- **类比句改用"连接路由→服务路由"**：用户提议以"从连接路由管理到服务路由管理"替代"四层网络管理→七层服务管理"。定稿："这类似于把流量管理从连接路由升级为服务路由：管理粒度从连接与报文……下沉到单个请求——……"。OSI 层级术语撤出正文，对比直接用管理对象说话。
- **修正上一条：连接路由→服务路由是替换解释句，不是替换四层/七层类比**。用户澄清后定稿：两个类比并列保留、互为对仗——"这类似于将四层网络管理升级为七层服务管理、将连接路由管理升级为服务路由管理：方法、消息头等协议语义皆可解析，路由、处理、短路都落在单个请求上。"原"管理粒度从连接与报文……下沉到单个请求"解释句删（其信息被"落在单个请求上"承接）。四层/七层与连接/服务两组措辞各管一个坐标（OSI 层级 / 管理对象），不互相替代。
- **删"单个请求"的"单个"**：用户质疑。该强调意在区分"按连接决策"（LVS 式），但"连接路由→服务路由"的对比已承担此信息，且"请求"本为一一个的，"落在请求上"天然即逐请求语义。定稿："……皆可解析，路由、处理、短路都落在请求上。"
- **删除类比后的解释句**：用户要求删"方法、消息头等协议语义皆可解析，路由、处理、短路都落在请求上"。删得合理——前文"承接请求/统一转发"已是请求级描述，后文能力清单（处理链、路由、mock 短路）就是这句的展开，类比一句到位即可，不需要紧跟技术 elaboration。导语最终形态：定位句＋出入两向＋一句类比＋"提供以下能力："。
- **1.1 运维管理条删"供本机"**：用户质疑。"本机"源于 v1 无认证+默认环回监听的组合，属当前默认部署形态而非能力边界（endpoint 完全可配，远程管理是后置方向）；能力清单该讲"能干什么"，可达范围由 2.1 拓扑段（"环回监听将管理权限限定于本机"）与 4.1.1 承载。定为"内置管理页面与管理接口，支持配置、状态、调试等管理操作（4.1）"。
- **SVG 走线微调（用户标注）**：① 左列两竖线交换 x 位——调试虚线 x240→256、egress→DB/MQ 实线 x256→240，消除原 (256,813) 处横竖交叉；② egress→tool_lstn_out 虚线改从下方进入（y570 横段收至 x1115 盒中线，上入底边），不再绕右侧 x1240。
- **SVG 走线再调（用户：④ 上方留白、两线从上面走）**：egress→tool_lstn_in 与 egress→tool_lstn_out 两条调试虚线改由 egress 盒顶边出射（x350 / x450），上至 y720 横走——通道落在 ③ 带盒底（696）与分隔线（744）之间的空白带，④ 带标题（780）上方无线横穿；tool_lstn_out 仍从底边进入。C 横段与 admin debug call 竖线有一次虚线交叉，接受。
- **SVG 走线（用户标注两轮收敛）**：① 蓝调试线（egress→tool_lstn_out）与红探测线全部上移至 ③/④ 分隔线上方的空白带（蓝 y712、红 y730），蓝线出口在红线左侧（x340 vs x392），④ 带标题上下无线横穿、④ 不再下移；tool_lstn_out 改从**右边缘**进入（x1240 竖直上行至 y524 左入），避开红色探测线；全图线交叉仅剩 1 处（蓝横段 × admin debug call 竖线，同色可接受）。② 左列 B 线（egress 左缘→x256→tool_lstn_in）用户确认"走线对了"，不动。
- **SVG：④ 带标题上移至分隔线正下方**（y795→761），红蓝走线保持分隔线上方（蓝 y712/红 y730）不变；"admin debug call" 标签下移（y750→787）避让长标题，仍贴竖线右侧。
- **SVG：红蓝横段移入 ④ 带内部**（用户指令，替代上一轮"分隔线上方"方案）：蓝 y778、红 y794，走在 ④ 标题（761）与盒顶（813）之间；"admin debug call" 标签移至竖线左侧（anchor=end）、两线之间；红标签移到红线下方。线交叉 2 处（蓝横段、红横段各穿 admin debug call 竖线一次）。
- **SVG 标签两处落位（用户标注）**："admin debug call" 移入 ③ 带、竖线右侧（1125,720）；"debug request: egress → …" 长标签从 ④/⑤ 交界上移进 ④ 带红线与盒顶之间（555,808），消除与 "invokes inner-outbound" 的文字重叠。
- **SVG 删除 "debug request: egress → …" 长标签（用户确认）**：位置误导（贴红线似注脚）且内容与他处重复——调试入口语义已由 ① 带标题（tool_lstn_in = admin debug entry, full inbound path）、② 带 input (debug) 盒、④ 带标题（incl. admin debug）与 admin debug call 标签分段承载，读线链条完整，无需总括句。
- **SVG：蓝调试线（egress→tool_lstn_out）改从 egress 右边缘出射**（用户指令）：路径 492,828 → x545 上行 → y778 横段 → x1240 → 右入 tool_lstn_out。egress 盒三边各走一线（左缘 B 线、右缘 C 线、顶边红探测线），彼此分离；新增 1 处交叉（x545 竖段穿红线 y794）。
- **修正上一条：撤销 C 线右缘出射改动（用户要求恢复）**：蓝调试线回到从 egress 顶边 x340 出射（顶边两线并出：蓝 x340、红 x392），x545 竖段与红线 y794 的交叉随之消除，全图交叉回到 2 处（蓝、红横段各穿 admin debug call 竖线一次）。
- **SVG：蓝 C 线竖段移出白框**（用户标注）：egress→tool_lstn_out 的右侧竖段 x1240→1265，走 servicefilter 容器（右缘 1250）与 Local APP（左缘 1290）之间的外部间隙，③ 带内部不再被调试线纵穿；y778 横段与红线 y794 同样以穿容器边框方式出入（与既有实线/红线穿框惯例一致）。
- **SVG 删除 "invokes inner-outbound" 标签（用户确认）**：指代不清（悬于 ④/⑤ 分隔线旁、离箭头本体远）且与 health_check 盒内 "via inner-outbound" 行重复；调用方向由红色虚线箭头（health_check 顶边→trigger 底边）自明。
- **SVG："readiness / health probe" 标签移位（用户箭头标注）**：从 ④ 带红线横段旁（1140,810）移到 health_check→trigger 红色箭头左侧（1105,896，anchor=end），占据先前删除的 "invokes inner-outbound" 位置——探测的发起方即 health_check 扩展，标签归到调用入口一处指代。
- **SVG 图例补 "traffic flow"（黑实线）条目**：全图线型使用审计——probe（红虚线，egress→APP 探测路径 + health_check→trigger 发起段）、debug loop（蓝虚线，admin debug call + egress→两个 tool listener）、out-of-band（灰点线，otlp→collector）均与图例匹配；唯一缺口是使用量最大的黑色实线（正常流量走向）无图例锚点。第二行图例改为 flow/probe/debug/oob 四项，整体重排右移至容器边缘内。
- **SVG 三处文字越界修复（用户标注）**：① 图例第二行整体左收（traffic flow 起 x720、间距压缩），"out-of-band" 不再压容器白边；② ② 带 final handler 盒加宽 170→190（x550-740），"service-2-output lookup" 入框，进出箭头端点同步（734→744、560→550）；③ trigger 盒加宽 190→220（x1005-1225），"via in-process SDK facade" 入框，左侧出箭改起 x1005；health_check→trigger 红箭端点 862→877（原箭头戳入盒内，现止于盒底缘外）。
- **SVG 右对齐两处（用户标注）**：图例第二行整体右移 32px，"out-of-band" 尾端与第一行 "output" 右缘对齐（~x1231）；"admin debug call" 改 anchor=end 于 x1240——仍在竖线 x1115 右侧、③ 带内，尾部距白框 10px，不再被裁切。
- **SVG 图例二次右对齐修正**：上轮按估算宽度右移仍致 "out-of-band" 压白边（字体实际渲染宽于估算）。改为 anchor=end 钉死尾端 x1230（与第一行 output 右缘对齐），线样与其余三项按安全间距左排，右缘不再依赖字宽估算。

### 2026-10-19（全文自洽审计与修正）

- **全文逻辑自洽审计（ai.md L86-87 指令）**：通读正文+附录出具两级问题清单（逻辑矛盾 6 项、首读障碍 6 项），逐条裁决后全部修复。硬伤：① 2.3 删除"总体图中 inner-outbound 的 cache/db 输出件"句——现行图 ④ 带与 schema 均只有 egress 通用通道，属旧版图例残留；② 2.1 final handler 定义句原将 outbound 的查表行为泛化到"每条业务管道"，与 2.1 表及 2.4 AppForwarder 形态矛盾，改为 outbound 查表 / inbound 恒路由 grpc_client/default 分述；③ 扩展名统一 otel→otlp（2.2 规则 5、4.2 观测、M4-12 三处，与速查表及 schema 键名对齐）；④ mock 存储口径修正——"均为内存态重启后失效"与 4.2.1"静态规则由配置提供"矛盾，改为 admin 下发生效期内存态、配置静态规则随 Reload 恢复；⑤ 附录 A.1（现行摘要，非归档豁免）：D1"仅使用 gRPC"→"默认仅以 gRPC 交流，HTTP 应用模式经转换组件支持"，D4"五管道"→"四条流量管道 + admin 占位节"，两处展开指针改号（2.3→1.1、2.4→2.5）；⑥ 2.3 Invoke targetRef 指称面定准：由"outputs 定义中的组件 id"改为"装配于 inner_outbound 的 output 实例 id"（与装配-校验体系一致）。首读障碍修复：3.3 补探测缺省语义（优先 health Check，未实现则以 gRPC 连接层握手为通过判据）；3.4 "唯一不确定因素"句展开（宣告时刻对外能力已就位，未启动的 active 组件与外部流量承接无关）；2.3 Host().Outbound() 补（4.1.1）指针、remote_config 补（配置远程来源，2.5）指针、删"与 admin 的对外需求"冗余并列（admin 本体在 inner-inbound 内）；2.4 代码块补 `Component` 公共观察面接口（Error() <-chan error），此前导语句引用无出处。
- **SVG 补不透明白底**：用户指出暗色页面下部分文字不可见——SVG 画布无背景矩形，透明区域露出暗底，标题（#222）等深色文字消失。在 defs 后铺满 viewBox（1560×1010）白色 rect 作首层背景；图内配色本按浅底设计，白底恢复后全部元素可读。
- **SVG 删 "loopback" 箭头标签（用户确认）**：挂在 Browser→admin_lstn 箭头上方、单词语义不明（协议？地址？步骤？），且环回默认值已由文档 2.1/2.3 承载、③ 带标题已有 admin entry——删除，箭头不另标注。
- **SVG otlp 框删 "(exception)"（用户确认）**：该词指"对外访问一律经 ④ 统一出口"这条总规矩的例外，但规矩写在三个带之外的 ④ 标题里，脱离上下文指代不明；且框内 "out-of-band" 一词加灰点线已完整表达"不走统一出口"，属重复信息。删除后余两行垂直居中（948/966）。
- **SVG Local APP 盒加宽（用户标注"括号没了"）**：括号并未丢失——"(zero control-plane integration)" 行渲染宽几乎等于盒宽 230，两侧括号贴边框线被视觉吃掉。盒加宽 230→252（右缘 1542，距 viewBox 边缘 18px），三行文字中线 x1405→1416；全部连线接左缘与底缘，不受影响。
- **1.1 HTTP 模式句去未定义词"管道"**：用户指出"管道内 gRPC 报文"拿 1.2 才收录、2.1 才展开的概念解释当前语句（以内部注释内部）。改为"应用的 HTTP 报文与 servicefilter 内的 gRPC 报文之间的互转，由协议转换组件完成"——限定词换成开篇即确立的主体名，"servicefilter 的"随限定语转移省略。全文扫描确认"管道"首现于速查表定义行，无其他先于定义的用例。
- **1.1 "两个方向都无法绕过它"改写**：用户不认可该说法（"绕过"是假设读者先想规避再予否定的辩护视角）。改直陈收束："应用不集成客户端驱动，也不暴露 servicefilter 之外的服务入口，出入流量皆经由它。"2.1 拓扑段"外部流量在物理上无法绕过 servicefilter"保留——该处"无法绕过"是 UDS-only 监听推出的物理事实陈述，非同一句式问题。
- **就绪探测目标改服务名（用户裁决："经 outbound 出，此处仅定义服务名即可"）**：health_check.app 的 `endpoint: unix:///var/run/sf/app.sock` 与 `grpc_client/default` 的 address 是同一地址的双份配置。定稿：探测经 ④ 统一出口出发，目标仅以 app-id 标识（`app: { service: hello-world, … }`），连接地址由查表路由命中的 output 实例（default）持有，组件不重复配置。级联落点：① 2.1/2.5 两处 schema 及注释；② service-2-output 恢复 `hello-world: default` 条目（原"不配置避免自环"注释作废——自环担忧针对 default-output 兜底句仍成立，显式条目语义是"对本机应用调用的正常一跳"，且为探测的目的地）；③ inner_outbound 装配 outputs 补 default（[egress, default]）；④ 校验规则 4 从"引用实例须出现在 service.outbound.outputs"放宽为"在 outputs 定义区定义即可"（定义区 output 全部先于监听 Start，查表命中即可用；原规则对跨管道共用的 default 过严），outbound.outputs 行注释同步；⑤ 2.1 拓扑段"两者的 endpoint 均配置为 APP 监听地址"句改写；⑥ 3.3 探测句改引 `health_check.app.service`。与 2.2 规则 4 自洽：探测是另一次调用，health_check 作为调用方注入目标 app-id。
- **health_check 字段 self_path 更名 path（用户裁决）**：字段已在 health_check 节内，"self" 前缀与节名语义重复。2.1/2.5 两处 schema 同步，全文无其他 self_path 引用。
- **2.1 admin 拓扑条去细节（用户指定删除四处）**：删 `（sf.admin.v1.*）`、"要求 TCP，浏览器不具备 UDS 能力"、"脚本、命令行工具均属普通 gRPC 客户端；可另配本机 UDS 实例，与 TCP 入口共享同一服务集"、"v1 admin 无认证，环回监听将管理权限限定于本机；对外开放须先实现认证方案"。本条只留管道级事实（唯一管理入口、构成、两种访问方式、endpoint 由配置决定+默认形态）；被删信息正式出处均在别处——服务命名空间与本体见 4.1，入口形态（TCP 环回/UDS 另配共享服务集）见 2.3 与 4.1.1，认证约束见 2.3/2.5 注释/4.1.1，无事实丢失。
- **2.1 admin 条尾句措辞（用户定稿）**："endpoint 完全由配置决定，默认形态为"→"endpoint 由配置决定，默认地址为"——去冗余强化词"完全"，"形态"换实指"地址"。
- **2.2 两标识段删关联推论句（用户指定）**：删"二者仅在'被调方收到 inbound 请求'一点上取值相同：因全链路透传……"与"请求头中不存在调用方身份，'谁在调用我'经 W3C traceparent 与两端 servicefilter 的本地日志关联回答（规则 5）"两句。段内只留两标识的定义句；被删内容无信息丢失——"被调方观察到自身 id"由规则 4（全链路透传）承载，traceparent 用途由规则 5 承载，源身份不设 header 的决策在 A.1 D3 与本段"发起方身份由配置恒定"的表达中仍在。
- **新增 header 传播图（2.2 嵌入，ai.md L108-110 三 header 模型的图示）**：新文件 images/servicefilter-headers.svg——一次 A→B 调用横向展开三跳：应用 A→A 端 sf 仅带 `servicefilter-app-id: B`；sf↔sf 跳 A 端注入 `caller-app-id`（值=宿主 app.id）随请求透传；B 端 sf→应用 B 补写 `callee-app-id`（值=本机 app.id），app-id 止步于 sf 边界。图下三行编号读图注。图示采用推荐裁决（caller 发起方注入 / callee 目标方补写 / app-id 不进应用）；正文对应改动（速查表、2.2 规则 3/4、A.1 D2/D3 等 11 处）待四个裁决点确认后批量执行，"系统中有两个标识"定义句与图的"三头"张力届时一并消除。
- **header 图 ②→③ 关系标全（用户两次标注）**：初版仅画 app-id→callee 的"同一值"弧；用户指出两跳间 caller-app-id 也是同 key 同值（透传）。弧注改为完整陈述"caller 同 key 同值透传；app-id 换名为 callee（同值）"，弧从 ② 标签组右缘指向 ③ 标签组左缘（组对组，覆盖两个 header 的关系）。
- **header 图三次收敛：app-id 为本机即止头（用户裁决）**：app-id 仅存在于"应用 A → A 端 sf"一跳（A 端 final handler 查表路由完即止），不再随 ② 跳跨机透传；callee-app-id 由 B 端 sf 以本机 app.id 自填（此前"从上一跳 app-id 换名继承"的表述作废——值本就同源，无需继承）。图：② 跳标签删 app-id 行只剩 caller；弧注简化为"caller 原样透传"；读图注三行改写。对正文批量修改的增量影响：规则 3"inbound 校验 app-id 存在"对象消失（B 端收到的是 caller，裸客户端直连时两者皆无），规则 4"被调方 inbound 观察到的值即其自身 id"改由 callee 承载且恒真。
- **header 图四次收敛：callee 改 A 端注入（用户指定）**：② 跳补上 callee-app-id: B——A 端 sf 同时注入 caller（=宿主 app.id）与 callee（=本次路由的目标 id，即 ① 跳 app-id 的值），②③ 两跳头集合完全相同，B 端转为原样透传（可校验 callee = 本机 app.id），"B 端自填"表述作废。弧注改"caller / callee 原样透传"。最终模型：app-id 单跳即止，caller/callee 自 A 端注入后全程随行。
- **header 图去读图注与透传弧（用户红框指定"去掉"）**：底部三行 ①②③ 读图注与 "caller / callee 原样透传" 虚线弧全部删除——每跳箭头上方已直接标注该跳的 header 全集，"③ 与 ② 同集合"视觉可比对得出，透传与注入动作属正文（2.2 规则）承载，图不重复。连带清理：viewBox 420→300 压缩底部空白，失去引用者的 hdot marker 与 .note 样式删除。
- **header 图全文案英文化（用户指令）**：与总体图语言统一。标题→"Header Propagation: an A → B Call, Two Hops, Three Headers"；应用 A/B→App A/B；servicefilter（A/B 端）→servicefilter (A/B side)；outbound/inbound 链→chain；"查 service-2-output"→"lookup service-2-output"。header 标签与 final handler 行原本即英文，未动。
- **header 图标题去副句（用户红框"去掉"）**："Header Propagation: an A → B Call, Two Hops, Three Headers" 截去冒号后副句，只留 "Header Propagation"——跳数/头数是图本体直接呈现的事实，不必在标题预告。
- **三 header 模型整理入正文（用户指令，兑现"待批量执行"承诺）**：图示模型（app-id 本机即止 + caller/callee A 端注入全程随行）落为正文口径，7 处改动——① 1.2 速查表：app.id 行改"caller/callee 值来源"，servicefilter-app-id 行加"仅一跳"限定，新增 caller/callee 两行；② 2.2 节标题 "`servicefilter-app-id` 路由语义"→"Header 体系与路由语义"，定义段改"系统中有三个标识"；③ 规则五条重排：规则 2 补 final handler 注入动作（caller=本机 app.id、callee=路由目标 id），原规则 4"全链路透传"改为规则 3"跨机随行"（caller/callee 透传、app-id 止步发起方边界、nacos 重建连保留 metadata、派生访问按规则 1 注入），原规则 3 inbound 改规则 4（校验 callee=本机 app.id，不符即拒；裸客户端直连两者皆缺、校验不适用——"可选一致性 interceptor"作废）；④ 流程示例插两步（注入 hop、对端校验+原样交付），重编号 1-6；⑤ 2.1 final handler 段补注入/交付分工；⑥ A.1：D2 删"inbound 上恰等于本机 app.id"（旧透传模型残留）改"一跳即止+caller/callee 承载跨机身份"，D3 删"**不设置源身份 header**"（已被模型推翻）改"恒定身份仍按请求随行携带"；⑦ M1-4 补实现项（final handler 注入与 callee 校验，现实现仅有 app-id 透传）。与 Dapr 现行机制同构（dapr-app-id 本机即止为 v1.16 修复项 #8495，caller/callee 为官方自动头），无 namespace 为有意省略（app-id 全局唯一平铺域）。
- **2.2 规则重组（用户指令"重新组织下这里"）**：五条改六条，每条只讲一件事并按一次调用时间线排序——①注入（应用侧，补"应用只需要声明目标"点题）②路由与身份注入（outbound）③随行（传输）④校验与交付（inbound，补"经链后原样交付应用"，与裸客户端缺省情形同条）⑤适用范围与派生访问（DB/MQ 无语义、派生访问按规则 1 注入，自原规则 3 拆出）⑥traceparent。每条加"环节（主体）"引导词。删去"（output 转发保留原 metadata，含 nacos 通道解析地址后重新建连）"——旧透传模型时代针对换连接丢 metadata 的实现防呆，对象已变且层级错位，"随行"语义自含（用户上一轮已质疑）。编号引用同步：流程示例步骤 4"规则 3、4"→"规则 4"；M1-4"规则 2/4"新编号下恰指向注入与校验，无需改动。
- **删除 inbound callee 一致性校验（用户裁决"没这个校验"）**：规则 4"校验与交付"改"交付"——inbound 对 caller/callee 不做任何校验，经链后原样交付；裸 gRPC 客户端直连时无任何 servicefilter header，应用侧不依赖之即可正常处理。级联：流程示例步骤 4 删校验句、M1-4 实现项删"inbound callee 校验"（仅剩 final handler 注入，指针改"规则 2"）。header 体系至此只保留两处硬动作：outbound 缺 app-id 即拒（规则 2）、inbound 零校验纯交付；callee 退化为纯信息头（供应用侧日志/业务归因），与 Dapr 行为一致（dapr 亦不强制校验 callee）。
- **traceparent 移出 header 规则列表（用户指出"和上面的事没关系"）**：规则六条改五条，traceparent 原规则 6 摘出，成为 2.2 内"**链路追踪**"加粗小段，与"注册中心语义/路由配置/流程示例"并列——规则列表恢复单一主题（三个 servicefilter header 的生命周期），并补"不属于上述 servicefilter header 体系"边界句。编号引用核查：流程示例引用规则 1/2/4、M1-4 引用规则 2，均不受影响。
- **链路追踪段删"不属于上述体系"边界句（用户："不属于放这里干啥"）**：单独立段这一结构事实本身已表达归属区分，句内再声明属重复；上轮添加属过度说明。
- **链路追踪内容迁出 2.2，新建 4.3 otlp（用户确认落点方案）**：2.2 原"**链路追踪**"段删除（traceparent 与 header 体系、路由均无关，属滞留孤儿）；otlp extension 此前无正式介绍位置（仅 2.3 例外规则、速查表、M4-12 顺带提及），新建"**4.3 otlp：观测导出**"三条承载——职责（traceparent 生成与续传 + logs/traces/metrics 直连导出，配置指针 2.5）、带外通道（2.3 例外的自环论证收正式出处，原散落 2.3）、消费方（mock 命中、日志指标，4.2.2 trace-id 匹配的来源有了归属）。第 4 章标题"管理与测试"容纳观测扩展的越界由 M4"观测与策略"里程碑呼应，不再另组。M4-12 补"职责见 4.3"指针。注册中心语义段经审读留 2.2——它讲 service-output 值的通道语义，属"路由语义"本体。
- **修正上条**：4.3 带外通道条初稿重述了自环论证——该论证的正式出处一直在 2.3，已改回单指针（"唯一适用对象，论证见彼处"），非"收编"。
- **2.2 删"注册中心语义"段（用户裁决：非 servicefilter 框架之事）**：nacos 通道承担的双流、键精确匹配约束、default-output 建议属具体驱动组件的契约与用法，非框架路由语义。级联：① 流程示例原步骤 6（order-service 经通道转发演示）同域删除，示例收为五步；② 保命迁移——"应用不做服务发现、由通道完成发现与转发"是框架边界事实，一句话并入"**路由配置**"段（通道型 output 值的通用表达，不点 nacos 名）；③ 三份 schema 注释同步瘦身：2.1 实例"（发现转发 + 自我注册）"删、2.5 实例 nacos/registry 双流注释与 order-service 精确匹配注释收为单句，"2.2 注册中心语义"指针删。3.4 宣告段（经 nacos 通道转发）保留——其主题是宣告时机框架不干预，通道仅作既定事实出现。
- **路由配置段边界句修正（用户："servicefilter 负责实例的选择与执行"）**：上轮保命句把"不参与"划给了 servicefilter 路由层，画错主体——通道拿回实例列表后的**实例选择与执行正是 servicefilter（通道 output）的职责**，被免除方只有应用。改为"由通道获取实例列表——servicefilter 负责实例的选择与执行，应用全程不做服务发现"。
- **流程示例补通道型目标的"选择实例、执行转发"（用户指令）**：上轮删步骤 6 时把该事实一并删了，现恢复为分支条件步骤 6——通道取回实例列表后，servicefilter 负责选择实例、执行转发，应用侧无感知（指针"路由配置"段）。初插曾打断主线（echo 调用中途冒出 order-service），调整为步骤 4 归位主线、分支两条（5 缺头/兜底、6 通道型）并列收尾，六步结构恢复。
- **消除"通道型 output"框架二分（用户裁决：servicefilter 不知道哪些是通道型，所有 output 都自行选择实例、执行实例）**：前两轮为保"应用不做服务发现"事实造出"直达 output vs 通道型 output"二分，属把 nacos 组件实现细节抬进框架契约——框架视角映射值统一为 output 实例，目标实例的选择与请求执行是每个 output 的内部事务（地址固定或经注册中心获取，框架不区分）。修正：① 路由配置段改一般化表述；② 流程示例步骤 6"通道型分支"删除（该事实已被路由配置段普遍承载，不再是分支特例），收为五步。schema 中"nacos 通道"字样保留——指该组件自身，非框架分类。
