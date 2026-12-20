// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// ProposalService. Reads degrade to labelled demo data. Decisions never
// pretend: without a control plane they report "demo, not persisted",
// and control-plane refusals come back as typed errors.

import "server-only";
import { demoProposals } from "@/lib/demo/proposals";
import { toProposal, type Proposal, type ProposalJson } from "@/lib/proposals/types";
import { callUnary, type RpcResult } from "./rpc";
import { demo, live, type Sourced } from "./source";

const SERVICE = "kubehero.v1.ProposalService";

export type ProposalsView = {
  proposals: Proposal[];
  /** False when the control plane has agent actions switched off. */
  enabled: boolean;
};

export async function listProposals(q: { state?: string; limit?: number } = {}): Promise<Sourced<ProposalsView>> {
  const res = await callUnary<{ proposals?: ProposalJson[]; enabled?: boolean }>("cp", SERVICE, "ListProposals", { state: q.state ?? "", limit: q.limit ?? 300 }, {
    // An older control plane has no ProposalService: that is an answer.
    expected: ["unimplemented"],
  });
  if (!res.ok) {
    if (res.error.code === "not_configured") return demo({ proposals: demoProposals(), enabled: true }, "unset");
    if (res.error.code === "unimplemented") return live({ proposals: [], enabled: false });
    return demo({ proposals: demoProposals(), enabled: true }, "error", `${res.error.code}: ${res.error.message}`.slice(0, 160));
  }
  return live({ proposals: (res.data.proposals ?? []).map(toProposal), enabled: !!res.data.enabled });
}

// ─── writes (called from server actions only) ──────────────────────────

export function approveProposal(id: string, reason: string): Promise<RpcResult<{ proposal?: ProposalJson }>> {
  return callUnary("cp", SERVICE, "ApproveProposal", { id, reason }, { timeoutMs: 20_000 });
}

export function rejectProposal(id: string, reason: string): Promise<RpcResult<{ proposal?: ProposalJson }>> {
  return callUnary("cp", SERVICE, "RejectProposal", { id, reason });
}
