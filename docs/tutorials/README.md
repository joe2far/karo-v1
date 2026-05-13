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

## Prerequisites

You need a Mac or Linux machine with:

- Docker (or Colima) running
- [`kind`](https://kind.sigs.k8s.io/) 0.20+
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/) 1.28+
- [`helm`](https://helm.sh/) 3+
- An `ANTHROPIC_API_KEY` if you want the agent to actually call a model.
  The tutorials work without one — the agent pod will start, just won't
  produce useful output.

Everything else (cert-manager, the operator, the agent harness image, the
`karo` CLI) is set up by the tutorial steps.

## The tutorials

| #  | Tutorial | What you'll learn |
|----|----------|-------------------|
| 00 | [Install KARO locally](./00-install-karo-locally.md) | Bring up a kind cluster, install the operator, put the `karo` CLI on your PATH, verify the install. |
| 01 | [Your first agent](./01-your-first-agent.md) | Build a single-agent setup from scratch: `ModelConfig`, `AgentSpec`, `AgentTeam`, `Dispatcher`. Send your first task with `karo sling`. |
| 02 | [Teams and capability routing](./02-teams-and-capability-routing.md) | Add a second agent. Route `design` tasks to a planner and `impl` tasks to a coder using `Dispatcher.capabilityRoutes`. |
| 03 | [TaskGraphs, dependencies, and eval gates](./03-taskgraphs-and-eval-gates.md) | Define a real DAG: a `design` task that an `impl` task depends on, with an `EvalSuite` gate that holds the work back until quality criteria pass. |
| 04 | [Memory, tools, and policy](./04-memory-tools-and-policy.md) | Give agents persistent memory (`MemoryStore`), MCP tools (`ToolSet`), and guardrails (`AgentPolicy` — model allowlists, loop limits, audit). |
| 05 | [Loops and human-in-the-loop](./05-loops-and-channels.md) | Schedule autonomous runs with `AgentLoop` (cron + event triggers). Add a Slack `AgentChannel` so the agent escalates approval tasks to a human. |

After tutorial 05 you've touched every v1alpha1 CRD that has a runtime
role and you've seen how they compose.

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
resources in a single namespace (`karo-tutorial`) so cleanup is one
command.

## The `karo` CLI

These tutorials lean heavily on a small CLI shipped with the repo:

```
./hack/local/karo list                              # what's running
./hack/local/karo agents [<ns>]                     # AgentSpecs
./hack/local/karo mailbox [<ns>] [<agent>]          # pending message counts
./hack/local/karo sling <ns>/<agent> "<task>"       # dispatch a one-task TaskGraph
./hack/local/karo logs <ns>/<agent>                 # tail the agent's pod
./hack/local/karo describe <ns>/<agent>             # AgentInstance + pod detail
```

Tutorial 00 puts it on your `PATH` so you can drop the `./hack/local/`
prefix. From there every tutorial assumes you can just type `karo …`.

## Cleaning up

At any point:

```bash
# Drop just the tutorial namespace (keeps the operator + cluster).
kubectl delete namespace karo-tutorial

# Or tear the whole cluster down.
make local-down
```

## Got stuck or found something rough?

These tutorials are also the validation harness for the implementation —
if a step doesn't behave the way the spec says it should, that's a bug.
Open an issue with the tutorial number and the step you got stuck on.
