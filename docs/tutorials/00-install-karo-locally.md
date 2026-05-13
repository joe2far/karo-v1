# 00 — Install KARO locally

Goal: a working KARO operator on a local `kind` cluster, the `karo` CLI on
your `$PATH`, and a green checkup. About 5–10 minutes of mostly-waiting.

## What you'll build

```
   ┌────────────────────────────────────┐
   │ kind cluster: karo-local           │
   │                                    │
   │   karo-system/                     │
   │     cert-manager (webhook CA)      │
   │     karo-operator   ←── 14 CRDs    │
   │                                    │
   └────────────────────────────────────┘

   on your shell:
     $ karo list      # uses kubectl context kind-karo-local
```

The kind cluster only contains the operator. You'll create the tutorial
namespace + agents in [tutorial 01](./01-your-first-agent.md).

## Concepts

KARO is a Kubernetes operator. Installing it means:

1. A Kubernetes cluster — we use `kind` so everything runs in Docker on
   your laptop.
2. **cert-manager**, because the operator runs a validating webhook that
   needs a TLS cert.
3. The **KARO Helm chart** under `charts/karo/`, which installs the 14
   CRDs, the operator Deployment, and its RBAC.
4. The **`karo` CLI** (`hack/local/karo`) — a thin wrapper around
   `kubectl` that knows how to list KARO-managed namespaces, peek at
   mailboxes, dispatch ad-hoc tasks (`karo sling`), and tail agent logs.

You can do all of this by hand, but `make local-up` handles steps 1–3 in
one shot.

## Steps

### 1. Install the host tools

On macOS:

```bash
brew install kind kubectl helm
# Pick a container runtime — Docker Desktop or Colima:
brew install --cask docker
# …or:
brew install colima docker
colima start --cpu 4 --memory 8
```

On Linux: install `kind`, `kubectl`, `helm`, and Docker via your package
manager.

Sanity check:

```bash
docker info >/dev/null && echo "docker ok"
kind version
kubectl version --client --short || kubectl version --client
helm version --short
```

### 2. Bring up the cluster + operator

From the repo root:

```bash
make local-up
```

This runs `hack/local/up.sh`, which:

- Creates a 2-node kind cluster called `karo-local`.
- Installs cert-manager.
- Builds the operator image (`ghcr.io/joe2far/karo-operator:local`), the
  `agent-runtime-mcp` sidecar, and the harness images. These are loaded
  directly into the kind nodes — nothing is pulled from a registry.
- Installs the KARO Helm chart with `hack/local/values-local.yaml`.
- Waits for the operator to be Ready.

First run is 3–5 minutes (dominated by the image builds). Re-runs reuse
the cluster and Docker layers.

### 3. Put the `karo` CLI on your PATH

The CLI lives at `hack/local/karo`. The most convenient way to use it
without typing the full path is to add an alias:

```bash
# In the shell you'll use for the tutorials:
alias karo="$(pwd)/hack/local/karo"
```

If you want it permanently, add the absolute path to your shell rc:

```bash
# bash:  echo 'alias karo="<repo>/hack/local/karo"' >> ~/.bashrc
# zsh:   echo 'alias karo="<repo>/hack/local/karo"' >> ~/.zshrc
```

Or symlink it into a directory that's already on your `PATH`:

```bash
ln -sf "$(pwd)/hack/local/karo" /usr/local/bin/karo
```

There's also a Makefile shortcut that prints the right alias for your
current checkout:

```bash
make karo-cli-path
```

### 4. Verify

```bash
# kubeconfig context — should be kind-karo-local
kubectl config current-context

# Operator pod
kubectl -n karo-system get pods -l app.kubernetes.io/name=karo-operator

# All 14 KARO CRDs registered
kubectl get crds | grep karo.dev | wc -l    # expect 14

# CLI works
karo list
```

`karo list` should print nothing — you have no KARO-managed namespaces
yet. That's the success state for this tutorial.

## Troubleshooting

### `docker info` fails

Docker / Colima isn't running. Start it (`open -a Docker` on macOS, or
`colima start --cpu 4 --memory 8`) and re-run.

### `make local-up` hangs on `kind create cluster`

```bash
docker ps -a              # any old kind containers?
kind delete cluster --name karo-local
make local-up
```

If you're on Apple Silicon and see `exec format error`, make sure
`docker buildx` is using `linux/arm64`. The default build doesn't
cross-compile; the kind nodes are also arm64 so the architectures match.

### Operator pod is `ImagePullBackOff`

The image build failed and `kind load` had nothing to load:

```bash
docker images | grep karo
SKIP_HARNESSES=true hack/local/up.sh
```

The `values-local.yaml` sets `image.pullPolicy: IfNotPresent`, so kubelet
won't try to pull from `ghcr.io` — it expects the image to already be in
the kind node's local Docker.

### `karo: command not found`

Your alias isn't in effect — either re-run the `alias karo="…"` line in
the current shell, or call the CLI directly:

```bash
./hack/local/karo list
```

### Webhook errors when applying YAML later

```
Error from server (InternalError): … failed calling webhook
"vmodelconfig.kb.io": … x509: certificate signed by unknown authority
```

cert-manager hasn't injected the webhook CA yet. Wait 30 seconds and
retry. If it persists:

```bash
kubectl -n cert-manager get pods
kubectl describe certificate -n karo-system karo-webhook-cert
```

## What's next

[Tutorial 01 — Your first agent](./01-your-first-agent.md). You'll build
the smallest possible KARO setup: one `AgentSpec`, one `Dispatcher`, one
`AgentTeam`, then dispatch a task with `karo sling` and watch it land.
