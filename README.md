<p align="center">
  <img src="docs/logo.svg" alt="KARO — Kubernetes Agent Runtime Orchestrator" width="480" />
</p>

<p align="center">
  <em>Pronounced <strong>KAH-roh</strong>, rhymes with "pharaoh"</em>
</p>

KARO is a Kubernetes-native operator that provides first-class CRD primitives for deploying, orchestrating, and governing AI agents at scale. It brings the same declarative, observable, and policy-driven approach that Kubernetes uses for containers to the world of AI agents.

## Overview

KARO defines 14 Custom Resource Definitions that cover the full lifecycle of AI agent operations:

| CRD | Purpose |
|-----|---------|
| **ModelConfig** | Model provider bindings (Anthropic, OpenAI, Bedrock, Vertex); optional `gatewayRef` routes calls through [agentgateway.dev](https://github.com/agentgateway/agentgateway) |
| **AgentSpec** | Agent identity, capabilities, model binding, and scaling policy |
| **AgentInstance** | Running agent lifecycle (Pending, Running, Idle, Hibernated, Terminated) |
| **AgentTeam** | Multi-agent teams with shared resources and role-based routing |
| **TaskGraph** | DAG-based task orchestration with eval gates and retry policies |
| **Dispatcher** | Capability-based task routing and agent scaling |
| **AgentMailbox** | Persistent messaging between operator and agents (survives restarts) |
| **MemoryStore** | Long-term agent memory (mem0, Redis, pgvector backends) |
| **ToolSet** | MCP tool registration and governance; optional `gatewayRef` routes MCP calls through agentgateway.dev |
| **SandboxClass** | Security boundaries (gVisor, network policy, filesystem restrictions) |
| **AgentLoop** | Cron and event-driven agent scheduling |
| **AgentPolicy** | Governance: model constraints, tool limits, audit, data classification |
| **EvalSuite** | Automated evaluation gates for task quality |
| **AgentChannel** | Human-agent communication via Slack, Telegram, Discord, Teams |

Request-level gateway concerns (rate limits, budgets, provider failover, unified metrics/tracing) are delegated to [agentgateway.dev](https://github.com/agentgateway/agentgateway). KARO translates `ModelConfig` / `ToolSet` resources into native `AgentgatewayBackend` + Gateway API `HTTPRoute` objects attached to a user-owned Gateway — see the spec §15 for the contract.

## Architecture

Tasks reach an agent through three entry points — a user `karo sling`
command (manual dispatch), an `AgentLoop` (cron / event-driven), or an
`AgentChannel` (human-in-the-loop from Slack / Telegram / Discord /
Teams). All three land on a `TaskGraph`, which the `Dispatcher` then
routes to the right agent by capability.

```
  ┌────────────────────┐  ┌──────────┐  ┌──────────────┐
  │  karo sling (CLI)  │  │AgentLoop │  │ AgentChannel │ ◄── Slack / Telegram /
  │  user command      │  │ (cron /  │  └──────┬───────┘     Discord / Teams
  │  → TaskGraph       │  │  events) │         │
  └─────────┬──────────┘  └────┬─────┘         │
            │                  │               │
            └─────────┬────────┴───────┬───────┘
                      ▼                ▼
              ┌──────────────────────────┐    ┌──────────────┐
              │        TaskGraph         │◄───┤  EvalSuite   │
              │      (DAG of tasks)      │    └──────────────┘
              └────────────┬─────────────┘
                           ▼
                ┌──────────────────────┐
                │     Dispatcher       │
                │ (capability routing) │
                └──────────┬───────────┘
                           │
              ┌────────────┼────────────┐
              ▼            ▼            ▼
        ┌──────────┐ ┌──────────┐ ┌──────────┐
        │ AgentInst│ │ AgentInst│ │ AgentInst│
        │  (pod)   │ │  (pod)   │ │  (pod)   │
        └─────┬────┘ └────┬─────┘ └────┬─────┘
              │           │            │
              ▼           ▼            ▼
        ┌──────────────────────────────────┐
        │    agent-runtime-mcp sidecar     │
        │  (8 MCP tools over JSON-RPC 2.0) │
        └────────────────┬─────────────────┘
                         │ LLM / MCP / A2A
                         ▼
        ┌──────────────────────────────────┐
        │   agentgateway.dev (delegated)   │ ──► Anthropic, OpenAI, Bedrock, Vertex,
        │   AgentgatewayBackend + HTTPRoute│     MCP servers, peer agents
        │   rendered from ModelConfig /    │     (rate limits, budgets, failover, tracing
        │   ToolSet by the KARO operator   │      enforced by agentgateway itself)
        └──────────────────────────────────┘
```

### Sling view — user → agent in one command

`karo sling` is the manual dispatch path: it lets a human drop a task
straight onto a team (or pin to a specific agent) without writing a
`TaskGraph` YAML by hand. Under the hood it's `kubectl create taskgraph`
with smart defaults plus an optional watch loop, so it works against
local kind and any remote cluster identically.

```
  ┌──────────────────────────────────┐
  │ user@laptop                      │
  │                                  │
  │   $ karo sling alpha "fix auth"  │
  │   $ karo sling alpha/coder ...   │   ── pin to a specific agent
  │   $ karo sling ... --wait        │   ── block until terminal
  │   $ karo sling ... --into <tg>   │   ── append to an existing TaskGraph
  │                                  │      (gated by AgentPolicy.taskMutation)
  └────────────────┬─────────────────┘
                   │ kubectl create taskgraph
                   ▼
       ┌───────────────────────────┐
       │ TaskGraph (1 task, ready) │
       └─────────────┬─────────────┘
                     ▼
              Dispatcher → AgentMailbox → AgentInstance (pod)
                                            │
                                            ▼
                                  agent-runtime-mcp sidecar
                                  (poll_mailbox → ack → complete_task)
```

Key properties of the sling view:

- **Same binary, any cluster.** `karo sling` uses the current
  kubeconfig context — no separate "local" vs "remote" code path.
- **Pinning.** `karo sling <team>/<agent>` skips capability routing
  and addresses an agent directly (useful for debugging or operator
  overrides).
- **Mutation gate.** `--into <existing-taskgraph>` appends a task to
  a running graph, but only if `AgentPolicy.taskMutation.externalSources`
  permits it; otherwise the webhook rejects with `SlingNotPermitted`.
- **Inputs.** `-f file.yaml`, `-` (stdin), `--context-file`,
  `--type`, `--priority`, and `--needs` let you attach structured
  context or wire dependencies on prior tasks.
- **Observability.** `--wait` plus `karo task watch` / `karo mailbox
  tail` give you the same telemetry the operator sees.

See spec §11 ("`karo` CLI command surface") for the full flag set and
the `SlingNotPermitted` / `RequireUnbound` admission semantics.

## Key Features

- **DAG Task Orchestration** -- TaskGraph defines tasks with dependencies, eval gates, and retry policies. The Dispatcher routes tasks to agents by capability.
- **Scale-to-Zero** -- Agents hibernate when idle, wake on mailbox messages. No pods running when there's no work.
- **MCP-First Runtime Contract** -- Every agent pod gets an `agent-runtime-mcp` sidecar exposing 8 tools (`poll_mailbox`, `ack_message`, `complete_task`, `fail_task`, `add_task`, `query_memory`, `store_memory`, `report_status`).
- **Request-Level Gateway (delegated)** -- Set `gatewayRef` on a `ModelConfig`, `ToolSet`, or `AgentSpec` and KARO renders the native [agentgateway.dev](https://github.com/agentgateway/agentgateway) resources (`AgentgatewayBackend` + Gateway API `HTTPRoute`) so traffic flows through the gateway. Rate limits, budgets, provider failover, and unified metrics/tracing are enforced by agentgateway itself — KARO owns the declarative wiring.
- **Agent Framework Agnostic** -- Reference harnesses for [Goose](https://github.com/block/goose), Claude Code, Claw Code, and [OpenCode](https://github.com/sst/opencode). Any agent that speaks MCP can plug in.
- **Policy & Governance** -- AgentPolicy controls model access, tool usage, loop limits, and data classification. EvalSuite gates ensure quality before tasks close.
- **Human-in-the-Loop** -- AgentChannel integrates with Slack, Telegram, Discord, and Teams for approvals, overrides, and notifications.
- **Observability** -- 60+ Prometheus metrics, VictoriaMetrics integration, 10 alerting rules, and a Grafana dashboard out of the box.

## Quick Start

### Prerequisites

- Kubernetes cluster (1.28+)
- Helm 3
- `kubectl` configured

### Local development (kind on macOS / Linux)

For iterating on `ModelConfig` / `AgentSpec` / `TaskGraph` locally before
shipping to a real cluster:

```bash
make local-up           # creates a kind cluster, builds images, installs KARO
make local-dev-team     # (optional) deploys the dev-team example
make local-down         # tears it all down
```

See [`docs/local-deployment-guide.md`](docs/local-deployment-guide.md) for
the full walkthrough, plus k3d and minikube alternatives.

### Learning KARO — step-by-step tutorials

If you're new, follow the
[**tutorial series**](docs/tutorials/README.md). It walks from a blank
laptop to a multi-agent team with policy guardrails and human approvals,
one CRD at a time. Each tutorial is ~10–20 minutes and stays in a single
namespace so cleanup is one command.

| #  | Tutorial | Concepts |
|----|----------|----------|
| 00 | [Install KARO locally](docs/tutorials/00-install-karo-locally.md) | kind, cert-manager, Helm, the `karo` CLI |
| 01 | [Your first agent](docs/tutorials/01-your-first-agent.md) | `ModelConfig`, `AgentSpec`, `Dispatcher`, `AgentTeam`, `karo sling` |
| 02 | [Teams and capability routing](docs/tutorials/02-teams-and-capability-routing.md) | Multi-agent teams, `capabilityRoutes` |
| 03 | [TaskGraphs and eval gates](docs/tutorials/03-taskgraphs-and-eval-gates.md) | DAG dependencies, `EvalSuite`, retries |
| 04 | [Memory, tools, and policy](docs/tutorials/04-memory-tools-and-policy.md) | `MemoryStore`, `ToolSet`, `AgentPolicy` |
| 05 | [Loops and human-in-the-loop](docs/tutorials/05-loops-and-channels.md) | `AgentLoop` (cron + events), `AgentChannel`, `approval` tasks |

### The `karo` CLI

KARO ships a small CLI at [`hack/local/karo`](hack/local/karo) that
wraps `kubectl` for the common loops: listing what's running, peeking
at mailboxes, dispatching ad-hoc tasks, and tailing agent pods.

```bash
karo list                              # KARO-managed namespaces
karo agents [<ns>]                     # AgentSpecs
karo mailbox [<ns>] [<agent>]          # pending message counts
karo sling <ns>/<agent> "<task>"       # dispatch a one-task TaskGraph
karo logs <ns>/<agent>                 # tail the agent pod
karo describe <ns>/<agent>             # AgentInstance + pod detail
```

Put it on your PATH with `make karo-cli-path` (prints the exact alias /
symlink command for your checkout). The tutorials assume you've done
this; you can also call the script directly as `./hack/local/karo …`.

### Install with Helm

```bash
helm install karo charts/karo/ \
  --namespace karo-system \
  --create-namespace
```

### Create Your First Agent

```yaml
# 1. Configure a model
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-sonnet
spec:
  provider: anthropic
  name: claude-sonnet-4-20250514
  apiKeySecret:
    name: anthropic-credentials
    key: api-key

# 2. Define an agent
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: coder-agent
spec:
  modelConfigRef:
    name: claude-sonnet
  systemPrompt:
    inline: "You are a software engineer..."
  capabilities:
    - name: impl
    - name: review
  scaling:
    minInstances: 0
    maxInstances: 3
    startPolicy: OnDemand

# 3. Create a task graph
apiVersion: karo.dev/v1alpha1
kind: TaskGraph
metadata:
  name: feature-auth
  labels:
    team: alpha
spec:
  tasks:
    - id: design
      title: "Design auth module"
      type: design
      description: "Design OAuth2 integration"
    - id: implement
      title: "Implement auth module"
      type: impl
      deps: [design]
  dispatchPolicy:
    maxConcurrent: 2
    retryPolicy:
      maxRetries: 2
      onExhaustion: EscalateToHuman
```

See [`config/samples/`](config/samples/) for complete examples of all 14 CRDs, including [`agentgateway-integration-sample.yaml`](config/samples/agentgateway-integration-sample.yaml) for the agentgateway.dev delegation flow.

## Project Structure

```
├── api/v1alpha1/          # CRD type definitions (14 CRDs)
├── cmd/
│   ├── main.go            # Operator entrypoint
│   └── agent-runtime-mcp/ # MCP sidecar binary
├── internal/
│   ├── controller/        # 14 reconcilers
│   ├── gateway/           # ModelConfig/ToolSet -> agentgateway.dev translator
│   ├── dag/               # DAG cycle detection (Kahn's algorithm)
│   ├── eval/              # Eval case runner
│   ├── git/               # Git credential injection
│   └── runtime/           # MCP server, tools, debug server
├── harness/
│   ├── goose/             # Goose reference harness
│   ├── claude-code/       # Claude Code reference harness
│   ├── claw-code/         # Claw Code reference harness
│   ├── copilot-cli/       # GitHub Copilot CLI reference harness
│   └── open-code/         # OpenCode reference harness
├── charts/karo/           # Helm chart
├── config/
│   ├── crd/bases/         # Generated CRD manifests
│   ├── rbac/              # Generated RBAC
│   └── samples/           # Sample manifests for all CRDs
└── docs/
    └── karo-spec.md               # Full specification
```

## Documentation

- [**Tutorials**](docs/tutorials/README.md) -- Hands-on walkthroughs, in order, from `make local-up` to a multi-agent team with approvals. Start here if you're new.
- [Local deployment guide](docs/local-deployment-guide.md) -- kind / k3d / minikube setup details, troubleshooting, image loading.
- [EKS deployment guide](docs/eks-deployment-guide.md), [GKE deployment guide](docs/gke-deployment-guide.md) -- Production deployment paths.
- [Full Specification](docs/karo-spec.md) -- Complete spec with all CRD definitions, Go types, controller flows, and implementation details (~5,200 lines).

## Development

```bash
# Build the operator
go build ./...

# Run tests
go test ./...

# Generate deepcopy functions
controller-gen object paths="./api/..."

# Generate CRD manifests
controller-gen crd:allowDangerousTypes=true paths="./api/..." output:crd:artifacts:config=config/crd/bases

# Generate RBAC
controller-gen rbac:roleName=manager-role paths="./internal/..." output:rbac:artifacts:config=config/rbac
```

## License

Apache License 2.0
