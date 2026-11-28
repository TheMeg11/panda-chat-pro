"use client";

import { useState } from "react";
import Link from "next/link";
import { cn, initials, pastelFor } from "@/lib/utils";

/** Panda Chat mark — the official panda sticker. */
export function PandaMark({ size = 36, className }: { size?: number; className?: string }) {
  return (
    // eslint-disable-next-line @next/next/no-img-element
    <img
      src="/icons/panda-mark.png"
      alt=""
      aria-hidden="true"
      width={size}
      height={size}
      className={`inline-block select-none ${className ?? ""}`}
      style={{ width: size, height: size }}
      draggable={false}
    />
  );
}

export function Logo({
  size = 34,
  href = "/",
  className,
  subtitle,
  onDark = false,
}: {
  size?: number;
  href?: string | null;
  className?: string;
  subtitle?: string;
  onDark?: boolean;
}) {
  const content = (
    <span className={cn("inline-flex items-center gap-2.5", className)} dir="ltr">
      <PandaMark size={size} className="shrink-0" />
      <span className="flex flex-col leading-none">
        <span className={cn("whitespace-nowrap text-[1.06rem] font-extrabold tracking-tight", onDark ? "text-white" : "text-ink")}>
          Panda Chat <span className={onDark ? "text-[#9d8cff]" : "text-accent-ink"}>Pro</span>
        </span>
        {subtitle ? <span className="mt-1 text-[0.68rem] font-bold uppercase tracking-[0.14em] text-muted">{subtitle}</span> : null}
      </span>
    </span>
  );
  if (!href) return content;
  return (
    <Link href={href} className="rounded-xl outline-offset-4" aria-label="Panda Chat">
      {content}
    </Link>
  );
}

export function Avatar({
  name,
  size = 36,
  className,
  square = false,
  src,
  online,
}: {
  name: string;
  size?: number;
  className?: string;
  square?: boolean;
  /** optional picture URL (e.g. /api/users/<id>/avatar?v=<version>) */
  src?: string;
  /** green presence dot (DM peers) */
  online?: boolean;
}) {
  // A broken/missing picture falls back to the initials bubble. Tracked PER URL:
  // a new avatar version must get a fresh chance to load.
  const [brokenSrc, setBrokenSrc] = useState<string | null>(null);
  const broken = brokenSrc !== null && brokenSrc === src;
  const setBroken = () => setBrokenSrc(src ?? null);
  const [from, to] = pastelFor(name);
  const bubble = (
    <span
      aria-hidden="true"
      className={cn(
        "relative inline-grid shrink-0 select-none place-items-center overflow-hidden font-extrabold text-[#2f3647]",
        square ? "rounded-[30%]" : "rounded-full",
        online ? null : className,
      )}
      style={{
        width: size,
        height: size,
        fontSize: Math.max(10, Math.round(size * 0.36)),
        backgroundImage: `linear-gradient(135deg, ${from}, ${to})`,
      }}
    >
      {src && !broken ? (
        <img
          key={src}
          src={src}
          alt=""
          loading="lazy"
          decoding="async"
          onError={setBroken}
          className={cn("absolute inset-0 size-full object-cover", square ? "rounded-[30%]" : "rounded-full")}
        />
      ) : (
        initials(name)
      )}
    </span>
  );
  if (!online) return bubble;
  const dot = Math.max(9, Math.round(size * 0.26));
  return (
    // Layout classes (margins, shadows, rings) move to the wrapper so the dot
    // sits on the avatar's edge, not on a margin box.
    <span className={cn("relative inline-flex shrink-0", square ? "rounded-[30%]" : "rounded-full", className)} style={{ width: size, height: size }}>
      {bubble}
      <span
        aria-hidden="true"
        className="presence-dot absolute bottom-0 end-0 rounded-full bg-[#22c55e] shadow-[0_0_0_2px_var(--surface)]"
        style={{ width: dot, height: dot }}
      />
    </span>
  );
}
