// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors
"use client";

// Motion primitives for the dashboard. The moving parts are CSS (the
// "kx-" block in globals.css): they run on the compositor and switch
// off under prefers-reduced-motion. Nothing here changes the look of a
// settled page; it only changes how a page gets there.

import { useEffect, useRef, useState } from "react";
import { motion, useReducedMotion } from "motion/react";

const DIGITS = ["0", "1", "2", "3", "4", "5", "6", "7", "8", "9"];

const SR: React.CSSProperties = { position: "absolute", width: 1, height: 1, overflow: "hidden", clip: "rect(0 0 0 0)", whiteSpace: "nowrap" };
const COL: React.CSSProperties = { position: "relative", display: "inline-block", height: "1.2em", lineHeight: "1.2em", overflow: "hidden" };
const STRIP: React.CSSProperties = { position: "absolute", left: 0, top: 0, display: "flex", flexDirection: "column", userSelect: "none" };
const CELL: React.CSSProperties = { height: "1.2em", lineHeight: "1.2em", whiteSpace: "pre" };

/**
 * An odometer. Takes the already formatted string ("$701.6k", "134")
 * and rolls only its digits: each one is a strip of 0 to 9 that slides
 * to its value. Digits are keyed from the right so "$980" to "$1,020"
 * rolls the columns that line up. Screen readers get the plain string.
 */
export function NumberTicker({ value, className, style }: { value: string; className?: string; style?: React.CSSProperties }) {
  const [mounted, setMounted] = useState(false);
  const prev = useRef(value);
  const [dir, setDir] = useState<"up" | "down" | null>(null);

  useEffect(() => {
    const r = requestAnimationFrame(() => setMounted(true));
    return () => cancelAnimationFrame(r);
  }, []);

  useEffect(() => {
    if (prev.current === value) return;
    const a = parseFloat(prev.current.replace(/[^0-9.-]/g, ""));
    const b = parseFloat(value.replace(/[^0-9.-]/g, ""));
    prev.current = value;
    if (!Number.isFinite(a) || !Number.isFinite(b) || a === b) return;
    setDir(b > a ? "up" : "down");
    const t = setTimeout(() => setDir(null), 1100);
    return () => clearTimeout(t);
  }, [value]);

  const chars = value.split("");
  const n = chars.length;
  return (
    <span
      className={`kx-ticker${dir ? ` is-${dir}` : ""}${className ? ` ${className}` : ""}`}
      style={{ display: "inline-flex", alignItems: "baseline", fontVariantNumeric: "tabular-nums", ...style }}
    >
      <span style={SR}>{value}</span>
      {chars.map((c, i) => {
        const fromRight = n - i;
        if (c >= "0" && c <= "9") {
          const d = mounted ? Number(c) : 0;
          return (
            <span key={`d${fromRight}`} aria-hidden style={COL}>
              <span className="kx-tick-strip" style={{ ...STRIP, transform: `translateY(${-d * 10}%)`, transitionDelay: `${Math.min(fromRight, 8) * 28}ms` }}>
                {DIGITS.map((x) => (
                  <span key={x} style={CELL}>
                    {x}
                  </span>
                ))}
              </span>
              <span style={{ visibility: "hidden" }}>{c}</span>
            </span>
          );
        }
        return (
          <span key={`c${fromRight}${c}`} aria-hidden style={CELL}>
            {c}
          </span>
        );
      })}
    </span>
  );
}

/** A square status dot with a slow ring, for things that are live right now. */
export function LiveDot({ tone, pulse = true, size = 6 }: { tone: string; pulse?: boolean; size?: number }) {
  return (
    <span className={`kx-live${pulse ? " is-on" : ""}`} style={{ width: size, height: size, background: tone, color: tone }} aria-hidden />
  );
}

/**
 * A mark that glides between whichever siblings render it. Every
 * element sharing a `group` is one mark: when the active item changes,
 * the mark moves there instead of blinking.
 */
export function SlideMark({ group, className, style }: { group: string; className?: string; style?: React.CSSProperties }) {
  const reduce = useReducedMotion();
  return (
    <motion.span
      layoutId={group}
      aria-hidden
      className={className}
      style={style}
      transition={reduce ? { duration: 0 } : { type: "spring", stiffness: 520, damping: 42, mass: 0.7 }}
    />
  );
}
