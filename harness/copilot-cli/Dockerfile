# GitHub Copilot CLI harness for KARO
# GitHub Copilot CLI is GitHub's official terminal-native coding agent
# (https://github.com/github/copilot-cli). Published on npm as
# `@github/copilot`; the binary is `copilot`.
#
# Note: Copilot CLI authenticates against the user's GitHub Copilot
# subscription, not a per-provider API key. The KARO ModelConfig for this
# harness should use `provider: github` with a credentials Secret carrying
# a GitHub token (PAT or GitHub App installation token) -- exposed in the
# pod as GH_TOKEN / GITHUB_TOKEN, which Copilot CLI reads natively.
FROM node:22-slim

# Install GitHub Copilot CLI
RUN npm install -g @github/copilot

# Install envsubst (from gettext-base), curl for health checks, git for workspace ops
RUN apt-get update && \
    apt-get install -y --no-install-recommends gettext-base curl git && \
    rm -rf /var/lib/apt/lists/*

# Create workspace directory and Copilot config dir
RUN mkdir -p /workspace /root/.copilot

COPY bootstrap-copilot-cli.sh /usr/local/bin/karo-bootstrap
COPY build-task-prompt.sh /usr/local/bin/karo-build-task-prompt
COPY mcp-config.json.template /etc/karo/mcp-template.json

RUN chmod +x /usr/local/bin/karo-bootstrap \
    /usr/local/bin/karo-build-task-prompt

WORKDIR /workspace

ENTRYPOINT ["/usr/local/bin/karo-bootstrap"]
