# Roadmap

Where KubeHero is headed. This is direction, not a promise: order and scope
change with what users report. Tell us what matters to you in
[Discussions](https://github.com/kubehero-io/platform/discussions) or open a
[feature request](https://github.com/kubehero-io/platform/issues/new/choose).

For what has shipped, see the [changelog](CHANGELOG.md).

## Next

- **Sign in with your identity provider.** An OIDC login flow in the dashboard
  (Okta, Entra ID, Google Workspace, Keycloak), instead of pasting a token.
- **API tokens you can manage.** Create, expire and revoke tokens, stored in
  Postgres.
- **`kubehero doctor`.** A preflight check for kernel, cgroup v2, privileged
  admission and store reachability, and a "connect a cluster" screen in the
  dashboard.
- **Audit log you can use.** Pagination, time filters, export, and a real
  auditor role.
- **Scheduling controls in the chart.** `nodeSelector`, tolerations,
  topology spread and `imagePullSecrets` for every workload.
- **Configurable retention.** Per-signal retention as chart values instead
  of fixed table TTLs.
- **Control-plane metrics.** Ingest rate, drops and query latency on
  `/metrics`.

## Later

- **Prices that match your bill.** Spot, reserved, savings-plan and
  committed-use pricing, and reconciliation against AWS CUR, the GCP billing
  export and Azure cost exports.
- **Disk cost.** Persistent volumes in the cost model.
- **Team-scoped access.** Roles limited to namespaces, teams and clusters.
- **Vulnerability ingest.** Trivy Operator and cloud posture findings joined
  with spend. The posture page is a preview until this lands.
- **SCIM provisioning that controls access.** Today the endpoint is a preview.
- **Alert rules as code.** Rules as files and a CRD, plus email and scheduled
  cost reports.
- **Published scale tests.** Measured limits for nodes, pods and log volume.
- **Replicated ClickHouse.** Schema support for self-managed replicated
  clusters.

## Not planned

- A metrics store or PromQL engine. KubeHero exports to Prometheus and works
  beside it.
- A hosted or paid version.
