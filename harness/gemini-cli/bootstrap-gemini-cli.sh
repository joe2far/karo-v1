#!/bin/bash
set -euo pipefail

echo "[karo-harness] Starting Gemini CLI agent harness..."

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
#   Gemini direct (AI Studio): GEMINI_API_KEY
#   Vertex AI:                 GOOGLE_GENAI_USE_VERTEXAI=true,
#                              GOOGLE_CLOUD_PROJECT, GOOGLE_CLOUD_LOCATION,
#                              GOOGLE_APPLICATION_CREDENTIALS (Workload Identity
#                              on GKE; sealed-secrets-mounted SA key elsewhere)
# Gemini CLI reads these natively -- no additional config needed.

# Map KARO model name to Gemini CLI's expected selector
if [ -n "${KARO_MODEL_NAME:-}" ]; then
  export GEMINI_MODEL="${KARO_MODEL_NAME}"
fi

# --- 2. Generate .gemini/settings.json with agent-runtime-mcp sidecar ---
# Gemini CLI loads workspace-scoped settings from .gemini/settings.json
# (project root) and merges them with the user-scoped ~/.gemini/settings.json.
echo "[karo-harness] Generating .gemini/settings.json from template..."
mkdir -p /workspace/.gemini
cat /etc/karo/mcp-template.json | envsubst > /workspace/.gemini/settings.json

# --- 2a. Merge per-agent extra MCP servers, if mounted ---
# Mount a ConfigMap at /etc/karo-mcp/extra-mcp.json (via AgentSpec.agentConfigFiles
# with mountPath: /etc/karo-mcp) whose contents look like
#   {"mcpServers": {"jira": {...}, "github": {...}}}.
# A dedicated mountPath is used so we don't shadow operator-managed mounts
# under /etc/karo/. We envsubst the file first so $KARO_NAMESPACE etc. resolve.
if [ -f /etc/karo-mcp/extra-mcp.json ]; then
  echo "[karo-harness] Merging extra MCP servers from /etc/karo-mcp/extra-mcp.json..."
  envsubst < /etc/karo-mcp/extra-mcp.json > /tmp/karo-extra-mcp.json
  node -e '
    const fs = require("fs");
    const path = "/workspace/.gemini/settings.json";
    const base = JSON.parse(fs.readFileSync(path, "utf8"));
    const extra = JSON.parse(fs.readFileSync("/tmp/karo-extra-mcp.json", "utf8"));
    base.mcpServers = Object.assign({}, base.mcpServers || {}, extra.mcpServers || {});
    fs.writeFileSync(path, JSON.stringify(base, null, 2));
  '
fi

# --- 3. Mount GEMINI.md from agentConfigFiles (if present) ---
# The AgentInstance controller mounts agentConfigFiles to /workspace/
# Gemini CLI reads /workspace/GEMINI.md automatically (its convention for
# repository instructions, equivalent to CLAUDE.md/AGENTS.md).
# Also support CLAUDE.md -> GEMINI.md symlink for cross-harness compatibility.
if [ -f /workspace/CLAUDE.md ] && [ ! -f /workspace/GEMINI.md ]; then
  ln -s /workspace/CLAUDE.md /workspace/GEMINI.md
  echo "[karo-harness] Symlinked CLAUDE.md -> GEMINI.md for compatibility."
fi
if [ -f /workspace/GEMINI.md ]; then
  echo "[karo-harness] Found GEMINI.md in workspace."
fi

# --- 4. Agent loop ---
echo "[karo-harness] Entering agent loop (poll interval: ${KARO_POLL_INTERVAL:-10}s)..."

# Trap SIGTERM for graceful shutdown
SHUTDOWN=0
trap 'echo "[karo-harness] Received SIGTERM, shutting down..."; SHUTDOWN=1' SIGTERM

# Optional model flag (Gemini CLI accepts --model / -m)
MODEL_FLAG=()
if [ -n "${GEMINI_MODEL:-}" ]; then
  MODEL_FLAG=(--model "${GEMINI_MODEL}")
fi

# --yolo: auto-approve tool calls (suitable inside a sandboxed pod, where the
#         pod boundary is the trust boundary, not interactive confirmation).
# -p:     non-interactive prompt mode.
while [ "$SHUTDOWN" -eq 0 ]; do
  # Poll mailbox for pending messages
  MESSAGES=$(gemini "${MODEL_FLAG[@]}" --yolo \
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

  # Run Gemini CLI in headless mode
  # Gemini CLI exposes built-in tools (read_file, write_file, edit, shell,
  # grep, glob, web_fetch, ...) plus any configured MCP servers.
  gemini "${MODEL_FLAG[@]}" --yolo -p "$TASK_PROMPT" || {
      echo "[karo-harness] Task execution failed, reporting failure..."
      gemini "${MODEL_FLAG[@]}" --yolo \
        -p "Call karo_fail_task with reason 'Agent execution failed with non-zero exit code'." \
        2>/dev/null || true
    }

  # Report status back to idle
  gemini "${MODEL_FLAG[@]}" --yolo \
    -p "Call karo_report_status with status 'idle'." \
    2>/dev/null || true

  echo "[karo-harness] Task complete, returning to poll loop."
done

echo "[karo-harness] Shutdown complete."
