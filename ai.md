servicefilter 管理应用的出入流量.

servicefilter 采用grpc作为通信协议,建议应用使用 uds 与 servicefilter 进行通信. 
servicefilter 由五个重要部分: admin inbound outbound inner-outbound inner-inbound
servicefilter 通过 inbound 管理应用的入口流量, 包括其他服务请求、定时任务触发、消息监听等.
servicefilter 通过 outbound 管理应用的出口流量, 包括请求其他服务、数据库访问、发送消息等.支持基于trace的数据 mock.
servicefilter 通过 admin 管理自身,包括加载刷新配置、inbound和outbound 的 interceptor、listen 等的管理. admin 提供grcp接口供集群服务器调用,同时提供web供本地访问. admin 可调试inbound 及 outbound. admin 具备可扩展的前端接口与后端接口,用于增加组件的管理页面及后端.
servicefilter 中的访问走 inner-inbound 用来处理连接及扩展
servicefilter 中访问外部即 inbound outbound admin inner-inbound 访问外部走 inner-outbound

servicefilter 有网关模式与代理模式
代理模式: servicefilter 启动后维护一个业务应用状态,待业务应用启动完成后通知servicefilter, servicefilter 根据配置的监听顺序值按照顺序号批量执行启动,例如确保在发送给注册中心前允许inbound接收数据,定时任务的input, 对外监听的input 都需要在对外发送启动完成前完成启动.
网关模式: 外部网关和内部网关,无须关心应用状态值,开启即处理请求.

配置参数: 使用 -c 读取配置文件
配置文件选择:
指定云端拉去配置文件 或者 使用本地当前的这个配置文件,二者只能其一

配置文件内容
健康检查 自身提供健康检查的路径、是否主动检查应用健康及检查路径频率
otel 日志、链路、指标的暴露方式
app 自身信息,包括 id 实例id 一些tag

配置方式参考 opentelemetry-collecotr https://opentelemetry.io/docs/collector/configuration/
```yaml
app:
    id:
    instance_id:
    tags:

remote_config:
    address:

inputs:
    grpc_server:
        endpoint: 0.0.0.0:50051
    grpc_server/grpc_server_name_demo:
        endpoint: 0.0.0.0:50052
interceptors:
outputs:
extensions:
    health_check:
    otlp:

service:
    extensions: [health_check, otlp]
    inbound:
        inputs: [ grpc_server ]
        interceptors: []
        outputs: []
    outbound:
        inputs: [ grpc_server/grpc_server_name_demo ]
        interceptors: []
        outputs: []
    inner_inbound:
        inputs: []
        interceptors: []
    inner_outbound:
        interceptors: []
        outputs: []
    admin:
```

现在已经创建雏形,请先分析现在的应用,
- 目录是否还有优化空间
    - [text](cmd/servicefilter) 启动及组件注册
    - [text](docs) 文档
    - [text](examples/) 例子
    - [text](internal) 内部实现
    - [text](pkg) 供外部引用扩展
    - [text](scripts) 部分脚本
    - [text](vendor) vendor
    - [text](ai-assist) ai 设计文档,用于后续存储设计文件及继续执行时恢复上下文
- 查看上面的程序设计是否还有优化空间
- 检查代码实现是否有优化空间
- 考虑设计 inner-inbound inner-outbound 来处理请求以及admin inbound outbound 的对外请求. 
检查是否有疑问,有疑问生成 quesiton.md 放到 [text](ai-assist) 目录下,无疑问生成设计文档到 [text](ai-assist) 目录下


生成servicefilter 说明到 [text](README-zh.md)

增加一个段落: 常见问题解答 或者换个名字
* 为什么不采用服务网格的无感(netfilter处理链接)方式来实现
* 对性能损耗的担忧

检查下逻辑是否自洽
以第一次看此文档的视角,看描述是否还需优化

[text](ai-assist/design.md)

![alt text](ai-assist/images/servicefilter-overview.svg)

欠缺实例选择算法
组件命名规则 name{-sdkversion{-version}}
主动处理链路追踪信息的传递
扩展
调用分析: 成功/失败原因 接口调用情况(耗时、次数)
调用端认证: 开启认证后基于 mTLS 来认证

dapr-caller-app-id	调用方应用程序的 ID	myapp
dapr-caller-namespace	调用方应用程序的命名空间	production
dapr-callee-app-id	被调用应用程序的 ID	mathService
https://docs.dapr.io/reference/api/service_invocation_api/

dapr-app-id 头即可启用服务调用，该头指定目标服务的 ID
https://docs.dapr.io/getting-started/quickstarts/serviceinvocation-quickstart/

servicefilter-app-id 应用调用 servicefilter 使用
servicefilter-caller-app-id	servicefilter 向目标应用调用时,调用方应用程序id 
servicefilter-callee-app-id	servicefilter 向目标应用调用时,被调用应用程序id


根据 [text](ai-assist/describe.md) 中的描述 生成 [text](README-zh.md) 注意要以第一次看此文档的视角,且符合 README 的文风


![alt text](docs/images/zh/servicefilter-concepts.svg) ![alt text](docs/images/zh/servicefilter-startup.svg)

将这俩生成英文版 放到 [text](docs/images) 目录下

将使用场景放到 [text](README-zh.md) 中
proxy ![alt text](docs/images/servicefilter.svg) ![alt text](docs/images/wasm-ecosystem-support.svg)
gateway ![alt text](docs/images/servicefilter-env.svg)

![alt text](docs/images/wasm-ecosystem-support.svg) 想表达的是集成到其他应用中的wasm应用,可以使用 servicefilter 来扩展其能力,支持访问数据库 消息等. 组件还支持用 Wasm 扩展，专注业务逻辑、不增大二进制体积。 这个描述不正确

[text](README-zh.md) 引用的文件改到 [text](docs/images) 目录下,注意 有两个中文的 引用[text](docs/images/zh) 这个目录下的

[text](README-zh.md) 生成一份英语版本放到 [text](README.md) 注意图片直接引用 [text](docs/images) 下的


开发一款可以让业务应用更加专注于业务的程序.
开发的业务应用通常有业务逻辑,开发语言,开发语言对应的框架,外部依赖,包括数据库,缓存,消息队列,配置等等.
开发语言是必须的,为了简化或者规范使用开发框架也是必须的,业务逻辑是业务程序的目标也是必须的.外部依赖可以完成数据保存,信息传递等也是必须的.
但是外部依赖需要以每种外部依赖使用其提供的驱动包,以及各种配置.现状是几乎每种依赖都有自己的驱动包且互相不通用.配置也各异.假设如果大家都提供grp协议并通过protobuf来定义接口.那么我们可以减少很多依赖.当然配置还是需要本地配置.现状是很少有支持grp协议的.因此可以考虑实现一个使用grpc协议来代理各种依赖驱动的方式.实现业务程序中的驱动及配置外置.
目前java语言的spring-boot, go的gin 是在业务应用中集成依赖.依赖多的问题是
开发语言升级困难,例如java8升级,启动编译报错的帖子有很多.
发布程序包变大,发布时会消耗更多时间,集群越大越明显.
需管理大量配置,外置不能减少配置,但可在集成环境中直接配置出来.
难以独立演进,当有集群定制化需求时,集成在程序中需程序发布才能推进,独立出来可以独立演进.
依赖冲突,虽然少发生但确实存在,两个依赖使用的最下面的依赖在不同版本有不同方法,导致冲突.

本想法解决的是代码上的依赖,并不能完全解决依赖对象的语法.
例如使用oracle或者mysql需要使用其对应的protobuf文件接口,以及sql语法.
但服务发现时使用consul或者erueka是业务应用无感的.
业务应用也不知道自己开发的应用是以单体或者集群运行,是否在云上运行.
开发也是需要注意的是锁设计不要以单体内设计,否则转为集群运行时会有问题.

安全上的收益,在依赖上减少,安全问题会减少;另外可将业务应用放到单独pod,不赋予任何网络权限,仅通过uds通信.

这个做法与dapr确实类似.但是dapr更加专注于定义统一接口,类似于做Linux 的 vfs 即 API 的统一.而我期望的是做通信协议的统一.尽量保留各种依赖的原有能力,包括依赖提供的功能能力及管理能力.前些年有些人说 React Vue Angular 的某些语法互相借鉴/抄袭成一致了,我认为是就像说条条大路通罗马,大家这是都找到罗马了,即找到了那个最优的语法解,我也希望各种依赖可以逐步演进到一致,可以让开发者更加专注于业务本身.

开发语言,对于大多数公司使用go提供的即可,对于线上要求有特殊要求的可以使用等价的rust版本.
使用者大概率会有定制化的诉求,提供wasm可以解决一部分定制化,但直接开发还是有很大诉求的,使用rust对大多数人来说门槛会提高不少.当然这是在人开发的假设下,使用AI可能门槛会被抹平.

对于支持的外部依赖越多,编译出的文件越大的问题,dapr opentelemetry-collector 等都面临同样问题, 语言本身不支持plugin机制,不能做到独立编译,确实对开发编译会有很大挑战,对于仅使用其中几种依赖的使用者,里面带着几十种用不到还占空间的情况,确实无法做到像nginx一样独立增加plugin的能力.


开发、运维管理

开发: 
自包含
mock 能力支持: 对方服务仅提供接口定义即可无障碍开发.
接口访问数据记录: 问题排障可直接查找链路中的数据,更容易定位问题.线上故障录制,线下回放.
开发环境打通: 可注册到集群,调用其他服务,可以配置不被其他应用调用,或者只被特定服务调用等.
管理工具能力集成
单体优雅升级集群服务: 想拆服务可以不用建注册中心,可以使用固定的配置或者动态发现,当集群规模够大时可直接转注册中心,应用无需关心.

测试:
可录制数据并回放测试,避免修改后的全量回归,类似代码中的单元测试.
需要网络IO相关的异常场景可直接测试,不用依赖混沌工程.


运维
原生提供运维能力: 可独立迭代适配集群环境,业务应用无需关心. 例如给服务配置的数据库,缓存等服务,服务可直接对接,无需配置,无需管理用户密码等信息.

按照上面的内容,结合下面的思路来组织全文,将文章组织到 [text](ai-assist/idea-zh.md) 文件中.
servicefilter 目标 让业务应用回归业务，让基础设施成为透明管道。
servicefilter 的工作方式: 以Grpc(Http)协议,代理依赖的驱动协议.简化业务应用依赖,  servicefilter 独立演进来满足定制化需求及环境适配等开发需求.

现在面临的问题主流解决方式与我们的解法
与dapr的对比

使用收益,开发,测试、运维
边界: 
    SQL 类：提供 Protobuf Schema 映射，但 SQL 仍由业务编写，servicefilter 不做翻译。
    服务发现：完全透明代理，业务无需感知 Consul/Eureka/Nacos 差异。
    并发模型警示：servicefilter 可配置并发锁,供单体服务使用,升级为集群时可配置为集群使用的锁服务,而无需修改业务应用,但服务应避免单体内锁设计（如 synchronized 保护共享状态），确保代码天然适配分布式部署。Sidecar 无法修复错误的并发假设。
问题
    插件化与二进制体积
    仅替换了驱动一层,组织数据未替换: 即API统一简化,目前dapr的思路,也实现很好,满足业务可以直接使用.
    rust与go的选择.一切可以被重构的都应该用rust,但rust学习成本高
    后面大家都统一使用grpc后: 节省了其他服务驱动的依赖,但服务路由、录制回放、环境集成等能力依旧需要.
    (这样看不仅仅是代理驱动能力,而是一系列IO能力的提供,所以按照这个思路改下 servicefilter 的介绍)


更改 servicefilter 的介绍, servicefilter 是网络IO 代理, netfilter 工作在四层 servicefilter 工作在七层.
提供依赖协议转换,服务路由、调用记录与回放、环境集成、服务发现、并发锁等能力.


将 [text](ai-assist/idea-zh.md) 翻译到 [text](ai-assist/idea.md) 中
