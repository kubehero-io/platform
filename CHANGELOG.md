# Changelog

Every release, newest first. The same notes, with more context, are at
[kubehero.io/changelog](https://kubehero.io/changelog). Images are published
to `ghcr.io/kubehero-io/<image>:<version>` and the chart to
`oci://ghcr.io/kubehero-io/charts/kubehero`, all signed with cosign.

## v0.4.0 — 2026-12-20

Agents can now ask for a change. They file a proposal, an admin approves
it, and the cluster's operator applies it. Agents never hold cluster
credentials. The feature is off by default, and an install that leaves
it off behaves as 0.3.4 does.

**Upgrading from 0.3:** this release adds two fields to the
`RightsizingPolicy` CRD and Helm does not update CRDs. Apply them once,
then upgrade as usual:

```bash
helm show crds oci://ghcr.io/kubehero-io/charts/kubehero --version 0.4.0 \
  | kubectl apply --server-side -f -
helm upgrade kubehero oci://ghcr.io/kubehero-io/charts/kubehero \
  -n kubehero-system --reuse-values
```

The control plane applies Postgres migration `0004` on start.

### Agent actions (off by default)

- **Proposals.** `ProposalService` takes three kinds: `rightsizing.apply`
  (reduce one Deployment or StatefulSet to what KubeHero measured),
  `alert_rule.upsert` and `silence.create` (24 hours at most). An agent
  names the target and gives a reason and evidence. It never supplies
  sizes: the control plane measures when the proposal is filed and again
  when it is approved, and the operator measures when it applies.
- **Approval needs an admin.** The `agent` role is refused on approve,
  reject, token management and every other write. Tests cover each
  role against each call.
- **The operator applies.** It pulls approved actions from the control
  plane every 30 seconds and applies each one as a `RightsizingPolicy`
  limited to that one workload, reductions only, through every existing
  guard. It reports the result and a change id for `kubehero undo`.
- **Limits.** 60 proposals an hour per author, duplicates refused,
  proposals expire after 7 days, protected namespaces are checked by the
  control plane and by the operator, and alert-rule proposals cannot
  touch notification channels.
- **Turn it on** with `agents.enabled=true`. It needs
  `controlPlane.auth.requireAuth=true`; the chart refuses to render
  otherwise and the control plane refuses to enable it.
  `agents.protectedNamespaces` adds namespaces a proposal can never
  target.
- Guide: <https://kubehero.io/docs/agent-actions>.

### Tokens

- **Managed API tokens.** `TokenService` and `kubehero tokens
  create|list|revoke`. Tokens have a role (including the new `agent`
  role), an expiry, and for agents optional limits by cluster, namespace
  and proposal kind. A token limited by cluster or namespace can only
  file rightsizing proposals, because alert rules and silences reach
  the whole fleet. Only a SHA-256 hash is stored, and a revoked token
  stops working within seconds. Install-time API keys and OIDC work as
  before.

### CLI and MCP

- `kubehero proposals list|show|approve|reject|withdraw|create`.
- `kubehero mcp --allow-proposals` adds `propose_action`,
  `list_proposals`, `get_proposal` and `withdraw_proposal`. Without the
  flag the server exposes the same 13 read-only tools as before. There
  is no tool to approve.

### Operator

- `RightsizingPolicy` gains `targets` (limit a policy to named
  workloads) and `reductionsOnly` (never raise a request or limit).
- The operator refuses a proposal policy that is not confined to one
  workload, and checks with a dry run that the installed CRD keeps the
  new fields. On a 0.3 CRD it fails the proposal with a message that
  says to apply `crds/`; it does not widen the change.

### Fixed

- **Arming from the dashboard and `kubehero cap --arm` reaches the
  cluster.** The control plane recorded the request but nothing carried
  it to the operator, so only `kubectl annotate` armed a policy. The
  operator now reports its policies to the control plane and applies arm
  and disarm requests, recording who asked.

### Dashboard

- **Proposals.** An inbox for what agents have proposed, with KubeHero's
  own measurement, the evidence, approve and reject for admins, and the
  result and undo command once applied.
- **Motion.** Views ease in, numbers roll, charts draw themselves and the
  active mark glides between sidebar items and tabs. Off under
  `prefers-reduced-motion`. No new dependencies.
- **A sidebar you can read on narrow screens.** The icon rail slides open
  with labels on hover or keyboard focus and can be pinned.

## v0.3.4 — 2026-12-19

A security and honesty patch. Upgrade the dashboard: its Next.js version
had two critical advisories. The 100-node production limit is gone from
the licence. No API, schema or chart-values changes.

### Security

- **Dashboard on Next.js 16.4.6.** 16.3.6 had two unauthenticated
  remote-code-execution advisories (image optimization and `use cache`),
  plus an SSRF and a denial of service. The dashboard does not use
  `use cache`; upgrade anyway.
- **Go 1.26.12 and `golang.org/x/net` 0.65** for every service and the
  CLI, which fixes the `net/http` and `crypto/x509` advisories
  `govulncheck` reported as reachable. Also `klauspost/compress` 1.21.0,
  `andybalholm/brotli` 1.3.0 and OpenTelemetry 1.48.0 in the operator.
- `govulncheck` is clean on every module, and `pnpm audit` has no high or
  critical findings.

### Licensing

- **No node limit.** The BSL 1.1 grant allowed production use up to 100
  nodes. It now allows production use at any scale; the one thing it does
  not allow is reselling the BSL components as a hosted or managed
  service.
- The advisor and the docs source are listed in `LICENSE-BSL-1.1` (their
  file headers already said BSL), the licence files carry the full texts,
  and the new `LICENSING.md` has the per-component table in plain
  language.

### Dashboard

- **Settings shows real data.** The page was a mock-up: invented team
  members, API keys and a node count, buttons that did nothing, and CLI
  commands that do not exist. It now shows who is signed in, with which
  role, whether the control plane is connected and how many clusters are
  registered, and points to the Helm values and CLI commands that
  configure everything else.
- **Posture says it is a preview.** The control plane does not ingest
  vulnerability feeds yet. With a control plane connected, the page showed
  sample CVEs under a "live" badge; it is now labelled as sample data.
- The onboarding tour prints the real install command. It printed
  `--set org=…` and `--set agent.token=…`, which the chart does not have.

### Control plane

- **A connected store never returns sample rows.** On a fresh install the
  audit log was padded with demo entries until the first real one, and
  `ListVulnerabilities` always returned sample CVEs. With Postgres or
  ClickHouse configured, `ListAuditLog`, `ListClusters` and
  `ListVulnerabilities` now return what is there, which can be nothing.
  Demo data is served only when no store is configured at all.

### Docs

- **SCIM is marked as a preview.** The `/scim/v2` endpoint keeps users in
  memory and is not consulted for access; the docs described it as
  provisioning. Access is decided by OIDC group claims and API keys.

### Upgrade notes

- Upgrade in place: `helm upgrade` to chart 0.3.4 with the values you
  installed with.

## v0.3.3 — 2026-09-29

eBPF CPU profiling on local clusters. No API, schema or chart-values
changes.

### eBPF

- **CPU profiling on kind, k3d and Docker Desktop.** There, every
  Kubernetes node is a container sharing one kernel, so the collector
  never saw the kernel's top-level PIDs and switched the profiler off.
  It now maps each container cgroup it can see to its PID namespace, has
  the kernel record each sample's PID inside the process's own namespace,
  and maps it back per container. Each node profiles only its own pods:
  samples from other nodes are dropped before a stack is taken
  (`samples_foreign` in the collector's metrics). No BTF needed; Linux
  5.7+. Behaviour on regular nodes is unchanged.

### Tests

- The kind e2e requires eBPF CPU profiles (its nodes are containers, so
  this is the nested path), and a kernel test covers it
  (`make ebpf-test-nested` in `services/collector`).

### Upgrade notes

- Upgrade in place: `helm upgrade` to chart 0.3.3 with the values you
  installed with.

## v0.3.2 — 2026-09-29

A security patch. **Upgrade if you run the advisor without network
policies** (the default): the advisor answered unauthenticated callers.
No API, schema or chart-values changes.

### Security

- **The advisor authenticates its callers**
  ([GHSA-w8qv-6r23-wjjc](https://github.com/kubehero-io/platform/security/advisories/GHSA-w8qv-6r23-wjjc)).
  It reads the control plane
  with its own service token but did not check who was asking, so any pod
  that could reach it could read briefings and investigations over cost,
  logs and alerts, and with an Anthropic key configured, run up the
  operator's Claude bill. Every advisor RPC now needs a bearer token the
  control plane accepts, with the `viewer` role or above; cluster
  enrollment tokens are refused. A call without a token passes only when
  the control plane itself accepts anonymous requests. The dashboard, the
  CLI and `kubehero mcp` already send the signed-in user's token.
- **`kubehero mcp --http` refuses cross-origin browser requests**, so a
  web page can't drive a local MCP server that holds your token (DNS
  rebinding was already refused).

### Tests

- The end-to-end suite on GitHub's runners now covers every product path:
  the Loki / OTLP / OpenCost / FOCUS APIs, alert rules firing, the
  operator's guarded rightsizing from recommend through armed apply to
  `kubehero undo`, the advisor, the CLI and its MCP server, and the
  dashboard. A second job upgrades the latest release in place with live
  data and checks that nothing is lost. eBPF flows are required.

### Upgrade notes

- Upgrade in place: `helm upgrade` to chart 0.3.2 with the values you
  installed with. Anything that calls the advisor directly needs a
  KubeHero token (the same one it uses for the control plane).

## v0.3.1 — 2026-09-28

A patch release: the dashboard fits a phone screen. No API, schema or
chart-values changes.

### Fixes

- **Dashboard on phones.** Six pages (allocation, chargeback, ceiling log,
  logs, profiles, network) were wider than a phone screen and scrolled
  sideways. Time charts' screen-reader data tables no longer widen the
  page, segmented pickers scroll within themselves, and on narrow screens
  the top bar shows the cluster switcher and account menu as icons (both
  keep their accessible names), with the cluster picker opening as a
  full-width sheet. Desktop layouts are unchanged.

### Project

- GitHub Release notes are generated from this changelog and unwrapped, so
  they render without hard line breaks.

### Upgrade notes

- Upgrade in place: `helm upgrade` to chart 0.3.1 with the values you
  installed with.

## v0.3.0 — 2026-09-28

**Every signal, every dollar, one agent.** v0.3 turns KubeHero from a cost
tool into one install for the signals teams usually spread across five:
cost allocation, logs, continuous profiling, eBPF network cost and alerting.
Rightsizing now actually adjusts, and read-only agents tie it all together.
It also fixes the bugs that inflated spend on multi-node clusters. Upgrade
notes are at the end.

### Cost allocation (OpenCost-compatible)

- Allocation by any dimension: cluster, namespace, workload, controller, pod,
  container, node, nodepool, team, cost center, zone or `label:<key>`. Idle
  rows, idle sharing (weighted or even) and shared-namespace redistribution.
- Per-resource cost: CPU, RAM and GPU split by the cost model (GPU nodes
  attribute a documented share of the price to accelerators), plus network
  cost from eBPF flows and log volume per row.
- OpenCost-compatible `/allocation/compute` and `/allocation`. OpenCost and
  Kubecost API consumers, and the dashboards built on them, work unchanged.
- FinOps FOCUS 1.2 CSV export at `/api/v1/export/focus`, with allocated
  estimates labelled as such.
- Cost time series with a month-end forecast, chargeback by team and cost
  center, and a fleet efficiency score.

### Logs (Loki-class)

- The collector tails `/var/log/pods` on every node into ClickHouse. It
  handles CRI and docker json-file, reassembles partial lines, keeps
  rotation- and truncation-safe checkpoints, detects level and trace id, and
  rate-limits per container.
- LogQL: stream selectors, line filters, `json` / `logfmt` / `regexp`
  parsers, label filters, `line_format`, `drop` / `keep`, and metric queries
  (`count_over_time`, `rate`, `bytes_over_time`, `bytes_rate`,
  `absent_over_time` with `sum` / `avg` / `min` / `max` / `count` / `topk` /
  `bottomk` by or without), compiled to parameterised ClickHouse SQL.
- Live tail, Drain pattern mining, and log-volume cost per team.
- Drop-in Loki push (JSON and protobuf+snappy) and query APIs: Promtail,
  Grafana Alloy, Fluent Bit and Grafana's Loki datasource work unchanged.
  OTLP/HTTP logs at `/v1/logs`.

### Continuous profiling (Pyroscope-class)

- eBPF whole-node CPU profiling at 49 Hz: kernel and user stacks for every
  container, symbolised from ELF symbol tables and Go's pclntab. No code
  changes, no restarts.
- pprof scraping for pods annotated the Pyroscope/Alloy way
  (`profiles.grafana.com/*`) or with `kubehero.io/profile*`.
- A Pyroscope-compatible `/ingest` endpoint for SDK pushes (pprof and folded).
- Flamegraphs, diff flamegraphs against a baseline window, top functions, and
  $/month per function from the workload's CPU spend.

### eBPF network

- `cgroup_skb` ingress and egress programs account bytes and packets per
  endpoint pair; TCP retransmits come from the `tcp:tcp_retransmit_skb`
  tracepoint. The programs only observe: traffic is never dropped or altered.
- A workload service map with bytes, retransmits and cost per edge, and
  per-workload network spend.
- Cross-zone and internet egress priced per GB, with per-cloud defaults you
  can override.

### Rightsizing that adjusts

- Per-container p50 / p95 / p99 / max from 5-minute usage rollups. CPU is
  sized to a percentile plus headroom; memory never below the observed max
  and never down after an OOM kill; confidence comes from sample coverage;
  savings are priced from the workload's own cost.
- `RightsizingPolicy` now acts. `recommend` writes recommendations to status;
  `shadow` records and audits what it would change; `apply` patches requests
  only after a human arms the policy, with bounded steps, `maxChangePerDay`,
  a confidence floor, and never mid-rollout or on a container a VPA owns.
- The previous resources are recorded so `kubehero undo` restores them.

### Alerting

- One evaluator over logs (LogQL metric queries), spend rate, budget burn,
  anomalies, network spend and cluster events: OOM kills, crash loops,
  unschedulable pods.
- pending → firing → resolved with templated annotations, silences and
  re-notification. Test a rule before you save it.
- Channels: Slack, PagerDuty, Opsgenie, Microsoft Teams, Discord, generic
  webhooks and Alertmanager.
- A default rule set on first boot: error spikes, OOM kills, spend anomalies,
  budget burn and egress.

### Agents

- Ask KubeHero: investigations run a bounded, read-only tool loop over
  allocation, anomalies, logs and patterns, profiles, the service map,
  network costs, alerts and rightsizing, and answer with cited evidence, deep
  links and guarded proposals.
- Claude as the brain with your own Anthropic API key (Claude Opus 5 by
  default, set `KUBEHERO_ADVISOR_MODEL` to change it), and a deterministic
  rules brain as the offline default and the fallback on any error. Without a
  key, nothing leaves the cluster.
- `kubehero mcp`: an MCP server (stdio or streamable HTTP) exposing the same
  read-only tools to Claude and other agents.
- Every proposal from any brain is validated against the CRD whitelist;
  anything else is downgraded to investigate-only. The advisor holds no
  Kubernetes credentials.

### CLI, dashboard and chart

- CLI: `kubehero cost`, `logs` (`-f` live tail, `--patterns`),
  `profile top | flame`, `network`, `rightsize`, `alerts`, `ask` and `mcp`.
- Dashboard on Next.js 16: logs, profiles, network, allocation, rightsizing,
  alerts and Ask explorers, plus a per-workload correlation page. Token
  sign-in with per-user roles.
- Helm chart 0.3.0: embedded single-replica Postgres 18 and ClickHouse 26.8
  LTS by default (managed stores via a DSN Secret for production), generated
  and persisted tokens with auth required by default, network policies and
  restricted security contexts throughout.

### Fixes

- **Per-node collector attribution.** Every collector pod listed all pods in
  the cluster and fetched every node's kubelet summary, so an N-node cluster
  reported N× its real cost (and made N² kubelet calls). Each collector now
  reports only its own node; cluster-scoped scans run on an elected leader.
- **Spend priced as rate × interval.** Samples arrive every few seconds, but
  rollups summed per-second rates as if every row covered one second.
  Rollups and the burn rate now use `cost_usd_sec × interval_sec`.
- **A ClickHouse schema that actually applies.** Versioned migrations,
  applied once and recorded, and a control plane that waits for its stores
  instead of quietly serving demo data.
- **AWS prices without the memory spike.** The pricing engine decoded
  AWS's whole regional EC2 offer file (about 460 MB for us-east-1) into
  memory on every cache miss, far past its 256 MiB limit. It now streams
  each region once every 12 hours, keeping only on-demand Linux rates (a
  few MB of memory), downloads in the background, and answers from its
  cache or the static table in the meantime.
- **Enrollment tokens are verified.** A cluster token now authenticates its
  own cluster only, and can't write telemetry for another.
- **Public images and chart**, tagged to the app version. A Helm install now
  wires the stores into the control plane, so it runs on real data instead of
  demo fixtures.

### Upgrade notes

- Migrations run automatically on control-plane start (ClickHouse
  `0002_signals` and `0003_logs_exact_volume`, and the new Postgres
  migrations). `control-plane migrate` runs them on their own.
- The collector DaemonSet gains host mounts (`/var/log/pods` read-only,
  `/var/lib/kubehero`, the cgroup v2 filesystem) and, with eBPF on, runs
  privileged with `hostPID`. Set `collector.ebpf.enabled=false` to run it
  unprivileged without the kernel signals.
- Auth is required by default: read the admin token from the
  `kubehero-control-plane` Secret.
- The Bitnami Postgres / ClickHouse subcharts are gone: use the embedded
  stores, or point `postgresql.external` / `clickhouse.external` at your own.
- Coming from 0.1.x: v0.2.0 was a source milestone and never shipped images
  or a chart. Everything in it (the advisor image included) ships here.

## v0.2.0 — 2026-07-09 (source only, not tagged)

- New advisor service: agentic briefings (headline, markdown and a spoken
  script) generated by Claude with your Anthropic API key, or by a
  deterministic rules engine without one. Every proposed action is validated
  against the CRD schema; anything else is downgraded to investigate-only.
- Dashboard: Advisor page with voice playback and guarded-CRD action cards.
  Session cookies are HMAC-signed and httpOnly.
- Collector: measured utilization from the kubelet Summary API, blended with
  requests for attribution.
- Pricing engine: live AWS, GCP and Azure catalogs behind a TTL cache with
  request coalescing and stale-then-static fallback.
- Control plane: spend-anomaly detection (rolling z-scores per workload) and
  `KUBEHERO_DEMO_MODE=false` to hard-disable demo fixtures.
- Reference Terraform for GKE.

## v0.1.0 — 2026-05-22

Initial public release: six multi-arch images (control-plane, operator,
collector, pricing-engine, cli, dashboard), cosign-signed with SBOM
attestations, and the Helm chart. The operator reconciles BudgetPolicy,
CeilingPolicy and RightsizingPolicy (Ready / Armed / Tripped) with an HPA-cap,
evict and cordon actuator; the control plane has API-key and OIDC auth; the
CLI covers cluster enrollment, scan, rightsize, apply, `cap --arm`, undo and
quote.
