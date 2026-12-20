# Spec: agent actions with bounded auto-approve

Status: phase 1 (M0 to M5: agent tokens, proposals, the operator channel, MCP and CLI, human approval) shipped in 0.4.0. Approval rules, pause, auto-revert, wake-ups and the advisor hand-off (M6 to M9) are not built yet.
Target: KubeHero 0.4.
Decision already taken: agents may apply changes without a human only inside limits an admin sets ("bounded auto-approve"). Default is off.

## 1. Objective

Let a fleet of AI agents (Claude Code, the Claude Agent SDK, anything that speaks MCP, and KubeHero's own advisor) do four things against a KubeHero install:

1. **Advise.** Read every signal. This exists today.
2. **Alert.** Get woken up when something fires, and create or tune alert rules.
3. **Reduce waste.** Get rightsizing applied to workloads.
4. **Patch.** Change resource requests, limits and KubeHero policies. Image and CVE patching is out of scope (section 9).

The rule that makes this safe to sell: **no model ever holds cluster-write credentials.** Agents file proposals. A gate approves them: a human by default, or an approval rule with hard limits that an admin wrote. The operator stays the only component that writes to a workload, and every change stays bounded, audited and reversible.

### Who it is for

- **Platform and FinOps engineers** who want waste removed without reviewing 164 recommendations by hand.
- **Teams already running agents** who want KubeHero as a tool their agents can act through.
- **Security reviewers** who need to see who changed what, on whose authority, and how to stop it.

### Success criteria

- An agent with an `agent` token can file a rightsizing proposal through MCP, and it lands in the dashboard inbox with evidence and expected saving.
- A human approves it; the operator applies it within one reconcile interval; `kubehero undo` reverts it.
- With an approval rule for a non-production namespace, the same proposal applies with no human, and is refused when it exceeds any limit in the rule.
- `kubehero agents pause` stops every pending and future agent-originated apply within 60 seconds.
- An agent token cannot approve a proposal, create or change an approval rule, or mint a token. Tests prove each refusal.
- Every step (proposed, approved by whom or by which rule, applied, reverted) is one audit row tied to the agent's identity.
- An install that never enables the feature behaves exactly as 0.3.4 does.

## 2. What exists today (verified in the code)

- **MCP server:** `kubehero mcp` exposes 13 tools, all annotated read-only (`cli/kubehero/internal/mcpserver/server.go`).
- **Advisor:** returns `ProposedAction` messages with a ready CRD manifest and `status = "proposed"`. It has no Kubernetes credentials and calls no mutation RPCs (`packages/proto/kubehero/v1/advisor.proto`).
- **Operator:** reconciles `BudgetPolicy`, `CeilingPolicy`, `RightsizingPolicy`. It acts only when the object carries `kubehero.kubehero.io/armed: "true"` (`services/operator/internal/controller/arming.go`). Rightsizing has safety options: `minReplicas`, `p95HeadroomPct`, `observationWindow`, `maxChangePerDay`, `minConfidence`.
- **Recommendations:** the operator does not compute sizes. It asks the control plane (`ListRightsizing`), which owns the usage history.
- **Roles:** viewer, member, auditor, admin, owner (`services/control-plane/internal/auth/auth.go`). `ArmPolicy` requires admin.
- **Audit:** append-only rows with an HMAC signature (`store.AuditStore`).
- **Undo:** `kubehero undo <id>` runs from the CLI with the user's kubeconfig.
- **Alert channels:** Slack, PagerDuty, Opsgenie, Teams, Discord, generic JSON webhook, Alertmanager.

### A gap to close first

The control plane has a `policies` table described as a mirror of the cluster's CRDs, and `ArmPolicy` flips an `armed` column in it. I found no code that writes that mirror (`PolicyStore.Upsert` has no caller outside the store package) and no code in the operator that reads the armed column. The operator's only arming input is the annotation on the CRD.

If that reading is right, arming from the dashboard or `kubehero cap --arm` records the intent in Postgres but does not reach the cluster. **Task 0 is to confirm this with a test.** Either way this spec needs a real channel from the control plane to each cluster's operator, and section 4.4 defines one. Fixing it also makes dashboard arming work in federated installs.

## 3. Capability map

| Id | Module | Depends on | Phase |
|---|---|---|---|
| M0 | Confirm and test the control-plane-to-operator gap | none | 1 |
| M1 | Agent identity: `agent` role and managed tokens | none | 1 |
| M2 | Proposals: store, state machine, RPCs, audit | M1 | 1 |
| M3 | Delivery: operator pulls approved actions and reports results | M2 | 1 |
| M4 | Agent surface: MCP tools and CLI | M2 | 1 |
| M5 | Human approval: dashboard inbox and CLI | M2, M3 | 1 |
| M6 | Approval rules: bounded auto-approve, budgets, pause switch | M2, M3 | 2 |
| M7 | Auto-revert on regression | M3 | 2 |
| M8 | Wake-ups: signed agent webhook channel | none | 3 |
| M9 | Advisor files its own proposals | M2 | 3 |

Phase 1 ships "agents propose, humans approve" end to end and is useful by itself. Phase 2 adds the autonomy. Phase 3 closes the loop so agents react without polling.

## 4. Design

### 4.1 Agent identity (M1)

- New role `agent`, ranked beside `member`: it can read everything a viewer can and can create and withdraw **its own** proposals. It cannot approve, arm, register clusters, manage rules or manage tokens.
- Tokens move from an install-time Secret to Postgres: `api_tokens(id, name, role, token_hash, scopes, created_by, created_at, expires_at, revoked_at, last_used_at)`. Only a hash is stored. The token is shown once.
- Agent tokens must have an expiry (default 30 days, maximum 90) and may carry scopes: clusters, namespaces, proposal kinds.
- `KUBEHERO_API_KEYS` keeps working, so existing installs do not break.
- This is the same work as the roadmap item "API tokens you can manage".

### 4.2 Proposals (M2)

A proposal is a request for one bounded change.

```
proposals(
  id, org_id, cluster_id, kind, target, params jsonb,
  rationale text, evidence jsonb, expected_monthly_usd,
  risk, state, created_by, created_at, expires_at,
  decided_by, decided_via, decided_at, decision_reason,
  applied_at, undo_id, result jsonb, dedupe_key
)
```

**States:** `proposed` → `approved` | `rejected` | `withdrawn` | `expired`; `approved` → `applying` → `applied` | `failed`; `applied` → `reverted`.

**Kinds in version 1:**

| Kind | What it does | Auto-approvable |
|---|---|---|
| `rightsizing.apply` | Apply KubeHero's current recommendation to one workload | Yes |
| `alert_rule.upsert` | Create or change an alert rule | Yes |
| `silence.create` | Silence an alert for a bounded time (maximum 24 hours) | Yes |
| `budget.upsert` | Create or change a `BudgetPolicy` (reporting only) | Yes |
| `ceiling.upsert` | Create or change a `CeilingPolicy`, unarmed | No, human only |
| `ceiling.arm` | Arm a ceiling, which can scale down or evict | No, human only |

**Rules that hold for every proposal:**

- **Agents select, they do not author numbers.** A `rightsizing.apply` proposal names a workload. The CPU and memory values come from KubeHero's own recommendation, recomputed at approval time. An agent may ask for a more conservative change (a smaller step), never a larger one. A hallucinated number cannot reach a pod.
- **Server-side validation.** Kind on the whitelist, target exists, target not in a protected namespace (`kube-system`, `kubehero-system`, plus a configurable list), params within the kind's schema. No free-form YAML: the control plane renders the CRD from `params`.
- **Evidence is required.** At least one reference to a signal KubeHero holds (a recommendation id, an alert id, a LogQL query with time range). The server checks the reference resolves.
- **Deduplication.** One open proposal per `(cluster, kind, target)`. A second one returns the first.
- **Expiry.** Unapproved proposals expire after 7 days. A stale recommendation is never applied.
- **Rate limit.** Per token: 60 proposals an hour by default.

**RPCs** (`ProposalService`, new proto file): `CreateProposal`, `GetProposal`, `ListProposals`, `WithdrawProposal` (agent or above); `ApproveProposal`, `RejectProposal`, `UndoProposal` (admin). Every state change writes an audit row.

### 4.3 The gate: approval rules (M6)

An approval rule lets proposals that fit inside it skip the human.

```yaml
name: nonprod-rightsizing
enabled: true
expiresAt: 2027-03-31        # required, maximum 90 days out
agents: [finops-bot]          # token names; empty means none, not all
match:
  kinds: [rightsizing.apply]
  clusters: [gke-euw4-batch]
  namespaces: [staging-*, dev-*]
  excludeNamespaces: [staging-payments]
limits:
  maxChangePct: 20            # per proposal, against current requests
  maxMonthlyUsdPerProposal: 200
  maxProposalsPerDay: 25
  maxMonthlyUsdPerDay: 500
  minConfidence: high
  minObservationWindow: 7d
  cooldownPerWorkload: 24h
  direction: down             # down | up | both; default down
```

- **Stored in the control plane**, managed by admin-only RPCs, the dashboard and `kubehero rules`. Agents have no path to read-modify-write them: the RPCs reject the `agent` role, and there is no MCP tool for rules at all.
- **Every limit is required.** There is no "unlimited" value. A rule without an expiry is rejected.
- **Evaluation is deterministic code, not a model.** A proposal either fits every field of a rule or it waits for a human. The decision records which rule approved it and the budget left.
- **The operator's own safety still applies** after approval: `maxChangePerDay`, `minReplicas`, headroom, the VPA skip. A rule can make things stricter than the operator, never looser.
- **Pause switch.** `kubehero agents pause [--cluster X]` (admin) stops auto-approval and holds every approved-but-unapplied agent action. Also a dashboard button. Target: effective within 60 seconds.
- **Scale-ups are off by default.** Reducing requests saves money and is reversible; raising them spends money. `direction: both` must be chosen on purpose.

### 4.4 Delivery to the cluster (M3)

The operator pulls. It already calls the control plane for recommendations and burn rate, so this adds no new network direction and works in federated installs where the hub cannot reach workload clusters.

- `ActionService.PullActions(cluster_id)` returns approved actions for that cluster. `ReportAction(id, state, result)` sends the outcome. Authenticated with the cluster's enrollment token.
- For each action the operator creates or updates the CRD, sets the armed annotation, and stamps provenance annotations: `kubehero.kubehero.io/proposal-id`, `approved-by`, `approved-via` (`human` or `rule/<name>`).
- `rightsizing.apply` becomes a `RightsizingPolicy` scoped to exactly one workload, in apply mode, owned by the proposal. It is removed once applied or failed, so it does not keep resizing.
- The same channel carries human arming from the dashboard (closing the gap in section 2) and undo requests, so `UndoProposal` works without a kubeconfig.
- Polling interval 30 seconds. The pause switch is read on every poll.

### 4.5 Agent surface (M4)

New MCP tools, **off unless the server is started with `--allow-proposals`**:

| Tool | Does |
|---|---|
| `propose_action` | File a proposal. Returns the id, the state, and whether a rule approved it |
| `list_proposals` | The caller's proposals and their states |
| `get_proposal` | One proposal, with the result or the refusal reason |
| `withdraw_proposal` | Withdraw an unapplied proposal |

There is no approve tool, no rule tool and no token tool in MCP, by design. A refusal returns the specific limit that failed, so an agent can adjust or stop instead of retrying.

CLI: `kubehero proposals list|show|approve|reject|undo`, `kubehero rules list|apply|delete`, `kubehero agents list|pause|resume`, `kubehero tokens create|list|revoke`.

### 4.6 Human approval (M5)

- Dashboard "Proposals" page: inbox grouped by agent, with evidence, the exact before and after values, expected saving, and approve or reject with a reason. Bulk approve is limited to one namespace at a time.
- "Agents" page: each token, what it proposed, what was applied, saving realised, reverts, and the pause button.
- "Approval rules" page: rules, remaining daily budget, expiry countdown.
- Approving from Slack is phase 3 at the earliest.

### 4.7 Auto-revert (M7)

After an agent-originated apply the operator watches the workload for 30 minutes. If it sees an OOM kill, a crash loop or a rollout that does not become ready, it reverts the change, marks the proposal `reverted` with the cause, and blocks further auto-approval for that workload for 7 days. The agent that proposed it sees the reason.

### 4.8 Wake-ups (M8)

New channel scheme `agent+https://…`. The body is JSON with the alert, the scope, links to evidence, and a suggested investigation question. It is signed with an HMAC header and carries a timestamp, so the receiver can reject forgeries and replays. KubeHero sends a notification only; it never executes anything the receiver returns.

### 4.9 Advisor (M9)

Opt-in Helm value `advisor.fileProposals`. When on, the advisor files its `ProposedAction` items through `CreateProposal` using its own `agent` token. It still has no Kubernetes credentials, and its proposals pass the same gate as any other agent's.

## 5. Project structure

```
packages/proto/kubehero/v1/proposals.proto     ProposalService, ActionService, messages
services/control-plane/internal/
  proposals/      store, state machine, validation, service
  approval/       rule store, deterministic evaluator, budgets, pause
  tokens/         managed tokens (hashing, expiry, scopes)
  auth/           + RoleAgent
  db/migrations/  0004_tokens, 0005_proposals, 0006_approval_rules
services/operator/internal/
  actions/        pull loop, CRD materialisation, reporting
  controller/     + auto-revert watcher
cli/kubehero/cmd/                proposals.go, rules.go, agents.go, tokens.go
cli/kubehero/internal/mcpserver/ + proposal tools behind --allow-proposals
apps/dashboard/app/(dashboard)/  proposals/, agents/, settings/rules/
apps/docs/content/docs/          agents.mdx (extend), agent-actions.mdx (new), crd-reference.mdx
deploy/helm/kubehero/            values: agents.enabled, advisor.fileProposals, protectedNamespaces
```

The control plane, operator and dashboard parts are BSL 1.1. The CLI and proto parts are Apache 2.0.

## 6. Commands

```bash
task proto                      # regenerate Go and TypeScript from proto
task lint && task test          # everything
(cd services/operator && make test)                 # envtest
(cd services/<module> && GOWORK=off go mod tidy && GOWORK=off go build ./...)   # every module, before pushing
task helm:lint && task helm:template
pnpm --filter dashboard typecheck && pnpm --filter dashboard test
```

Heavy end-to-end runs happen in GitHub Actions (`e2e.yml`), not on a laptop.

## 7. Code style

Follow what the repo does now: Connect-RPC handlers that check the role first (`auth.Require`), stores behind small interfaces with a Postgres implementation, table-driven Go tests, SPDX header on every new file, conventional commits. Two additions for this feature:

- **The evaluator is a pure function**: `Evaluate(proposal, rules, usage, now) -> Decision`. No I/O, no clock reads, no model calls. That makes every limit testable in isolation.
- **Fail closed.** Any error while evaluating a rule, reading a budget or checking the pause switch means "wait for a human", never "approve".

## 8. Testing strategy

- **Unit:** state machine (every illegal transition refused); evaluator (one test per limit at the boundary, just under and just over); validation; token hashing and expiry.
- **Authorisation matrix:** every new RPC against every role. An `agent` token must be refused on approve, reject, undo, rule and token RPCs. This table is the main security test.
- **Property test:** for random proposals and rules, an auto-approved proposal never exceeds any limit of the rule that approved it, and daily budgets never go negative under concurrent approvals.
- **Operator (envtest):** pull, materialise, apply, report; pause holds an approved action; auto-revert on a simulated OOM kill; the one-workload policy is removed afterwards.
- **End to end (kind, in CI):** agent token → MCP `propose_action` → human approve → applied → `undo`. Then the same with an approval rule and no human. Then a proposal over the limit stays in `proposed`. Upgrade from 0.3.4 with the feature off changes nothing.
- **Regression:** the existing 13 MCP tools stay read-only, and without `--allow-proposals` the tool list is unchanged.

## 9. Boundaries

**Always**

- The operator is the only writer to workloads.
- Every state change is audited with the acting identity.
- Sizes come from KubeHero's measurements, not from the agent.
- New behaviour is off by default and off after upgrade.
- Fail closed.

**Ask first**

- Adding a new auto-approvable kind.
- Raising a default limit or a maximum (rule expiry, rate limits).
- Any change to what the `agent` role may call.
- Changing public wording about agents (the site and roadmap currently say agents are read-only; section 10).

**Never**

- An approve, rule or token tool in MCP.
- Kubernetes credentials for the advisor or any model.
- Free-form YAML or arbitrary `kubectl` from an agent.
- Auto-approval of anything that can evict or scale to zero (`ceiling.arm`).
- Agent actions in protected namespaces.
- A rule with no expiry or a missing limit.

**Out of scope for 0.4**

- Image and CVE patching. It needs vulnerability ingest first.
- Node pool changes, HPA edits, deleting workloads.
- Approval from Slack or chat.
- Multi-step plans (one proposal is one change).

## 10. Public wording

The site, docs and `ROADMAP.md` say "Agents stay read-only" and list "automation nobody armed" under not planned. Both stay true in spirit and need a precise rewrite when this ships:

> Agents never hold cluster credentials. They propose; a human approves, or a rule you wrote approves inside limits you set. The operator makes the change, and you can undo it.

The roadmap gets a new 0.4 row now ("Agents that act, inside limits you set"), and the "not planned" line becomes "Automation outside limits you set".

## 11. Open questions

1. **Is the control-plane-to-operator gap real?** (M0.) It decides whether M3 is new work or a fix to something half-built.
2. **Approval rules as a CRD too?** Storing them in the control plane is simpler and works across clusters. Some teams will want them in Git. A CRD could be added later without changing the evaluator.
3. **Realised savings.** Should the "Agents" page claim dollars saved? Only if measured from usage after the change, not from the estimate.
4. **Default protected namespaces** beyond `kube-system` and `kubehero-system`.
5. **Scale-up proposals.** Off by default here. Is `direction: both` wanted in 0.4 at all?

## 12. Build order

1. M0: test that proves or disproves the gap.
2. M1: `agent` role and managed tokens.
3. M2: proposals store, RPCs, audit, authorisation matrix.
4. M3: pull channel and operator materialisation; human arming rides the same channel.
5. M4 and M5: MCP tools, CLI, dashboard inbox. **Phase 1 release candidate.**
6. M6: approval rules, budgets, pause.
7. M7: auto-revert. **Phase 2.**
8. M8, M9: agent webhook channel, advisor filing. **Phase 3.**
