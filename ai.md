servicefilter 管理应用的出入流量.

servicefilter 采用grpc作为通信协议,建议应用使用 uds 与 servicefilter 进行通信. 
servicefilter 由五个重要部分: admin inbound outbound inner-outbound inner-inbound
servicefilter 通过 inbound 管理应用的入口流量, 包括其他服务请求、定时任务触发、消息监听等.
servicefilter 通过 outbound 管理应用的出口流量, 包括请求其他服务、数据库访问、发送消息等.支持基于trace的数据 mock.
servicefilter 通过 admin 管理自身,包括加载刷新配置、inbound和outbound 的 interceptor、listen 等的管理. admin 提供grcp接口供集群服务器调用,同时提供web供本地访问. admin 可调试inbound 及 outbound. admin 具备可扩展的前端接口与后端接口,用于增加组件的管理页面及后端.
servicefilter 中的访问走 inner-inbound 用来处理连接及扩展
servicefilter 中访问外部即 inbound outbound admin inner-inbound 访问外部走 inner-outbound

servicefilter 有网关模式与代理模式
代理模式: servicefilter 启动后维护一个业务应用状态,待业务应用启动完成后通知servicefilter, servicefilter 根据配置的监听顺序值按照顺序号批量执行,例如确保在发送给注册中心前允许inbound接收数据.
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
    pipelines:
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
    - [text](ai-design) ai 设计文档,用于后续存储设计文件及继续执行时恢复上下文
- 查看上面的程序设计是否还有优化空间
- 检查代码实现是否有优化空间
- 考虑设计 inner-inbound inner-outbound 来处理请求以及admin inbound outbound 的对外请求. 
检查是否有疑问,有疑问生成 quesiton.md 放到 [text](ai-design) 目录下,无疑问生成设计文档到 [text](ai-design) 目录下
