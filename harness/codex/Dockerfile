# Codex harness for KARO
# Codex is OpenAI's terminal-native coding agent (Apache-2.0)
# https://github.com/openai/codex
#
# Note: Codex supports OpenAI models natively and any
# OpenAI-compatible endpoint via `[model_providers.*]` config. Use this
# harness with a KARO ModelConfig whose `provider: openai` (or compatible).

FROM node:22-slim

# Install Codex CLI (published as @openai/codex on npm)
RUN npm install -g @openai/codex

# Install envsubst (from gettext-base), curl for health checks, git for workspace ops
RUN apt-get update && \
    apt-get install -y --no-install-recommends gettext-base curl git && \
    rm -rf /var/lib/apt/lists/*

# Create workspace and Codex config directory
RUN mkdir -p /workspace /root/.codex

COPY bootstrap-codex.sh /usr/local/bin/karo-bootstrap
COPY build-task-prompt.sh /usr/local/bin/karo-build-task-prompt
COPY config.toml.template /etc/karo/mcp-template.toml

RUN chmod +x /usr/local/bin/karo-bootstrap \
    /usr/local/bin/karo-build-task-prompt

WORKDIR /workspace

ENTRYPOINT ["/usr/local/bin/karo-bootstrap"]
