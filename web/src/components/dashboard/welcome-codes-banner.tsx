"use client";

/**
 * v2.5.0 (B-07) — the one-time post-registration recovery-codes banner.
 *
 * v3: the register action returns the ten freshly minted recovery codes in
 * its JSON; the client hands them over in sessionStorage (never in a URL).
 * They are displayed ONCE here (the stash is wiped on mount), because
 * from then on only their sha256 hashes exist server-side. These codes are
 * the only way back into a forgotten-password account, so the banner is
 * deliberately loud and offers a download.
 */

import { useEffect, useState } from "react";
import { Copy, Download, ShieldAlert } from "lucide-react";
import { useI18n } from "@/components/i18n-provider";

export const WELCOME_CODES_KEY = "pc-welcome-codes";

function readWelcomeCodes(): string[] {
  try {
    const raw = sessionStorage.getItem(WELCOME_CODES_KEY);
    const list = raw ? (JSON.parse(raw) as unknown) : null;
    return Array.isArray(list) ? list.filter((c): c is string => typeof c === "string" && c.length > 3) : [];
  } catch {
    return [];
  }
}

export function WelcomeCodesBanner() {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [codes] = useState<string[]>(() => readWelcomeCodes());

  useEffect(() => {
    // Wipe the hand-over stash: a refresh must not show the codes again.
    try {
      sessionStorage.removeItem(WELCOME_CODES_KEY);
    } catch {
      /* storage unavailable */
    }
    if (location.search.includes("welcome=")) window.history.replaceState({}, "", "/dashboard");
  }, []);

  if (codes.length === 0 || dismissed) return null;

  const download = () => {
    const text =
      t.recovery.fileHeader +
      "\n\n" +
      codes.map((c, i) => `${i + 1}. ${c}`).join("\n") +
      "\n\n" +
      t.recovery.fileFooter +
      "\n";
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain;charset=utf-8" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = "panda-chat-recovery-codes.txt";
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 4000);
  };

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(codes.join("\n"));
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      /* clipboard blocked — the download button still works */
    }
  };

  return (
    <div className="mx-auto max-w-2xl px-4 pt-6">
      <div className="rounded-2xl border border-mint/50 bg-mint-soft/50 p-5" role="region" aria-label={t.recovery.title}>
        <p className="flex items-center gap-2 font-extrabold text-ink">
          <ShieldAlert className="size-5 text-mint-ink" />
          {t.recovery.title}
        </p>
        <p className="mt-1.5 text-sm leading-relaxed text-muted">{t.recovery.text}</p>
        <div className="mt-4 grid grid-cols-2 gap-2 sm:grid-cols-3">
          {codes.map((c) => (
            <code key={c} className="rounded-lg bg-surface px-2 py-1.5 text-center font-mono text-xs text-ink" dir="ltr">
              {c}
            </code>
          ))}
        </div>
        <p className="mt-3 text-xs font-bold text-mint-ink">{t.recovery.onceWarning}</p>
        <div className="mt-4 flex flex-wrap gap-2">
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void copy()}>
            <Copy className="size-4" />
            {copied ? t.recovery.copied : t.recovery.copy}
          </button>
          <button type="button" className="btn btn-soft btn-sm" onClick={download}>
            <Download className="size-4" />
            {t.recovery.download}
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setDismissed(true)}>
            {t.common.close}
          </button>
        </div>
      </div>
    </div>
  );
}
