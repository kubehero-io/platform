// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

import { describe, expect, it } from "vitest";
import { isOpen, PROPOSAL_ID_RE, toProposal } from "./types";

describe("toProposal", () => {
  it("maps the wire shape, including uint64 strings", () => {
    const p = toProposal({
      id: "7c1f0a52-3b1e-4d0c-9a51-0d6f1b2c3d4e",
      clusterId: "prod-eu",
      kind: "rightsizing.apply",
      target: "shop/Deployment/cart",
      state: "approved",
      expectedMonthlyUsd: 310,
      changes: [{ container: "app", cpuRequestFromCores: 2, cpuRequestToCores: 0.5, memRequestFromBytes: "4294967296", memRequestToBytes: "1073741824", savingsUsdMonth: 310, confidence: "high" }],
      changeIds: ["rs-1"],
    });
    expect(p.cluster).toBe("prod-eu");
    expect(p.state).toBe("approved");
    expect(p.changes[0]).toMatchObject({ cpuFrom: 2, cpuTo: 0.5, memFrom: 4294967296, memTo: 1073741824 });
    expect(p.changeIds).toEqual(["rs-1"]);
    expect(isOpen(p)).toBe(true);
  });

  it("never invents a decided state from junk", () => {
    const p = toProposal({ state: "definitely-approved", changes: [{ memRequestFromBytes: "NaN" }] });
    expect(p.state).toBe("proposed");
    expect(p.changes[0].memFrom).toBe(0);
    expect(p.id).toBe("");
  });

  it("treats decided states as closed", () => {
    for (const state of ["applied", "failed", "rejected", "withdrawn", "expired"]) {
      expect(isOpen(toProposal({ state }))).toBe(false);
    }
  });
});

describe("PROPOSAL_ID_RE", () => {
  it("accepts a UUID and nothing that could be a path or a prefix", () => {
    expect(PROPOSAL_ID_RE.test("7c1f0a52-3b1e-4d0c-9a51-0d6f1b2c3d4e")).toBe(true);
    for (const bad of ["", "7c1f0a52", "../x", "7c1f0a52-3b1e-4d0c-9a51-0d6f1b2c3d4e/approve", "7C1F0A52-3B1E-4D0C-9A51-0D6F1B2C3D4E "]) {
      expect(PROPOSAL_ID_RE.test(bad)).toBe(false);
    }
  });
});
