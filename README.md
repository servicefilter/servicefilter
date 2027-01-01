# Servicefilter

> A traffic management sidecar deployed alongside your application. Inbound: external requests are accepted by it and forwarded to the application; outbound: the application's access to databases, message queues, and other services is forwarded uniformly through it.

Servicefilter performs **request-level** traffic management: routing, processing, and short-circuiting all happen on individual requests, not on connections or byte streams. It's like upgrading traffic management from connection routing to service routing.

## Capabilities

- **Traffic processing chain**: requests are processed stage by stage along a configurable chain (logging, auth, mock, etc.); processing logic is assembled as components, with no application involvement.
- **Protocol normalization**: applications communicate only over gRPC by default; client drivers and external address configuration are all centralized in Servicefilter. For programs with poor gRPC support (browsers, scripts, wasm), Servicefilter can listen for external requests over HTTP and convert them into equivalent gRPC calls before entering the pipeline.
- **Externalized configuration**: addresses, connection parameters, and other settings for external resources are all centralized in Servicefilter; the application writes no code for them.
- **Operations & management**: a built-in management plane (gRPC service + web page) that manages Servicefilter itself and also serves as a development tool (similar to Postman / MySQL Workbench).

## Use cases

Two deployment forms reuse the same pipeline mechanism; they differ only in configuration.

**proxy (companion sidecar)**: deployed 1:1 with the business application in the same Pod, it carries all inbound and outbound traffic of the application — the most common form. The application stays pure gRPC with zero control-plane integration; traffic governance and protocol conversion are delegated to the sidecar.

![proxy mode](./docs/images/servicefilter.svg)

A wasm program embedded in another application typically only has HTTP/gRPC capabilities on its own; after connecting to Servicefilter, database and messaging access is handled on its behalf, letting the wasm side focus on business logic — without bundling those drivers into the wasm binary.

![Wasm ecosystem support](./docs/images/wasm-ecosystem-support.svg)

**gateway (cluster ingress / inter-cluster)**: Servicefilter can also be deployed as a cluster ingress or inter-cluster forwarding node, working with sidecars in each Pod to form a service mesh topology. In this form `mode: gateway`, the readiness barrier degrades and components start directly with the process.

![gateway and cluster topology](./docs/images/servicefilter-env.svg)

## Concept overview

See the big picture first, then each part explained. The numbers in the diagram correspond to the table below.

![Servicefilter concepts](./docs/images/servicefilter-concepts.svg)

| # | Concept | What it is |
|---|---|---|
| ①②③ | input / interceptor / output | The three component roles: entry, on-chain processing, and egress/driver. Defined globally; the assembly section references them by instance id |
| ④ | extension | A functional module of Servicefilter itself (health_check, otlp), not part of any pipeline; only instantiated if listed in the enabled list |
| ⑤ | pipeline | The assembly structure of one traffic path, four in total (see below) |
| ⑥ | admin | The management plane: gRPC service + embedded web page. In config it's just an empty node; the service body is built into inner-inbound |
| ⑦ | service-2-output | Routing table: target app-id → output instance; falls back to the default output when not found |
| ⑧ | three headers | `app-id` is only valid in the application → local Servicefilter segment and is the outbound routing key; caller (= local app.id) and callee (= routed target) are injected locally and then carried across machines |
| ⑨ | readiness barrier | The startup gate: until the application passes its first probe, listeners stay closed, requests aren't accepted, and scheduled tasks and message consumption don't trigger; Start happens only after the probe passes |
| ⑩ | APP and app.id | The local business application (gRPC by default, no control-plane integration); app.id is its identity and the source of caller/callee values |

String these concepts together and you get the full picture of how Servicefilter works:

![Servicefilter overview](./docs/images/servicefilter-overview.svg)

Names like `grpc_server/biz_lstn_in` and `echo/echo_1` in the diagram are component instance names (`type/instance`), covered in detail in "Configuration & pipelines".

## The four pipelines

All pipelines are isomorphic: input receives → interceptor chain processes → delivered at the end. They differ only at the two ends.

| Pipeline | input | end |
|---|---|---|
| inbound | business listener: accepts external/same-machine callers over gRPC or HTTP | forwards to the local APP |
| outbound | application call entry: accepts outgoing calls from the local application | selects an output via the `service-2-output` table |
| inner-inbound | management entry: accepts management requests from browsers or gRPC clients | admin built-in API + extensions (management & debugging) |
| inner-outbound | no input, triggered directly by internal modules | an independent output, the unified egress for all pipelines |

admin is the management plane: it manages Servicefilter itself (viewing and updating its own config, dynamic refresh, etc.) and controls extension components (such as pushing mock data return rules). The service is built into inner-inbound, so it isn't a standalone pipeline.

inner-outbound has no input: it doesn't open a listener; instead internal code invokes it directly — health checks, telemetry reporting, admin debugging, and other internal operations trigger this pipeline directly within the process.

## How a call flows

1. The application makes a call with metadata carrying `servicefilter-app-id: <target id>` (declares the target only, no service discovery);
2. The request enters outbound, and the tail routing handler looks up `service-2-output` with that value, injects caller (= local app.id) and callee (= target id), and hands it to the corresponding output;
3. caller/callee travel with the request to the peer; `servicefilter-app-id` stops at the originating boundary;
4. The peer's inbound delivers it to the application unchanged after the chain — the identity headers the application receives are the caller/callee pair.

Error handling: a missing header returns `Internal`; an unmatched mapping goes to `default-output`, and if `default-output` is also unconfigured, returns `Internal`. A bare gRPC client connecting directly carries no Servicefilter headers, and the application can work normally without depending on them.

## Component model

Components fall into two categories: traffic components (participating in pipelines) and management components (mounted on admin).

### Traffic components

Three roles with these lifecycles: input / output follow `Init → Start → Close`, interceptor follows `Init → Close` (no Start; execution timing is determined by its position in the chain). Errors are reported to startup orchestration via return values; `log.Fatalf` is forbidden inside components.

```go
type ServicefilterInput interface {
	Init(ctx context.Context, md Metadata, h StreamHandler) error
	Start(ctx context.Context) error // work begins only on Start: passive listeners open to receive, active triggers start producing traffic; no traffic may be produced before Start
	io.Closer
}

type ServicefilterInterceptor interface {
	Init(ctx context.Context, md Metadata) error
	Interceptor(md *metadata.MD, ss grpc.ServerStream, next StreamHandler) error
	io.Closer
}

type ServicefilterOutput interface {
	Init(ctx context.Context, md Metadata) error
	Start(ctx context.Context) error // notifies this component to begin running
	Invoke(stream grpc.ServerStream) error
	io.Closer
}
```

`StreamHandler` is `func(*metadata.MD, grpc.ServerStream) error`; both the input's `h` and the interceptor's `next` are it. Note that `metadata.MD` here is the request header, distinct from the component assembly context `Metadata`.

Each of the three component types has a factory registry; component packages register themselves via `init()`, and the builder instantiates by the id in the definition section.

### Management components

Backend services and frontend pages mounted on admin handle two kinds of work:

1. **Manage Servicefilter itself**: view config, trigger Reload, view status and probe results, add/remove mock rules, etc.;
2. **Debug external resources**: API calls, database or cache queries, message delivery — a built-in Postman / MySQL Workbench in its own right.

Neither of these opens a separate channel: `Host().Outbound()` is the sole egress, requests start from inner-outbound, and when needed they run through the full path of the debugged pipeline via the debug entry — so connections, routing, mock hits, and interceptor behavior are identical to business traffic. What you debug is exactly what runs in production.

Extension components can register backend services and frontend pages: the backend provides data and operations, the frontend renders them, and together they complete a full management feature.

## Configuration & pipelines

Configuration has two sections: the definition section groups components by role (inputs / interceptors / outputs / extensions), while the `service:` assembly section groups by pipeline and references ids only. Keys in the definition section are written as `type/id` (e.g. `grpc_server/biz_lstn_in`), while the assembly section references only the `id` (e.g. `biz_lstn_in`). The bands in the overview diagram above correspond to the keys under `service:` in the assembly section: inbound → `inbound`, outbound → `outbound`, management → `inner_inbound`, internal → `inner_outbound`, extensions → the `extensions` enabled list.

An example of a complete configuration:

```yaml
app:
  id: hello-world

mode: proxy                                              # proxy | gateway

inputs:                                                  # definition section
  grpc_server/biz_lstn_in:   { endpoint: "0.0.0.0:50050" }
  grpc_server/biz_lstn_out:  { endpoint: "unix:///var/run/sf/biz-out.sock" }
  grpc_server/tool_lstn_in:  { endpoint: "127.0.0.1:50053" }
  grpc_server/tool_lstn_out: { endpoint: "127.0.0.1:50054" }
  grpc_server/admin_lstn:    { endpoint: "127.0.0.1:9606" }
  http_server/biz_http_in:   { endpoint: "0.0.0.0:8080" } # HTTP entry, converted to gRPC then into the same chain
  task_local/report_cron:    { interval: 1m }            # scheduled trigger (generates traffic on its own)

interceptors:
  log-servicefilter-app-id/log_appid: {}

outputs:
  grpc_client/default: { address: "unix:///var/run/sf/app.sock" }   # → local APP
  echo/echo_1: {}
  nacos/registry: { server: "127.0.0.1:8848" }
  grpc_client/egress: {}                                 # internal unified egress

extensions:
  health_check:
    path: /healthz
    app: { service: default, interval: 2s, timeout: 2s }
  otlp:
    endpoint: "http://127.0.0.1:4318"

service:                                                 # assembly section
  extensions: [ health_check, otlp ]                     # only those listed here are instantiated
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
    default-output: registry                             # fallback: unmatched targets
    service-output:
      hello-world: default
      echo: echo_1
```

Three easy-to-confuse points:

- `report_cron` belongs to the inbound band like business listeners, but it generates traffic on its own (scheduled trigger) and only Starts after the application passes its first probe;
- target selection for the outbound band is entirely in `service-2-output`: unmatched headers go to `default-output`, and only when both are missing does it return `Internal`;
- debug requests can avoid connecting directly to the APP or an external target, and instead be routed by the internal band to `tool_lstn_in` / `tool_lstn_out`, then traverse the full path of the debugged pipeline.

## Startup & readiness

Zero control-plane integration on the application side: no SDK, no status reporting; Servicefilter learns the application's state through active probing (preferring `grpc.health.v1` Check, falling back to a successful gRPC handshake if unimplemented).

The startup sequence is built in and not configurable. The core idea is to defer work that "depends on the business application being ready" until after the application is ready:

1. **Init**: all components initialize — establish connections, fetch configuration. These don't depend on whether the business application is ready;
2. **Probe**: health_check continuously probes the application; the first pass marks the application ready;
3. **Start**: only after the application is ready do components begin working — opening listeners to accept requests, registering externally, and scheduled tasks and message consumption starting to generate traffic.

![Servicefilter startup sequence](./docs/images/servicefilter-startup.svg)

The readiness barrier blocks exactly Start: before the probe passes, listeners stay closed, requests aren't accepted, and scheduled tasks and message consumption don't trigger — preventing the application from receiving requests it can't handle before it's ready. Under `mode: gateway` there's no business application to wait for, so the probe is skipped and Start runs directly.

At runtime: the one-time readiness determination and continuous health sampling come from the same probe stream; the latter only reports and never breaks the stream. The state machine is `Starting → Ready → Running`, SIGHUP/Reload enters `Reloading`, and a signal-triggered exit enters `Stopping/Stopped` (Close in reverse order).

## Management & debugging

- **admin**: a gRPC service built into inner-inbound + an embedded web page, listening on loopback by default. Capabilities: config viewing and Reload, status and probe results, debugging, mock rule CRUD.
- **mock**: two ordinary components with no special framework handling. mock output does target-level full simulation (just replace the `service-output` entries with mock instances); mock interceptor does conditional short-circuiting (matching by trace-id / app-id / method / first request frame, writing back on hit and skipping next).
- **otlp**: generates and renews `traceparent`; logs/traces/metrics go directly to the collector via its own SDK. It doesn't use inner-outbound — if the export path depended on the observed channel it would form a self-loop, the only exception to the unified egress rule.

## More docs

- Example: [`examples/helloworld`](./examples/helloworld)
- Idea: [`idea`](ai-assist/idea.md)
- Idea from spring service client: [`service-client-spring`](https://github.com/seal90/service-client-spring)