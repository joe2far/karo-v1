#!/usr/bin/env bash
# hack/local/up-private.sh — Bring up a local KARO kind cluster, then apply
# every namespace under local-agents/.
#
# Layout this script expects (local-agents/ is gitignored):
#
#   local-agents/
#     <namespace-A>/
#       .secrets.env          # optional — KEY=VALUE pairs per Secret
#       *.yaml                # CRDs scoped to <namespace-A>
#     <namespace-B>/
#       ...
#
# Each subdirectory of local-agents/ is treated as one Kubernetes namespace.
# The directory name becomes the namespace name. All YAML files in it are
# applied. A .secrets.env, if present, is parsed for lines of the form
#   <secret-name>:<key>=<value>
# and turned into individual `kubectl create secret generic` calls.
#
# Re-running is safe: the cluster, helm release, and namespace manifests are
# all upserted.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

LOCAL_AGENTS_DIR="${LOCAL_AGENTS_DIR:-local-agents}"
SKIP_CLUSTER="${SKIP_CLUSTER:-false}"

log()  { printf '\033[1;34m[karo-private]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[karo-private]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[karo-private]\033[0m %s\n' "$*" >&2; exit 1; }

# 1. Boot the cluster + operator (delegates to up.sh) ---------------------
if [[ "$SKIP_CLUSTER" != "true" ]]; then
  log "delegating to hack/local/up.sh"
  hack/local/up.sh
else
  warn "SKIP_CLUSTER=true — assuming cluster + operator are already up"
fi

# 2. Apply each namespace under local-agents/ -----------------------------
if [[ ! -d "$LOCAL_AGENTS_DIR" ]]; then
  warn "no $LOCAL_AGENTS_DIR/ directory — copy a template to get started:"
  warn "  mkdir -p $LOCAL_AGENTS_DIR"
  warn "  cp -r hack/local/templates/jira-agent $LOCAL_AGENTS_DIR/jira"
  warn "  edit $LOCAL_AGENTS_DIR/jira/.secrets.env"
  warn "  hack/local/up-private.sh"
  exit 0
fi

shopt -s nullglob
ns_dirs=("$LOCAL_AGENTS_DIR"/*/)
shopt -u nullglob

if [[ ${#ns_dirs[@]} -eq 0 ]]; then
  warn "$LOCAL_AGENTS_DIR/ is empty — nothing to apply"
  exit 0
fi

for ns_dir in "${ns_dirs[@]}"; do
  ns="$(basename "$ns_dir")"
  # Skip dotfile directories and the templates/ convention.
  [[ "$ns" == .* ]] && continue
  [[ "$ns" == "templates" ]] && continue

  log "==> namespace: $ns"

  # Ensure namespace exists with the karo.dev/managed label.
  if ! kubectl get ns "$ns" >/dev/null 2>&1; then
    kubectl create namespace "$ns"
  fi
  kubectl label namespace "$ns" karo.dev/managed=true --overwrite >/dev/null

  # Apply secrets from .secrets.env (lines: <secret-name>:<key>=<value>).
  secrets_file="$ns_dir/.secrets.env"
  if [[ -f "$secrets_file" ]]; then
    log "applying secrets from .secrets.env"
    # Group values by secret name so multi-key secrets work.
    declare -A secret_args
    while IFS= read -r line || [[ -n "$line" ]]; do
      # Strip trailing CR (Windows line endings) and skip comments / blanks.
      line="${line%$'\r'}"
      [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]] && continue
      if [[ ! "$line" =~ ^([A-Za-z0-9._-]+):([A-Za-z0-9_]+)=(.*)$ ]]; then
        warn "  ignoring malformed line: $line"
        continue
      fi
      sec="${BASH_REMATCH[1]}"
      key="${BASH_REMATCH[2]}"
      val="${BASH_REMATCH[3]}"
      secret_args[$sec]+=" --from-literal=${key}=${val}"
    done < "$secrets_file"

    for sec in "${!secret_args[@]}"; do
      log "  secret/$sec"
      # shellcheck disable=SC2086
      kubectl create secret generic "$sec" -n "$ns" \
        ${secret_args[$sec]} \
        --dry-run=client -o yaml | kubectl apply -f -
    done
    unset secret_args
  fi

  # Apply every YAML in the namespace dir, in lexical order.
  shopt -s nullglob
  yaml_files=("$ns_dir"*.yaml "$ns_dir"*.yml)
  shopt -u nullglob

  if [[ ${#yaml_files[@]} -eq 0 ]]; then
    warn "  no YAML files in $ns_dir"
    continue
  fi

  for f in "${yaml_files[@]}"; do
    log "  kubectl apply -f $(basename "$f")"
    kubectl apply -n "$ns" -f "$f"
  done
done

cat <<EOF

KARO is up locally with your private agents.

Inspect:
  hack/local/karo list
  hack/local/karo agents
  hack/local/karo mailbox
  hack/local/karo logs <namespace>/<agent-spec-or-instance>

Send a task to an agent:
  hack/local/karo sling <namespace>/<agent-spec> "Triage JIRA-1234"

Tear everything down:
  hack/local/down.sh
EOF
