# `bindings/eks`

Skeleton TeamBinding for EKS. Three placeholder fields to fill in
before applying:

- `<REPLACE-aws-region>` — e.g. `us-east-1`
- `<REPLACE-aws-account-id>` — the IAM-role-owning account
- `<REPLACE-bedrock-model-id>` — e.g. `anthropic.claude-sonnet-4-20250514-v1:0`

## Prerequisites

- EKS cluster with OIDC enabled.
- An IAM role whose trust policy permits the per-AgentSpec
  ServiceAccount `karo-agent-<spec>` to assume it. The KARO operator's
  C1 fix creates this SA per AgentSpec and annotates it with the
  `irsaRoleArn` from this ModelConfig automatically (`internal/controller/agent_credentials.go`).
- The gVisor RuntimeClass installed cluster-wide (or remove
  `01-sandboxclass.yaml`).

## Usage

```sh
sed -i 's|<REPLACE-aws-region>|us-east-1|; s|<REPLACE-aws-account-id>|123456789012|; s|<REPLACE-bedrock-model-id>|anthropic.claude-sonnet-4-20250514-v1:0|' bindings/eks/*.yaml
helm install sample-team charts/sample-team -n karo-prod --create-namespace
kubectl apply -f bindings/eks/ -n karo-prod
```

## What's NOT in the skeleton

- A sealed-secret PAT for GitHub. Add it as a `Secret` and reference
  it from the TeamBinding's `credentials` list.
- An `AgentChannel` for Slack approvals. Add it and reference from the
  TeamBinding's `channels` list. The matching require in the team
  chart is marked optional, so leaving it out is non-blocking.
