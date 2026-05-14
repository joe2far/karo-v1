# KARO Tutorials

A hands-on walkthrough of KARO from a blank laptop to a multi-agent team
with policy guardrails, scheduled loops, and human approvals — all on a
local `kind` cluster, all driven through the `karo` CLI.

The tutorials are designed to be worked through in order. Each one builds
on what the previous one set up, and each one stays inside a single
namespace so you can blow it away and start over without affecting your
other work.

> If you're new to the project: this is the right starting point. The
> [full specification](../karo-spec-v0.4.0-alpha.md) is the reference
> document; these tutorials are the on-ramp.

> **What ships in v0.4.0-alpha:** the review pass in `review/` enumerates
> the current implementation status. The headlines: agent pod RBAC is
> auto-created, model API keys are injected into pods, the stub model
> provider works offline, the Skill CRD is present, the TeamBinding
> CRD + AgentTeam.requires are present, the dashboards' metrics are
> emitted. The Slack / Discord channel gateway pod is still
> kubectl-based (annotation contract) -- a real reverse-tunnel gateway
> is on the v1beta1 roadmap.

## Prerequisites

You need a Mac or Linux machine with:

- Docker (or Colima) running
- [`kind`](https://kind.sigs.k8s.io/) 0.20+
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/) 1.28+
- [`helm`](https://helm.sh/) 3+
- An `ANTHROPIC_API_KEY` if you want the agent to actually call a model.
  The tutorials work without one — the stub model provider answers every
  task with a canned response so the full orchestration loop can run
  offline. See tutorial 06 for the stub setup.

Everything else (cert-manager, the operator, the agent harness image, the
`karo` CLI) is set up by the tutorial steps.

## The tutorials

### Foundation series (01–05)

These build the full KARO conceptual surface one CRD at a time.
Complete these before diving into the applied tutorials.

| #  | Tutorial | What you'll learn |
|----|----------|-------------------|
| 00 | [Install KARO locally](./00-install-karo-locally.md) | Bring up a kind cluster, install the operator, put the `karo` CLI on your PATH, verify the install. |
| 01 | [Your first agent](./01-your-first-agent.md) | Build a single-agent setup from scratch: `ModelConfig`, `AgentSpec`, `AgentTeam`, `Dispatcher`. Send your first task with `karo sling`. |
| 02 | [Teams and capability routing](./02-teams-and-capability-routing.md) | Add a second agent. Route `design` tasks to a planner and `impl` tasks to a coder using `Dispatcher.capabilityRoutes`. |
| 03 | [TaskGraphs, dependencies, and eval gates](./03-taskgraphs-and-eval-gates.md) | Define a real DAG: a `design` task that an `impl` task depends on, with an `EvalSuite` gate that holds the work back until quality criteria pass. |
| 04 | [Memory, tools, and policy](./04-memory-tools-and-policy.md) | Give agents persistent memory (`MemoryStore`), MCP tools (`ToolSet`), and guardrails (`AgentPolicy` — model allowlists, loop limits, audit). |
| 05 | [Loops and human-in-the-loop](./05-loops-and-channels.md) | Schedule autonomous runs with `AgentLoop` (cron + event triggers). Add a Slack `AgentChannel` so the agent escalates approval tasks to a human. |

### Applied series (06–09)

Real-world patterns built on top of the foundation. Each tutorial is
self-contained — you can jump to any of them after completing 00.

| #  | Tutorial | What you'll learn |
|----|----------|-------------------|
| 06 | [A real PM team](./06-pm-team-jira.md) | Build a six-agent project management team (epic-creator, story-creator, backlog-refiner, progress-reporter, cr-reviewer, deploy-approver). Sling a Jira ID to `cr-reviewer`, run the full review + human-approval cycle, and schedule weekly backlog refinement and progress reporting with `AgentLoop`. Works offline with the stub model. |
| 07 | [Multi-model and multi-harness routing](./07-multi-model-routing.md) | Use a different AI model per task type: Claude Sonnet (Claude Code harness) for `impl`, Gemini Flash (Goose harness) for `review` and `eval`. Understand when to choose each harness and how to optimise cost through Dispatcher routing. |
| 08 | [Sharing team configs and moving to production](./08-sharing-and-teambinding.md) | Package a team as a shareable Helm chart with no secrets. Use `TeamBinding` to wire it into kind (stub model), staging (real API key), and production EKS/GKE (IRSA / Workload Identity, gVisor sandbox) without changing the team chart. Git workflow: public team chart + private bindings. |
| 09 | [Alerting and recovering stuck agents](./09-alerting-and-ops.md) | Configure Prometheus alerting rules for stuck tasks, crash-looping agents, full mailboxes, and runaway loops. Import a Grafana dashboard. Step-by-step runbooks for every failure mode: how to investigate, how to manually cancel or retry a task, how to stop a crash loop. |

## How the tutorials are structured

Each tutorial follows the same shape:

1. **What you'll build** — one paragraph summary and an ASCII diagram of
   the resources you'll create.
2. **Concepts** — short notes on the CRD(s) introduced, just the fields
   the tutorial uses. Pointers into the spec for the full surface.
3. **Steps** — copy-pasteable YAML and `kubectl` / `karo` commands.
4. **Verify** — what you should see when it's working.
5. **Troubleshooting** — common failure modes for this specific tutorial.
6. **What's next** — a one-line bridge to the next tutorial.

You can apply the YAML inline (heredoc into `kubectl apply -f -`) or save
the snippets into a file — either works. Every tutorial keeps its
resources in a single namespace so cleanup is one command.

## The `karo` CLI

These tutorials lean heavily on a small CLI shipped with the repo:

```
./hack/local/karo list                              # what's running
./hack/local/karo agents [<ns>]                     # AgentSpecs
./hack/local/karo mailbox [<ns>] [<agent>]          # pending message counts
./hack/local/karo sling <ns>/<agent> "<task>"       # dispatch a one-task TaskGraph
./hack/local/karo logs <ns>/<agent>                 # tail the agent's pod
./hack/local/karo describe <ns>/<agent>             # AgentInstance + pod detail
./hack/local/karo binding generate <team>           # emit TeamBinding skeleton
```

Tutorial 00 puts it on your `PATH` so you can drop the `./hack/local/`
prefix. From there every tutorial assumes you can just type `karo …`.

## Running without API keys

All tutorials work offline using the **stub model provider**
(`ModelConfig.spec.provider: stub`). The agent-runtime-mcp sidecar returns
canned responses per task type so you can see the full orchestration loop
without spending API credits.

Tutorial 06 uses the stub provider end-to-end. When you're ready to use
real models, swap the `ModelConfig` provider block and add the credential
secret — nothing else changes.

The stub provider is disabled in namespaces annotated
`karo.dev/disable-stub-provider: "true"`. Set this annotation on all
production namespaces to prevent accidental stub usage in production.

## Choosing a model and harness

Different task types benefit from different models and agent frameworks.
Tutorial 07 covers this in detail. Quick reference:

| Task | Recommended model | Recommended harness |
|------|------------------|---------------------|
| `impl`, `design` (complex) | Claude Sonnet 4 / Opus 4 | Claude Code |
| `review`, `eval` (high volume) | Gemini 2.0 Flash / GPT-4o-mini | Goose |
| Any (audit-sensitive) | Any Anthropic | Claw Code (MIT, Rust binary) |
| Local / air-gapped | Qwen / Llama via Ollama | Goose |

All three harnesses can mix in the same cluster — different `AgentSpec`s
reference different `runtime.image` values.

## Sharing team configs

Tutorial 08 covers the full git workflow. Short version:

- **Team chart** (Helm, shareable): `AgentTeam`, `AgentSpec`s with
  `fromTeam:` refs, `Dispatcher`, `AgentPolicy`. No secrets, no provider names.
- **TeamBinding** (per-environment, private): resolves logical names
  (`primary`, `cheap`, `github`, `team-chat`, `default`) to real cluster
  resources.

This lets you commit the team chart to a public repo, share it with
colleagues, and have each environment supply its own binding with its own
credentials. Same chart YAML runs on kind (stub model), staging (real API
key), and production EKS/GKE (IRSA / Workload Identity).

## When something gets stuck

Tutorial 09 has the full runbooks. Quick checklist:

```bash
# Is the task stuck?
kubectl -n <ns> get taskgraph <name> -o jsonpath='{.status.taskStatuses}' | jq

# Is the agent pod running?
kubectl -n <ns> get pods -l karo.dev/agentspec=<agent>

# What do the logs say?
karo logs <ns>/<agent>

# Is the mailbox backed up?
karo mailbox <ns> <agent>

# Is the operator healthy?
kubectl -n karo-system get pods
kubectl -n karo-system logs -l app.kubernetes.io/name=karo-operator | tail -50
```

## Cleaning up

At any point:

```bash
# Drop just the tutorial namespace (keeps the operator + cluster).
kubectl delete namespace karo-tutorial     # or pm-team, coding-team, etc.

# Or tear the whole cluster down.
make local-down
```

## Got stuck or found something rough?

These tutorials are also the validation harness for the implementation —
if a step doesn't behave the way the spec says it should, that's a bug.
Open an issue with the tutorial number and the step you got stuck on.
