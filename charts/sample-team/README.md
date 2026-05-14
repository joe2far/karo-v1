# `charts/sample-team`

A minimal shareable KARO team. Two agents (implementer + reviewer), one
dispatcher, no secrets, no environment-specific ModelConfig. This chart
is the canonical "publishable team" example referenced by spec §11 and
`CLAUDE.md`.

## What this ships

- `AgentTeam sample-team`
  - `spec.requires.models[main]` (non-optional)
  - `spec.requires.credentials[github-pat]` (optional)
  - `spec.requires.channels[approvals]` (optional)
  - `spec.requires.sandboxes[default]` (optional)
- Two `AgentSpec` (implementer + reviewer) referencing
  `modelConfigRef: { name: main }`. A `TeamBinding` in your namespace
  creates the concrete `ModelConfig main`.
- One `Dispatcher sample-team-dispatcher` with capability routing.

## What this does NOT ship

Anything environment-specific. No `ModelConfig`, no `Secret`, no
`AgentChannel`, no `SandboxClass`. Those live in a TeamBinding under
`bindings/`:

- `bindings/kind/` — stub model provider; demo-grade fake credentials;
  no Slack; no gVisor. Suitable for `karo dev up`.
- `bindings/eks/` — real Anthropic via IRSA on EKS; sealed-secrets PAT;
  gVisor sandbox; Slack channel.
- `bindings/gke/` — same, on GKE with Workload Identity.

## Usage

```sh
# 1. Install the team
helm install sample-team charts/sample-team \
  -n karo-demo --create-namespace

# 2. Apply the binding that supplies the team's requires
kubectl apply -f bindings/kind/ -n karo-demo

# 3. Watch the team go from Unbound -> Ready
kubectl get agentteam -n karo-demo -w

# 4. Submit a task
karo sling sample-team "write a hello-world function" -n karo-demo
```

Without step 2, `AgentTeam.status.phase=Unbound`,
`AgentInstance.status.conditions[BindingUnsatisfied]=False`, and the
agent pods stay un-created. That's the intended fail-fast behaviour.

## Stub-mode quickstart (no API key required)

`bindings/kind/` uses `ModelConfig.spec.provider: stub` which routes
the agent containers' Anthropic / OpenAI API calls to the sidecar's
canned-response shim (see `internal/runtime/stub.go`). The whole loop
runs offline with no real model credentials.
