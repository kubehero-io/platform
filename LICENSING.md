# Licensing

KubeHero is free to self-host, in production, on any number of nodes and
clusters. There is no node cap, no paid tier and no licence key.

The repository uses three licences. Every source file says which one applies
in its `SPDX-License-Identifier` header; this page is the summary.

| Component | Path | Licence |
|---|---|---|
| Collector (DaemonSet) | `services/collector/` | Apache 2.0 |
| eBPF programs | `services/collector/internal/ebpf/bpf/` | GPL-2.0-only OR Apache-2.0 |
| CLI and MCP server | `cli/kubehero/` | Apache 2.0 |
| API definitions | `packages/proto/` | Apache 2.0 |
| Cost model | `packages/cost-model/` | Apache 2.0 |
| Helm chart, demo and build tooling | `deploy/`, `infra/` | Apache 2.0 |
| Control plane | `services/control-plane/` | BSL 1.1 |
| Operator | `services/operator/` | BSL 1.1 |
| Pricing engine | `services/pricing-engine/` | BSL 1.1 |
| Advisor | `services/advisor/` | BSL 1.1 |
| Dashboard | `apps/dashboard/` | BSL 1.1 |
| Docs site source | `apps/docs/` | BSL 1.1 |

Licence texts: [`LICENSE-APACHE-2.0`](LICENSE-APACHE-2.0),
[`LICENSE-BSL-1.1`](LICENSE-BSL-1.1), [`LICENSE-GPL-2.0`](LICENSE-GPL-2.0).

## What the BSL parts allow

The Business Source License is source-available, not an OSI open-source
licence. For KubeHero it means:

- **You can** read, modify, redistribute and run these components, including
  in production, at any scale, for your own organization and its affiliates.
  That includes monitoring infrastructure you operate for your customers.
- **You cannot** sell them to third parties as a hosted or managed KubeHero
  service.
- **On 2029-01-01** each BSL component becomes Apache 2.0. A given release
  converts no later than four years after it was first published.

Up to v0.3.3 the BSL grant limited production use to 100 nodes. That limit
was removed in v0.3.4.

## Why the eBPF programs are dual-licensed

The kernel only lets GPL-compatible programs call the helpers these programs
use, so the C sources under `services/collector/internal/ebpf/bpf/` are
`GPL-2.0-only OR Apache-2.0`. The Go loader and the rest of the collector are
Apache 2.0.

## Something this doesn't cover?

If you want to offer KubeHero as a service, or need different terms, write to
hello@kubehero.io.
