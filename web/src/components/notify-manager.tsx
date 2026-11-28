"use client";

import { useEffect, useRef } from "react";
import { useI18n } from "@/components/i18n-provider";
import { getNotifyPrefs } from "@/lib/local-store";
import { playSound } from "@/lib/sounds";
import type { DashboardChat } from "@/lib/rooms";


/**
 * Show a system notification through the BEST available channel:
 * the service-worker registration first (the ONLY path that works on
 * Android/installed PWA — the `new Notification()` constructor is not
 * available there), then the classic constructor.
 */
async function showNotification(title: string, options: NotificationOptions): Promise<boolean> {
  try {
    const reg = (await navigator.serviceWorker?.getRegistration?.()) ?? null;
    if (reg) {
      await reg.showNotification(title, options);
      return true;
    }
  } catch {
    /* fall through to the constructor */
  }
  if (typeof Notification !== "undefined" && Notification.permission === "granted") {
    try {
      new Notification(title, options);
      return true;
    } catch {
      /* constructor can throw on some platforms */
    }
  }
  return false;
}

/**
 * Dashboard notification runtime — no props, renders nothing.
 *
 * v3: no polling. The chat list re-pulls /api/chats whenever the WebSocket
 * says something changed and broadcasts the result as a `pc:chats` event. When a conversation flips from
 * read → unread it fires a system notification (with a preview snippet when
 * allowed) and/or the WebAudio chime, and keeps a red dot + counter on the
 * favicon & tab title. Everything lives inside the effect, so SSR is a no-op.
 */
export function NotifyManager() {
  const { t } = useI18n();
  /** chatId → unread count on the previous list refresh */
  const prevUnreadRef = useRef<Map<string, number>>(new Map());
  const initializedRef = useRef(false);
  /** icon <link> hrefs captured once, before the first overwrite */
  const originalIconsRef = useRef<Array<{ el: HTMLLinkElement; href: string }> | null>(null);
  const originalTitleRef = useRef<string | null>(null);
  const lastBadgeRef = useRef(-1);
  /** rendered badge data URLs per unread count (canvas work is not free) */
  const badgeCacheRef = useRef<Map<number, string>>(new Map());

  useEffect(() => {
    let stopped = false;

    /* ---- favicon badge ---- */
    const iconLinks = (): HTMLLinkElement[] =>
      Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]'));

    const captureOriginals = () => {
      if (originalIconsRef.current === null) {
        originalIconsRef.current = iconLinks().map((el) => ({ el, href: el.href }));
      }
      if (originalTitleRef.current === null) {
        originalTitleRef.current = document.title;
      }
    };

    const restoreIcons = () => {
      for (const { el, href } of originalIconsRef.current ?? []) el.href = href;
      if (originalTitleRef.current !== null) document.title = originalTitleRef.current;
      lastBadgeRef.current = -1;
    };

    const applyBadge = async (count: number) => {
      try {
        if (count === lastBadgeRef.current) return;
        captureOriginals();
        if (count <= 0) {
          restoreIcons();
          return;
        }
        let dataUrl = badgeCacheRef.current.get(count);
        if (!dataUrl) {
          const img = new Image();
          img.src = "/icons/icon-32.png";
          await img.decode();
          const canvas = document.createElement("canvas");
          canvas.width = 32;
          canvas.height = 32;
          const ctx = canvas.getContext("2d");
          if (!ctx) return;
          ctx.drawImage(img, 0, 0, 32, 32);
          ctx.fillStyle = "#e11d48";
          ctx.beginPath();
          ctx.arc(25, 7, 7, 0, Math.PI * 2);
          ctx.fill();
          ctx.strokeStyle = "#fff";
          ctx.lineWidth = 1.5;
          ctx.stroke();
          dataUrl = canvas.toDataURL("image/png");
          badgeCacheRef.current.set(count, dataUrl);
        }
        for (const { el } of originalIconsRef.current ?? []) el.href = dataUrl;
        document.title = `(${count}) ${originalTitleRef.current ?? ""}`;
        lastBadgeRef.current = count;
      } catch {
        /* icon fetch/draw failed — badge is cosmetic, never fatal */
      }
    };

    /* ---- react to every chat-list refresh (pushed over the WebSocket) ---- */
    const onChats = async (chats: DashboardChat[]) => {
      if (stopped) return;
      const prefs = getNotifyPrefs();
      const prev = prevUnreadRef.current;
      if (!initializedRef.current) {
        // First response only seeds the baseline — never notifies.
        initializedRef.current = true;
      } else {
        // The conversation open in a visible tab is being read: the chat view
        // plays its own (quieter) in-chat sound instead.
        const openId = document.hidden ? null : (location.pathname.match(/dashboard\/rooms\/([^/]+)/)?.[1] ?? null);
        let ring = false;
        for (const chat of chats) {
          const before = prev.get(chat.id) ?? 0;
          const now = chat.hasUnread ? Math.max(1, chat.unreadCount || 0) : 0;
          if (now <= before) continue; // only NEW unread messages
          if (openId !== null && chat.id === openId) continue;
          ring = true;
          if (prefs.enabled) {
            const snippet = prefs.preview ? (chat.lastMessage?.body ?? "") : "";
            await showNotification(prefs.preview ? chat.name : "Panda Chat", {
              body: prefs.preview && snippet ? snippet.slice(0, 80) : t.notify.newMessageBody,
              tag: `pc-${chat.id}`,
              icon: "/icons/icon-192.png",
              data: { url: `/dashboard/rooms/${chat.id}` },
              renotify: true,
              silent: true, // our own soft sound replaces the system one
            } as NotificationOptions);
          }
        }
        if (ring && prefs.sound) playSound(prefs.soundId, prefs.volume);
      }
      prev.clear();
      for (const chat of chats) prev.set(chat.id, chat.hasUnread ? Math.max(1, chat.unreadCount || 0) : 0);
      if (prefs.badge) void applyBadge(chats.filter((c) => c.hasUnread).length);
      else restoreIcons();
    };
    const handler = (e: Event) => void onChats(((e as CustomEvent).detail ?? []) as DashboardChat[]);
    window.addEventListener("pc:chats", handler);

    return () => {
      stopped = true;
      window.removeEventListener("pc:chats", handler);
      restoreIcons();
    };
  }, [t]);

  return null;
}
