// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// ProposalService wire shapes (Connect JSON) and the view model the
// inbox renders. Pure and client-safe.

export const PROPOSAL_STATES = ["proposed", "approved", "applying", "applied", "failed", "rejected", "withdrawn", "expired"] as const;
export type ProposalState = (typeof PROPOSAL_STATES)[number];

export const OPEN_STATES: readonly ProposalState[] = ["proposed", "approved", "applying"];

export type ProposalChangeJson = {
  container?: string;
  cpuRequestFromCores?: number;
  cpuRequestToCores?: number;
  /** uint64 travels as a string in proto JSON. */
  memRequestFromBytes?: string | number;
  memRequestToBytes?: string | number;
  savingsUsdMonth?: number;
  confidence?: string;
  direction?: string;
};

export type ProposalJson = {
  id?: string;
  clusterId?: string;
  kind?: string;
  target?: string;
  paramsJson?: string;
  rationale?: string;
  evidence?: { type?: string; ref?: string; note?: string }[];
  expectedMonthlyUsd?: number;
  risk?: string;
  state?: string;
  createdBy?: string;
  createdByRole?: string;
  createdAt?: string;
  expiresAt?: string;
  decidedBy?: string;
  decidedVia?: string;
  decidedAt?: string;
  decisionReason?: string;
  appliedAt?: string;
  result?: string;
  changeIds?: string[];
  changes?: ProposalChangeJson[];
  summary?: string;
};

export type ProposalChange = {
  container: string;
  cpuFrom: number;
  cpuTo: number;
  memFrom: number;
  memTo: number;
  savingsUsdMonth: number;
  confidence: string;
};

export type Proposal = {
  id: string;
  cluster: string;
  kind: string;
  target: string;
  params: string;
  rationale: string;
  evidence: { type: string; ref: string; note: string }[];
  expectedMonthlyUsd: number;
  risk: string;
  state: ProposalState;
  createdBy: string;
  createdByRole: string;
  createdAt: string;
  expiresAt: string;
  decidedBy: string;
  decidedVia: string;
  decidedAt: string;
  decisionReason: string;
  appliedAt: string;
  result: string;
  changeIds: string[];
  changes: ProposalChange[];
  summary: string;
};

const num = (v: unknown): number => {
  const n = typeof v === "string" ? Number(v) : typeof v === "number" ? v : 0;
  return Number.isFinite(n) ? n : 0;
};
const str = (v: unknown): string => (typeof v === "string" ? v : "");

export function toProposal(j: ProposalJson): Proposal {
  const state = (PROPOSAL_STATES as readonly string[]).includes(str(j.state)) ? (j.state as ProposalState) : "proposed";
  return {
    id: str(j.id),
    cluster: str(j.clusterId),
    kind: str(j.kind),
    target: str(j.target),
    params: str(j.paramsJson),
    rationale: str(j.rationale),
    evidence: (j.evidence ?? []).map((e) => ({ type: str(e.type), ref: str(e.ref), note: str(e.note) })),
    expectedMonthlyUsd: num(j.expectedMonthlyUsd),
    risk: str(j.risk),
    state,
    createdBy: str(j.createdBy),
    createdByRole: str(j.createdByRole),
    createdAt: str(j.createdAt),
    expiresAt: str(j.expiresAt),
    decidedBy: str(j.decidedBy),
    decidedVia: str(j.decidedVia),
    decidedAt: str(j.decidedAt),
    decisionReason: str(j.decisionReason),
    appliedAt: str(j.appliedAt),
    result: str(j.result),
    changeIds: (j.changeIds ?? []).filter((x): x is string => typeof x === "string"),
    changes: (j.changes ?? []).map((c) => ({
      container: str(c.container),
      cpuFrom: num(c.cpuRequestFromCores),
      cpuTo: num(c.cpuRequestToCores),
      memFrom: num(c.memRequestFromBytes),
      memTo: num(c.memRequestToBytes),
      savingsUsdMonth: num(c.savingsUsdMonth),
      confidence: str(c.confidence),
    })),
    summary: str(j.summary),
  };
}

export function isOpen(p: Pick<Proposal, "state">): boolean {
  return OPEN_STATES.includes(p.state);
}

export const KIND_LABEL: Record<string, string> = {
  "rightsizing.apply": "rightsizing",
  "alert_rule.upsert": "alert rule",
  "silence.create": "silence",
};

export function stateTone(s: ProposalState): string {
  switch (s) {
    case "proposed":
      return "var(--color-warn)";
    case "approved":
    case "applying":
      return "var(--color-cool)";
    case "applied":
      return "var(--color-signal)";
    case "failed":
      return "var(--color-accent)";
    default:
      return "var(--color-fg-faint)";
  }
}

/** The canonical proposal id is a UUID; nothing else is sent upstream. */
export const PROPOSAL_ID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
