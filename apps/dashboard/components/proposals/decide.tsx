// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors
"use client";

import { useState, useTransition } from "react";
import { Check, Loader2, X } from "lucide-react";
import { decideProposal } from "@/app/(dashboard)/proposals/actions";
import { useToast } from "@/components/toast";

// Two-step on purpose: pick approve or reject, then confirm with a
// reason. Nothing is sent on the first click.
export function DecideProposal({ id, summary, canDecide, needsCluster }: { id: string; summary: string; canDecide: boolean; needsCluster: boolean }) {
  const [choice, setChoice] = useState<"approve" | "reject" | null>(null);
  const [reason, setReason] = useState("");
  const [pending, start] = useTransition();
  const { toast } = useToast();

  if (!canDecide) {
    return <span className="font-mono text-[10.5px] text-[var(--color-fg-faint)]">An admin decides this.</span>;
  }
  if (!choice) {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" onClick={() => setChoice("approve")} className="btn-secondary !px-2.5 !py-1 !text-[12px]">
          <Check className="h-3.5 w-3.5" aria-hidden /> Approve
        </button>
        <button
          type="button"
          onClick={() => setChoice("reject")}
          className="inline-flex items-center gap-1.5 px-2 py-1 font-mono text-[11px] uppercase tracking-[0.12em] text-[var(--color-fg-dim)] hover:text-[var(--color-warn)]"
        >
          <X className="h-3.5 w-3.5" aria-hidden /> Reject
        </button>
      </div>
    );
  }
  const approve = choice === "approve";
  const submit = () =>
    start(async () => {
      const r = await decideProposal({ id, decision: choice, reason });
      if (!r.ok) {
        toast({ tone: "err", title: approve ? "Not approved" : "Not rejected", sub: r.error.message });
        return;
      }
      if (r.demo) toast({ tone: "info", title: "Demo mode", sub: r.note });
      else if (!approve) toast({ tone: "info", title: "Proposal rejected" });
      else if (r.data?.state === "applied") toast({ tone: "info", title: "Approved and applied", sub: r.data.result });
      else if (r.data?.state === "failed") toast({ tone: "err", title: "Approved, but it could not be applied", sub: r.data.result });
      else toast({ tone: "info", title: "Approved", sub: "The cluster's operator picks it up within about 30 seconds." });
      setChoice(null);
      setReason("");
    });

  return (
    <form
      className="flex w-full max-w-xl flex-col gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <p className="text-[12px] leading-relaxed text-[var(--color-fg-dim)]">
        {approve
          ? needsCluster
            ? "Approving hands this to the cluster's operator. It applies KubeHero's current measurement through every safety guard, and the change can be undone."
            : "Approving applies this now, with your permissions."
          : "Rejecting closes the proposal. The same change can be proposed again later."}
      </p>
      <label className="flex flex-col gap-1">
        <span className="font-mono text-[10px] uppercase tracking-[0.14em] text-[var(--color-fg-faint)]">
          Reason {approve ? "(optional)" : "(required)"}
        </span>
        <input
          autoFocus
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          maxLength={1500}
          required={!approve}
          aria-label={`Reason to ${choice}: ${summary}`}
          placeholder={approve ? "Recorded in the audit log" : "The proposer reads this"}
          className="border border-[var(--color-line-bright)] bg-[var(--color-bg)] px-2 py-1.5 text-[12.5px] text-[var(--color-fg)] outline-none focus:border-[var(--color-cool)]"
        />
      </label>
      <div className="flex items-center gap-3">
        <button type="submit" disabled={pending || (!approve && !reason.trim())} className="btn-secondary !px-2.5 !py-1 !text-[12px] disabled:opacity-50">
          {pending ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden /> : approve ? <Check className="h-3.5 w-3.5" aria-hidden /> : <X className="h-3.5 w-3.5" aria-hidden />}
          {approve ? "Confirm approval" : "Confirm rejection"}
        </button>
        <button type="button" disabled={pending} onClick={() => setChoice(null)} className="font-mono text-[11px] text-[var(--color-fg-faint)] hover:underline">
          Cancel
        </button>
      </div>
    </form>
  );
}
