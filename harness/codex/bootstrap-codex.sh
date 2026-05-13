#!/bin/bash
set -euo pipefail

echo "[karo-harness] Starting Codex agent harness..."

# --- Wait for MCP sidecar to be ready ---
MCP_READYZ_URL="http://localhost:9091/readyz"
MAX_WAIT="${KARO_SIDECAR_TIMEOUT:-120}"
WAITED=0

echo "[karo-harness] Waiting for agent-runtime-mcp sidecar at ${MCP_READYZ_URL}..."
until curl -sf "${MCP_READYZ_URL}" > /dev/null 2>&1; do
  if [ "$WAITED" -ge "$MAX_WAIT" ]; then
    echo "[karo-harness] ERROR: MCP sidecar not ready after ${MAX_WAIT}s. Exiting."
    exit 1
  fi
  sleep 2
  WAITED=$((WAITED + 2))
done
echo "[karo-harness] MCP sidecar is ready (waited ${WAITED}s)."

# --- 1. Configure model provider from KARO ModelConfig env vars ---
# The AgentInstance controller injects provider-specific env vars:
#   OpenAI direct:        OPENAI_API_KEY
#   Azure OpenAI:         AZURE_OPENAI_API_KEY, AZURE_OPENAI_ENDPOINT
#   OpenAI-compatible:    OPENAI_API_KEY, OPENAI_BASE_URL
# Codex reads OPENAI_API_KEY natively. Other providers (Azure /
# self-hosted gateways) are wired in via `[model_providers.*]` in
# config.toml -- which can be supplied per-agent through the extra
# config mechanism below.

# Map KARO model selection to Codex's --model flag.
if [ -n "${KARO_MODEL_NAME:-}" ]; then
  export CODEX_MODEL="${KARO_MODEL_NAME}"
fi

# --- 2. Generate ~/.codex/config.toml with agent-runtime-mcp sidecar ---
echo "[karo-harness] Generating ~/.codex/config.toml from template..."
mkdir -p /root/.codex
envsubst < /etc/karo/mcp-template.toml > /root/.codex/config.toml

# --- 2a. Merge per-agent extra Codex config, if mounted ---
# Mount a ConfigMap at /etc/karo-codex/extra-config.toml (via
# AgentSpec.agentConfigFiles with mountPath: /etc/karo-codex) whose
# contents contain additional Codex config (extra [mcp_servers.*]
# tables, [model_providers.*], profile overrides, etc.). We envsubst
# the file so ${KARO_*} placeholders resolve, then append it to the
# rendered config.toml. TOML allows multiple top-level tables to be
# concatenated, so this is safe as long as the operator-managed and
# user-managed sections do not redeclare the same table.
if [ -f /etc/karo-codex/extra-config.toml ]; then
  echo "[karo-harness] Merging extra Codex config from /etc/karo-codex/extra-config.toml..."
  echo "" >> /root/.codex/config.toml
  envsubst < /etc/karo-codex/extra-config.toml >> /root/.codex/config.toml
fi

# --- 3. Mount AGENTS.md from agentConfigFiles (if present) ---
# The AgentInstance controller mounts agentConfigFiles to /workspace/.
# Codex reads /workspace/AGENTS.md automatically (OpenAI's repository
# instructions convention, equivalent to CLAUDE.md).
# Also support CLAUDE.md -> AGENTS.md symlink for cross-harness compatibility.
if [ -f /workspace/CLAUDE.md ] && [ ! -f /workspace/AGENTS.md ]; then
  ln -s /workspace/CLAUDE.md /workspace/AGENTS.md
  echo "[karo-harness] Symlinked CLAUDE.md -> AGENTS.md for compatibility."
fi
if [ -f /workspace/AGENTS.md ]; then
  echo "[karo-harness] Found AGENTS.md in workspace."
fi

# --- 4. Agent loop ---
echo "[karo-harness] Entering agent loop (poll interval: ${KARO_POLL_INTERVAL:-10}s)..."

# Trap SIGTERM for graceful shutdown
SHUTDOWN=0
trap 'echo "[karo-harness] Received SIGTERM, shutting down..."; SHUTDOWN=1' SIGTERM

# Optional model flag (Codex accepts -m / --model)
MODEL_FLAG=()
if [ -n "${CODEX_MODEL:-}" ]; then
  MODEL_FLAG=(--model "${CODEX_MODEL}")
fi

# Sandbox mode for `codex exec`. The pod itself is already sandboxed by
# the KARO SandboxClass (gVisor / Kata / runc), so the default here is
# `danger-full-access` -- the sandbox isolation comes from the pod, not
# from Codex's process-level guardrails. Operators can override via
# KARO_CODEX_SANDBOX env var on the AgentSpec if they want defense in
# depth (e.g. `workspace-write`).
CODEX_SANDBOX="${KARO_CODEX_SANDBOX:-danger-full-access}"

while [ "$SHUTDOWN" -eq 0 ]; do
  # Poll mailbox for pending messages.
  # `codex exec` is the non-interactive (headless) subcommand: it runs
  # the prompt to completion and exits, suitable for automation.
  MESSAGES=$(codex exec "${MODEL_FLAG[@]}" \
    --sandbox "${CODEX_SANDBOX}" \
    --cd /workspace \
    "Call karo_poll_mailbox with limit 1. If no messages, respond ONLY with the word EMPTY." \
    2>/dev/null || echo "EMPTY")

  if echo "$MESSAGES" | grep -q "EMPTY"; then
    sleep "${KARO_POLL_INTERVAL:-10}" &
    wait $! || true
    continue
  fi

  # Build task prompt from message
  TASK_PROMPT=$(karo-build-task-prompt "$MESSAGES")

  echo "[karo-harness] Running task..."

  # Run Codex in headless mode (`codex exec`). The pod-level sandbox
  # plus KARO's AgentPolicy / mutation gates are the real safety
  # boundary -- Codex's own approval mode is bypassed via
  # --dangerously-bypass-approvals-and-sandbox so the loop is fully
  # autonomous inside the already-isolated pod.
  codex exec "${MODEL_FLAG[@]}" \
    --dangerously-bypass-approvals-and-sandbox \
    --cd /workspace \
    "$TASK_PROMPT" || {
      echo "[karo-harness] Task execution failed, reporting failure..."
      codex exec "${MODEL_FLAG[@]}" \
        --sandbox "${CODEX_SANDBOX}" \
        --cd /workspace \
        "Call karo_fail_task with reason 'Agent execution failed with non-zero exit code'." \
        2>/dev/null || true
    }

  # Report status back to idle
  codex exec "${MODEL_FLAG[@]}" \
    --sandbox "${CODEX_SANDBOX}" \
    --cd /workspace \
    "Call karo_report_status with status 'idle'." \
    2>/dev/null || true

  echo "[karo-harness] Task complete, returning to poll loop."
done

echo "[karo-harness] Shutdown complete."
