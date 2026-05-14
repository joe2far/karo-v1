# KARO — Phase 3 Skills & Coding-Agent Integration

The instruction was: prove KARO is not just plumbing. The user wanted to know whether the dev-team end-to-end demo actually works, whether skills are first-class, and how the model-routing matrix looks (Anthropic / Bedrock / Vertex / OpenAI / local CLI / self-hosted).

Per the user's earlier choice (Phase 0 question 1), Phase 3.3 is **static-only**: I traced the code paths, did not apply manifests to a live cluster.

The Phase 3 headline: **the dev-team scenario will not run today, end-to-end, in any of three independent ways. Plus the model-routing matrix is empty — none of the seven paths work without manual harness image hacks.**

---

## 3.1 Skills — *not first-class*

### Today's state

The closest thing to a skill in v0.4.0-alpha is `AgentCapability.skillPrompt`. Path:

- `api/v1alpha1/agentspec_types.go:57–62` defines `AgentCapability{Name, SkillPrompt *SystemPromptConfig, RequiredTools []string}`.
- Dispatcher resolves the capability per task: `internal/controller/dispatcher_controller.go:125–131` finds the matching capability (by `task.type`) and writes `mailbox.spec.skillPrompt = <string>` into the next mailbox message.
- The harness's task-prompt builder concatenates this string into the prompt fed to the agent CLI.

`AgentConfigFiles` mounts ConfigMaps into the pod (`agentinstance_controller.go` L456–474) for `SOUL.md`, `CLAUDE.md`, `AGENTS.md`, `GEMINI.md`, `CLAW.md` — but these are *workspace instructions*, not skills. Harnesses look for them as system-prompt overlays; there's no convention for "skill X lives at `/workspace/skills/X/SKILL.md`".

No `Skill` CRD, no `skillRef`, no eval-cases-attached-to-skill, no cross-team sharing.

The spec doc acknowledges the gap (`docs/karo-spec-v0.4.0-alpha.md` ~L4714: "Skills/plugins system is incomplete — no bundled registry or marketplace"; ~L6009 lists `Skill` CRD as future work).

### Verdict

**Not first-class.** What exists today is sufficient for "give an agent a different prompt depending on task type" but does not enable: reusing a skill across teams, attaching eval cases to a skill, sharing a skill via OCI, or pinning skill versions.

### Recommended addition (smallest viable surface)

A new `Skill` CRD + a new optional `skillRef` field on `AgentCapability`.

```yaml
apiVersion: karo.dev/v1alpha1
kind: Skill
metadata:
  name: code-review
  namespace: shared-skills
spec:
  description: "Review PRs, assess quality, recommend improvements"
  prompt:
    inline: "You are a code reviewer..."   # or configMapRef
  requiredTools: ["github"]                  # advisory; AgentCapability still grants
  evalCases:
    - input: "Review this PR: https://..."
      expect: { contains: "Approved" }      # reuses EvalSuite assertion types
```

Update `AgentCapability` to allow `skillRef: { name, namespace? }` alongside the current `skillPrompt`. Dispatcher would resolve `skillRef → Skill.spec.prompt` at route time and write it into the mailbox message just as it does today. **Net change to harnesses: zero** — the mailbox `skillPrompt` string field stays the same.

Rough cost: ~80 LOC `skill_types.go`, ~120 LOC `skill_controller.go` (validation + status), ~20 LOC dispatcher delta, one webhook (defaulting) if we add one. Less than a day's work.

Why not the alternatives:

- *ToolSet variant*: conflates MCP server provisioning with prompt content. Eval cases would have nowhere clean to live. Pass.
- *Filesystem convention (`/workspace/skills/<name>/SKILL.md`)*: no admission validation, no namespace-scoped sharing, no version pinning. Works for personal experiments, not for a platform.

I'm not implementing this in the review — Phase 5 fix plan will list it as a high-priority follow-up.

---

## 3.2 Coding-agent harnesses

The repo has six harnesses (two more than the README claims): `claude-code`, `claw-code`, `codex`, `gemini-cli`, `goose`, `open-code`. All follow the same shape: install the agent CLI in a container, wait for the MCP sidecar on `:9091/readyz`, render an MCP config from env vars, poll mailbox in a bash loop, run the task with the agent CLI, report status.

Per-harness highlights from the inventory ([INV §5.8]):
- **claude-code**: `npm i -g @anthropic-ai/claude-code`. `bootstrap-claude-code.sh` does `claude -p "Call karo_poll_mailbox" --allowedTools "mcp__agent-runtime-mcp__karo_poll_mailbox" --max-turns 2`, then on a hit runs `claude -p "$TASK_PROMPT" --allowedTools "mcp__*,Read,Edit,Write,Bash,Search,Glob,Grep" --max-turns 50`. Supports Vertex/Bedrock routing via native CLI env vars (`CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_BEDROCK`).
- **claw-code**: Rust reimplementation, same flags + behaviour. Symlinks `CLAUDE.md → CLAW.md` for compat. Append-system-prompt from `SOUL.md`.
- **codex**: OpenAI Codex CLI. Pod-level sandbox is primary boundary; CLI invoked with `--dangerously-bypass-approvals-and-sandbox`. Supports Azure OpenAI and OpenAI-compatible base URLs.
- **gemini-cli**: `@google/gemini-cli`. Supports Vertex via `GOOGLE_GENAI_USE_VERTEXAI=true`.
- **goose**: Uses upstream `ghcr.io/block/goose:latest`. Renders `~/.config/goose/config.yaml` from env vars. Supports anthropic/openai/bedrock/vertex/ollama/azure.
- **open-code**: `npm i -g opencode-ai`. Auto-detects provider from env vars.

### Does the dev-team scenario's tooling exist in any harness?

The acceptance scenario needs: clone a git repo, implement a feature on a branch, open a PR, run tests, review the PR.

| Capability | Available? | Evidence |
|---|---|---|
| **Workspace clone** | ❌ No. `internal/git/injector.go:12–26` only configures git **credentials** (writes `~/.git-credentials`, sets `credential.helper: store`). It does not `git clone` anything. The agent prompt has to drive the clone — and that requires a tool that can run `git clone`. The only harness with a shell-capable tool is goose (auto-built-in), claude-code (`Bash`), claw-code (`Bash`), codex (`shell`), gemini-cli (built-in `shell`), open-code (built-in `bash`). So `Bash` is the cloning vehicle. OK, but: there's nothing in the harness images that knows where the target repo is. The task description has to contain the URL. |
| **`gh` CLI baked in** | ❌ No. Searched every harness Dockerfile. None install `gh`. None install `gh-mcp-server`. |
| **GitHub MCP server in-cluster** | ❌ No. `examples/dev-team/02-infrastructure.yaml:88–91` declares a ToolSet entry: `transport: streamable-http, endpoint: http://github-mcp-server.dev-team.svc:8080`. **No Deployment/Service named `github-mcp-server` is created by any manifest in `examples/dev-team/`, nor by the operator, nor by any Dockerfile in the repo.** The endpoint resolves to NXDOMAIN. Agents will try to call the tool over MCP and get a connection refused / context deadline exceeded. |
| **PR opening** | ❌ Blocked by both above gaps. Without `gh` and without a github-mcp, the agent has no path to call the GitHub PR-create API. It *could* shell out with curl + `$GITHUB_TOKEN` but no prompt instructs it to, and no harness templates that flow. |
| **Test execution** | ⚠️ Partial. Claude-code/claw-code/codex/gemini-cli/open-code can shell out via `Bash`/`shell`. But the harness images install only the agent CLI — no language toolchains. To run `npm test` or `pytest`, the agent has to `apt-get install`/`pip install` at runtime, which requires the SandboxClass network policy to allow it. Without a permissive ToolSet/SandboxClass, this dies. |
| **PR review by reviewer-agent** | ❌ Broken architecturally. See 3.3 finding D. |

### Does anything proxy a *local* `claude` or `gemini` CLI on the user's machine?

No. All six harnesses install the CLI **inside the container** and run it there. There is no `harness/local-cli/` that mounts `/usr/local/bin/claude` or shells out to the host. Adding one is feasible (it would need a privileged volume mount, or `docker.sock`, or some IPC) but it's a substantial change with security implications. Phase 5 will list it as an "if you want this, here's the design" follow-up.

---

## 3.3 Acceptance test: dev-team end-to-end — **CANNOT RUN**

Per the user's choice (Phase 0 question 1), I traced statically rather than applying to a live cluster. Here's what would happen if you ran `kubectl apply -f examples/dev-team/` against a freshly installed KARO operator today. Ordered by where the failure bites in the flow.

| # | Failure | Root cause | Where it bites |
|---|---|---|---|
| 1 | **ImagePullBackOff on every agent pod** | Sidecar image hardcoded to `ghcr.io/karo-dev/agent-runtime-mcp:latest` (`agentinstance_controller.go:393`). The `karo-dev` org does not host this image; the operator's own image is published at `ghcr.io/joe2far/karo-operator`. Local `hack/local/up.sh` builds the sidecar at `ghcr.io/joe2far/karo-agent-runtime-mcp:local` and `kind load`s it, but the controller doesn't look for that path. | Pod start. No agent ever runs. |
| 2 | **ImagePullBackOff on AgentChannel gateway** | `internal/channel/gateway.go:35` hardcodes `ghcr.io/karo-dev/karo-channel-gateway:latest`. **No Dockerfile for this image exists in the repo.** | AgentChannel `karochannel.dev-team.slack` will never be Ready. Slack integration dead. |
| 3 | **ImagePullBackOff on AgentLoop cron** | `internal/controller/agentloop_controller.go:223` hardcodes `ghcr.io/karo-dev/loop-trigger:latest`. **No Dockerfile for this image exists either.** | Daily standup cron CronJob fails. Event-driven loops are already unimplemented. |
| 4 | **403 Forbidden on every MCP call** | Agent pod uses namespace `default` SA. No Role/RoleBinding grants `karo.dev/*` access. Phase 1 §1.3 critical finding. | First `karo_poll_mailbox` call in `bootstrap-claude-code.sh:64` returns `agentmailboxes.karo.dev is forbidden`. Bash loop logs error, sleeps, repeats forever. |
| 5 | **No model API credentials in the pod** | `agentinstance_controller.go:361–379` injects only `KARO_*` env vars. **`buildPod` never reads `ModelConfig.spec.apiKeySecret` and never adds `envFrom: secretRef` to the container.** Harness expects `ANTHROPIC_API_KEY` (or Bedrock IRSA, or Vertex Workload Identity); none provided. | Even if RBAC were fixed, `claude` CLI's first model call would fail with `No API key found`. |
| 6 | **`github` MCP tool unreachable** | `examples/dev-team/02-infrastructure.yaml:88–91` declares the tool with endpoint `http://github-mcp-server.dev-team.svc:8080` but no Deployment/Service of that name is ever created. | Agent's `gh_create_pr` (or equivalent) call → DNS NXDOMAIN → MCP timeout. |
| 7 | **Reviewer can't see implementer's output** | `TaskAssignedPayload` (`api/v1alpha1/agentmailbox_types.go:58–70`) carries `priorFailureNotes`, `skillPrompt`, `contextRefs` — but **no field for the previous task's `resultArtifactRef`**. When the `review` task is dispatched after `implement` closes, the reviewer agent's mailbox message contains the task description but not the implementer's PR URL. The reviewer would have to re-read TaskGraph status to find it; no harness prompt instructs the agent to do this. | Step 3 (review) of the TaskGraph cannot find the artifact to review. |
| 8 | **Approval task one-way trip** | `agentchannel_controller.go:248–292` transitions `task.phase: approval` to `AwaitingApproval` and posts to the channel gateway, but the gateway never has a callback path back into the operator to resolve the approval. (The gateway pod won't start anyway — see #2.) | `approval-merge` task in `06-taskgraph.yaml:149–157` stuck in `AwaitingApproval` forever. |
| 9 | **`close` task has no trigger** | The scenario assumes "close on PR merge" — but there's no GitHub webhook ingress in the repo, and `AgentLoop` `event` triggers are explicitly no-ops (`agentloop_controller.go:106–110`). | TaskGraph never reaches `Completed`. |

#### What would need to be true for the demo to work

In rough order of expected effort:

1. Create a per-namespace ServiceAccount + Role + RoleBinding granting `karo.dev/*` access to the agent pods. Either by the operator (preferred) or by a template in the team chart (acceptable). (Fix for #4.)
2. Fix the three hardcoded `ghcr.io/karo-dev/...` image refs. Either by parameterising them (env var on the operator deployment, plumbed from values.yaml) or by retargeting to `joe2far` and providing the missing Dockerfiles. The two missing Dockerfiles (`karo-channel-gateway`, `loop-trigger`) need to be written. (Fix for #1, #2, #3.)
3. In `buildPod`, fetch the `ModelConfig`, resolve `apiKeySecret`, add an `envFrom: secretRef` for the provider's expected env var(s). For Bedrock, annotate the pod's SA with `eks.amazonaws.com/role-arn`. For Vertex, annotate with `iam.gke.io/gcp-service-account`. (Fix for #5.)
4. Either build a github-mcp-server pod in the dev-team example, or replace the `github` MCP tool with installing `gh` in the harness image. The former is cleaner; the latter is faster. (Fix for #6.)
5. Add `priorResultArtifactRef *string` to `TaskAssignedPayload` and have the Dispatcher populate it from completed task ancestry. (Fix for #7.)
6. Build the channel gateway Dockerfile and wire the Slack response → operator-status callback. (Fix for #2 + #8.) This is the largest fix on the list — Slack reverse-tunnel + an HTTP endpoint on the operator that takes an approval verdict and patches the TaskGraph.
7. Add a GitHub webhook ingress (probably a small Deployment in the dev-team example) that translates `pull_request: closed && merged: true` into a TaskGraph mutation. Or wire AgentLoop event triggers. (Fix for #9.)

That is — generously — a 1–2 week engineering project. Today the scenario doesn't run.

---

## 3.4 Model routing matrix

The user wanted: "trace how a Claude Code harness pod ends up calling Vertex or Bedrock". Here is the truth.

`agentinstance_controller.go:361–379` (`buildPod`) sets exactly these env vars on the agent container:

```go
KARO_AGENT_INSTANCE = instance.Name
KARO_AGENT_SPEC     = agentSpec.Name
KARO_NAMESPACE      = instance.Namespace
KARO_MODEL_CONFIG   = bindings.ModelConfigRef  // string name only
KARO_MEMORY_STORE   = bindings.MemoryRef       // optional
KARO_TOOL_SET       = bindings.ToolSetRef      // optional
KARO_SANDBOX_CLASS  = bindings.SandboxClassRef // optional
```

That's the **complete** model-config payload reaching the pod. There is no `envFrom: secretRef` for the ModelConfig's API key, no IRSA annotation on the SA, no Workload Identity annotation, no resolved endpoint, no provider-specific env. The pod gets the *name* of a ModelConfig and nothing else.

The harnesses don't compensate: every harness bootstrap script reads classic env vars (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_BEDROCK`, `AWS_REGION`, `GOOGLE_APPLICATION_CREDENTIALS`, etc.) directly from the environment. If the operator doesn't inject them, the harness errors at the first model call.

| Path | How a pod would reach the model | Required CRDs | Required secrets / IAM | Currently working? | Evidence |
|---|---|---|---|---|---|
| Anthropic API direct | `claude` reads `ANTHROPIC_API_KEY` | `ModelConfig.provider: anthropic`, `apiKeySecret` | `Secret/anthropic-api-key` mounted as env | **Not wired** | `buildPod` never reads `apiKeySecret`. Pod gets `KARO_MODEL_CONFIG=claude-sonnet` and that's all. |
| AWS Bedrock (IRSA on agent SA) | `claude` with `CLAUDE_CODE_USE_BEDROCK=1` + AWS SDK reading IRSA token | `ModelConfig.provider: bedrock`, `bedrock.irsaRoleArn`, `bedrock.region` | IRSA on the **agent pod's SA** (annotation `eks.amazonaws.com/role-arn: <arn>`) | **Not wired** | `buildPod` never sets the pod's SA, never annotates an SA, never sets `AWS_REGION`. |
| Google Vertex (Workload Identity on agent SA) | `claude` with `CLAUDE_CODE_USE_VERTEX=1` + `ANTHROPIC_VERTEX_PROJECT_ID` / `CLOUD_ML_REGION` | `ModelConfig.provider: vertex`, `vertex.gcpServiceAccount`, `vertex.project`, `vertex.location` | Workload Identity binding on the agent SA | **Not wired** | Same as Bedrock — the operator never touches the SA or the env. |
| OpenAI direct | `codex` / `open-code` read `OPENAI_API_KEY` | `ModelConfig.provider: openai`, `apiKeySecret` | `Secret/openai-api-key` | **Not wired** | Same gap. |
| Local `claude` CLI on user's host | No harness implements this | (would need a new `harness/local-cli/`) | (host filesystem mount or `docker.sock`) | **Not implemented** | Not in the repo at all. |
| Local `gemini` CLI on user's host | Same — no harness | Same | Same | **Not implemented** | Not in the repo. |
| Self-hosted Ollama / vLLM | Harness reads `OPENAI_API_KEY` and `OPENAI_BASE_URL` pointing to the in-cluster service | `ModelConfig.provider: openai`, `endpoint: <svc>`, dummy `apiKeySecret` | A throwaway secret + a vLLM/Ollama Deployment+Service | **Partial** | `modelconfig-gemma4-vllm.yaml` shows the shape (uses `provider: openai` with `endpoint: http://vllm-gemma4.karo-models.svc:8000/v1`), but the operator never injects `OPENAI_BASE_URL` into the pod, so the harness would call `api.openai.com` unless the agent image is pre-baked with the base URL. |
| Via agentgateway (`gatewayRef` set) | Harness should call the operator-rendered HTTPRoute path; gateway handles auth/rate limits | `ModelConfig` + `gatewayRef`, `Gateway` (user-owned), agentgateway-controller running | (Whatever the gateway requires — none from the agent pod's view) | **Partial — translator works, consumer doesn't** | `internal/gateway/translator.go` renders Backend + HTTPRoute correctly. `ModelConfig.status.resolvedEndpoint` is set. **No harness or sidecar code reads `resolvedEndpoint`.** So the gateway is configured but nothing routes through it. |

**Score: 0 of 7 paths work end-to-end out of the box. 2 of 7 work partially (Ollama/vLLM and via gateway) if the user manually pre-bakes credentials/endpoints into the agent image. The remaining 5 require operator work in `buildPod` plus SA annotations.**

### What it would take to make this matrix turn green

`buildPod` needs to grow a few hundred lines that read the `ModelConfig`, branch on `provider`, and:

- For `anthropic`/`openai`: resolve the `apiKeySecret`, add `envFrom: { secretRef: { name: <secret> } }` (or a precise `env: [{ valueFrom: { secretKeyRef: ... }}]`). Optionally allow per-provider env name override.
- For `bedrock`: set the pod's `ServiceAccountName` (which means creating a per-AgentSpec SA), and annotate that SA with `eks.amazonaws.com/role-arn: <arn>`. Inject `AWS_REGION`, `AWS_BEDROCK_MODEL_ID`, `CLAUDE_CODE_USE_BEDROCK=1`.
- For `vertex`: same SA pattern, annotate with `iam.gke.io/gcp-service-account: <gsa>`. Inject `ANTHROPIC_VERTEX_PROJECT_ID`, `CLOUD_ML_REGION`, `CLAUDE_CODE_USE_VERTEX=1`.
- For `openai` with `endpoint` (self-hosted): inject `OPENAI_BASE_URL`.
- When `gatewayRef` is set: prefer `status.resolvedEndpoint` over the provider env, and re-target the relevant env var. Conceptually the same code path: provider-specific env mapping with one extra "is it gatewayed?" branch.

None of this is hard. It's about a day of careful work, plus tests. But it must happen before anyone outside the author can use KARO with a single coding agent. **Today, every tutorial that says "set up your `ANTHROPIC_API_KEY` Secret and the agent will use it" is fiction.**

### What about the user's local CLI use case?

A `harness/local-cli/` that wraps `claude -p` / `gemini -p` running on the developer's machine (not inside a container) is a sensible local-dev addition. It would need:

- A mode where the AgentInstance controller skips pod creation entirely and instead notifies a local daemon (port-forward or a tunneled endpoint) that picks up work.
- The daemon spawns the local CLI in a fresh `cwd`, captures stdout, posts the result back.
- Sandbox / isolation is the user's host machine — no gVisor.

This is a meaningful design decision; it's not just a new harness image. The Phase 5 fix plan will list it as a "yes — and here's the rough design" follow-up.

---

## Phase 3 — Headline

- **Skills are not first-class.** What exists works for per-capability prompt overrides; for reusable, shareable, evaluatable skills you need a new `Skill` CRD. Roughly a day's work.
- **The dev-team scenario fails on apply in seven independent ways.** Three of them are missing images (no Dockerfiles in the repo); two are missing operator wiring (RBAC, secret injection); two are missing features (artifact handoff between tasks, approval resolution path).
- **The model-routing matrix is empty.** Zero of seven paths work end-to-end. The root cause is a single fixable function: `buildPod` never reads the `ModelConfig` past the name. Fixing it is the highest-leverage change in the entire repo.
- **The user's local-CLI use case is not implemented.** Adding it is a real design effort, not a one-Dockerfile addition.
