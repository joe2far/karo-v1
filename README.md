# KARO v1 (karo-v1) — Kubernetes Agent Runtime Orchestrator

> ## ⚠️ Archived — KARO v1
>
> **This repository is archived and no longer maintained.** It is **KARO v1**
> (`karo-v1`), the original proof-of-concept exploring Kubernetes-native
> primitives for agent orchestration. It is preserved for reference only —
> expect rough edges, incomplete features, and APIs that will never stabilize
> here.
>
> **A newer, more focused KARO v2 is being built to replace it** at
> **[github.com/joe2far/karo](https://github.com/joe2far/karo)**. Please use
> that going forward. This repo will not receive further development.
>
> _(This repository is being renamed to `karo-v1`; KARO v2 takes over the
> `joe2far/karo` location.)_

---

**KARO** is a Kubernetes-native operator that provides first-class CRD primitives for deploying, orchestrating, and governing AI agents at scale.

## What was KARO v1?

KARO treated AI agents as first-class Kubernetes citizens. Instead of bolting agents onto existing infrastructure, KARO provided purpose-built Custom Resource Definitions (CRDs) that modeled the full lifecycle of agentic systems — from individual agent specs to multi-agent teams, task orchestration, memory, evaluation, and human-in-the-loop approval flows.

KARO v1 validated the core ideas. The lessons learned here are feeding into a leaner, more focused **[KARO v2](https://github.com/joe2far/karo)**.

## Status

**Archived — KARO v1 (`karo-v1`).** Not maintained, not production-ready, APIs frozen as-is. A successor, [KARO v2](https://github.com/joe2far/karo), is in development.

## Architecture

KARO is built around 15 CRDs that compose into a complete agent orchestration platform:

### Core Primitives

| CRD | Purpose |
|-----|---------|
| **SandboxClass** | Defines isolation/security profiles (gVisor, Kata, runc) for agent workloads |
| **ModelConfig** | LLM provider configuration (OpenAI, Anthropic, local models, stub for testing) |
| **MemoryStore** | Persistent and ephemeral memory backends for agents |
| **ToolSet** | Declarative tool/capability definitions available to agents |
| **AgentPolicy** | Governance: rate limits, mutation rules, security constraints |
| **EvalSuite** | Evaluation gates and quality checks for agent outputs |

### Agent & Execution

| CRD | Purpose |
|-----|---------|
| **AgentSpec** | Declarative agent definition (model, tools, memory, policy refs) |
| **AgentMailbox** | Message queue for agent task delivery |
| **AgentInstance** | A running agent (maps to a Pod) |

### Orchestration

| CRD | Purpose |
|-----|---------|
| **TaskGraph** | DAG of tasks with dependencies, eval gates, and aggregation |
| **Dispatcher** | Routes tasks from TaskGraphs to agent mailboxes |
| **AgentTeam** | Groups of agents with shared resources and bindings |

### Sharing & Binding

| CRD | Purpose |
|-----|---------|
| **TeamBinding** | Binds logical resource names to concrete cluster resources |

### Runtime & Loop

| CRD | Purpose |
|-----|---------|
| **AgentLoop** | Continuous/scheduled agent execution |
| **AgentChannel** | External integrations (Slack, Telegram, Discord) for approvals |
