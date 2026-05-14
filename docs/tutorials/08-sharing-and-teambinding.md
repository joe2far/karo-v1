# 08 — Sharing team configs and moving to production

Goal: package your team as a **shareable Helm chart** that contains no
credentials or provider-specific config, then use **TeamBindings** to wire it
into three environments — local kind (stub model), staging (real API keys),
and production EKS/GKE (IRSA / Workload Identity, gVisor sandboxing). The
same chart YAML works unchanged across all three.

This is the pattern that makes it safe to commit team configs to a public
repo and keep credentials private.

> **Status (v0.4.0-alpha):** the `TeamBinding` CRD and the AgentTeam
> `spec.requires` field both ship in v0.4.0-alpha (`review/05-verdict.md`
> C7). The AgentTeam controller computes `status.bindingRef` and
> `status.unsatisfiedRequires` from the matching TeamBinding in the same
> namespace; teams with any non-optional unbound requires move to
> `phase: Unbound`. The CLI `karo binding generate <team>` referenced
> below is still scaffolding work; you can hand-write the binding from
> the AgentTeam's `spec.requires` for now.

---

## The core idea: team chart + binding

```
┌────────────────────────────────────────────────────────────┐
│  Team chart (commit to public repo, share freely)          │
│  ─────────────────────────────────────────────────────────  │
│  AgentTeam     → declares spec.requires: [primary, cheap,  │
│                   github, team-chat, default]               │
│  AgentSpec(s)  → modelConfigRef.fromTeam: primary          │
│  ToolSet       → credentialSecret.fromTeam: github          │
│  AgentPolicy   → same across all envs                      │
│  Dispatcher    → same across all envs                      │
│  EvalSuite     → same across all envs                      │
└──────────────────────────────┬─────────────────────────────┘
                               │ helm install
                               ▼
┌────────────────────────────────────────────────────────────┐
│  TeamBinding (per environment — keep private)              │
│  ─────────────────────────────────────────────────────────  │
│  bindings.models:                                          │
│    - name: primary     → ModelConfigRef                    │
│    - name: cheap       → ModelConfigRef                    │
│  bindings.credentials:                                     │
│    - name: github      → SecretRef                         │
│  bindings.channels:                                        │
│    - name: team-chat   → AgentChannelRef                   │
│  bindings.sandboxes:                                       │
│    - name: default     → SandboxClassRef                   │
└────────────────────────────────────────────────────────────┘
```

The `fromTeam:` refs in the team chart are resolved at AgentInstance
creation time by looking up the matching TeamBinding. If the binding is
missing or incomplete, the AgentTeam reports `phase: Unbound` and the
admission webhook blocks pod creation — there is no silent fallback.

---

## Recommended repository layout

```
my-team/                             # ← shareable (public repo, OCI chart)
├── Chart.yaml
├── values.yaml                      # tunables only — NO secrets, NO provider names
├── README.md                        # what bindings the chart needs
└── templates/
    ├── agentteam.yaml               # spec.requires: [primary, cheap, github, team-chat, default]
    ├── agentspec-coder.yaml         # modelConfigRef.fromTeam: primary
    ├── agentspec-reviewer.yaml      # modelConfigRef.fromTeam: cheap
    ├── toolset-github.yaml          # credentialSecret.fromTeam: github
    ├── agentchannel-teamchat.yaml   # platformSecret.fromTeam: team-chat
    ├── dispatcher.yaml
    ├── agentpolicy.yaml
    └── evalsuite.yaml

my-team-bindings/                    # ← private (never push secrets here)
├── kind/                            # local dev — stub model, fake creds
│   ├── kustomization.yaml
│   ├── teambinding.yaml
│   ├── modelconfig-stub.yaml
│   ├── secret-github-fake.yaml
│   └── agentchannel-noop.yaml
├── staging/                         # real model, real Slack, sandboxed
│   ├── kustomization.yaml
│   ├── teambinding.yaml
│   ├── modelconfig-sonnet-staging.yaml
│   ├── modelconfig-flash-staging.yaml
│   ├── sealed-secrets/
│   │   ├── github-token.yaml        # bitnami-labs/sealed-secrets
│   │   └── slack-bot.yaml
│   ├── agentchannel-slack.yaml
│   └── sandboxclass-runc.yaml
└── prod/                            # IRSA/WI, gVisor, sealed-secrets
    ├── kustomization.yaml
    ├── teambinding.yaml
    ├── modelconfig-claude-prod.yaml  # provider: bedrock, roleArn: …
    ├── modelconfig-flash-prod.yaml   # provider: vertex, WI annotation
    ├── sealed-secrets/
    │   ├── github-token.yaml
    │   └── slack-bot.yaml
    ├── agentchannel-slack-prod.yaml
    └── sandboxclass-gvisor.yaml
```

---

## Steps

We'll build the PM team from [tutorial 06](./06-pm-team-jira.md) as the
shareable artifact. The same steps apply to any team.

### 1. Build the shareable team chart

Create `my-team/Chart.yaml`:

```yaml
apiVersion: v2
name: pm-team
description: PM agent team — epic creation, CR review, backlog refinement
version: 0.1.0
appVersion: v1alpha1
```

Create `my-team/values.yaml` (tunables only, no secrets):

```yaml
# values.yaml — safe to commit, no secrets here
team:
  name: pm-team
  namespace: pm-team
  maxInstances:
    epics: 1
    stories: 1
    backlog: 1
    reporter: 1
    crReviewer: 2     # allow up to 2 concurrent CR reviews
    deployApprover: 1
  cooldownSeconds: 180
  maxContextTokens: 100000
  approvals:
    timeoutMinutes: 480
    onTimeout: Escalate
```

Create `my-team/templates/agentteam.yaml` — note the `spec.requires` block
and the `fromTeam:` refs in the AgentSpecs:

```yaml
---
# agentteam.yaml
apiVersion: karo.dev/v1alpha1
kind: AgentTeam
metadata:
  name: {{ .Values.team.name }}
  namespace: {{ .Values.team.namespace }}
spec:
  description: "PM agent team. Requires a TeamBinding to activate."
  agents:
    - agentSpecRef: { name: epic-creator }
      role: orchestrator
    - agentSpecRef: { name: story-creator }
      role: executor
    - agentSpecRef: { name: backlog-refiner }
      role: reviewer
    - agentSpecRef: { name: progress-reporter }
      role: reviewer
    - agentSpecRef: { name: cr-reviewer }
      role: reviewer
    - agentSpecRef: { name: deploy-approver }
      role: reviewer
  requires:
    - name: primary       # heavy model for impl/design
    - name: cheap         # lighter model for review/eval
    - name: github        # credential for GitHub MCP tool
      optional: true      # optional — team works without it, just no GitHub tools
    - name: team-chat     # AgentChannel for approval notifications
      optional: true      # optional — approvals fall back to webhook
    - name: default       # SandboxClass — required in production, optional locally
      optional: true
  dispatcherRef:
    name: pm-router
  policyRef:
    name: pm-policy
```

Create `my-team/templates/agentspec-cr-reviewer.yaml` — using `fromTeam:`
so no real credential is named in this file:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: cr-reviewer
  namespace: {{ .Values.team.namespace }}
  labels:
    team: pm
    role: reviewer
spec:
  modelConfigRef:
    fromTeam: primary              # ← resolved by TeamBinding at runtime
  systemPrompt:
    inline: |
      You are a cr-reviewer agent. Produce a structured code/design review
      with: Summary, Issues Found, Impact Scope, Verdict (APPROVED /
      CHANGES REQUESTED).
  capabilities:
    - name: review
      skillPrompt:
        inline: |
          Review the described change request. Output: Summary, Issues,
          Impact, Verdict.
  runtime:
    image: ghcr.io/joe2far/karo-harness-claude-code:local
    resources:
      requests: { cpu: "100m", memory: "256Mi" }
      limits:   { cpu: "1",    memory: "1Gi" }
  maxContextTokens: {{ .Values.team.maxContextTokens }}
  onContextExhaustion: checkpoint
  dispatchable: true
  scaling:
    minInstances: 0
    maxInstances: {{ .Values.team.maxInstances.crReviewer }}
    startPolicy: OnDemand
    cooldownSeconds: {{ .Values.team.cooldownSeconds }}
```

Add similar `fromTeam:` refs for all other AgentSpecs and for the ToolSet.

### 2. Create the kind binding (local dev)

`my-team-bindings/kind/modelconfig-stub.yaml`:

```yaml
---
# provider: stub — no API key needed
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: stub-primary
  namespace: pm-team
spec:
  provider: stub
  stub:
    latencyMs: 250
    responses:
      - matchTaskType: review
        body: "[STUB/primary] Review: {{ .task.title }} — APPROVED"
      - default: "[STUB/primary] {{ .task.title }} — done"
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: stub-cheap
  namespace: pm-team
spec:
  provider: stub
  stub:
    latencyMs: 100
    responses:
      - default: "[STUB/cheap] {{ .task.title }} — done"
```

`my-team-bindings/kind/secret-github-fake.yaml`:

```yaml
---
# Fake GitHub token for local dev — does not connect to GitHub
apiVersion: v1
kind: Secret
metadata:
  name: github-fake
  namespace: pm-team
type: Opaque
stringData:
  GITHUB_TOKEN: "github_pat_FAKE_LOCAL_DEV_ONLY"
```

`my-team-bindings/kind/agentchannel-noop.yaml`:

```yaml
---
# No-op channel — notifications are logged but not delivered anywhere
apiVersion: karo.dev/v1alpha1
kind: AgentChannel
metadata:
  name: noop-channel
  namespace: pm-team
spec:
  platform:
    type: webhook
    webhook:
      outboundUrl: "http://localhost/dev-null"
      inboundUrl: "http://localhost/dev-null"
      authSecret:
        name: noop-secret
        key: SECRET
  inbound:
    defaultTeamRef:
      name: pm-team
    mode: human-override
  outbound:
    notifyOn: []
    format: minimal
  approvals:
    enabled: false
    timeoutMinutes: 60
    onTimeout: Approve         # auto-approve locally — no blocking
```

`my-team-bindings/kind/teambinding.yaml` — the glue:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TeamBinding
metadata:
  name: pm-team-kind
  namespace: pm-team
spec:
  teamRef:
    name: pm-team
  bindings:
    models:
      - name: primary           # logical name from AgentTeam.spec.requires
        modelConfigRef:
          name: stub-primary    # real resource name in this namespace
      - name: cheap
        modelConfigRef:
          name: stub-cheap
    credentials:
      - name: github
        secretRef:
          name: github-fake
    channels:
      - name: team-chat
        agentChannelRef:
          name: noop-channel
    # sandboxes: not specified — "default" is optional, so Unbound is fine
```

`my-team-bindings/kind/kustomization.yaml`:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: pm-team
resources:
  - modelconfig-stub.yaml
  - secret-github-fake.yaml
  - agentchannel-noop.yaml
  - noop-secret.yaml           # create this: Secret name: noop-secret, key: SECRET
  - teambinding.yaml
```

### 3. Bring up locally

```bash
# Install the team chart (no credentials in it)
helm install pm-team ./my-team \
  --namespace pm-team --create-namespace

# Apply the kind binding (this is what wires model + credentials)
kubectl apply -k my-team-bindings/kind/

# Wait for the AgentTeam to resolve bindings
kubectl wait --for=condition=BindingsResolved agentteam/pm-team \
  --namespace pm-team --timeout=60s

# Confirm all required bindings are satisfied
kubectl -n pm-team get agentteam pm-team \
  -o jsonpath='{.status.unsatisfiedRequires}{"\n"}'
# [] — empty means all required bindings are met

# The team is live. Sling a task.
karo sling pm-team/cr-reviewer "Review PR #100 for JIRA-42" --type review
```

### 4. Create the production binding (EKS)

`my-team-bindings/prod/modelconfig-claude-prod.yaml`:

```yaml
---
# IRSA-backed Bedrock access — no static API key
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-prod
  namespace: pm-team
  annotations:
    eks.amazonaws.com/role-arn: "arn:aws:iam::123456789:role/karo-bedrock"
spec:
  provider: bedrock
  name: anthropic.claude-3-5-sonnet-20241022-v2:0
  bedrock:
    region: us-east-1
    roleArn: "arn:aws:iam::123456789:role/karo-bedrock"
  parameters:
    maxTokens: 8192
    temperature: 0.2
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-flash-prod
  namespace: pm-team
  annotations:
    eks.amazonaws.com/role-arn: "arn:aws:iam::123456789:role/karo-bedrock"
spec:
  provider: bedrock
  name: amazon.nova-lite-v1:0     # cheap model for review tasks
  bedrock:
    region: us-east-1
    roleArn: "arn:aws:iam::123456789:role/karo-bedrock"
  parameters:
    maxTokens: 4096
    temperature: 0.3
```

`my-team-bindings/prod/sandboxclass-gvisor.yaml`:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: SandboxClass
metadata:
  name: gvisor-standard
  namespace: pm-team
spec:
  runtimeClassName: gvisor         # cluster must have gVisor installed
  networkPolicy:
    allowEgress:
      - cidr: "0.0.0.0/0"
        ports: [{ port: 443, protocol: TCP }]   # HTTPS only
    denyIngress: true
  resourceLimits:
    cpu: "2"
    memory: "4Gi"
    ephemeralStorage: "10Gi"
```

`my-team-bindings/prod/teambinding.yaml`:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TeamBinding
metadata:
  name: pm-team-prod
  namespace: pm-team
spec:
  teamRef:
    name: pm-team
  bindings:
    models:
      - name: primary
        modelConfigRef:
          name: claude-prod
      - name: cheap
        modelConfigRef:
          name: claude-flash-prod
    credentials:
      - name: github
        secretRef:
          name: github-token-sealed      # applied by sealed-secrets controller
    channels:
      - name: team-chat
        agentChannelRef:
          name: slack-prod
    sandboxes:
      - name: default
        sandboxClassRef:
          name: gvisor-standard
```

### 5. Bring up on EKS (or GKE)

```bash
# Target the production cluster
kubectl config use-context eks-prod

# Ensure KARO operator is installed
helm install karo oci://ghcr.io/joe2far/charts/karo \
  --namespace karo-system --create-namespace --version 0.4.0

# Install the team chart — same chart, same namespace, different context
helm install pm-team ./my-team \
  --namespace pm-team --create-namespace

# Apply the production binding
kubectl apply -k my-team-bindings/prod/

# Sealed secrets controller decrypts the secrets
# Then verify:
kubectl wait --for=condition=BindingsResolved agentteam/pm-team \
  --namespace pm-team --timeout=90s

# Sling a task — exact same command, different cluster
karo --context eks-prod sling pm-team/cr-reviewer \
  "Review PR #456 for JIRA-789" --type review
```

The only difference between kind and prod is the TeamBinding. The team chart
hasn't changed a character.

---

## GKE variant (Workload Identity)

On GKE, replace the Bedrock `ModelConfig` with a Vertex one and annotate the
AgentSpec's ServiceAccount:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: gemini-prod
  namespace: pm-team
spec:
  provider: vertex
  name: gemini-2.0-flash-exp
  vertex:
    project: my-gcp-project
    location: us-central1
    serviceAccountEmail: karo-agent@my-gcp-project.iam.gserviceaccount.com
  parameters:
    maxTokens: 4096
    temperature: 0.3
```

Bind it in the GKE TeamBinding:

```yaml
    models:
      - name: cheap
        modelConfigRef:
          name: gemini-prod
```

The AgentInstance controller automatically adds the Workload Identity
annotation to the pod's ServiceAccount when the ModelConfig uses a Vertex
provider with a `serviceAccountEmail`.

---

## Environment comparison table

| Concern | `kind` (local) | `staging` (EKS/GKE) | `prod` (EKS/GKE) |
|---------|---------------|---------------------|-----------------|
| `models.primary` | `provider: stub` | `provider: anthropic` (direct key) | `provider: bedrock` (IRSA) / `provider: vertex` (WI) |
| `models.cheap` | `provider: stub` | `provider: openai` (direct key) | `provider: bedrock` Nova Lite / Gemini Flash |
| `credentials.github` | fake Secret | sealed-secrets GitHub PAT | sealed-secrets GitHub PAT |
| `channels.team-chat` | no-op log channel | real Slack AgentChannel | real Slack AgentChannel |
| `sandboxes.default` | not set (optional) | `runtimeClassName: ""` (runc) | `runtimeClassName: gvisor` |
| Stub provider allowed? | ✅ | ❌ (`disable-stub-provider: "true"`) | ❌ |

The team chart sees none of these differences. The binding is the only thing
that changes.

---

## Git workflow for keeping secrets private

```
# public repo (GitHub, GitLab, etc.)
git remote add origin https://github.com/myorg/pm-team-chart

# Track only the shareable chart
echo "my-team-bindings/" >> .gitignore
git add my-team/ README.md
git commit -m "Add PM team chart v0.1.0"
git push

# private repo or vault — secrets live here
cd my-team-bindings/
git init
git remote add origin git@github.com:myorg/pm-team-bindings-private
# Optionally: add kubeseal to encrypt secrets at rest even in the private repo
```

For SRE / platform teams who want to share the bindings skeleton without
exposing values, use `karo binding generate`:

```bash
# Generate a TeamBinding skeleton from the AgentTeam's spec.requires
karo binding generate pm-team --namespace pm-team

# Output:
# apiVersion: karo.dev/v1alpha1
# kind: TeamBinding
# metadata:
#   name: pm-team-<env>
#   namespace: pm-team
# spec:
#   teamRef:
#     name: pm-team
#   bindings:
#     models:
#       - name: primary       # FILL IN: modelConfigRef.name
#       - name: cheap         # FILL IN: modelConfigRef.name
#     credentials:
#       - name: github        # FILL IN: secretRef.name (optional)
#     channels:
#       - name: team-chat     # FILL IN: agentChannelRef.name (optional)
#     sandboxes:
#       - name: default       # FILL IN: sandboxClassRef.name (optional)
```

The skeleton carries no real values — hand it to a new team member and they
fill in what they have.

---

## Troubleshooting

### AgentTeam is stuck `Unbound`

```bash
kubectl -n pm-team get agentteam pm-team \
  -o jsonpath='{.status.unsatisfiedRequires}{"\n"}'
# ["primary","cheap"]  ← these two required bindings have no matching entry
```

Either the TeamBinding doesn't exist yet, or its `bindings.models[].name`
doesn't match the AgentTeam's `spec.requires[].name` exactly (case-sensitive).

```bash
kubectl -n pm-team get teambinding
kubectl -n pm-team describe teambinding pm-team-kind
```

### Agent pod starts but fails with "model config not found"

The TeamBinding exists but the `modelConfigRef.name` it points at doesn't
exist in the namespace:

```bash
kubectl -n pm-team get modelconfig
# The name in teambinding.yaml must match exactly
```

### Sealed-secrets not decrypting

The sealed-secrets controller must be installed in the target cluster, and
the sealed secret must be encrypted with that cluster's public key:

```bash
kubectl get pods -n kube-system | grep sealed-secrets
kubeseal --fetch-cert > cluster-cert.pem
kubeseal --cert cluster-cert.pem < github-token-plain.yaml > github-token.yaml
```

### `helm install` fails with "CRDs not found"

KARO's CRDs must be installed before the team chart. Run `helm install karo`
in `karo-system` first.

---

## What's next

- [Tutorial 09](./09-alerting-and-ops.md) — add Prometheus alerting for stuck
  tasks, set up a runbook for stuck harnesses, and learn how to manually
  intervene in a stalled agent.
- For a complete production hardening checklist see the
  [EKS deployment guide](../eks-deployment-guide.md) and
  [GKE deployment guide](../gke-deployment-guide.md).
