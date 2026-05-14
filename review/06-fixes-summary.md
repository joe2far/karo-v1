# KARO — Fixes Applied On This Branch

This document records the seven fix commits applied to `claude/karo-end-to-end-review-UmIo2` during the review.

## Critical fixes (matched 1:1 to the verdict's C1–C3)

### C2 — Configurable sidecar/channel-gateway/loop-trigger image refs (`842d56f`)

The operator hardcoded three image paths under `ghcr.io/karo-dev/*` that no registry hosts. Switch to env-var-driven config with sane defaults under `ghcr.io/joe2far/*` (matching this repo's image-publishing convention). Helm `values.yaml` adds an `images.*` block; `hack/local/values-local.yaml` pins to `:local` so `make local-up` and the operator agree on the same image tags.

**After this fix:** the local dev path's first agent pod no longer hits `ImagePullBackOff` on the sidecar.

**Note:** the underlying Dockerfiles for `karo-channel-gateway` and `karo-loop-trigger` still don't exist in this repo — that's a separate follow-up. Their image refs are now overridable so platform teams can point at their own implementations.

### C1 — Per-AgentSpec ServiceAccount + Role + RoleBinding (`56df618`)

`buildPod` was creating pods without setting `Spec.ServiceAccountName`, so every agent pod ran under the namespace `default` SA which has zero `karo.dev/*` permissions. Every MCP tool call from the sidecar returned 403.

Added `internal/controller/agent_rbac.go` (new file, 207 LOC) with `EnsureAgentRBAC`, which provisions per AgentSpec:

- `ServiceAccount karo-agent-<agentSpec>`
- `Role karo-agent-<agentSpec>` with exactly the verbs the 8 MCP tools need
- `RoleBinding karo-agent-<agentSpec>`

All three are owned by the AgentSpec so they cascade-delete on `kubectl delete agentspec`.

The AgentInstance reconciler now calls `EnsureAgentRBAC` before pod build; the SA name flows through `EffectiveBindings.ServiceAccountName` onto `pod.Spec.ServiceAccountName`. The operator's ClusterRole gains `roles/rolebindings` verbs.

**After this fix:** `karo_poll_mailbox` succeeds (assuming the sidecar image now exists thanks to C2).

### C3 — Model credential injection by provider (`9734e5c`)

`buildPod` was setting `KARO_MODEL_CONFIG=<name>` and nothing else from the ModelConfig. The harnesses expected `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` / `CLAUDE_CODE_USE_BEDROCK` / etc., none of which were injected. Phase 3.4 documented all 7 model paths as Not Wired.

Added `internal/controller/agent_credentials.go` (new file, 166 LOC) with `modelProviderEnv` + `modelProviderSAAnnotations`. The reconciler resolves the full `ModelConfig` in `resolveEffectiveBindings`, passes provider-specific annotations through to `EnsureAgentRBAC` (so the SA gets IRSA for Bedrock, Workload Identity for Vertex), and threads the provider-specific env vars through `buildPod`.

Per-provider behaviour:

| Provider | Env vars injected | SA annotation |
|---|---|---|
| `anthropic` | `ANTHROPIC_API_KEY` (SecretKeyRef), `ANTHROPIC_BASE_URL` (when gatewayed) | — |
| `openai` | `OPENAI_API_KEY` (SecretKeyRef), `OPENAI_BASE_URL` (self-hosted / gateway) | — |
| `bedrock` / `aws-bedrock` | `AWS_REGION, AWS_BEDROCK_MODEL_ID, CLAUDE_CODE_USE_BEDROCK=1` | `eks.amazonaws.com/role-arn: <IRSA>` |
| `vertex` / `google-vertex` | `CLOUD_ML_REGION, ANTHROPIC_VERTEX_PROJECT_ID, GOOGLE_CLOUD_PROJECT, GOOGLE_CLOUD_LOCATION, CLAUDE_CODE_USE_VERTEX=1, GOOGLE_GENAI_USE_VERTEXAI=true` | `iam.gke.io/gcp-service-account: <GSA>` |

Provider name aliases (`aws-bedrock`/`google-vertex`) are normalized so the spec-doc vs. code-enum drift no longer matters at runtime.

The new `validateProviderForCredentials` surfaces a `ModelConfigInvalid` Warning event when the provider config is internally inconsistent (e.g. `provider: bedrock` with no `spec.bedrock` block), so the user gets a clue without reading agent-container logs.

**Tests added:** `internal/controller/agent_credentials_test.go` covers 6 provider scenarios + the validator (18 sub-tests, all green).

**After this fix:** end-to-end model calls work for all four provider families.

## High-priority fixes (matched to H1–H3 from the verdict)

These were applied earlier in the review, before the Critical-fix phase.

### H1 — `karo_add_task` cycle bypass (`70e2a5b`)

`internal/runtime/tools.go:405` now runs `dag.ValidateNoCycles` before persist. Cycle-injecting agent calls are rejected synchronously with a clear error. Also added `internal/dag/validator_test.go` (7 test cases, was zero before).

### H2 — SandboxClass enforcement was dead code (`c51dc5a`)

`buildPod` now resolves the SandboxClass at bind time and:
- Stamps `pod.Spec.RuntimeClassName` from `SandboxClass.spec.runtimeClassName` (gVisor / Kata now actually applies).
- Stamps `karo.dev/sandbox-class: <name>` on pod labels so the NetworkPolicy created by `internal/network/policy.go` actually selects the pod.

### H3 — Sample manifest enum mismatch (`83a623b`)

`config/samples/agentmailbox-sample.yaml` now uses `delivery.type: pull` (the CRD's actual enum) instead of `polling` (the spec doc's enum). Also fixed the CI matrix to build the `harness/codex` and `harness/gemini-cli` images that were added 2026-05-13.

---

## What's still open from the verdict

The five remaining Critical issues (C4–C7) are described in `review/05-verdict.md`. Brief recap:

- **C4 — Stub model provider missing.** Need `provider: stub` + `StubConfig` + the `karo.dev/disable-stub-provider` namespace gate. ~3 days.
- **C5 — Observability is fiction.** Zero custom Prometheus metrics emitted; alerts and dashboards reference non-existent names. ~1–2 weeks.
- **C6 — No webhook handlers.** Decide: implement the spec's webhooks, or retire the chart's webhook plumbing. ~1 day or ~1 week.
- **C7 — `TeamBinding` CRD missing.** Whole sharing model unbuildable. ~1 week.

The 13 High-priority items (H4–H13, of which H1/H2/H3 are now done) are also still open: eval-gate retry budget, message-delivery dedup, AgentMailbox watch on AgentInstance, llm-route mode, reviewer artifact handoff, AgentLoop event triggers, AgentChannel approval resolution, tutorial accuracy, etc.

---

## End-to-end state after C1+C2+C3

Following tutorial 01 on a fresh `make local-up` cluster, an agent pod should now:

1. Pull both the harness image and the sidecar image successfully (C2).
2. Start with `Spec.ServiceAccountName = karo-agent-<name>`; the agent-runtime-mcp sidecar's first `karo_poll_mailbox` succeeds against the API (C1).
3. The agent container has `ANTHROPIC_API_KEY` mounted from the secret the tutorial said to create (C3). The first model call succeeds.
4. Apply a SandboxClass with `runtimeClassName: gvisor` and the pod actually runs on gVisor; declare egress restrictions and they actually apply (H2).
5. Submit a `karo sling` task to a TaskGraph with `allowAgentMutation: true` — if the agent tries to introduce a cycle via `karo_add_task`, the call is rejected (H1).

What still won't work end-to-end without C4–C7 follow-up:

- `karo dev up` with no real API keys (needs stub provider, C4).
- Anyone observing the operator via the Grafana dashboard (needs metrics, C5).
- `helm install karo charts/karo/` with defaults (needs webhook story resolved, C6) — workaround `--set webhook.enabled=false` still applies.
- The shareable team-chart-plus-binding story (needs TeamBinding, C7).
- AgentLoop event/webhook triggers, AgentChannel approval resolution, etc. (H-list).

**Recommendation unchanged from the verdict: don't share yet — but C1+C2+C3 are the foundation everything else stands on, and they're done.**
