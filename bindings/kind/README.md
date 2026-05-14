# `bindings/kind`

The local-kind binding for `charts/sample-team`. **Apply this in the
team's namespace AFTER installing the team chart**:

```sh
helm install sample-team charts/sample-team -n karo-demo --create-namespace
kubectl apply -f bindings/kind/ -n karo-demo
```

## What this binding does

- Creates a `ModelConfig main` with `provider: stub`, so the agent
  pods' Anthropic / OpenAI API calls land on the sidecar's stub HTTP
  shim and return canned per-task-type responses (`internal/runtime/stub.go`).
- Creates a `TeamBinding sample-team-kind` that satisfies the team's
  `requires.models[main]`. The optional requires (github-pat,
  approvals, default sandbox) are left unbound; the team still goes
  Ready since they are marked optional.

## What's deliberately missing

- **No real API key.** This is the whole point of the stub provider.
  `karo dev up` works without ever exchanging a real Anthropic /
  OpenAI / Bedrock / Vertex token.
- **No Slack channel.** The optional `approvals` require stays unbound;
  no actual Slack workspace is contacted. The AgentChannel approval
  flow can still be exercised via `kubectl annotate` against the
  TaskGraph.
- **No SandboxClass.** Pods run with the default Kubernetes runtime.
  Switch to `bindings/eks/` or `bindings/gke/` for gVisor isolation.

## Verifying

```sh
kubectl get agentteam sample-team -n karo-demo -o yaml | yq .status
# Expected:
#   phase: Ready
#   bindingRef:
#     name: sample-team-kind
#   unsatisfiedRequires:
#     - channels/approvals
#     - credentials/github-pat
#     - sandboxes/default
```

The three unsatisfiedRequires lines are *informational*: they're all
optional, so they don't gate readiness. Apply the matching binding
entries to make them disappear.
