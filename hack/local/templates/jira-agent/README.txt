hack/local/templates/jira-agent/
================================

A working template: Claude Code (claude-code harness) + Sonnet 4.5 + a Jira
MCP server, all in one Kubernetes namespace.

To use it, copy into a private namespace directory and edit the secrets:

  mkdir -p local-agents/jira
  cp -a hack/local/templates/jira-agent/. local-agents/jira/
  mv local-agents/jira/.secrets.env.example local-agents/jira/.secrets.env
  $EDITOR local-agents/jira/.secrets.env       # fill in real credentials

Then bring everything up:

  hack/local/up-private.sh

What gets created in the namespace:

  ModelConfig/claude-sonnet           Sonnet 4.5 via Anthropic direct
  MemoryStore/jira-memory             In-memory; swap to mem0 later
  AgentPolicy/jira-policy             Modest guardrails
  Deployment/jira-mcp-server          mcp-atlassian (community) on SSE :9000
  Service/jira-mcp-server             ClusterIP for the above
  ConfigMap/jira-extra-mcp            extra-mcp.json mounted into the agent
  ConfigMap/jira-agent-prompt         CLAUDE.md system prompt
  ToolSet/jira-tools                  Declarative tool inventory
  AgentSpec/jira-agent                The agent itself
  AgentTeam/jira-personal             Single-member team (creates the mailbox)
  Dispatcher/jira-router              Routes `team: jira-personal` taskgraphs
  AgentLoop/jira-triage-loop          Manual-only by default; uncomment cron

Drive it from the CLI:

  hack/local/karo sling jira/jira-agent "Triage JIRA-1234" \
      --type review \
      --description "Recent crash report; needs priority + component"
  hack/local/karo logs jira/jira-agent

The --type flag picks which capability skill prompt the agent uses. Valid
types: design | impl | eval | review | infra | approval.

Files in this template:

  .secrets.env.example       Copy to .secrets.env, fill in real values
  01-infrastructure.yaml     ModelConfig + MemoryStore + AgentPolicy
  02-jira-mcp-server.yaml    mcp-atlassian Deployment/Service + extra-mcp ConfigMap
  03-prompts.yaml            CLAUDE.md system prompt for the agent
  04-toolset.yaml            ToolSet declaration
  05-agent.yaml              AgentSpec + AgentTeam + Dispatcher
  06-loop.yaml               AgentLoop (cron disabled)

Customising:

  - Swap models by editing 01-infrastructure.yaml's ModelConfig.
  - Add more MCP servers by editing the `jira-extra-mcp` ConfigMap to add
    extra entries under `mcpServers`. The harness merges all of them into
    /workspace/.mcp.json on startup.
  - Add more capabilities by editing AgentSpec.spec.capabilities.
  - To run multiple distinct agents in the same namespace, duplicate this
    template and rename `jira-agent` -> `<your-agent>` in every file.
