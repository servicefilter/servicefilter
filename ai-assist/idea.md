# Servicefilter

## 1 Concept

Servicefilter is a **service-network IO proxy**: netfilter operates at layer 4, managing connections and byte streams; Servicefilter operates at layer 7, managing service call requests. It uses gRPC (HTTP) as the unified entry point and provides the business application with a set of **request-level IO capabilities** — dependency protocol conversion, service routing, call recording and replay, environment integration, service discovery, and more.

Among these, "dependency protocol conversion" deserves a separate explanation. A business application typically needs to access external dependencies such as databases, caches, message queues, and configuration centers, and each dependency has its own proprietary access protocol — MySQL has the MySQL protocol, Redis has RESP, Kafka has the Kafka protocol. Accessing any one of them requires pulling in the corresponding driver package and writing its own connection and configuration, forcing the business application to face multiple mutually incompatible protocols at once. Servicefilter absorbs these protocol differences into itself: to the business application it exposes only a unified gRPC (HTTP) protocol, while toward external dependencies it uses their respective native protocols.

Servicefilter aims to move capabilities such as development, testing, operations, and security out of the business application and into itself, decoupling from the application and evolving independently. The business application can thereby focus on its business logic, with a better development, testing, and operations experience.

## 2 Provided Capabilities

As a service-network IO proxy, Servicefilter provides a set of request-level IO capabilities, including:

- **Unified protocol**: converges multiple dependency protocols into a single gRPC (HTTP) protocol on the business side;
- **Service routing**: forwards requests to the corresponding service based on the target application;
- **Service discovery**: resolves the address of the target service, transparently proxying "config-file-defined services / dynamic self-discovery (mDNS) / dynamic service registration (Consul)", so the business need not perceive any differences;
- **Request recording**: records request data in the pipeline for troubleshooting and replay;
- **Request replay**: replays recorded data offline for regression testing and fault reproduction;
- **Environment integration**: can register into a cluster and call other services, and can also be restricted to being called only by specific services; it can also coordinate management and configuration within a larger integrated environment, e.g. shutting down an instance to stop accepting requests, or letting an instance directly obtain configuration after the cluster configures a database, without additional setup;
- **Mock capability**: development can proceed without obstacles once the counterpart provides only the interface definition;
- **Extension capability**: supports traffic-management extensions and tool extensions.

## 3 Current Problems, Mainstream Solutions, and Our Solution

The current mainstream development model (Spring Boot / Gin) embeds infrastructure drivers into the business process as SDKs, which causes a series of problems. The table below lists each pain point, its concrete manifestation, and Servicefilter's corresponding solution:

| Pain point | Manifestation | Servicefilter solution |
|---|---|---|
| Rigid evolution | Java 8 → 17 upgrade fails to compile due to dependency conflicts; cluster customization requires shipping the business release | Independent infrastructure sidecar; upgrade with zero business changes, reducing dependency conflicts |
| Bloated delivery | 20 dependencies imported but only 3 used; image size grows linearly | Business keeps only a gRPC client; sidecar is reused |
| Security exposure | Business Pod holds DB passwords and exposes public network access | UDS communication + credential custody, business Pod network isolation |
| Difficult mocking | Integration requires waiting for downstream readiness; fault reproduction depends on full-link logs | protobuf as the contract, native traffic recording and replay |
| Topology binding | Splitting a monolith into microservices requires code changes to join a registry | Fixed config → service discovery → registry, seamless switch for the business |

## 4 Comparison with Service Mesh and Dapr

| Solution | Protocol unification | API unification | Mainly solves |
|---|---|---|---|
| Service Mesh | No | No | Traffic governance for service-to-service calls (connection, routing, observability) |
| Servicefilter | Yes | No | Protocol unification on the business side, preserving native capabilities of each dependency |
| Dapr | Yes | Yes | Interface unification + protocol unification |

Service Mesh operates at the service-call layer, solving the discovery, routing, observability, and governance of service A calling service B — it unifies connections and traffic between services, but does not touch the dependency problem of "how the business application accesses databases, caches, and message queues"; the business application still needs to import a driver for each dependency.

Dapr is like a Linux VFS — API unification: it unifies not only the protocol but also the API, for example trading cross-component consistency for generic interfaces like StateStore, at the cost of losing each component's advanced features.

Servicefilter, by contrast, focuses on the protocols between the business application and external dependencies, converging the protocols of databases, caches, message queues, and more into a single gRPC (HTTP) protocol on the business side. What it achieves is **communication-protocol unification**: preserving each dependency's full capabilities and management capabilities, not re-abstracting an API layer, but only unifying the one "language" the business side faces. The evolution and extension of dependency-side capabilities are also completed inside Servicefilter, completely transparent to the business application.

Servicefilter's view on API unification: years ago some people said that certain syntaxes of React, Vue, and Angular were borrowing from each other and converging, and I think that is "all roads lead to Rome" — everyone arrived at the same optimal solution from different directions. Infrastructure interfaces will eventually converge into a few categories (database, cache, message, etc.), but that will take a long time. Therefore Servicefilter's strategy is to unify the protocol, reducing the business side's dependency on infrastructure while preserving each dependency's full capabilities to the greatest extent.

## 5 Benefits

### 5.1 Development

- **Develop before the service is ready**: relying on the Mock capability, development can proceed without obstacles once the counterpart provides only the interface definition, without waiting for readiness;
- **Pipeline data is inspectable**: relying on the request-recording capability, request data in the pipeline is recorded, making troubleshooting and location easier; online faults can be recorded and replayed offline;
- **Development environment connectivity**: relying on the environment-integration capability, it can register into a cluster and call other services, and can also be configured to not be called by other applications, or to be called only by specific services;
- **Built-in debugging tools**: relying on the extension capability, management tools are integrated with the sidecar, with no additional installation or deployment;
- **Graceful monolith-to-cluster upgrade**: relying on the service-discovery capability, splitting services no longer requires building a registry first; one can start with fixed configuration or dynamic discovery, and later smoothly switch to a registry when the cluster is large enough, without the application perceiving anything.

### 5.2 Testing

- **Regression testing without full regression**: relying on the request-replay capability, data can be recorded and replayed for testing, avoiding full regression after changes, similar to unit tests in code;
- **Network anomalies directly testable**: relying on the decoupled design, network-related anomaly scenarios can be constructed and tested directly, without depending on chaos engineering.

### 5.3 Operations

- **Native operations capability**: relying on the environment-integration and extension capabilities, the sidecar can iterate and adapt to the cluster environment independently, with no concern for the business application. For example, when a database or cache is configured for a service, the service can connect directly without configuring connection information or managing credentials such as user passwords.

### 5.4 Security

- **Improved security**: relying on the unified protocol, the business application no longer needs to import various dependencies, reducing the attack surface; relying on UDS communication, the business application can be placed in a separate Pod without any network permissions, isolating it at the network layer.

## 6 Boundaries

What Servicefilter solves is **communication-protocol unification**; it cannot completely solve the problems of the dependency objects themselves. For example:

- **SQL type**: Servicefilter only replaces the driver layer; the organization and writing of SQL remain the business application's responsibility — it provides Protobuf Schema mapping but does not do SQL organization or composition;
- **Concurrency-model warning**: Servicefilter can configure concurrency locks, externalizing the lock-implementation strategy from business code — a local lock in monolith mode, switched to a distributed lock when upgraded to a cluster, without changing the business application. But externalizing the lock strategy does not mean solving concurrency design for the business: the business should still avoid in-process locks (such as using synchronized to protect shared state), otherwise it will break once deployed in a distributed manner — an erroneous assumption the sidecar cannot fix.

## 7 Problems

### 7.1 Pluginization and binary size

The more external dependencies supported, the larger the compiled binary — Dapr and OpenTelemetry Collector face the same problem. The Go language does not natively support a true plugin mechanism, so dependencies cannot be compiled independently. This leads to two consequences: first, for users who use only a few of the dependencies, the binary carries dozens of unused dependencies, wasting space; second, it cannot add plugins on demand the way nginx does.

### 7.2 Only the driver layer was replaced

Servicefilter only replaces the driver layer; it neither replaces the data-organization approach nor unifies the API. Because it obtains the raw data, extensions to dependencies can be moved out of the application and implemented independently inside Servicefilter. What Servicefilter aims for is to externalize common capabilities so they can evolve independently of the business; it can also give wasm the ability to access infrastructure. When a unified API is desired, one can consider using Dapr directly.

### 7.3 After everyone unifies on gRPC in the future

When all dependencies eventually unify on gRPC, the business application can avoid importing various drivers. But a set of request-level IO capabilities — service routing, recording and replay, environment integration, and more — are still needed; these capabilities will not disappear just because protocols unify, so Servicefilter still has value.

### 7.4 The choice of Rust vs. Go

From a performance and security standpoint, "Rewrite It In Rust" is indeed the optimal solution; but Rust's learning cost is high, with a steep threshold for most people. Go is therefore the more pragmatic choice: most companies can use the Go version, while Rust is left to those with special production requirements who are willing to bear the learning cost. However, the existence of AI may flatten this threshold.
