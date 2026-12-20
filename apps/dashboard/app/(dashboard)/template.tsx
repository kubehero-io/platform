// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// A template remounts on every route change (not on ?tab= or filter
// changes), so each view eases in once. The motion itself is CSS: see
// the "kx-" block in globals.css.

export default function DashboardTemplate({ children }: { children: React.ReactNode }) {
  return <div className="kx-page">{children}</div>;
}
