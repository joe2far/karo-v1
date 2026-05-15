#!/bin/bash
set -euo pipefail

echo "[karo-harness] Starting GitHub Copilot CLI agent harness..."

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

# --- 1. Configure GitHub auth from KARO ModelConfig env vars ---
# Copilot CLI authenticates against the user's GitHub Copilot
# subscription rather than a per-provider API key. The AgentInstance
# controller is expected to inject one of:
#   GH_TOKEN        (preferred, Copilot CLI's native env var)
#   GITHUB_TOKEN    (fallback; promoted to GH_TOKEN if GH_TOKEN unset)
# from the Secret named on the ModelConfig (e.g. a PAT with
# `read:user` + Copilot access, or a GitHub App installation token).
if [ -z "${GH_TOKEN:-}" ] && [ -n "${GITHUB_TOKEN:-}" ]; then
  export GH_TOKEN="${GITHUB_TOKEN}"
fi

if [ -z "${GH_TOKEN:-}" ]; then
  echo "[karo-harness] WARNING: neither GH_TOKEN nor GITHUB_TOKEN is set." \
       "Copilot CLI will fail to authenticate. Check ModelConfig credentials."
fi

# Map KARO model name to Copilot CLI's --model selector.
# Copilot CLI exposes a small allowlist (e.g. claude-sonnet-4, gpt-5)
# managed by GitHub; KARO_MODEL_NAME should match one of those.
if [ -n "${KARO_MODEL_NAME:-}" ]; then
  export COPILOT_MODEL="${KARO_MODEL_NAME}"
fi

# --- 2. Generate ~/.copilot/mcp-config.json with agent-runtime-mcp sidecar ---
# Copilot CLI loads MCP servers from ~/.copilot/mcp-config.json by
# default. We render the template through envsubst so the pod-identity
# vars (${KARO_NAMESPACE} etc.) are baked in.
echo "[karo-harness] Generating ~/.copilot/mcp-config.json from template..."
mkdir -p /root/.copilot
envsubst < /etc/karo/mcp-template.json > /root/.copilot/mcp-config.json

# --- 2a. Merge per-agent extra MCP servers, if mounted ---
# Mount a ConfigMap at /etc/karo-mcp/extra-mcp.json (via
# AgentSpec.agentConfigFiles with mountPath: /etc/karo-mcp) whose
# contents look like {"mcpServers": {"jira": {...}, "github": {...}}}.
# A dedicated mountPath is used so we don't shadow operator-managed
# mounts under /etc/karo/. We envsubst the file first so ${KARO_*}
# placeholders resolve.
if [ -f /etc/karo-mcp/extra-mcp.json ]; then
  echo "[karo-harness] Merging extra MCP servers from /etc/karo-mcp/extra-mcp.json..."
  envsubst < /etc/karo-mcp/extra-mcp.json > /tmp/karo-extra-mcp.json
  node -e '
    const fs = require("fs");
    const path = "/root/.copilot/mcp-config.json";
    const base = JSON.parse(fs.readFileSync(path, "utf8"));
    const extra = JSON.parse(fs.readFileSync("/tmp/karo-extra-mcp.json", "utf8"));
    base.mcpServers = Object.assign({}, base.mcpServers || {}, extra.mcpServers || {});
    fs.writeFileSync(path, JSON.stringify(base, null, 2));
  '
fi

# --- 3. Mount AGENTS.md from agentConfigFiles (if present) ---
# The AgentInstance controller mounts agentConfigFiles to /workspace/.
# Copilot CLI reads /workspace/AGENTS.md automatically (OpenAI's
# cross-tool repository instructions convention, also adopted by
# Codex and OpenCode). Symlink CLAUDE.md -> AGENTS.md for
# cross-harness compatibility when only CLAUDE.md is supplied.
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

# Optional model flag (Copilot CLI accepts --model).
MODEL_FLAG=()
if [ -n "${COPILOT_MODEL:-}" ]; then
  MODEL_FLAG=(--model "${COPILOT_MODEL}")
fi

# --allow-all-tools: auto-approve every tool call. Suitable inside a
# sandboxed pod, where the pod boundary (gVisor/Kata/runc via
# SandboxClass) plus KARO's AgentPolicy and mutation gates are the
# real trust boundary, not interactive confirmation.
# -p: non-interactive prompt mode (single-shot, exit on completion).
while [ "$SHUTDOWN" -eq 0 ]; do
  # Poll mailbox for pending messages.
  MESSAGES=$(copilot "${MODEL_FLAG[@]}" --allow-all-tools \
    -p "Call karo_poll_mailbox with limit 1. If no messages, respond ONLY with the word EMPTY." \
    2>/dev/null || echo "EMPTY")

  if echo "$MESSAGES" | grep -q "EMPTY"; then
    sleep "${KARO_POLL_INTERVAL:-10}" &
    wait $! || true
    continue
  fi

  # Build task prompt from message
  TASK_PROMPT=$(karo-build-task-prompt "$MESSAGES")

  echo "[karo-harness] Running task..."

  # Run Copilot CLI in headless mode. The pod-level sandbox plus
  # KARO's AgentPolicy / mutation gates are the real safety boundary;
  # --allow-all-tools makes the loop fully autonomous inside the
  # already-isolated pod.
  copilot "${MODEL_FLAG[@]}" --allow-all-tools -p "$TASK_PROMPT" || {
      echo "[karo-harness] Task execution failed, reporting failure..."
      copilot "${MODEL_FLAG[@]}" --allow-all-tools \
        -p "Call karo_fail_task with reason 'Agent execution failed with non-zero exit code'." \
        2>/dev/null || true
    }

  # Report status back to idle
  copilot "${MODEL_FLAG[@]}" --allow-all-tools \
    -p "Call karo_report_status with status 'idle'." \
    2>/dev/null || true

  echo "[karo-harness] Task complete, returning to poll loop."
done

echo "[karo-harness] Shutdown complete."
