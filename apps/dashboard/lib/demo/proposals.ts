// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// Demo ProposalService: what the inbox looks like once agents are
// filing proposals. Workloads match the rest of the demo world. Demo
// decisions are never persisted and the page says so.

import type { Proposal } from "@/lib/proposals/types";

const MIN = 60_000;
const HOUR = 60 * MIN;
const GI = 1024 ** 3;
const iso = (ms: number) => new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");

export function demoProposals(now: number = Date.now()): Proposal[] {
  const base = {
    params: "{}",
    decidedBy: "",
    decidedVia: "",
    decidedAt: "",
    decisionReason: "",
    appliedAt: "",
    result: "",
    changeIds: [] as string[],
    evidence: [] as Proposal["evidence"],
    changes: [] as Proposal["changes"],
  };
  return [
    {
      ...base,
      id: "7c1f0a52-3b1e-4d0c-9a51-0d6f1b2c3d4e",
      cluster: "prod-us-east",
      kind: "rightsizing.apply",
      target: "payments/Deployment/checkout-api",
      rationale:
        "checkout-api has requested 16 cores for 30 days and its p95 is 3.1. The last four deploys did not move usage, and there were no CPU throttling alerts in the window.",
      evidence: [
        { type: "recommendation", ref: "prod-us-east/payments/checkout-api/app", note: "measured by KubeHero" },
        { type: "logql", ref: 'sum(count_over_time({namespace="payments", workload="checkout-api"} |= "throttl" [7d]))', note: "0 throttling lines in 7 days" },
      ],
      expectedMonthlyUsd: 6200,
      risk: "low",
      state: "proposed",
      createdBy: "finops-bot",
      createdByRole: "agent",
      createdAt: iso(now - 42 * MIN),
      expiresAt: iso(now + 7 * 24 * HOUR - 42 * MIN),
      summary: "payments/Deployment/checkout-api · app: cpu 16 cores to 3.6 cores, memory 32Gi to 18Gi · saves about $6,200 a month",
      changes: [{ container: "app", cpuFrom: 16, cpuTo: 3.6, memFrom: 32 * GI, memTo: 18 * GI, savingsUsdMonth: 6200, confidence: "high" }],
    },
    {
      ...base,
      id: "1d9b77c4-52aa-4f06-8e2b-6a0c9f3e5b11",
      cluster: "",
      kind: "silence.create",
      target: "Error log spike",
      params: '{"comment":"search reindex, expected parse errors","duration":"2h0m0s","matchers":{"alertname":"Error log spike","namespace":"search"}}',
      rationale: "The nightly search reindex logs parse errors for about 90 minutes. The on-call was paged for it three nights in a row.",
      evidence: [{ type: "alert", ref: "Error log spike", note: "fired 01:04, 01:02 and 01:07 on the last three nights" }],
      expectedMonthlyUsd: 0,
      risk: "medium",
      state: "proposed",
      createdBy: "oncall-assistant",
      createdByRole: "agent",
      createdAt: iso(now - 3 * HOUR),
      expiresAt: iso(now + 7 * 24 * HOUR - 3 * HOUR),
      summary: 'silence "Error log spike" for 2h0m0s',
    },
    {
      ...base,
      id: "a3e4c0d2-9f17-4b6d-b0a8-2c5e7d1f8a90",
      cluster: "prod-us-east",
      kind: "rightsizing.apply",
      target: "search/Deployment/indexer",
      rationale: "indexer requests 8Gi per replica and has peaked at 2.9Gi in 30 days.",
      evidence: [{ type: "recommendation", ref: "prod-us-east/search/indexer/app", note: "measured by KubeHero" }],
      expectedMonthlyUsd: 940,
      risk: "low",
      state: "applied",
      createdBy: "finops-bot",
      createdByRole: "agent",
      createdAt: iso(now - 26 * HOUR),
      expiresAt: iso(now + 6 * 24 * HOUR),
      decidedBy: "dana@example.com",
      decidedVia: "human",
      decidedAt: iso(now - 25 * HOUR),
      decisionReason: "matches what we saw in the capacity review",
      appliedAt: iso(now - 25 * HOUR + MIN),
      result: "app: memory 8Gi to 4Gi (bounded to a 50% step) · undo: kubehero undo rs-5f2c9a1e",
      changeIds: ["rs-5f2c9a1e"],
      summary: "search/Deployment/indexer · app: memory 8Gi to 3.5Gi · saves about $940 a month",
      changes: [{ container: "app", cpuFrom: 2, cpuTo: 2, memFrom: 8 * GI, memTo: 3.5 * GI, savingsUsdMonth: 940, confidence: "high" }],
    },
    {
      ...base,
      id: "c84f2b16-0e3d-47a9-a1c5-9b7d3e6f0a42",
      cluster: "prod-eu-west",
      kind: "rightsizing.apply",
      target: "ml/Deployment/embedder",
      rationale: "embedder CPU requests look 3x over the p95.",
      evidence: [{ type: "recommendation", ref: "prod-eu-west/ml/embedder/app", note: "measured by KubeHero" }],
      expectedMonthlyUsd: 1800,
      risk: "medium",
      state: "rejected",
      createdBy: "finops-bot",
      createdByRole: "agent",
      createdAt: iso(now - 50 * HOUR),
      expiresAt: iso(now + 5 * 24 * HOUR),
      decidedBy: "sam@example.com",
      decidedVia: "human",
      decidedAt: iso(now - 49 * HOUR),
      decisionReason: "batch window starts Friday; usage triples then",
      summary: "ml/Deployment/embedder · app: cpu 12 cores to 4 cores · saves about $1,800 a month",
      changes: [{ container: "app", cpuFrom: 12, cpuTo: 4, memFrom: 24 * GI, memTo: 24 * GI, savingsUsdMonth: 1800, confidence: "medium" }],
    },
  ];
}
