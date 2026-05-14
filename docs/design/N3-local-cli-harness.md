# Local-CLI Harness (N3) — Design Note

Status: **proposed, not implemented in v0.4.0-alpha**. The six existing
harnesses (`claude-code`, `claw-code`, `codex`, `gemini-cli`, `goose`,
`open-code`) all install the agent CLI fresh inside the container. The
review (Phase 3.2) called out a missing seventh harness: one that
proxies the developer's host-installed `claude` or `gemini` CLI so they
don't burn cloud-side credits / latency while iterating on team configs
locally.

This note records why the obvious shape of "just mount the binary"
isn't enough, and the design we'll pick when we land this.

## Why a separate harness, not a flag

The other harnesses spawn the agent CLI as a child process inside the
container, capturing stdout. A local-CLI harness has to flip that: the
CLI runs on the host, the harness has to dispatch work to it without
violating the agent pod sandbox.

Three options, in order of feasibility:

### Option A: `docker.sock` mount (rejected)

Mount `/var/run/docker.sock` into the agent pod, then have the harness
`docker exec` into a host-side container running the local CLI. Works
but:
- gVisor/Kata sandbox enforcement breaks (the agent pod can launch
  privileged containers).
- Not portable beyond Docker Desktop / Colima.
- Conflicts with our SandboxClass story (review finding #2).

### Option B: HostPath of the CLI binary + workspace (workable)

Mount `/usr/local/bin/claude` and the workspace dir into the agent pod
via `hostPath`. The harness invokes the binary like the others do.

Tradeoffs:
- gVisor sandboxing is incompatible with `hostPath` mounts; the local
  harness has to declare `runtimeClassName: ""` (host default).
- Only works on kind (single-node, host filesystem is the node's). Not
  EKS/GKE.
- Local-only by design; the AgentSpec must be labeled
  `karo.dev/harness-mode: local` so the AgentInstance reconciler
  refuses to schedule it onto a real cluster.

### Option C: TCP bridge to a host daemon (recommended)

Run a tiny `karo-local-runner` process on the developer's host that
listens on `127.0.0.1:9094`. The local-CLI harness is a regular pod;
it speaks a thin protocol over that port to dispatch tasks back to
the host daemon, which then runs `claude -p` / `gemini -p` locally and
streams output back.

Tradeoffs:
- Needs an `extraPortMapping` in `hack/local/kind-config.yaml` to expose
  the host port into the kind cluster (already a one-liner pattern).
- Same SandboxClass + cluster portability story as the other harnesses:
  no privileged mounts.
- The host daemon is the only new piece -- ~200 LOC of Go.
- The protocol is straightforward: `{taskID, prompt, tools}` ->
  `{result, contextTokensUsed, error}` over a single HTTP call per
  task. No persistent connection state.

## Shape of the implementation

`harness/local-cli/`:
  Dockerfile based on debian:slim (no agent CLI installed).
  bootstrap-local-cli.sh: same poll/build/run loop as the others, but
  the "run task" step posts to `KARO_HOST_RUNNER_URL` (default
  `http://host.docker.internal:9094/run`) and reads the JSON response.

`cmd/karo-local-runner/main.go`:
  Tiny HTTP server. On `POST /run` it shells out to the CLI named
  in `KARO_LOCAL_CLI` (default `claude`), captures stdout, returns a
  JSON envelope. Refuses to start if `KARO_LOCAL_CLI` isn't on PATH.

`hack/local/up.sh` gains a `--with-local-runner` flag that runs
`go run ./cmd/karo-local-runner` in the background after the cluster is
up.

## Why this isn't in v0.4.0-alpha

The host daemon adds a meaningfully different operational surface
(process lifecycle, security boundary on the host) that the review
flagged as a real design effort. The seven existing harnesses give
operators every cloud-side path; adding the local-CLI one is a v1beta1
deliverable rather than a v0.4.0-alpha cleanup task. Tracking issue:
`review/05-verdict.md` N3.
