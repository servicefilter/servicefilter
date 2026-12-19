# ServiceFilter 设计疑问清单

> 配套 [analysis.md](./analysis.md)。状态图例：✅ 已由架构图解决 / ◐ 部分解决 / ⏳ 仍待确认。
> 每题附拟定默认方案（⭐），若无异议可直接按默认方案执行。

## Q1. inner-inbound 的对端到底是谁？ —— ◐ 基本收窄（倾向 C）

ai.md 原文"servicefilter **中的访问**走 inner-inbound"存在歧义，可能指：

- A. 业务应用 → servicefilter 的控制面流量（注册、就绪通知、心跳）；
- B. servicefilter 集群多实例之间的内部互访；
- C. admin（本机进程/浏览器）→ servicefilter 的管理流量；
- D. 以上全部。

⭐ 默认：D（A+C 为主体，B 暂不设计，单实例部署）。

**图解更新**：servicefilter.svg 中只有 `web admin → inner-inbound` 箭头，**没有** APP → inner-inbound；实例间流量在 env 图中由独立的 inner servicefilter 网关角色承担，不是管道。故收敛为：**对端 = admin/本地工具（C）**。残留问题：代理模式的"应用就绪通知"走哪个入口，图未画 → 归入 Q2。

## Q2. 代理模式的"通知"机制是什么形式？ —— ◐ 半解（A 方向确认，通道待定）

- A. 业务应用启动完成后主动调用 servicefilter 接口（需约定注册/就绪 API，走 UDS）；
- B. servicefilter 通过 health_check 主动探测应用端口，探测成功后按顺序号放行；
- C. A+B 都支持，配置二选一。

**ai.md 修订解答**："待业务应用启动完成后**通知** servicefilter" → 确认应用主动通知（A）。通道仍未写明；结合代码意图：inner-inbound 尚未实现，而 inbound/outbound 是数据面（混入控制消息会破坏路由），控制通知走 **inner-inbound（UDS）** 是唯一自洽选择，待确认。

⭐ 更新默认：A，通知 API 暴露在 inner-inbound 的 UDS 上；health_check 降为独立的自身健康上报（Q9），不承担就绪探测。

## Q3. "监听顺序值"配置在哪里、语义是什么？ —— ◐ 基本解决（全局序号）

初步理解：每个 inbound input 携带 `order` 字段，servicefilter 收到应用就绪通知后按 order 从小到大依次启动监听（例：确保晚于注册中心心跳完成）。顺序号是全局一套还是 inbound/outbound 各自一套？

**ai.md 修订解答**：新增"批量执行**启动**"与约束"**定时任务的 input、对外监听的 input 都需要在对外发送启动完成前完成启动**"。解读：
- 顺序值配在各 listener input 上，同序号为一**批**，批次间串行启动；
- 约束是跨管道的（inbound input 必须先于"对外发送启动完成"，即 outbound 放行注册中心流量之前），故顺序号是**全局一套**，不是每管道独立；
- "对外发送启动完成"= 应用经 outbound 向注册中心宣告可用，servicefilter 在其之前确保自身接收面就绪。

待确认残留："应用就绪通知"本身是否要求 order=0（最先到达）；网关模式下 order 是否失效（ai.md："无须关心应用状态值，开启即处理请求"→ 失效，批量顺序仅代理模式使用）。

⭐ 更新默认：全局 order 序列，同值批量并发启动，小者先；未配置 order 的 input 视为 +∞（最后启动）；网关模式忽略 order。

## Q4. 配置文件格式最终采用哪种？ —— ✅ 已解：Collector 引用风格，service 直挂管道

当前实现（组件内联进 pipeline）与 ai.md 示例（Collector 风格：全局定义组件 + pipeline 按 id 引用）不一致。Collector 风格支持组件复用与多 pipeline 组装，改造成本主要在 config schema 与 builder。

**ai.md 修订解答**：用户主动将示例从 `service.pipelines.<name>` 改为 `service.<name>` 直挂，并保留全局 `inputs/interceptors/outputs/extensions` 定义区 → 确认采用引用风格；重构方向：
- `service.inbound/outbound/inner_inbound/inner_outbound/admin` 五节直挂；
- **inner_inbound 只有 inputs+interceptors（无 outputs，终结于本地 handler）；inner_outbound 只有 interceptors+outputs（无 inputs，由内部模块发起）；admin 为空节（内置，不由配置装配）**；
- 当前 config.yaml 内联式与 `xds:` 段届时作废重写。

## Q5. outbound 的路由依据？ —— ✅ 已答：维持 servicefilter-app-id 匹配，db/mq 同样注册为 app-id

当前 `service-2-output` 用发起方 app-id 路由，但数据库/消息等非 RPC 出口的目标并非 app-id。路由键建议升级为 `(目标服务名 | full-method 前缀 | 协议类型) → output`，app-id 只作为 metadata 透传。

**图解更新**：outbound 出口明确区分 service/db/mq，mock 框标注 `service/db/...` → 路由必须按目标类型/service 维度，router 方案成立；具体匹配规则仍待定。

⭐ 答：servicefilter-app-id 根据这个匹配服务名称,db mq 都有 appid

**采纳**：维持现有 `service-2-output` 机制（header 值 → output，兼容 default-output 兑底），不另设 full-method router。→ 该回答隐含的 header 语义（目标资源 vs 发起应用）需确认，见新增 **Q13**。

## Q6. admin web 与后端的通信方式？ —— ⏳ 未解（图仅确认 web admin 经 inner-inbound 接入，协议未画）

- A. 内嵌静态前端 + grpc-web/connect-rpc 调 admin 后端；
- B. 内嵌静态前端 + REST/JSON 网关；
- C. 只给 gRPC 接口，web 后期再做。

⭐ 默认：A（connect-rpc 对 gRPC/proto 生态最顺滑），admin 默认仅监听本机。

## Q7. trace 数据 mock 的存储与规则来源？ —— ✅ 已答：admin 下发内存态，四元组匹配

Mock 数据放：A. 配置文件；B. admin 动态下发（内存态，重启失效）；C. 云端对象存储按 trace-id 拉取。匹配维度：仅 trace-id，还是 trace-id + method？

**图解更新**：mock 是 outbound interceptor 链末端的内建组件（`mock service/db/...`），非可选外部服务 → 挂载点解决。规则来源/存储仍未画；结合 inner-outbound 自带 db/cache，"admin 下发 + 落 inner-outbound db/cache 持久化"是顺势方案。

**采纳（含用户修订）**：B 为主（admin 下发、内存存储），规则匹配键 = `(trace-id, servicefilter-app-id, full-method, md5(req)) → 响应字节流`，挂在 outbound interceptor 链；md5 直接对 ByteCodec 透传的请求字节计算，无需 proto 解析。

## Q8. `remote_config` 与 `xds` 的关系？ —— ◐ 基本解决：xds 暂不在设计内

config.yaml 有 `xds:` 段，ai.md 有 `remote_config:` 段。二者是同一件事（xds 是 remote_config 的协议），还是两个独立来源？"云端拉取 或 本地配置二选一"——云端配置是否需要校验失败回退本地兑底？

**ai.md 修订解答**：本轮修订完整重写了 yaml 示例，其中仍只有 `remote_config`、未纳入 xds → 判定 xds 段是 config.yaml 的残留，暂不在设计中，应删除。"云端/本地二选一"已明确。

⭐ 更新默认：仅 `remote_config.address` 一个来源，拉取失败启动即报错退出，不做静默回退；config.yaml 删除 `xds:`。

## Q9. 健康检查"主动检查应用"失败后的状态机？ —— ✅ 已答

检查对象是应用的哪个地址（inbound 转发目标？独立 health 端口？）；连续失败 N 次后：停止接收 inbound？摘除 outbound 路由？仅上报？

⭐ 答： 通过extensions.health_check 主动检查 通过 admin 暴露状态，不自动断流，动作留给后续策略扩展。

**采纳**：health_check 为 extension，主动探测 + 状态仅经 admin 暴露，不干预流量；具体探测地址/路径/频率由 extension 配置提供。

## Q10. 一个 servicefilter 实例服务几个应用？ —— ✅ 已解：sidecar 单应用

sidecar 模型（1 实例 : 1 应用进程，app.id 唯一）还是共享模型（多应用注册进同一实例）？这决定 inner-inbound 注册协议是否允许多 app 并存，以及 `servicefilter-app-id` 由谁注入（应用 SDK or servicefilter 按连接来源推断）。

**图解更新**：env 图中每个 Pod = 1 service + 1 servicefilter 共置 → sidecar 单应用确认；集群间多对多由 gateway/inner servicefilter 承担。`servicefilter-app-id` 由应用侧注入（现有行为）。

⭐ 默认：sidecar 单应用，但协议预留 app 字段以便未来扩展；`servicefilter-app-id` 由业务应用侧注入 metadata（现有行为）。

## Q11. 组件接口是否需要版本化？ —— ⏳ 未解（图未涉及）

registry 的 `Create*(name, version, ...)` 已预留 version 参数但被注释。`pkg/` 面向外部扩展，接口一旦发布即难改。是否现在定稿 v1 接口（含 Init/Close 生命周期、错误上报回调），还是继续快速迭代不承诺兼容？

⭐ 默认：本轮重构时定稿 v1 接口（补齐生命周期：Init → Start → Close，去掉全局变量依赖），暂不做多版本查找。

## 图带来的新增设计事实（无需提问，已写入 analysis.md 第四节）

1. inbound/outbound 均为 **biz/lstn + tool/lstn 双监听**（业务面/调试面入口分离）；
2. admin 调试模型 = 直接操控各管道的 interceptor 与 tool/lstn，非合成请求注入；
3. **interceptor 运行期对外依赖也走 inner-outbound**；inner-outbound 自带 db/cache 输出件；
4. 部署三角色：proxy sidecar / gateway servicefilter / inner servicefilter（集群间）。

---

# 第二轮问题（2026-09-27 回答后新增）—— ✅ 全部关闭，已定稿 [design.md](./design.md)

> Q5/Q7/Q9 已采纳。以下由回答派生或尚未拍板，答完即定稿设计文档。

## Q12. db/mq 等非 gRPC 出口流量如何进入 outbound？ —— ✅ 已答（重大架构决策）

Q5 确定"db、mq 都有 app-id"，但 servicefilter 的 outbound 入口是 gRPC server（识别 metadata 里的 app-id），而 mysql/redis/kafka 客户端流量本身不是 gRPC。入口形态：

- A. 业务侧通过 SDK/驱动插件把 db/mq 调用转为对 servicefilter 的 gRPC 请求，并注入目标资源 app-id；
- B. servicefilter 新增 **tcp-proxy 型 input**：按本地端口→app-id 静态映射透传字节，不解析协议（需每个 db 实例占一个本地端口）；
- C. 两者都要：gRPC 类目标走 A，非 gRPC 协议走 B。

答: servicefilter 的使命是将所有驱动都从业务应用中挪出来,放到本系统中,业务应用只有grpc协议.

**采纳**：驱动全部外置为 output 组件，无 tcp-proxy 路线；代理型 output 透传原 method，驱动型 output 自带 proto 契约（design.md §4/§12）。

## Q13. servicefilter-app-id 的精确语义确认 —— ✅ 已解（示例代码得出）

Q5 回答意味着 outbound 请求的 app-id = **目标资源标识**（service/db/mq 名），而非发起应用；sidecar 单应用下发起方身份可由配置 `app.id` 得出，无需额外 header。但仍需确认 **inbound 方向**的 app-id 含义：

- A. 由调用方（或其 servicefilter/网关）注入，值 = 调用方应用 id，本地 servicefilter 仅用于日志/鉴权/mock 归因，不参与路由（目标就是本机唯一应用）；
- B. v1 对 inbound 的 app-id 语义不作约定，透传即可。

⭐ 看下 [text](../examples/helloworld/client/main.go) 这个实例 应该有答案

**示例解答**：client 注入 app-id="hello-world" 连 :50052（outbound），值 = config.yaml `service-output` 的目标键；metadata 全链路透传到被调方 inbound，恰等于其自身 `app.id`。即 **app-id = 目标标识，双向统一**；发起方身份由 sidecar 配置 `app.id` 得出，无需新 header。已写入 design.md §3。

## Q14. 就绪通知的通道与超时策略（Q2 残留确认） —— ✅ 默认方案接受（未修改）

1. 通道是否确认 = **inner-inbound 的 UDS gRPC API**（如 `AppControl/NotifyReady(app_id, instance_id)`）？
2. servicefilter 启动后等待通知的时限？超时行为：
   - A. 永久保持 Starting + 告警，不启动 input 批次（与 Q9 "不断流"立场一致）；
   - B. 超时后按 order 强制启动全部 input（降级启动）。

⭐ 默认：1 确认；2 取 A，超时阈值可配置（默认 0=永久等待），仅告警。

## Q15. admin 对集群的 gRPC 暴露形态 —— ✅ 已答：inner-inbound 按普通管道装配 input 实例

ai.md L7："admin 提供 grcp 接口供集群服务器调用，同时提供 web 供本地访问"。env 图中 gateway/inner servicefilter 属集群部署。需确认：

1. "集群服务器"指谁？（中心管控台？其他 servicefilter 实例？同 Pod 工具？）
2. 远程管理是否需要 TCP 监听 + 认证？还是 v1 仅本机 UDS（web/工具），远程能力后置？

⭐ 默认：v1 inner-inbound 使用input实例,配置哪个实例用哪个 无须关心；远程 gRPC 管理接口后置，认证走 inner-inbound 的 interceptor 链扩展。

**采纳**：inner-inbound 不特制，按普通管道装配；v1 默认 UDS，TCP 可配置放开；远程管理后置（design.md §7/§8）。

## Q16. biz/lstn 与 tool/lstn 在配置中的表达方式 —— ✅ 默认方案接受（未修改）

图中每管道双监听，v1 组件模型可不加新字段：**管道 inputs 引用多个 input 组件即天然表达**（业务 listener 与调试 listener 各是一个 grpc_server 实例，指向不同 endpoint）；admin 调试接口通过组件 id 引用定位，不引入 `role: biz|tool` 专用 schema。

⭐ 默认：上述方式，若有异议可要求显式 role 字段。

## 待确认的遗留项（若无异议即按默认执行，将直接写入设计文档）

- **Q2 通道**：inner-inbound UDS（已并入 Q14-1）；
- **Q3 order 配置位置**：全局序号，写在管道 inputs 引用条目上（如 `- {ref: grpc_server, order: 10}`），同值批量并发；
- **Q6 web↔后端协议**：connect-rpc，admin 仅监听本机（v1 靠 UDS/TCP localhost）；
- **Q11 接口版本**：本轮定稿 v1（Init → Start → Close 生命周期，去全局变量），不做多版本查找。
