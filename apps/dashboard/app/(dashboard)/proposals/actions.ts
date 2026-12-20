// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors
"use server";

// Approve / reject a proposal. Server actions are forgeable POSTs, so
// each one re-checks the session and requires admin before the control
// plane does the same. The control plane is the authority: it refuses
// the agent role on these RPCs no matter what this layer says.

import { refresh } from "next/cache";
import { requireAdmin, type ActionResult } from "@/lib/api/guard";
import { approveProposal, rejectProposal } from "@/lib/api/proposals";
import { describeRpcError, upstreamBase, type RpcError } from "@/lib/api/rpc";
import { PROPOSAL_ID_RE, toProposal } from "@/lib/proposals/types";

function upstreamError(e: RpcError) {
  return {
    ok: false as const,
    error: {
      code: e.code === "permission_denied" ? ("permission_denied" as const) : e.code === "invalid_argument" ? ("invalid_argument" as const) : ("upstream" as const),
      message: describeRpcError(e),
    },
  };
}

export async function decideProposal(input: {
  id: string;
  decision: "approve" | "reject";
  reason: string;
}): Promise<ActionResult<{ state: string; result: string }>> {
  const gate = await requireAdmin();
  if (!gate.ok) return gate;
  const id = typeof input?.id === "string" ? input.id : "";
  if (!PROPOSAL_ID_RE.test(id)) return { ok: false, error: { code: "invalid_argument", message: "bad proposal id" } };
  if (input.decision !== "approve" && input.decision !== "reject") {
    return { ok: false, error: { code: "invalid_argument", message: "decision must be approve or reject" } };
  }
  let reason = String(input.reason ?? "").trim().slice(0, 1500);
  if (input.decision === "reject" && !reason) {
    return { ok: false, error: { code: "invalid_argument", message: "say why. The proposer reads the reason." } };
  }
  if (!upstreamBase("cp")) return { ok: true, demo: true, note: "demo mode · nothing was decided or changed" };
  // With a shared service credential the control plane cannot see who
  // clicked, so the reviewer is recorded in the reason.
  const who = gate.session.email || gate.session.subject || "";
  if (gate.session.mode !== "token" && who) reason = `${reason}${reason ? " " : ""}(decided in the dashboard by ${who})`;

  const res = input.decision === "approve" ? await approveProposal(id, reason) : await rejectProposal(id, reason);
  if (!res.ok) {
    // A proposal that could not be approved may have been closed by
    // the attempt (its recommendation no longer holds): show that.
    refresh();
    return upstreamError(res.error);
  }
  refresh();
  const p = toProposal(res.data.proposal ?? {});
  return { ok: true, data: { state: p.state, result: p.result } };
}
