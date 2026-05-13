# Gemini CLI harness for KARO
# Gemini CLI is Google's official open-source command-line agent for Gemini
# models (Apache-2.0). https://github.com/google-gemini/gemini-cli
FROM node:22-slim

# Install Gemini CLI
RUN npm install -g @google/gemini-cli

# Install envsubst (from gettext-base), curl for health checks, git for workspace ops
RUN apt-get update && \
    apt-get install -y --no-install-recommends gettext-base curl git && \
    rm -rf /var/lib/apt/lists/*

# Create workspace directory and Gemini settings dir
RUN mkdir -p /workspace /workspace/.gemini

COPY bootstrap-gemini-cli.sh /usr/local/bin/karo-bootstrap
COPY build-task-prompt.sh /usr/local/bin/karo-build-task-prompt
COPY settings.json.template /etc/karo/mcp-template.json

RUN chmod +x /usr/local/bin/karo-bootstrap \
    /usr/local/bin/karo-build-task-prompt

WORKDIR /workspace

ENTRYPOINT ["/usr/local/bin/karo-bootstrap"]
