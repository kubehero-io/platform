// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// Settings shows what this install actually knows: who is signed in and
// what is connected. Everything else is configured through the Helm chart
// and the CLI, so the page points there instead of drawing controls that
// would do nothing.

import Link from "next/link";
import { ExternalLink } from "lucide-react";
import { Topbar } from "@/components/topbar";
import { isLive, listClusters } from "@/lib/api/client";
import { authMode } from "@/lib/auth-mode";
import { getSessionView } from "@/lib/session";

export const metadata = { title: "Settings · KubeHero" };

const DOCS = "https://kubehero.io/docs";

type Pointer = { area: string; where: string; note: string; href: string };

const CONFIGURATION: Pointer[] = [
  {
    area: "Sign-in and roles",
    where: "controlPlane.auth.apiKeysSecret · controlPlane.auth.oidc",
    note: "API keys with a role each, or OIDC tokens with groups mapped to roles.",
    href: `${DOCS}/integrations/identity`,
  },
  {
    area: "Clusters",
    where: "kubehero cluster add · kubehero cluster list",
    note: "Register another cluster with the control plane and get its enrollment token.",
    href: `${DOCS}/deploy`,
  },
  {
    area: "Alert rules and channels",
    where: "kubehero alerts rules · kubehero alerts test",
    note: "Slack, PagerDuty, Opsgenie, Teams, Discord, webhook and Alertmanager receivers.",
    href: `${DOCS}/alerts`,
  },
  {
    area: "Teams and chargeback",
    where: "chargeback.teamLabel",
    note: "Spend is grouped by the team label your workloads already carry.",
    href: `${DOCS}/chargeback`,
  },
  {
    area: "Storage, retention and sizing",
    where: "postgresql · clickhouse",
    note: "Embedded or external stores, how long each signal is kept, and backups.",
    href: `${DOCS}/production`,
  },
  {
    area: "Advisor",
    where: "advisor.anthropic.existingSecret · advisor.model",
    note: "Read-only agents. Rule-based out of the box; add your own Anthropic API key for the Claude brain.",
    href: `${DOCS}/agents`,
  },
];

function formatExpiry(ms: number | undefined): string {
  if (!ms) return "—";
  return new Date(ms).toISOString().replace("T", " ").slice(0, 16) + " UTC";
}

export default async function SettingsPage() {
  const s = await getSessionView();
  const mode = authMode();
  const live = isLive();
  const clusters = live ? await listClusters() : null;
  const clusterCount = clusters ? String(clusters.clusters?.length ?? 0) : "—";

  return (
    <>
      <Topbar crumbs={[{ label: "settings" }]} range={false} />
      <div className="px-5 py-6">
        <div className="mb-6">
          <div className="mb-2 font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
            /// settings
          </div>
          <h1 className="text-[22px] font-medium tracking-tight text-[var(--color-fg)]">
            Your session and this install.
          </h1>
        </div>

        <div className="grid gap-8">
          <section className="border border-[var(--color-line-bright)] bg-[var(--color-bg-raised)]">
            <Header title="Session" cli="kubehero auth whoami" />
            <div className="grid gap-[1px] bg-[var(--color-line)] md:grid-cols-2">
              <KV label="Signed in as" value={s?.email || s?.subject || "—"} />
              <KV label="Role" value={s?.role ?? (mode === "demo" ? "demo" : "—")} />
              <KV label="Sign-in" value={mode === "demo" ? "Demo (no control plane)" : "Control-plane credential"} />
              <KV label="Session expires" value={formatExpiry(s?.expiresAt)} />
            </div>
          </section>

          <section className="border border-[var(--color-line-bright)] bg-[var(--color-bg-raised)]">
            <Header title="Install" cli="kubehero health" />
            <div className="grid gap-[1px] bg-[var(--color-line)] md:grid-cols-2">
              <KV
                label="Control plane"
                value={live ? (clusters ? "Connected" : "Not responding") : "Not configured (demo data)"}
                tint={live && clusters ? "var(--color-signal)" : live ? "var(--color-warn)" : undefined}
              />
              <KV label="Clusters registered" value={clusterCount} />
              <KV label="Edition" value="Self-hosted" />
              <KV label="Organization" value={s?.org || "default"} />
            </div>
          </section>

          <section className="border border-[var(--color-line-bright)] bg-[var(--color-bg-raised)]">
            <Header title="Configuration" cli="helm upgrade -f values.yaml" />
            <div className="border-b border-[var(--color-line)] px-4 py-3 text-[12.5px] text-[var(--color-fg-dim)]">
              KubeHero is configured through the Helm chart and the CLI, so every change is reviewable
              and lives in Git. Nothing on this page changes your install.
            </div>
            <div className="flex flex-col gap-[1px] bg-[var(--color-line)]">
              {CONFIGURATION.map((c) => (
                <Link
                  key={c.area}
                  href={c.href}
                  target="_blank"
                  rel="noreferrer"
                  className="group flex items-start gap-3 bg-[var(--color-bg-raised)] px-4 py-3 hover:bg-[var(--color-bg-sunken)]"
                >
                  <span className="min-w-0 flex-1">
                    <span className="block text-[13px] text-[var(--color-fg)]">{c.area}</span>
                    <span className="mt-0.5 block text-[12px] text-[var(--color-fg-dim)]">{c.note}</span>
                    <code className="mt-1 block truncate font-mono text-[10.5px] text-[var(--color-fg-faint)]">
                      {c.where}
                    </code>
                  </span>
                  <ExternalLink
                    aria-hidden
                    className="mt-1 h-3 w-3 shrink-0 text-[var(--color-fg-faint)] group-hover:text-[var(--color-fg)]"
                  />
                </Link>
              ))}
            </div>
          </section>
        </div>
      </div>
    </>
  );
}

function Header({ title, cli }: { title: string; cli: string }) {
  return (
    <div className="flex items-center justify-between border-b border-[var(--color-line)] px-4 py-3">
      <span className="font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
        /// {title.toLowerCase()}
      </span>
      <code className="font-mono text-[10px] text-[var(--color-fg-faint)]">{cli}</code>
    </div>
  );
}

function KV({ label, value, tint }: { label: string; value: string; tint?: string }) {
  return (
    <div className="flex items-baseline justify-between gap-3 bg-[var(--color-bg-raised)] px-4 py-3 font-mono">
      <span className="text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
        {label}
      </span>
      <span className="truncate text-[12px]" style={{ color: tint ?? "var(--color-fg)" }}>
        {value}
      </span>
    </div>
  );
}
