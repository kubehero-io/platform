// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// /proposals: the inbox for changes agents ask for. An agent files a
// proposal (it holds no cluster credentials); an admin approves or
// rejects it here; the cluster's operator makes the change through the
// same guards as any policy. The numbers shown are KubeHero's own
// measurement, never the proposer's.

import Link from "next/link";
import { ArrowUpRight, Inbox } from "lucide-react";
import { Topbar } from "@/components/topbar";
import { DataSourceBadge } from "@/components/data-source-badge";
import { PageHeader } from "@/components/ui/page-header";
import { UrlTabs } from "@/components/ui/url-tabs";
import { Chip } from "@/components/ui/chip";
import { EmptyState } from "@/components/ui/empty-state";
import { CopyButton } from "@/components/ui/copy-button";
import { DecideProposal } from "@/components/proposals/decide";
import { listProposals } from "@/lib/api/proposals";
import { authMode } from "@/lib/auth-mode";
import { canAdmin } from "@/lib/roles";
import { getSessionView } from "@/lib/session";
import { formatAgo, formatBytes, formatCores, formatUsd } from "@/lib/chart/scale";
import { isOpen, KIND_LABEL, stateTone, type Proposal } from "@/lib/proposals/types";
import { flatParams, param, type SearchParamsRecord } from "@/lib/url";
import { requestNow } from "@/lib/request-time";

export const metadata = { title: "Proposals · KubeHero" };
export const dynamic = "force-dynamic";

const PATH = "/proposals";
const DOCS = "https://kubehero.io/docs/agent-actions";
const TABS = ["waiting", "in-progress", "history"] as const;
type Tab = (typeof TABS)[number];

export default async function ProposalsPage({ searchParams }: { searchParams: Promise<SearchParamsRecord> }) {
  const sp = await searchParams;
  const params = flatParams(sp);
  const tab: Tab = (TABS as readonly string[]).includes(param(sp, "tab")) ? (param(sp, "tab") as Tab) : "waiting";

  const [res, session] = await Promise.all([listProposals(), getSessionView()]);
  const admin = authMode() === "demo" || canAdmin(session?.role);
  const now = requestNow();
  const all = res.data.proposals;
  const waiting = all.filter((p) => p.state === "proposed");
  const inProgress = all.filter((p) => p.state === "approved" || p.state === "applying");
  const history = all.filter((p) => !isOpen(p));
  const shown = tab === "waiting" ? waiting : tab === "in-progress" ? inProgress : history;
  const waitingUsd = waiting.reduce((s, p) => s + p.expectedMonthlyUsd, 0);

  const tabs = [
    { id: "waiting", label: "waiting for you", count: waiting.length, tone: waiting.length > 0 ? "var(--color-warn)" : undefined },
    { id: "in-progress", label: "in progress", count: inProgress.length },
    { id: "history", label: "history", count: history.length },
  ];

  const title = !res.data.enabled
    ? "Agent actions are off."
    : waiting.length > 0
      ? `${waiting.length} proposal${waiting.length === 1 ? "" : "s"} waiting for a decision.`
      : "Nothing is waiting for a decision.";

  return (
    <>
      <Topbar crumbs={[{ label: "agents" }, { label: "proposals" }]} range={false} />
      <div className="px-5 py-6">
        <PageHeader
          icon={Inbox}
          iconTone={waiting.length > 0 ? "var(--color-warn)" : undefined}
          eyebrow={<>/// proposals · agents propose · you approve · the operator applies</>}
          title={title}
          sub={
            res.data.enabled ? (
              <>
                Agents never hold cluster credentials. They propose a change here, an admin decides, and the operator makes it through every safety guard.
                {waitingUsd > 0 && <> Waiting proposals add up to about {formatUsd(waitingUsd)} a month.</>}
              </>
            ) : (
              <>Agents can read and advise, but they cannot file proposals until an admin turns this on.</>
            )
          }
          actions={
            <>
              <a href={DOCS} target="_blank" rel="noreferrer" className="btn-secondary !px-2.5 !py-1 !text-[12px]">
                How it works <ArrowUpRight className="h-3.5 w-3.5" aria-hidden />
              </a>
              <DataSourceBadge source={res.source} reason={res.reason} detail={res.detail} />
            </>
          }
        />

        {!res.data.enabled && all.length === 0 ? (
          <div className="border border-[var(--color-line-bright)] bg-[var(--color-bg-raised)]">
            <EmptyState
              icon={Inbox}
              title="Turn on agent actions to let agents propose changes"
              body="It is off by default and needs sign-in to be required. Once it is on, create a token for your agent and connect it over MCP. Nothing changes in a cluster until an admin approves."
              code={"helm upgrade kubehero kubehero/kubehero --reuse-values \\\n  --set agents.enabled=true\n\nkubehero tokens create finops-bot --namespace shop"}
              secondary={{ href: DOCS, label: "Read the guide" }}
            />
          </div>
        ) : (
          <div className="border border-[var(--color-line-bright)] bg-[var(--color-bg-raised)]">
            <UrlTabs pathname={PATH} params={params} tabs={tabs} active={tab} label="proposal views" />
            {shown.length === 0 ? (
              <EmptyState
                compact
                icon={Inbox}
                title={tab === "waiting" ? "No proposals are waiting" : tab === "in-progress" ? "Nothing is being applied" : "No decided proposals yet"}
                body={
                  tab === "waiting"
                    ? "When an agent proposes a change it shows up here with KubeHero's own measurement of what would change."
                    : tab === "in-progress"
                      ? "Approved changes sit here until the cluster's operator reports the result, usually within a minute."
                      : undefined
                }
              />
            ) : (
              <ul data-nav-list>
                {shown.map((p) => (
                  <ProposalRow key={p.id} p={p} now={now} admin={admin} />
                ))}
              </ul>
            )}
          </div>
        )}
      </div>
    </>
  );
}

function ago(iso: string, now: number): string {
  const t = Date.parse(iso);
  return Number.isFinite(t) ? `${formatAgo(now - t)} ago` : "";
}

function ProposalRow({ p, now, admin }: { p: Proposal; now: number; admin: boolean }) {
  const expires = Date.parse(p.expiresAt);
  const rightsizing = p.kind === "rightsizing.apply";
  return (
    <li className="border-b border-[var(--color-line)] px-4 py-4 last:border-b-0">
      <div className="flex flex-wrap items-center gap-2">
        <Chip tone={stateTone(p.state)}>{p.state}</Chip>
        <Chip dot={false}>{KIND_LABEL[p.kind] ?? p.kind}</Chip>
        <span className="font-mono text-[13px] text-[var(--color-fg)]" data-nav-item tabIndex={-1}>
          {p.target}
        </span>
        {p.cluster && <span className="font-mono text-[11px] text-[var(--color-fg-faint)]">on {p.cluster}</span>}
        {p.expectedMonthlyUsd > 0 && (
          <span
            className="ml-auto font-mono text-[12.5px] tabular-nums"
            style={{ color: isOpen(p) || p.state === "applied" ? "var(--color-signal)" : "var(--color-fg-faint)" }}
            title="KubeHero's estimate, not the proposer's"
          >
            {isOpen(p) || p.state === "applied" ? "saves" : "would have saved"} about {formatUsd(p.expectedMonthlyUsd)}/mo
          </span>
        )}
      </div>

      {p.summary && <p className="mt-2 text-[13px] leading-relaxed text-[var(--color-fg)]">{p.summary}</p>}

      <p className="mt-2 max-w-3xl text-[12.5px] leading-relaxed text-[var(--color-fg-dim)]">
        <span className="font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">Why · </span>
        {p.rationale}
      </p>

      {p.changes.length > 0 && (
        <div className="mt-3 max-w-3xl overflow-x-auto">
          <table className="w-full border-collapse text-[12px]">
            <caption className="pb-1 text-left font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
              Measured by KubeHero, not by the proposer
            </caption>
            <thead>
              <tr className="border-b border-[var(--color-line)] text-left font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
                <th scope="col" className="py-1.5 pr-3 font-normal">container</th>
                <th scope="col" className="py-1.5 pr-3 font-normal">cpu request</th>
                <th scope="col" className="py-1.5 pr-3 font-normal">memory request</th>
                <th scope="col" className="py-1.5 pr-3 font-normal">confidence</th>
              </tr>
            </thead>
            <tbody>
              {p.changes.map((c) => (
                <tr key={c.container} className="border-b border-[var(--color-line)] font-mono tabular-nums last:border-b-0">
                  <td className="py-1.5 pr-3 text-[var(--color-fg)]">{c.container}</td>
                  <td className="py-1.5 pr-3 text-[var(--color-fg-dim)]">
                    {c.cpuFrom === c.cpuTo ? "unchanged" : `${formatCores(c.cpuFrom)} → ${formatCores(c.cpuTo)}`}
                  </td>
                  <td className="py-1.5 pr-3 text-[var(--color-fg-dim)]">
                    {c.memFrom === c.memTo ? "unchanged" : `${formatBytes(c.memFrom)} → ${formatBytes(c.memTo)}`}
                  </td>
                  <td className="py-1.5 pr-3 text-[var(--color-fg-dim)]">{c.confidence || "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {rightsizing && isOpen(p) && (
            <p className="mt-1.5 text-[11.5px] leading-relaxed text-[var(--color-fg-faint)]">
              The operator measures again when it applies, only ever reduces, and moves at most 50% per change, so the first step can be smaller.
            </p>
          )}
        </div>
      )}

      {!rightsizing && p.params && p.params !== "{}" && (
        <pre className="mt-3 max-w-3xl overflow-x-auto border border-[var(--color-line)] bg-[var(--color-bg-sunken)] px-3 py-2 font-mono text-[11px] leading-relaxed text-[var(--color-fg-dim)]">
          {pretty(p.params)}
        </pre>
      )}

      {p.evidence.length > 0 && (
        <ul className="mt-3 max-w-3xl space-y-1">
          {p.evidence.map((e, i) => (
            <li key={i} className="flex flex-wrap items-baseline gap-x-2 text-[12px] text-[var(--color-fg-dim)]">
              <span className="font-mono text-[10px] uppercase tracking-[0.12em] text-[var(--color-fg-faint)]">{e.type}</span>
              {e.type === "logql" ? (
                <Link href={`/logs?q=${encodeURIComponent(e.ref)}`} className="break-all font-mono text-[11.5px] text-[var(--color-cool)] hover:text-[var(--color-fg)]">
                  {e.ref}
                </Link>
              ) : (
                <span className="break-all font-mono text-[11.5px]">{e.ref}</span>
              )}
              {e.note && <span>{e.note}</span>}
            </li>
          ))}
        </ul>
      )}

      <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-[11px] text-[var(--color-fg-faint)]">
        <span>
          filed by {p.createdBy || "unknown"}
          {p.createdByRole ? ` (${p.createdByRole})` : ""} {ago(p.createdAt, now)}
        </span>
        {p.risk && <span>risk {p.risk}</span>}
        {p.state === "proposed" && Number.isFinite(expires) && expires > now && <span>expires in {formatAgo(expires - now)}</span>}
        {p.decidedBy && (
          <span>
            {p.state === "rejected" ? "rejected" : "approved"} by {p.decidedBy} {ago(p.decidedAt, now)}
          </span>
        )}
      </div>

      {p.decisionReason && (
        <p className="mt-2 max-w-3xl text-[12.5px] leading-relaxed text-[var(--color-fg-dim)]">
          <span className="font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">Reviewer · </span>
          {p.decisionReason}
        </p>
      )}
      {p.result && (
        <p className="mt-2 max-w-3xl text-[12.5px] leading-relaxed" style={{ color: p.state === "failed" ? "var(--color-warn)" : "var(--color-fg-dim)" }}>
          <span className="font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">Result · </span>
          {p.result}
        </p>
      )}
      {p.changeIds.length > 0 && (
        <div className="mt-2 flex flex-wrap items-center gap-2 font-mono text-[11.5px] text-[var(--color-fg-dim)]">
          <span className="text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">Undo</span>
          {p.changeIds.map((id) => (
            <span key={id} className="inline-flex items-center gap-1.5 border border-[var(--color-line)] bg-[var(--color-bg-sunken)] px-1.5 py-0.5">
              kubehero undo {id}
              <CopyButton text={`kubehero undo ${id}`} />
            </span>
          ))}
        </div>
      )}

      {p.state === "proposed" && (
        <div className="mt-4">
          <DecideProposal id={p.id} summary={p.summary || p.target} canDecide={admin} needsCluster={rightsizing} />
        </div>
      )}
    </li>
  );
}

function pretty(json: string): string {
  try {
    return JSON.stringify(JSON.parse(json), null, 2);
  } catch {
    return json;
  }
}
