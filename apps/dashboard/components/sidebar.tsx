// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors
"use client";

// Sidebar: the IA from lib/nav.tsx, grouped. Badges and the footer come
// from /api/nav (components/nav-status.tsx) — live numbers, or demo
// numbers while the whole dashboard is in demo mode, or nothing at all.
// Below lg it collapses to an icon rail so tablets keep their width.

import Link from "next/link";
import { usePathname } from "next/navigation";
import { PanelLeftClose, PanelLeftOpen, Zap } from "lucide-react";
import { LiveDot, NumberTicker, SlideMark } from "@/components/motion";
import { useNavStatus } from "@/components/nav-status";
import { NAV, type NavBadge } from "@/lib/nav";
import { useLocalStorageString, writeLocalStorage } from "@/lib/use-local-storage";

const PIN_KEY = "kh:sidebar-pinned";

export function Sidebar() {
  const path = usePathname() ?? "";
  const status = useNavStatus();
  // Below the desktop width the sidebar is an icon rail. It slides open
  // with every label on hover or keyboard focus, and can be pinned open.
  const pinned = useLocalStorageString(PIN_KEY) === "1";

  const badge = (b?: NavBadge): { text: string; tone: string; label: string } | null => {
    if (!b || !status) return null;
    if (b === "firing" && status.firing !== null && status.firing > 0) {
      return { text: String(status.firing), tone: "var(--color-accent)", label: `${status.firing} alerts firing` };
    }
    if (b === "recommendations" && status.recommendations !== null && status.recommendations > 0) {
      return { text: String(status.recommendations), tone: "var(--color-fg-faint)", label: `${status.recommendations} rightsizing recommendations` };
    }
    if (b === "proposals" && status.proposals !== null && status.proposals > 0) {
      return { text: String(status.proposals), tone: "var(--color-warn)", label: `${status.proposals} proposals waiting for a decision` };
    }
    if (b === "clusters" && status.clusters.length > 0) {
      return { text: String(status.clusters.length), tone: "var(--color-fg-faint)", label: `${status.clusters.length} clusters` };
    }
    return null;
  };

  const health = status?.health;
  const healthTone = health === "live" ? "var(--color-signal)" : health === "unreachable" ? "var(--color-warn)" : "var(--color-fg-faint)";
  const healthText = health === "live" ? "control plane · connected" : health === "unreachable" ? "control plane · unreachable" : health === "demo" ? "demo · no control plane" : "connecting…";

  return (
    <aside className="kx-side" data-pinned={pinned ? "" : undefined}>
     <div className="kx-side-panel">
      <div className="flex items-center border-b border-[var(--color-line)]">
        <Link
          href="/overview"
          className="flex min-w-0 flex-1 items-center gap-2 px-[22px] py-4 font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)] hover:text-[var(--color-fg-dim)]"
          aria-label="KubeHero dashboard home"
        >
          <Zap className="h-3 w-3 shrink-0 text-[var(--color-accent)]" aria-hidden />
          <span className="kx-side-label min-w-0 truncate">kubehero · dashboard</span>
        </Link>
        <button
          type="button"
          onClick={() => writeLocalStorage(PIN_KEY, pinned ? null : "1")}
          aria-pressed={pinned}
          title={pinned ? "Collapse the sidebar to icons" : "Keep the sidebar open"}
          aria-label={pinned ? "Collapse the sidebar to icons" : "Keep the sidebar open"}
          className="kx-side-pin mr-2 rounded-[2px] p-1.5 text-[var(--color-fg-faint)] transition-colors hover:text-[var(--color-fg)] focus-visible:outline focus-visible:outline-1 focus-visible:outline-[var(--color-cool)]"
        >
          {pinned ? <PanelLeftClose className="h-3.5 w-3.5" aria-hidden /> : <PanelLeftOpen className="h-3.5 w-3.5" aria-hidden />}
        </button>
      </div>

      <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col overflow-y-auto overflow-x-hidden px-2 py-2">
        {NAV.map((g, gi) => (
          <div key={gi} className={gi > 0 ? "mt-3" : ""}>
            {g.label && (
              <div className="kx-side-label mb-1 px-3 font-mono text-[9.5px] uppercase tracking-[0.16em] text-[var(--color-fg-faint)]">{g.label}</div>
            )}
            {!g.label && gi > 0 && <div className="mx-3 mb-2 border-t border-[var(--color-line)]" aria-hidden />}
            <ul className="flex flex-col gap-px">
              {g.items.map((i) => {
                const active = path === i.href || path.startsWith(i.href + "/") || (i.href === "/rightsizing" && path === "/waste");
                const Icon = i.icon;
                const b = badge(i.badge);
                return (
                  <li key={i.href}>
                    <Link
                      href={i.href}
                      aria-current={active ? "page" : undefined}
                      aria-label={i.label}
                      title={i.key ? `${i.label} · press g then ${i.key}` : i.label}
                      className={`relative flex items-center gap-2.5 rounded-[2px] px-3 py-[7px] text-[13px] transition-colors focus-visible:outline focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-[var(--color-cool)] ${
                        active ? "text-[var(--color-fg)]" : "text-[var(--color-fg-dim)] hover:bg-[var(--color-bg-raised)]/50 hover:text-[var(--color-fg)]"
                      }`}
                    >
                      {/* One mark for the whole nav: it glides to the active item. */}
                      {active && (
                        <SlideMark
                          group="nav-active"
                          className="absolute inset-0 rounded-[2px] bg-[var(--color-bg-raised)] shadow-[inset_2px_0_0_0_var(--color-fg)]"
                        />
                      )}
                      <Icon className="relative h-3.5 w-3.5 shrink-0" aria-hidden />
                      <span className="kx-side-label relative flex-1 truncate">{i.label}</span>
                      {b && (
                        <span
                          className="kx-side-badge font-mono tabular-nums"
                          style={{ color: b.tone }}
                          aria-label={b.label}
                          title={b.label}
                        >
                          <NumberTicker value={b.text} />
                        </span>
                      )}
                    </Link>
                  </li>
                );
              })}
            </ul>
          </div>
        ))}
      </nav>

      <div className="border-t border-[var(--color-line)] px-[22px] py-3" role="status" aria-live="polite">
        <div className="flex items-center gap-2 font-mono text-[10px] uppercase tracking-[0.14em]" style={{ color: healthTone }} title={healthText}>
          <LiveDot tone={healthTone} pulse={health === "live"} />
          <span className="kx-side-label truncate">{healthText}</span>
        </div>
        {status && status.clusters.length > 0 && (
          <div className="kx-side-label mt-2 font-mono text-[10px] text-[var(--color-fg-faint)]">
            {status.clusters.length} cluster{status.clusters.length === 1 ? "" : "s"} · {status.nodes.toLocaleString("en-US")} nodes
            {status.fleetSource === "demo" ? " · demo" : ""}
          </div>
        )}
        <div className="kx-side-label mt-2 font-mono text-[9.5px] text-[var(--color-fg-faint)]">
          <kbd className="border border-[var(--color-line)] px-1">?</kbd> shortcuts · <kbd className="border border-[var(--color-line)] px-1">⌘K</kbd> search
        </div>
      </div>
     </div>
    </aside>
  );
}
