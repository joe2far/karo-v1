# `bindings/gke`

Skeleton TeamBinding for GKE. Three placeholder fields to fill in
before applying:

- `<REPLACE-gcp-project>` — your GCP project ID
- `<REPLACE-gcp-location>` — e.g. `us-east5`
- `<REPLACE-gcp-service-account>` — e.g. `karo-agent@PROJECT.iam.gserviceaccount.com`

## Prerequisites

- GKE cluster with Workload Identity enabled.
- A GSA whose IAM policy permits the per-AgentSpec KSA
  `karo-agent-<spec>` (in your team's namespace) to impersonate it.
  The KARO operator's C1 fix creates this KSA per AgentSpec and
  annotates it with `iam.gke.io/gcp-service-account` from this
  ModelConfig automatically (`internal/controller/agent_credentials.go`).
- GKE Sandbox enabled on at least one nodepool (or remove
  `01-sandboxclass.yaml`).

## Usage

```sh
sed -i 's|<REPLACE-gcp-project>|my-project|; s|<REPLACE-gcp-location>|us-east5|; s|<REPLACE-gcp-service-account>|karo-agent@my-project.iam.gserviceaccount.com|' bindings/gke/*.yaml
helm install sample-team charts/sample-team -n karo-prod --create-namespace
kubectl apply -f bindings/gke/ -n karo-prod
```
