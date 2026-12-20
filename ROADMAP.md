# Roadmap

This is where KubeHero is headed. It is direction, not a promise: order and scope change with what users report, and nothing here has a date. To weigh in, open a [discussion](https://github.com/kubehero-io/platform/discussions) or a [feature request](https://github.com/kubehero-io/platform/issues/new/choose).

For what has already shipped, see the [changelog](CHANGELOG.md).

## 0.4: sign in, operate, audit

The theme is making KubeHero easy to run inside a company: real sign-in, fewer install surprises, and an audit trail you can hand to someone.

| Planned | Why | Today |
|---|---|---|
| **Sign in with your identity provider** | An OIDC login flow in the dashboard for Okta, Entra ID, Google Workspace and Keycloak. | The control plane verifies OIDC tokens, but the dashboard asks you to paste one. See [Identity](https://kubehero.io/docs/integrations/identity). |
| **API tokens you can manage** | Create, expire and revoke tokens from the dashboard and CLI. | Tokens are set in a Secret at install time. |
| **`kubehero doctor`** | A preflight check for kernel version, cgroup v2, privileged admission and store reachability, plus a "connect a cluster" screen. | [Troubleshooting](https://kubehero.io/docs/troubleshooting) lists the checks to run by hand. |
| **An audit log you can use** | Pagination, time filters, export, and an auditor role that can read it and nothing else. | The log records every change but can only be listed. |
| **Scheduling controls for every workload** | `nodeSelector`, tolerations, topology spread and `imagePullSecrets` on all components. | Only some components have them. |
| **Configurable retention** | Retention per signal as chart values. | Retention is fixed per table. See [Production](https://kubehero.io/docs/production). |
| **Control-plane metrics** | Ingest rate, drops and query latency on `/metrics`. | The collector and operator export metrics; the control plane exports little. |

## 0.5: prices that match your bill

The theme is cost accuracy and access control for larger organisations.

| Planned | Why | Today |
|---|---|---|
| **Discounted pricing** | Spot, reserved, savings-plan and committed-use prices applied to allocation. | Allocation uses list prices or a price you set per node. See [Allocation](https://kubehero.io/docs/allocation). |
| **Bill reconciliation** | Compare allocation with AWS CUR, the GCP billing export and Azure cost exports. | Not available. |
| **Disk cost** | Persistent volumes in the cost model. | CPU, memory, GPU and network are priced. |
| **Team-scoped access** | Roles limited to namespaces, teams and clusters. | Roles apply to the whole install. |
| **Published scale tests** | Measured limits for nodes, pods and log volume. | [Production](https://kubehero.io/docs/production) gives sizing starting points. |

## Later

- **Vulnerability ingest.** Trivy Operator and cloud posture findings joined with spend. The posture page is a preview until this lands.
- **SCIM provisioning that controls access.** The endpoint is a preview today.
- **Alert rules as code.** Rules as files and a CRD, plus email and scheduled cost reports.
- **Replicated ClickHouse.** Schema support for self-managed replicated clusters.

## Not planned

- **A metrics store or PromQL engine.** KubeHero exports to Prometheus and works beside it.
- **A hosted or paid version.** KubeHero is self-hosted and free to run.
- **Automation nobody armed.** Agents stay read-only. Changes go through policies a human arms.
