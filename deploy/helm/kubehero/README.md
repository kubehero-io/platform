# KubeHero

Kubernetes observability and cost monitoring in one Helm install: cost
allocation, logs, continuous profiling, eBPF network cost, alerting and
guarded rightsizing for EKS, GKE and AKS. Self-hosted. Your data stays in
your cluster.

Docs: <https://kubehero.io/docs> · Source: <https://github.com/kubehero-io/platform>

## Install

```bash
helm install kubehero oci://ghcr.io/kubehero-io/charts/kubehero \
  -n kubehero-system --create-namespace
```

Read your admin token and open the dashboard:

```bash
kubectl -n kubehero-system get secret kubehero-control-plane \
  -o jsonpath='{.data.admin-token}' | base64 -d; echo

kubectl -n kubehero-system port-forward svc/kubehero-dashboard 3001:3001
```

Requires Kubernetes 1.28 or newer. The eBPF signals need Linux 5.8 or newer
with cgroup v2, which current EKS, GKE and AKS node images have.

## What gets installed

| Component | Kind | Purpose |
|---|---|---|
| collector | DaemonSet | Usage, logs, events, eBPF CPU profiles and network flows from each node |
| control-plane | Deployment | Ingest, storage, queries, alerting, auth, audit, compatibility APIs |
| operator | Deployment | Applies `BudgetPolicy`, `CeilingPolicy` and `RightsizingPolicy`, only when a human arms them |
| pricing-engine | Deployment | Node prices for AWS, GCP and Azure |
| advisor | Deployment | Read-only briefings and investigations; rule-based unless you add an Anthropic API key |
| dashboard | Deployment | Web UI |
| Postgres, ClickHouse | StatefulSet | Embedded single-replica stores, or point the chart at your own |

## Settings most installs touch

| Value | Default | What it does |
|---|---|---|
| `collector.ebpf.enabled` | `true` | eBPF profiles and network flows. The collector runs privileged with `hostPID` when on; turn it off to run unprivileged and keep cost, logs and events. |
| `postgresql.embedded` / `postgresql.external.existingSecret` | embedded | Use a managed Postgres in production. |
| `clickhouse.embedded` / `clickhouse.external.existingSecret` | embedded | Use a managed or self-run ClickHouse in production. |
| `clickhouse.storage.size` | `50Gi` | Grows with log volume and retention. |
| `controlPlane.auth.oidc.*` | unset | Sign-in with your identity provider, with groups mapped to roles. |
| `controlPlane.existingSecret` | unset | Bring your own tokens and keys instead of generated ones. |
| `advisor.anthropic.existingSecret` | unset | Your Anthropic API key for the Claude-backed advisor. |
| `ingress.enabled` | `false` | Expose the dashboard and API. |
| `networkPolicies.enabled` | `false` | Restrict traffic between components. Needs a CNI that enforces NetworkPolicy. |

`values.production.yaml` and `values.airgap.yaml` in this chart are ready-made
overlays. Every value is described in `values.yaml` and checked by
`values.schema.json`.

## Upgrade and uninstall

```bash
helm upgrade kubehero oci://ghcr.io/kubehero-io/charts/kubehero \
  -n kubehero-system --reuse-values

helm uninstall kubehero -n kubehero-system
```

Schema migrations run when the control plane starts. Generated secrets
survive upgrades. Uninstalling keeps the persistent volume claims of the
embedded stores; delete them to remove the data.

## Verify what you run

Images and the chart are signed with cosign and ship SBOMs. See
<https://kubehero.io/docs/security>.

## Licence

The collector, CLI and this chart are Apache 2.0. The control plane,
operator, advisor, pricing engine and dashboard are BSL 1.1: free to run in
production at any scale, not for resale as a hosted service. Details:
<https://github.com/kubehero-io/platform/blob/main/LICENSING.md>
