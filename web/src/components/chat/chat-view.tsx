"use client";

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { refreshPage } from "next/navigation";
import {
  ArrowDown,
  Check,
  CheckCheck,
  Clock,
  ChevronDown,
  ChevronUp,
  Copy,
  Download,
  File as FileIcon,
  FileWarning,
  Image as ImageIcon,
  ImagePlay,
  KeyRound,
  Lock,
  LockKeyhole,
  Mic,
  Music,
  RotateCcw,
  Square,
  Paperclip,
  Plus,
  Search,
  Smile,
  Timer,
  Unlock,
  Reply,
  ShieldAlert,
  Trash2,
  Video,
  WifiOff,
  X,
} from "lucide-react";
import { Avatar } from "@/components/brand";
import { useMe as useAppMe } from "@/app-state";
import { useI18n } from "@/components/i18n-provider";
import { useHydrated } from "@/components/ui";
import { EmojiPicker } from "@/components/chat/emoji-picker";
import { GifPicker } from "@/components/chat/gif-picker";
import { useVoiceRecorder, VoicePlayer, formatSecs } from "@/components/chat/voice";
import { RecordingPill, MicStopButton } from "@/components/chat/voice-rec-pill";
import { MicDeniedGuide } from "@/components/chat/mic-denied-guide";
import {
  captureRows,
  cleanupGhosts,
  flyFromInput,
  reducedMotion,
  springRearrange,
  type FlightPlan,
  type RowSnapshot,
} from "@/components/chat/msg-motion";
import type { ChatMessage, ChatSnapshot } from "@/lib/chat";
import { errorText, formatDate, formatNumber } from "@/lib/i18n";
import { cn, fmt, relative } from "@/lib/utils";
import { getNotifyPrefs, useLocalFlag } from "@/lib/local-store";
import { rt, type Hint } from "@/lib/realtime";
import { playSound } from "@/lib/sounds";
import { avatarSrc } from "@/lib/rooms";
import {
  cacheUnlocked,
  decryptFile,
  decryptMessage,
  encryptFile,
  encryptMessage,
  getUnlocked,
  unwrapPrivateKey,
  type E2eeIdentity,
} from "@/lib/e2ee-client";

type Props = {
  endpoint: string;
  initial: ChatSnapshot;
  maxLength: number;
  headerStart?: ReactNode;
  headerActions?: ReactNode;
  className?: string;
  /**
   * v1.7.0 — tap the header title/avatar to open the profile/info panel.
   * Replaces the v1.5.3 hold-to-hide gesture on the title: the hold is gone,
   * hiding lives in the panel's ☰ menu instead.
   */
  onHeaderOpen?: () => void;
  /** v1.8.0 — DMs are peer-to-peer: no member is an "owner", no owner badge. */
  suppressOwnerBadge?: boolean;
  /** v2.3.0 — fires on every snapshot with the peer's lastSeenAt (DMs) so the
      profile panel can show a LIVE "online / last seen" line. */
  onPeerSeen?: (iso: string | null) => void;
  /** v1.8.0 — peer avatar URL (Telegram-style header + incoming bubbles in DMs) */
  peerAvatarSrc?: string;
  /** v1.8.0 — true for user-to-user chats: swaps member/online counts for the last-seen line */
  directPeer?: boolean;
};

type Item =
  | { kind: "day"; key: string; label: string }
  | { kind: "msg"; m: ChatMessage; cont: boolean };

const lastId = (list: ChatMessage[]) => list.reduce((max, m) => (m.id > max ? m.id : max), 0);
/** Stable React key: the optimistic echo and its confirmed server row share
    the clientId, so the DOM node is reused and the bubble never re-animates. */
const rowKey = (m: ChatMessage) => (m.clientId ? `c:${m.clientId}` : `m:${m.id}`);
/** Confirmed rows ordered by id; still-pending echoes stay at the end. */
function ordered(list: ChatMessage[]): ChatMessage[] {
  const real = list.filter((m) => !m.pending).sort((a, b) => a.id - b.id);
  const pend = list.filter((m) => m.pending);
  return pend.length ? [...real, ...pend] : real;
}
function newClientId(): string {
  const rnd = Math.random().toString(36).slice(2, 10);
  return `c${Date.now().toString(36)}${rnd}`.slice(0, 32);
}
/** Room id or invite token for the realtime subscription, derived from the endpoint. */
function subTarget(endpoint: string, roomId: string): { room?: string; token?: string } {
  const g = endpoint.match(/^\/api\/r\/([^/]+)\/messages$/);
  return g ? { token: decodeURIComponent(g[1]) } : { room: roomId };
}
const GROUP_MS = 5 * 60_000;

function formatSize(bytes: number): string {
  if (bytes >= 1048576) return `${(bytes / 1048576).toFixed(1)} MB`;
  return `${Math.max(1, Math.round(bytes / 1024))} KB`;
}

function linkify(text: string): ReactNode[] {
  return text.split(/(https?:\/\/[^\s<]+)/g).map((part, i) =>
    i % 2 === 1 ? (
      <a key={i} href={part} target="_blank" rel="noopener noreferrer nofollow" className="break-all font-semibold underline decoration-1 underline-offset-2">
        {part}
      </a>
    ) : (
      part
    ),
  );
}

/** v2.0 — highlights the active in-chat search query inside a message body. */
function highlight(text: string, query: string, active: boolean): ReactNode {
  const q = query.trim().toLowerCase();
  if (q.length < 2) return text;
  const lower = text.toLowerCase();
  const at = lower.indexOf(q);
  if (at < 0) return text;
  return (
    <>
      {text.slice(0, at)}
      <mark className={`rounded px-0.5 text-inherit ${active ? "bg-amber-300 text-[#171a3c]" : "bg-amber-200/80 text-[#171a3c]"}`}>
        {text.slice(at, at + q.length)}
      </mark>
      {text.slice(at + q.length)}
    </>
  );
}

export function ChatView({
  endpoint,
  initial,
  maxLength,
  headerStart,
  headerActions,
  className,
  onHeaderOpen,
  onPeerSeen,
  suppressOwnerBadge,
  peerAvatarSrc,
  directPeer,
}: Props) {
  const { t, lang } = useI18n();
  const hydrated = useHydrated();
  const me = initial.me;

  const [messages, setMessages] = useState<ChatMessage[]>(initial.messages);
  const [room, setRoom] = useState(initial.room);
  const [draft, setDraft] = useState("");
  const [replyTo, setReplyTo] = useState<ChatMessage | null>(null);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [offline, setOffline] = useState(false);
  const [lost, setLost] = useState<string | null>(null);
  const [epoch, setEpoch] = useState(0);
  const [activeId, setActiveId] = useState<number | null>(null);
  const [copiedId, setCopiedId] = useState<number | null>(null);
  const [unseen, setUnseen] = useState(0);
  const [pendingFile, setPendingFile] = useState<File | null>(null);
  const [dragActive, setDragActive] = useState(false);
  const dragDepthRef = useRef(0);
  const appFeatures = useAppMe().features;
  const maxFileBytes = (appFeatures.fileMaxMB ?? 15) * 1024 * 1024;
  /** Media policy: photos/videos/files/GIFs may be VIP-only; text + voice always work. */
  const canSendMedia = appFeatures.canSendMedia !== false;
  const [uploading, setUploading] = useState(false);
  const [retryable, setRetryable] = useState(false);
  /** v3 — live typing indicator: memberId → {name, until} */
  const [typers, setTypers] = useState<Record<string, { name: string; until: number }>>({});
  // v2.3.0 — Telegram-style voice recording (mic → stop/send/trash → send)
  const voice = useVoiceRecorder();
  /* ---- v2.4.1 Animorio recording pill ---- */
  const [pillClosing, setPillClosing] = useState(false);
  const [pillElapsed, setPillElapsed] = useState(0);
  const pillActionRef = useRef<"send" | "discard">("send");
  const reducedMotionPillRef = useRef(false);
  useEffect(() => {
    try {
      reducedMotionPillRef.current = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    } catch {
      reducedMotionPillRef.current = false;
    }
  }, []);
  /** Mic tapped again → collapse the pill, then finalize via the normal send path. */
  const stopAndSend = () => {
    if (voice.phase !== "recording") return;
    pillActionRef.current = "send";
    setPillElapsed(voice.elapsed);
    setPillClosing(true);
    voice.stop();
  };
  const discardRecording = () => {
    if (voice.phase !== "recording") return;
    pillActionRef.current = "discard";
    setPillElapsed(voice.elapsed);
    setPillClosing(true);
    voice.discard();
  };
  const pillClosed = () => {
    setPillClosing(false);
    if (pillActionRef.current !== "send") return;
    const trySend = (attempt: number): void => {
      const f = voice.take();
      if (f) {
        voice.discard();
        setPendingFile(f);
        void send(f);
        return;
      }
      // v2.5.1: the recorder's onstop (blob) can lag the pill's exit animation
      // on slow devices — a silent no-send here is exactly the "voice never
      // reached the other side" report. Retry briefly before giving up.
      if (attempt < 3) {
        window.setTimeout(() => trySend(attempt + 1), 350);
        return;
      }
      voice.discard();
      setError("voiceNotCaptured");
    };
    trySend(0);
  };

  /* ---- v2.4.0 premium message motion (fly-from-input + spring wave) ---- */
  const rowsRef = useRef<RowSnapshot[]>([]); // tops captured before each commit
  const prevIdsRef = useRef<string[]>(messages.map(rowKey));
  const skipMotionRef = useRef(true); // initial load never animates
  const flightRef = useRef<FlightPlan | null>(null);
  const cancelAnimRef = useRef<Animation[]>([]);
  const instantScrollRef = useRef(false);
  useEffect(() => cleanupGhosts, []);

  /** Captured by send() right before the snapshot lands, so the composer's
      on-screen position is measured before the draft clears. */
  const planFlight = (id: number, mine: boolean) => {
    const ta = inputRef.current;
    // The composer form is the stable anchor (the textarea unmounts during the
    // voice flow); its rect is captured before the draft clears.
    const form = ta?.closest("form") ?? document.querySelector("form[data-tutorial=composer]");
    const fromRect = (ta ?? form)?.getBoundingClientRect();
    if (!fromRect) return;
    flightRef.current = {
      id,
      mine,
      from: { x: fromRect.left, y: fromRect.top + fromRect.height / 2 - 14, width: fromRect.width },
    };
    instantScrollRef.current = true; // measure the destination on a settled layout
  };
  const [expiredFiles, setExpiredFiles] = useState<Set<string>>(new Set());
  // v2.5.0 (B-09): full-screen image viewer (lightbox) for file messages.
  const [zoomedFile, setZoomedFile] = useState<{ id: string; name: string } | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  /* ---- Swipe-to-reply (touch): tracks one gesture at a time ---- */
  const swipeRef = useRef<{ x: number; y: number; el: HTMLElement | null; locked: "h" | "v" | null; moved: number }>({
    x: 0,
    y: 0,
    el: null,
    locked: null,
    moved: 0,
  });
  /** true right after a swipe — the follow-up tap must not toggle the toolbar */
  const suppressClickRef = useRef(false);
  /* ---- Double-tap-to-reply (touch): a second tap within 320ms on the same
     bubble replies to it. Mirrors Telegram's gesture; the first tap still
     toggles the action toolbar, the second one replies. ---- */
  const lastTapRef = useRef<{ id: number; at: number }>({ id: 0, at: 0 });

  /* ---- E2EE (§4.1): keys fetched per conversation, unlocked per session ---- */
  const roomId = initial.room.id;
  const [e2eeIdentity, setE2eeIdentity] = useState<{ me: E2eeIdentity | null; peer: { publicKeyJwk: string } | null } | null>(null);
  const [e2eeUnlocked, setE2eeUnlocked] = useState(() => Boolean(getUnlocked(roomId)));
  const [e2eePassword, setE2eePassword] = useState("");
  const [e2eeError, setE2eeError] = useState<string | null>(null);
  const [plainBodies, setPlainBodies] = useState<Map<number, string>>(new Map());

  /* ---- Self-destruct (§4.2) & watermark (§4.11) ---- */
  const [ttlChoice, setTtlChoice] = useState<string>("default");
  const watermark = useLocalFlag("pc-watermark");

  /* ---- v2.0 in-chat search: query, matched ids, active match, open state ---- */
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [matchIndex, setMatchIndex] = useState(0);

  /** The plain, searchable text of a message (decrypted payload when E2EE). */
  const searchableText = useCallback(
    (m: ChatMessage): string => {
      if (m.authorRole === "system") return "";
      if (m.encrypted) {
        const dec = plainBodies.get(m.id);
        if (dec === undefined) return "";
        try {
          const parsed = JSON.parse(dec) as { text?: string; file?: { name?: string } };
          return `${parsed.text ?? ""} ${parsed.file?.name ?? ""}`.trim();
        } catch {
          return dec;
        }
      }
      return `${m.body ?? ""} ${m.file?.name ?? ""}`.trim();
    },
    [plainBodies],
  );

  const matches = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (q.length < 2) return [] as number[];
    return messages.filter((m) => searchableText(m).toLowerCase().includes(q)).map((m) => m.id);
  }, [messages, searchQuery, searchableText]);

  /** True when THIS message id is the currently focused search result (index auto-clamped). */
  const activeMatch = searchOpen && matches.length > 0 ? matches[Math.min(matchIndex, matches.length - 1)] : null;

  const jumpMatch = (dir: 1 | -1) => {
    if (matches.length === 0) return;
    const next = (matchIndex + dir + matches.length) % matches.length;
    setMatchIndex(next);
    const el = document.getElementById(`msg-${matches[next]}`);
    el?.scrollIntoView({ behavior: "smooth", block: "center" });
  };
  const runSearch = (value: string) => {
    setSearchQuery(value);
    setMatchIndex(0);
    const q = value.trim().toLowerCase();
    if (q.length < 2) return;
    const first = messages.find((m) => searchableText(m).toLowerCase().includes(q));
    if (first) document.getElementById(`msg-${first.id}`)?.scrollIntoView({ behavior: "smooth", block: "center" });
  };


  /* ---- v1.8.0 mobile composer: the "+" sheet + controlled pickers ---- */
  const [sheetOpen, setSheetOpen] = useState(false);
  const [emojiOpen, setEmojiOpen] = useState(false);
  const [gifOpen, setGifOpen] = useState(false);

  const versionRef = useRef(initial.stateVersion);
  const lastIdRef = useRef(lastId(initial.messages));
  const listRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const atBottomRef = useRef(true);
  const countRef = useRef(initial.messages.length);

  const apply = useCallback(
    (snap: ChatSnapshot) => {
    versionRef.current = snap.stateVersion;
    if (snap.reset) skipMotionRef.current = true;
    setRoom(snap.room);
    if (snap.room.direct && onPeerSeen) onPeerSeen(snap.room.peerLastSeenAt ?? null);
    if (snap.reset) {
      setMessages(snap.messages);
      lastIdRef.current = lastId(snap.messages);
    } else if (snap.messages.length) {
      setMessages((prev) => {
        const known = new Set(prev.map((m) => m.id));
        const fresh = snap.messages.filter((m) => !known.has(m.id));
        if (!fresh.length) return prev;
        // Reconcile optimistic echoes IN PLACE (same clientId → same row key),
        // so the bubble that just flew in is not removed and re-inserted.
        const byCid = new Map(fresh.filter((m) => m.clientId).map((m) => [m.clientId!, m]));
        const used = new Set<number>();
        const next = prev.map((m) => {
          if (!m.pending || !m.clientId) return m;
          const real = byCid.get(m.clientId);
          if (!real) return m;
          used.add(real.id);
          return real;
        });
        for (const m of fresh) if (!used.has(m.id)) next.push(m);
        return ordered(next);
      });
      lastIdRef.current = Math.max(lastIdRef.current, lastId(snap.messages));
    }
    },
    [onPeerSeen],
  );

  /* Fetch E2EE key material for this conversation (DM only, session-scoped).
     QA report F3: the keys change UNDER an open chat — publishing my key,
     the peer publishing theirs, enabling E2EE — so the snapshot is re-read on
     every page refresh signal (each of those actions emits one) and whenever
     the room's E2EE flag flips. unlockE2ee() additionally re-reads it right
     before unwrapping, so a stale copy can never masquerade as a wrong password. */
  type E2eeKeys = { me: E2eeIdentity | null; peer: { publicKeyJwk: string } | null };
  const fetchE2eeKeys = useCallback(async (): Promise<E2eeKeys | null> => {
    try {
      const res = await fetch(`/api/rooms/${roomId}/e2ee`, { cache: "no-store" });
      if (!res.ok) return null;
      const data = (await res.json()) as { e2eeEnabled: boolean } & E2eeKeys;
      return { me: data.me, peer: data.peer };
    } catch {
      return null; // offline
    }
  }, [roomId]);
  useEffect(() => {
    if (!initial.room.direct) return;
    let cancelled = false;
    const load = () => {
      void fetchE2eeKeys().then((keys) => {
        if (!cancelled && keys) setE2eeIdentity(keys);
      });
    };
    load();
    window.addEventListener("pc:refresh", load);
    return () => {
      cancelled = true;
      window.removeEventListener("pc:refresh", load);
    };
  }, [fetchE2eeKeys, initial.room.direct, room.e2eeEnabled]);

  /* Decrypt incoming E2EE envelopes with the unlocked private key. */
  useEffect(() => {
    if (!room.e2eeEnabled || !e2eeUnlocked) return;
    const unlocked = getUnlocked(roomId);
    if (!unlocked) return;
    const targets = messages.filter((m) => m.encrypted && !plainBodies.has(m.id));
    if (targets.length === 0) return;
    void (async () => {
      const updates = new Map<number, string>();
      for (const m of targets) {
        try {
          updates.set(m.id, await decryptMessage(unlocked.privateKey, unlocked.peerPublicKeyJwk, roomId, m.body));
        } catch {
          updates.set(m.id, ""); // undecryptable — show a locked placeholder
        }
      }
      setPlainBodies((prev) => {
        const next = new Map(prev);
        for (const [k, v] of updates) next.set(k, v);
        return next;
      });
    })();
  }, [messages, room.e2eeEnabled, e2eeUnlocked, roomId, plainBodies]);

  /** Unlocks the E2EE private key with the account password (browser-side only). */
  const [e2eeBusy, setE2eeBusy] = useState(false);
  const unlockE2ee = async () => {
    if (e2eeBusy) return;
    setE2eeError(null);
    setE2eeBusy(true);
    try {
      // Always unwrap the CURRENT key material (see the fetch effect above).
      const keys = (await fetchE2eeKeys()) ?? e2eeIdentity;
      if (keys) setE2eeIdentity(keys);
      if (!keys?.me) return setE2eeError("e2eeKeyMissing");
      if (!keys.peer) return setE2eeError("e2eePeerNotReady");
      let peerJwk: JsonWebKey;
      try {
        peerJwk = JSON.parse(keys.peer.publicKeyJwk) as JsonWebKey;
      } catch {
        return setE2eeError("e2eeInvalidKey");
      }
      try {
        const privateKey = await unwrapPrivateKey(keys.me, e2eePassword);
        cacheUnlocked(roomId, privateKey, peerJwk);
      } catch {
        return setE2eeError("e2eeUnlockFailed");
      }
      setE2eeUnlocked(true);
      setE2eePassword("");
    } finally {
      setE2eeBusy(false);
    }
  };

  /* v3.1 realtime — a new message arrives WITH its data: it is applied
     locally when the client provably has no gap (prev === our newest id and
     the same state version). Anything else — reconnects, deletions, a missed
     push — falls back to pulling the delta (?after=<lastId>&v=<stateVersion>),
     which stays the single source of truth. Read receipts, online counts and
     presence are applied from the event payload too: an open chat costs the
     server nothing while idle. A slow safety poll runs only while the socket
     is down (proxies that block WebSockets keep working). */
  const lostRef = useRef(false);
  const pullRef = useRef<() => Promise<void>>(async () => {});
  const seededRef = useRef(false);
  useEffect(() => {
    lostRef.current = false;
    let busy = false;
    let again = false;
    let disposed = false;
    const canRead = initial.me.role === "owner" || Boolean(initial.me.markRead);
    let readTimer = 0;
    /** Tell the server we've seen pushed messages (only while visible). */
    const scheduleRead = () => {
      if (!canRead || document.visibilityState !== "visible") return;
      clearTimeout(readTimer);
      readTimer = window.setTimeout(() => rt.send({ t: "read" }), 350);
    };
    const chime = () => {
      const prefs = getNotifyPrefs();
      if (prefs.sound && prefs.inChatSound && document.visibilityState === "visible") playSound(prefs.soundId, prefs.volume * 0.5);
    };
    const pull = async () => {
      if (disposed || lostRef.current) return;
      if (busy) {
        again = true;
        return;
      }
      busy = true;
      try {
        // Mark-as-read rides along on visible pulls only; hidden tabs must NOT
        // clear unread flags (notifications + chat-list badges rely on them).
        const read = document.visibilityState === "visible" ? "&read=1" : "";
        const before = lastIdRef.current;
        const res = await fetch(`${endpoint}?after=${lastIdRef.current}&v=${versionRef.current}${read}`, {
          cache: "no-store",
          signal: AbortSignal.timeout(12_000),
        });
        if ([401, 403, 404, 503].includes(res.status)) {
          const data = (await res.json().catch(() => ({}))) as { error?: string };
          lostRef.current = true;
          setLost(data.error ?? "gone");
          return;
        }
        if (!res.ok) throw new Error(String(res.status));
        const snap = (await res.json()) as ChatSnapshot;
        if (disposed) return;
        // Soft in-chat sound for messages from others (never on the first pull).
        if (seededRef.current && !snap.reset && snap.messages.some((m) => m.id > before && !m.mine && m.authorRole !== "system")) chime();
        seededRef.current = true;
        apply(snap);
        setOffline(false);
      } catch {
        if (!disposed) setOffline(rt.status !== "open");
      } finally {
        busy = false;
        if (again && !disposed) {
          again = false;
          void pull();
        }
      }
    };
    pullRef.current = pull;
    /** Applies a pushed message; false → caller pulls instead. */
    const applyPushed = (h: Hint): boolean => {
      const raw = h.m;
      if (!raw || busy || !seededRef.current || lostRef.current) return false;
      if (raw.id <= lastIdRef.current) return true; // already have it (own POST response won the race)
      if (h.sv !== versionRef.current || h.prev !== lastIdRef.current) return false;
      const mine = raw.authorRole !== "system" && raw.memberId === initial.me.memberId;
      const msg: ChatMessage = {
        id: raw.id,
        body: raw.body,
        authorName: raw.authorName,
        authorRole: raw.authorRole,
        source: raw.source,
        memberId: raw.memberId,
        createdAt: raw.createdAt,
        mine,
        canDelete: raw.authorRole !== "system" && (mine || initial.me.role === "owner"),
        file: raw.file,
        gifId: raw.gifId,
        replyTo: raw.replyTo,
        encrypted: raw.encrypted,
        expiresAt: raw.expiresAt,
        ...(mine && raw.clientId ? { clientId: raw.clientId } : {}),
      };
      lastIdRef.current = msg.id;
      setMessages((prev) => {
        if (prev.some((x) => x.id === msg.id)) return prev;
        if (msg.clientId) {
          // our own optimistic echo → reconcile IN PLACE (same row key)
          const i = prev.findIndex((x) => x.pending && x.clientId === msg.clientId);
          if (i >= 0) {
            const next = prev.slice();
            next[i] = msg;
            return ordered(next);
          }
        }
        return ordered([...prev, msg]);
      });
      if (!mine && msg.authorRole !== "system") {
        chime();
        scheduleRead();
      }
      return true;
    };
    const unsub = rt.subscribe(subTarget(endpoint, roomId));
    const off = rt.on((h: Hint) => {
      switch (h.t) {
        case "msg":
          if (h.room === roomId && !applyPushed(h)) void pull();
          break;
        case "online":
          if (h.room !== roomId) break;
          if (typeof h.n === "number") {
            const n = h.n;
            setRoom((r) => (r.onlineCount === n ? r : { ...r, onlineCount: n }));
          } else void pull();
          break;
        case "read":
          // our own read receipts echo back — ignore them
          if (h.room !== roomId || h.member === initial.me.memberId) break;
          if (h.at) {
            const at = h.at;
            setRoom((r) => ({ ...r, peerLastReadAt: at }));
          } else void pull();
          break;
        case "presence":
          if (initial.room.direct && h.user && h.user === initial.room.peerId) {
            const seen = new Date().toISOString();
            setRoom((r) => ({ ...r, peerOnline: Boolean(h.online), peerLastSeenAt: seen }));
            onPeerSeen?.(seen);
          }
          break;
        case "kicked":
          if (h.room === roomId) void pull();
          break;
        case "typing":
          if (h.room !== roomId || !h.member || h.member === initial.me.memberId) break;
          setTypers((prev) => {
            const next = { ...prev };
            if (h.on) next[h.member!] = { name: h.name ?? "", until: Date.now() + 7000 };
            else delete next[h.member!];
            return next;
          });
          break;
        case "reconnect":
          setOffline(false);
          void pull();
          break;
      }
    });
    const offStatus = rt.onStatus(() => {
      if (rt.status === "open") setOffline(false);
    });
    // safety net: slow poll while the socket is not open, very slow otherwise
    let ticks = 0;
    const iv = setInterval(() => {
      ticks++;
      if (document.hidden) return;
      if (rt.status !== "open") {
        if (ticks % 2 === 0) setOffline(true);
        void pull();
      } else if (ticks % 60 === 0) void pull(); // every ~5 min: cheap consistency check
    }, 5000);
    const first = setTimeout(() => void pull(), 250);
    const onVisible = () => {
      if (!document.hidden) void pull();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      disposed = true;
      clearTimeout(readTimer);
      clearInterval(iv);
      clearTimeout(first);
      document.removeEventListener("visibilitychange", onVisible);
      off();
      offStatus();
      unsub();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [endpoint, apply, epoch, roomId]);

  /* typing indicator housekeeping: expire stale entries */
  useEffect(() => {
    const keys = Object.keys(typers);
    if (!keys.length) return;
    const soonest = Math.min(...keys.map((k) => typers[k].until));
    const id = setTimeout(() => {
      const now = Date.now();
      setTypers((prev) => Object.fromEntries(Object.entries(prev).filter(([, v]) => v.until > now)));
    }, Math.max(200, soonest - Date.now()));
    return () => clearTimeout(id);
  }, [typers]);

  /* outgoing typing: throttled "on", explicit "off" after idle */
  const typingRef = useRef<{ last: number; idle?: ReturnType<typeof setTimeout> }>({ last: 0 });
  const signalTyping = (value: string) => {
    const tr = typingRef.current;
    if (tr.idle) clearTimeout(tr.idle);
    if (!value.trim()) {
      if (tr.last) rt.typing(false);
      tr.last = 0;
      return;
    }
    const now = Date.now();
    if (now - tr.last > 3000) {
      rt.typing(true);
      tr.last = now;
    }
    tr.idle = setTimeout(() => {
      rt.typing(false);
      tr.last = 0;
    }, 4000);
  };
  useEffect(() => () => {
    if (typingRef.current.idle) clearTimeout(typingRef.current.idle);
  }, []);

  const scrollToBottom = useCallback((smooth: boolean) => {
    const el = listRef.current;
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: smooth ? "smooth" : "auto" });
  }, []);

  useLayoutEffect(() => {
    scrollToBottom(false);
  }, [scrollToBottom]);

  /* v2.4.0 — premium message motion: FLIP + spring wave for the surrounding
     bubbles and a fly-from-input ghost for own sends. Runs in the layout
     phase so the destination is measured before paint; the initial load and
     history resets render instantly. */
  useLayoutEffect(() => {
    if (skipMotionRef.current || reducedMotion()) {
      skipMotionRef.current = false;
      prevIdsRef.current = messages.map(rowKey);
      rowsRef.current = captureRows(listRef.current);
      return;
    }
    const prevIds = new Set(prevIdsRef.current);
    prevIdsRef.current = messages.map(rowKey);
    // keyed by rowKey: a confirmed echo (same clientId) is NOT fresh
    const fresh = messages.filter((m) => !prevIds.has(rowKey(m)));
    if (!fresh.length) {
      rowsRef.current = captureRows(listRef.current);
      return;
    }
    const freshIds = new Set(fresh.map((m) => m.id));

    // Own send: fly the bubble from the composer to its measured destination.
    const plan = flightRef.current;
    flightRef.current = null;
    if (plan && freshIds.has(plan.id) && !room.e2eeEnabled) {
      instantScrollRef.current = true;
    }
    // Scroll FIRST (synchronously), then measure: the flight's destination
    // and the spring offsets are read from the settled, scrolled layout.
    if (atBottomRef.current) scrollToBottom(instantScrollRef.current ? false : true);
    instantScrollRef.current = false;
    if (atBottomRef.current) setUnseen(0);

    // Springs for every existing row that moved (staggered → the wave).
    if (rowsRef.current.length) springRearrange(rowsRef.current);

    if (plan && freshIds.has(plan.id) && !room.e2eeEnabled) {
      const row = document.getElementById(`msg-${plan.id}`);
      if (row) flyFromInput(row, plan, cancelAnimRef.current);
    }
    // Fresh rows get a one-shot entrance (class add → CSS animation).
    for (const m of fresh) {
      const row = document.getElementById(`msg-${m.id}`);
      if (row && !row.classList.contains("msg-ghosting")) row.classList.add("msg-in");
    }
    rowsRef.current = captureRows(listRef.current);
  }, [messages, scrollToBottom, room.e2eeEnabled]);

  useLayoutEffect(() => {
    const added = messages.length - countRef.current;
    countRef.current = messages.length;
    if (added <= 0) return;
    if (atBottomRef.current) {
      setUnseen(0);
    } else {
      setUnseen((n) => n + added);
    }
  }, [messages]);

  useLayoutEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 168)}px`;
  }, [draft]);

  const onScroll = () => {
    const el = listRef.current;
    if (!el) return;
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 90;
    atBottomRef.current = near;
    if (near) setUnseen(0);
  };

  const send = async (voiceOverride?: File) => {
    const rawBody = draft.trim();
    const file = voiceOverride ?? pendingFile;
    if ((!rawBody && !file) || sending) return;
    setRetryable(false);
    if (rawBody.length > maxLength) return setError("messageTooLong");
    setSending(true);
    setError(null);
    // v2.6.2 — Telegram-style optimistic send: the moment Enter is pressed the
    // bubble appears locally (pulsing-clock meta) and the composer empties — a
    // weak-network round-trip no longer holds the draft hostage. Any failure
    // withdraws the echo and restores the text so the retry affordance below
    // keeps working.
    const optimisticId = -Date.now(); // negative → never collides with server ids
    const clientId = newClientId();
    const replySnapshot = replyTo;
    if (typingRef.current.last) {
      rt.typing(false);
      typingRef.current.last = 0;
    }
    const withdrawEcho = () => {
      setMessages((prev) => prev.filter((x) => !(x.pending && x.clientId === clientId)));
      if (rawBody) {
        setDraft(rawBody);
        setReplyTo(replySnapshot);
      }
    };
    if (rawBody) {
      setMessages((prev) => [
        ...prev,
        {
          id: optimisticId,
          body: rawBody,
          authorName: me?.nickname ?? "",
          authorRole: "guest",
          source: "web",
          memberId: null,
          createdAt: new Date().toISOString(),
          mine: true,
          canDelete: false,
          file: null,
          gifId: null,
          replyTo: replySnapshot ? { id: replySnapshot.id, authorName: replySnapshot.authorName, body: replySnapshot.body, deleted: false } : null,
          encrypted: false,
          expiresAt: null,
          clientId,
          pending: true,
        },
      ]);
      setDraft("");
      setReplyTo(null);
      atBottomRef.current = true;
      // Fly-from-input now targets the echo row (same msg-<id> anchor the real
      // row will use) instead of waiting for the server round-trip.
      planFlight(optimisticId, true);
    }
    try {
      // E2EE conversations: encrypt BEFORE anything leaves the browser (§4.1).
      const unlocked = room.e2eeEnabled ? getUnlocked(roomId) : null;
      if (room.e2eeEnabled && !unlocked) {
        withdrawEcho();
        setE2eeError("e2eeLocked");
        return;
      }

      let body = rawBody;
      let fileId: string | null = null;
      let fileIv: string | null = null;
      let fileName: string | null = null;
      let fileMime: string | null = null;
      if (file) {
        setUploading(true);
        let uploadBlob: Blob = file;
        if (unlocked) {
          // Encrypt the file bytes with the conversation key; metadata travels
          // inside the encrypted message body, never in the clear.
          const enc = await encryptFile(unlocked.privateKey, unlocked.peerPublicKeyJwk, roomId, await file.arrayBuffer());
          uploadBlob = enc.blob;
          fileIv = enc.iv;
        }
        fileName = file.name;
        fileMime = file.type || "application/octet-stream";
        const form = new FormData();
        form.append("file", new File([uploadBlob], unlocked ? "encrypted.bin" : file.name, { type: unlocked ? "application/octet-stream" : file.type }));
        // voice notes stay allowed under the VIP media policy; encrypted bytes
        // are opaque, so the client declares them (server caps the size)
        if (voiceOverride) form.append("kind", "voice");
        const upRes = await fetch(endpoint.replace(/\/messages$/, "/files"), { method: "POST", body: form, signal: AbortSignal.timeout(30_000) });
        const upData = (await upRes.json().catch(() => ({}))) as { id?: string; error?: string };
        if (!upRes.ok || !upData.id) {
          withdrawEcho();
          setError(upData.error ?? "uploadFailed");
          return;
        }
        fileId = upData.id;
        setUploading(false);
      }
      if (unlocked) {
        const payload = { text: body, ...(fileIv ? { file: { name: fileName, mime: fileMime, iv: fileIv } } : {}) };
        body = await encryptMessage(unlocked.privateKey, unlocked.peerPublicKeyJwk, roomId, JSON.stringify(payload));
      }
      // Self-destruct: per-send override, else the conversation default (§4.2).
      const ttl = ttlChoice === "default" ? undefined : ttlChoice === "off" ? 0 : Number(ttlChoice);
      const res = await fetch(endpoint, {
        method: "POST",
        headers: { "content-type": "application/json" },
        // v2.3.0 — weak networks: bound the request so the user gets a retry
        // affordance instead of a spinner that never resolves.
        signal: AbortSignal.timeout(20_000),
        body: JSON.stringify({
          body,
          fileId,
          clientId,
          replyToId: replySnapshot?.id ?? null,
          after: lastIdRef.current,
          v: versionRef.current,
          ...(ttl !== undefined ? { ttl } : {}),
        }),
      });
      const data = (await res.json().catch(() => ({}))) as ChatSnapshot & { error?: string };
      if (!res.ok) {
        // v2.6.2 — withdraw the echo and hand the text back so the retry
        // affordance in the composer footer has something to resend.
        withdrawEcho();
        const code = data.error ?? "generic";
        if (res.status === 401 || res.status === 404 || res.status === 503 || (res.status === 403 && !["roomLocked", "unauthorized"].includes(code))) {
          setLost(code);
        } else {
          setError(code);
        }
        return;
      }
      // v3 — E2EE: seed the plaintext for the confirmed row so it never
      // flashes the "encrypted" placeholder while it is re-decrypted.
      const confirmed = data.messages?.find((x) => x.clientId === clientId);
      if (confirmed && unlocked) {
        const payload = JSON.stringify({ text: rawBody, ...(fileIv ? { file: { name: fileName, mime: fileMime, iv: fileIv } } : {}) });
        setPlainBodies((prev) => new Map(prev).set(confirmed.id, payload));
      }
      apply(data);
      // The echo was reconciled in place by apply() (same clientId → same
      // row, the clock flips to a check). Fallback when the server did not
      // echo the clientId (or the row is outside the snapshot window).
      if (rawBody && !confirmed) setMessages((prev) => prev.filter((x) => !(x.pending && x.clientId === clientId)));
      setPendingFile(null);
    } catch {
      // v2.3.0 — network failure keeps draft + attachment intact and offers
      // an explicit "retry" affordance in the composer footer.
      withdrawEcho();
      setError("network");
      setRetryable(true);
    } finally {
      setSending(false);
      setUploading(false);
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  };

  /**
   * Sends a GIF message — mirrors the text-send fetch/headers (after/v params
   * included) but the body only carries {gifId}; the API rejects GIFs for
   * guests and E2EE rooms, so the trigger is gated to authenticated members
   * of non-E2EE conversations (see the composer).
   */
  const sendGif = async (gifId: string) => {
    if (sending) return;
    setSending(true);
    setError(null);
    try {
      const res = await fetch(endpoint, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ gifId, replyToId: replyTo?.id ?? null, after: lastIdRef.current, v: versionRef.current }),
      });
      const data = (await res.json().catch(() => ({}))) as ChatSnapshot & { error?: string };
      if (!res.ok) {
        const code = data.error ?? "generic";
        if (res.status === 401 || res.status === 404 || res.status === 503 || (res.status === 403 && !["roomLocked", "unauthorized"].includes(code))) {
          setLost(code);
        } else {
          setError(code);
        }
        return;
      }
      setReplyTo(null);
      atBottomRef.current = true;
      apply(data);
    } catch {
      // v2.3.0 — network failure keeps draft + attachment intact and offers
      // an explicit "retry" affordance in the composer footer.
      setError("network");
      setRetryable(true);
    } finally {
      setSending(false);
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  };

  /** Inserts a picked emoji at the caret (falls back to append). */
  const insertEmoji = (emoji: string) => {
    const el = inputRef.current;
    const start = el?.selectionStart ?? draft.length;
    const end = el?.selectionEnd ?? draft.length;
    setDraft(draft.slice(0, start) + emoji + draft.slice(end));
    requestAnimationFrame(() => {
      el?.focus();
      const pos = start + emoji.length;
      el?.setSelectionRange(pos, pos);
    });
  };

  const remove = async (m: ChatMessage) => {
    setActiveId(null);
    if (!window.confirm(t.chat.deleteConfirm)) return;
    const res = await fetch(`${endpoint}?id=${m.id}`, { method: "DELETE" });
    if (res.ok) setMessages((prev) => prev.filter((x) => x.id !== m.id));
    else setError(((await res.json().catch(() => ({}))) as { error?: string }).error ?? "generic");
  };

  const copy = async (m: ChatMessage) => {
    try {
      await navigator.clipboard.writeText(m.body);
    } catch {
      /* clipboard unavailable */
    }
    setCopiedId(m.id);
    setTimeout(() => setCopiedId(null), 1300);
  };

  const startReply = (m: ChatMessage) => {
    setReplyTo(m);
    setActiveId(null);
    requestAnimationFrame(() => inputRef.current?.focus());
  };

  const jumpTo = (id: number) => {
    const el = document.getElementById(`msg-${id}`);
    if (!el) return;
    el.scrollIntoView({ behavior: "smooth", block: "center" });
    el.classList.add("animate-pulse");
    setTimeout(() => el.classList.remove("animate-pulse"), 1200);
  };

  const items = useMemo<Item[]>(() => {
    const out: Item[] = [];
    const now = new Date();
    const todayKey = now.toDateString();
    const yesterdayKey = new Date(now.getTime() - 86_400_000).toDateString();
    let prev: ChatMessage | null = null;
    for (const m of messages) {
      const d = new Date(m.createdAt);
      const newDay = !prev || new Date(prev.createdAt).toDateString() !== d.toDateString();
      if (hydrated && newDay) {
        const key = d.toDateString();
        const label =
          key === todayKey
            ? t.chat.today
            : key === yesterdayKey
              ? t.chat.yesterday
              : formatDate(d, lang, {
                  weekday: "long",
                  month: "long",
                  day: "numeric",
                  ...(d.getFullYear() !== now.getFullYear() ? { year: "numeric" } : {}),
                });
        out.push({ kind: "day", key: `day-${key}`, label });
      }
      const cont = Boolean(
        prev &&
          !newDay &&
          prev.authorRole !== "system" &&
          m.authorRole !== "system" &&
          prev.memberId === m.memberId &&
          prev.authorName === m.authorName &&
          d.getTime() - new Date(prev.createdAt).getTime() < GROUP_MS,
      );
      out.push({ kind: "msg", m, cont });
      prev = m;
    }
    return out;
  }, [messages, hydrated, lang, t]);

  /** Decrypted payload of an E2EE message: { text?, file? {name, mime, iv} }. */
  const decryptedOf = (m: ChatMessage): { text: string; file: { name: string; mime: string; iv: string } | null } | null => {
    if (!m.encrypted) return null;
    const plain = plainBodies.get(m.id);
    if (plain === undefined) return null;
    if (!plain) return { text: "", file: null };
    try {
      const parsed = JSON.parse(plain) as { text?: string; file?: { name?: string; mime?: string; iv?: string } };
      return {
        text: typeof parsed.text === "string" ? parsed.text : "",
        file: parsed.file?.iv && parsed.file?.name ? { name: parsed.file.name, mime: parsed.file.mime ?? "application/octet-stream", iv: parsed.file.iv } : null,
      };
    } catch {
      return { text: plain, file: null };
    }
  };

  /** §4.11 — download an E2EE file: fetch ciphertext, decrypt, save locally. */
  const downloadEncrypted = async (m: ChatMessage, meta: { name: string; iv: string }) => {
    const unlocked = getUnlocked(roomId);
    if (!unlocked || !m.file) return;
    try {
      const res = await fetch(`/api/files/${m.file.id}`, { cache: "no-store" });
      if (!res.ok) throw new Error("fetch failed");
      const blob = await decryptFile(unlocked.privateKey, unlocked.peerPublicKeyJwk, roomId, meta.iv, await res.arrayBuffer());
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = meta.name;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 4000);
    } catch {
      setError("network");
    }
  };

  const systemText = (m: ChatMessage) => {
    const map: Record<string, string> = {
      joined: fmt(t.chat.joined, { name: m.authorName }),
      left: fmt(t.chat.left, { name: m.authorName }),
      removed: fmt(t.chat.removed, { name: m.authorName }),
      cleared: t.chat.cleared,
      locked: t.chat.locked,
      unlocked: t.chat.unlocked,
      dmCreated: t.chat.dmCreated,
    };
    return map[m.body] ?? m.body;
  };

  const lostText =
    (
      {
        password: t.chat.lostPassword,
        banned: t.chat.lostBanned,
        join: t.chat.lostJoin,
        unauthorized: t.chat.lostUnauthorized,
        maintenance: t.chat.lostMaintenance,
        disabled: t.chat.lostDisabled,
      } as Record<string, string>
    )[lost ?? ""] ?? t.chat.lostGone;

  const remaining = maxLength - draft.length;
  const peerSrc = peerAvatarSrc ?? (room.direct ? avatarSrc(room.peerId, room.peerAvatarVersion) : undefined);
  const typingNames = Object.values(typers).map((x) => x.name).filter(Boolean);
  const someoneTyping = Object.keys(typers).length > 0;
  const peerReadAt = room.direct && room.peerLastReadAt ? new Date(room.peerLastReadAt).getTime() : 0;
  const composerLocked = room.isLocked && me.role === "guest";

  /* ---- v3 attachments: picker, drag & drop and clipboard paste share one path ---- */
  const canAttach = canSendMedia && !composerLocked && voice.phase === "idle" && !(room.e2eeEnabled && !e2eeUnlocked);
  const attachFile = (f: File | null | undefined) => {
    if (!f || f.size <= 0) return;
    if (f.size > maxFileBytes) {
      setError("fileTooBig");
      return;
    }
    if (error === "fileTooBig" || error === "uploadFailed" || error === "fileInvalid") setError(null);
    setPendingFile(f);
    requestAnimationFrame(() => inputRef.current?.focus());
  };
  const dragHasFiles = (e: React.DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes("Files");
  const onDragEnter = (e: React.DragEvent) => {
    if (!canAttach || !dragHasFiles(e)) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setDragActive(true);
  };
  const onDragOver = (e: React.DragEvent) => {
    if (!canAttach || !dragHasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
  };
  const onDragLeave = (e: React.DragEvent) => {
    if (!dragActive) return;
    e.preventDefault();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) setDragActive(false);
  };
  const onDrop = (e: React.DragEvent) => {
    if (!dragHasFiles(e)) return;
    e.preventDefault();
    dragDepthRef.current = 0;
    setDragActive(false);
    if (canAttach) attachFile(e.dataTransfer.files?.[0]);
  };
  const onPasteFiles = (e: React.ClipboardEvent) => {
    if (!canAttach) return;
    const f = Array.from(e.clipboardData?.files ?? [])[0];
    if (!f) return; // plain-text paste keeps its default behaviour
    e.preventDefault();
    // screenshots arrive as "image.png" — give them a unique, readable name
    const named = /^image\.(png|jpe?g|gif|webp)$/i.test(f.name)
      ? new File([f], `pasted-${new Date().toISOString().slice(0, 19).replace(/[T:]/g, "-")}.${f.name.split(".").pop()}`, { type: f.type })
      : f;
    attachFile(named);
  };

  return (
    <div
      className={cn("relative flex h-full min-h-0 flex-col bg-canvas", className)}
      onDragEnter={onDragEnter}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
    >
      {dragActive ? (
        <div className="drop-overlay pointer-events-none absolute inset-2 z-40 grid place-items-center rounded-3xl border-2 border-dashed border-accent bg-surface/85 backdrop-blur-sm" data-drop-overlay>
          <div className="flex flex-col items-center gap-2 px-6 text-center">
            <span className="grid size-14 place-items-center rounded-2xl bg-accent-soft text-accent-ink">
              <Paperclip className="size-7" />
            </span>
            <p className="text-base font-extrabold text-ink">{t.chat.dropHere}</p>
            <p className="text-xs text-muted">{fmt(t.chat.dropHint, { mb: String(Math.round(maxFileBytes / 1048576)) })}</p>
          </div>
        </div>
      ) : null}
      {/* Room header */}
      <header className="z-10 flex shrink-0 items-center gap-2 border-b border-line bg-surface/90 px-2 py-2.5 backdrop-blur sm:px-5 sm:py-3">
        {headerStart}
        {/* v2.0 in-chat search bar (replaces the plain header while open) */}
        {searchOpen ? (
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <div className="relative min-w-0 flex-1">
              <Search className="pointer-events-none absolute inset-y-0 start-3 my-auto size-4 text-faint" />
              <input
                type="search"
                value={searchQuery}
                onChange={(e) => runSearch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    jumpMatch(e.shiftKey ? -1 : 1);
                  }
                  if (e.key === "Escape") setSearchOpen(false);
                }}
                placeholder={t.chat.searchLabel}
                aria-label={t.chat.searchLabel}
                className="input h-10 rounded-full ps-9"
                autoFocus
              />
            </div>
            {searchQuery.trim().length >= 2 ? (
              <span className="shrink-0 text-xs font-bold text-muted" dir="ltr">
                {matches.length === 0
                  ? fmt(t.chat.searchNoResults, { q: searchQuery.trim().slice(0, 24) })
                  : fmt(t.chat.searchCount, { n: String(matchIndex + 1), m: String(matches.length) })}
              </span>
            ) : null}
            <button type="button" className="btn btn-ghost btn-icon btn-sm" onClick={() => jumpMatch(-1)} disabled={matches.length === 0} aria-label={t.common.back}>
              <ChevronUp className="size-4" />
            </button>
            <button type="button" className="btn btn-ghost btn-icon btn-sm" onClick={() => jumpMatch(1)} disabled={matches.length === 0} aria-label={t.common.open}>
              <ChevronDown className="size-4" />
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-icon btn-sm"
              onClick={() => {
                setSearchOpen(false);
                setSearchQuery("");
                setMatchIndex(0);
              }}
              aria-label={t.common.close}
            >
              <X className="size-4" />
            </button>
          </div>
        ) : (
          (() => {
          const titleBlock = (
            <>
              <Avatar
                name={room.name}
                size={40}
                square={!room.direct}
                src={room.direct ? peerSrc : undefined}
                online={room.direct ? Boolean(room.peerOnline) : undefined}
                className="shrink-0"
              />
              <div className="min-w-0 flex-1">
                <h1 className="truncate text-[0.98rem] font-extrabold text-ink" dir="auto">
                  {room.name}
                </h1>
                {room.direct ? (
                  /* v2.3.0 — live presence: the snapshot carries the peer's
                     lastSeenAt on every poll, so this flips to "online" the
                     moment they open the chat (the old header froze the @username
                     from page load and never showed presence). */
                  (() => {
                    const seen = room.peerLastSeenAt;
                    const online = Boolean(room.peerOnline) || (Boolean(seen) && Date.now() - new Date(seen!).getTime() < 90_000);
                    if (someoneTyping) {
                      return (
                        <p className="typing-line flex items-center gap-1.5 text-xs font-semibold text-accent-ink">
                          <TypingDots />
                          {t.chat.typingDm}
                        </p>
                      );
                    }
                    return (
                      <p className={cn("flex items-center gap-1.5 text-xs font-semibold", online ? "text-[#2ea36f]" : "text-muted")}>
                        <span className={cn("size-1.5 rounded-full", online ? "bg-[#4cc79a]" : "bg-faint")} aria-hidden="true" />
                        {online
                          ? t.dm.lastSeenOnline
                          : seen
                            ? fmt(t.dm.lastSeenAt, { time: relative(seen, lang) })
                            : t.dm.lastSeenRecently}
                      </p>
                    );
                  })()
                ) : room.subtitle ? (
                  <p className="truncate text-xs text-muted" dir="ltr">
                    {room.subtitle}
                  </p>
                ) : (
                  <p className="flex items-center gap-1.5 text-xs text-muted">
                    <span>{fmt(room.memberCount === 1 ? t.chat.membersCountOne : t.chat.membersCount, { n: formatNumber(room.memberCount, lang) })}</span>
                    <span aria-hidden="true">·</span>
                    <span className="inline-flex items-center gap-1">
                      <span className="size-1.5 rounded-full bg-[#4cc79a]" aria-hidden="true" />
                      {fmt(t.chat.onlineCount, { n: formatNumber(room.onlineCount, lang) })}
                    </span>
                  </p>
                )}
              </div>
            </>
          );
          // v1.7.0 — tapping the title/avatar opens the profile/info panel
          // (Telegram-style). The old 5-second hold-to-hide on the title is
          // gone; hiding now lives in the panel's ☰ menu.
          return onHeaderOpen ? (
            <button
              type="button"
              onClick={onHeaderOpen}
              className="-m-1 flex min-w-0 flex-1 items-center gap-3 rounded-xl p-1 text-start transition hover:bg-surface-2"
              aria-haspopup="dialog"
            >
              {titleBlock}
            </button>
          ) : (
            titleBlock
          );
        })()
        )}
        <div className="flex shrink-0 items-center gap-1.5">
          {!searchOpen ? (
            <button
              type="button"
              className="btn btn-ghost btn-icon btn-sm"
              onClick={() => setSearchOpen(true)}
              aria-label={t.chat.searchLabel}
              title={t.chat.searchLabel}
            >
              <Search className="size-[18px]" />
            </button>
          ) : null}
          {room.e2eeEnabled ? (
            <span className="badge badge-accent hidden sm:inline-flex" title={t.e2ee.subtitle}>
              {t.e2ee.badge}
            </span>
          ) : null}
          {room.hasPassword ? (
            <span className="badge badge-accent hidden sm:inline-flex">
              <KeyRound className="size-3" />
              {t.chat.protected}
            </span>
          ) : null}
          {room.isLocked ? (
            <span className="badge badge-amber">
              <Lock className="size-3" />
              {t.chat.lockedBadge}
            </span>
          ) : null}
          {headerActions}
        </div>
      </header>

      {/* Messages */}
      <div className="relative min-h-0 flex-1">
        {watermark ? <WatermarkOverlay username={me.nickname} /> : null}
        {offline ? (
          <div className="pointer-events-none absolute inset-x-0 top-3 z-20 flex justify-center">
            <span className="badge badge-amber shadow-soft">
              <WifiOff className="size-3" />
              {t.chat.reconnecting}
            </span>
          </div>
        ) : null}
        <div ref={listRef} onScroll={onScroll} className="chat-surface h-full overflow-y-auto overscroll-contain px-3 py-5 sm:px-6">
          <div className="mx-auto flex min-h-full max-w-3xl flex-col justify-end">
            <div className="mx-auto mb-6 mt-2 max-w-sm text-center">
              <Avatar name={room.name} size={58} square={!room.direct} src={room.direct ? peerSrc : undefined} className="mx-auto shadow-card" />
              <p className="mt-3 font-extrabold text-ink" dir="auto">
                {room.name}
              </p>
              {room.description ? (
                <p className="mt-1 text-sm leading-relaxed text-muted" dir="auto">
                  {room.description}
                </p>
              ) : null}
              <p className="mt-3 inline-flex items-center gap-1.5 rounded-full border border-line bg-surface/90 px-3 py-1 text-[11px] font-semibold text-muted shadow-soft">
                <LockKeyhole className="size-3" />
                {t.invite.privateNote}
              </p>
              {messages.length === 0 ? (
                <div className="mt-8">
                  <p className="font-extrabold text-ink">{t.chat.emptyTitle}</p>
                  <p className="mt-1 text-sm text-muted">{t.chat.emptyText}</p>
                </div>
              ) : null}
            </div>

            {items.map((item) => {
              if (item.kind === "day") {
                return (
                  <div key={item.key} className="my-4 flex justify-center">
                    <span className="rounded-full border border-line bg-surface/90 px-3 py-1 text-[11px] font-bold text-muted shadow-soft backdrop-blur">
                      {item.label}
                    </span>
                  </div>
                );
              }
              const { m, cont } = item;
              if (m.authorRole === "system") {
                return (
                  <div key={rowKey(m)} className="my-2.5 flex justify-center">
                    <span className="rounded-full bg-surface-3/90 px-3 py-1 text-center text-[11.5px] font-semibold text-muted" dir="auto">
                      {systemText(m)}
                    </span>
                  </div>
                );
              }
              const mine = m.mine;
              const active = activeId === m.id;
              return (
                <div
                  key={rowKey(m)}
                  id={`msg-${m.id}`}
                  data-msg-row=""
                  className={cn("group flex gap-2", mine ? "justify-end" : "justify-start", cont ? "mt-1" : "mt-4")}
                >
                  {!mine ? (
                    <div className="w-8 shrink-0">
                      {!cont ? (
                        <Avatar name={m.authorName} size={32} src={room.direct ? peerSrc : undefined} className="mt-[1.3rem]" />
                      ) : null}
                    </div>
                  ) : null}
                  <div className={cn("relative flex min-w-0 max-w-[min(82%,36rem)] flex-col", mine ? "items-end" : "items-start")}>
                    {!cont && !mine ? (
                      <div className="mb-1 flex max-w-full items-center gap-1.5 px-1 text-xs font-bold text-ink-2">
                        <span className="truncate" dir="auto">
                          {m.authorName}
                        </span>
                        {/* v1.8.0 — DMs are peer-to-peer: nobody owns the
                            conversation, so the owner badge never shows there. */}
                        {m.authorRole === "owner" && !suppressOwnerBadge ? (
                          <span className="badge badge-accent h-[1.15rem] rounded-md px-1.5 text-[10px]">{t.chat.ownerBadge}</span>
                        ) : null}
                      </div>
                    ) : null}
                    <div
                      role="button"
                      tabIndex={0}
                      data-bubble=""
                      aria-label={`${m.authorName}${mine ? ` · ${t.chat.send}` : ""}: ${m.body || m.file?.name || "GIF"}`}
                      /* Swipe-to-reply: a horizontal drag nudges the bubble sideways and
                         ≥72px of committed movement (either direction — works in RTL and
                         LTR alike) starts a reply. Vertical scrolling stays native
                         (touch-action: pan-y); nothing is ever preventDefault-ed. */
                      onClick={() => {
                        // A swipe just ended — swallow the trailing synthetic tap.
                        if (suppressClickRef.current) {
                          suppressClickRef.current = false;
                          return;
                        }
                        setActiveId(active ? null : m.id);
                      }}
                      /* Desktop: double-click a bubble to reply to it (the
                         single click still toggles the action toolbar). */
                      onDoubleClick={() => startReply(m)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          setActiveId(active ? null : m.id);
                        }
                      }}
                      style={{ touchAction: "pan-y" }}
                      onTouchStart={(e) => {
                        const t = e.touches[0];
                        // Double-tap-to-reply: second tap within 320ms on the
                        // same bubble → reply. The toolbar stays untouched.
                        const now = Date.now();
                        if (lastTapRef.current.id === m.id && now - lastTapRef.current.at < 320) {
                          lastTapRef.current = { id: 0, at: 0 };
                          suppressClickRef.current = true;
                          startReply(m);
                        } else {
                          lastTapRef.current = { id: m.id, at: now };
                        }
                        swipeRef.current = { x: t.clientX, y: t.clientY, el: e.currentTarget, locked: null, moved: 0 };
                      }}
                      onTouchMove={(e) => {
                        const s = swipeRef.current;
                        if (!s.el) return;
                        const t = e.touches[0];
                        const dx = t.clientX - s.x;
                        const dy = t.clientY - s.y;
                        if (!s.locked) {
                          if (Math.abs(dx) > 12 && Math.abs(dx) > 2 * Math.abs(dy)) s.locked = "h";
                          else if (Math.abs(dy) > 12) s.locked = "v";
                        }
                        if (s.locked === "h") {
                          s.moved = dx;
                          const c = Math.max(-90, Math.min(90, dx)) * 0.35;
                          s.el.style.transition = "none";
                          s.el.style.transform = `translateX(${c}px)`;
                        }
                      }}
                      onTouchEnd={() => {
                        const s = swipeRef.current;
                        if (s.el) {
                          s.el.style.transition = "transform .18s ease";
                          s.el.style.transform = "";
                        }
                        // The Reply ToolButton is unconditional for message bubbles,
                        // so every bubble is swipe-replyable.
                        if (s.locked === "h" && Math.abs(s.moved) >= 72) startReply(m);
                        if (Math.abs(s.moved) > 10) suppressClickRef.current = true;
                        s.locked = null;
                        s.moved = 0;
                      }}
                      onTouchCancel={() => {
                        const s = swipeRef.current;
                        if (s.el) {
                          s.el.style.transition = "transform .18s ease";
                          s.el.style.transform = "";
                        }
                        if (Math.abs(s.moved) > 10) suppressClickRef.current = true;
                        s.locked = null;
                        s.moved = 0;
                      }}
                      className={cn(
                        "bubble cursor-default text-start outline-none transition-shadow",
                        mine ? "bubble-out" : "bubble-in",
                        !mine && m.authorRole === "owner" && "bubble-owner",
                        cont && "bubble-cont",
                        active && "shadow-[0_0_0_3px_var(--ring)]",
                      )}
                    >
                      {m.replyTo ? (
                        <span
                          className="bubble-quote cursor-pointer"
                          onClick={(e) => {
                            e.stopPropagation();
                            jumpTo(m.replyTo!.id);
                          }}
                        >
                          <span className="block font-bold text-accent-ink" dir="auto">
                            {m.replyTo.authorName || "—"}
                          </span>
                          <span className="line-clamp-2 opacity-80" dir="auto">
                            {/* A live (non-deleted) quote with an empty preview body can only be a
                                GIF message — text carries a body, files render "📎 name". */}
                            {m.replyTo.deleted ? t.chat.deletedMessage : m.replyTo.body || "GIF"}
                          </span>
                        </span>
                      ) : null}
                      {(() => {
                        const dec = decryptedOf(m);
                        if (m.encrypted) {
                          if (!dec) {
                            return (
                              <p className="flex items-center gap-1.5 text-xs font-semibold text-muted" dir="auto">
                                <LockKeyhole className="size-3.5" />
                                {e2eeUnlocked ? t.chat.decrypting : t.e2ee.locked}
                              </p>
                            );
                          }
                          return (
                            <>
                              {dec.file ? (
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    void downloadEncrypted(m, dec.file!);
                                  }}
                                  className="mb-1 flex items-center gap-2.5 rounded-xl border border-line bg-surface-2 px-3 py-2.5 transition hover:border-accent/50"
                                >
                                  <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-surface-3 text-accent-ink">
                                    <LockKeyhole className="size-4" />
                                  </span>
                                  <span className="min-w-0 flex-1 text-start">
                                    <span className="block truncate text-xs font-bold text-ink" dir="auto">
                                      {dec.file.name}
                                    </span>
                                    <span className="text-[11px] text-muted">{t.e2ee.fileEncrypted} · {m.file ? formatSize(m.file.size) : ""}</span>
                                  </span>
                                  <Download className="size-4 shrink-0 text-muted" />
                                </button>
                              ) : null}
                              {dec.text ? (
                                <p dir="auto" className="whitespace-pre-wrap">
                                  {searchOpen && searchQuery.trim().length >= 2
                                    ? highlight(dec.text, searchQuery, activeMatch === m.id)
                                    : linkify(dec.text)}
                                </p>
                              ) : null}
                            </>
                          );
                        }
                        return (
                          <>
                            {m.file ? <FileBubble m={m} expired={expiredFiles.has(m.file.id)} onExpired={() => {
                    setZoomedFile((z) => (z?.id === m.file!.id ? null : z));
                    setExpiredFiles((prev) => new Set(prev).add(m.file!.id));
                  }} onZoom={() => setZoomedFile({ id: m.file!.id, name: m.file!.name })} /> : null}
                            {m.gifId ? (
                              // GIFs never ride along with text or files (the API rejects both
                              // combos) and stream through the same-origin proxy, so CSP
                              // img-src stays 'self'.
                              // eslint-disable-next-line @next/next/no-img-element
                              <img src={`/api/gifs/media/${m.gifId}`} alt="GIF" loading="lazy" className="max-w-[min(280px,70vw)] rounded-xl" />
                            ) : null}
                            {m.body ? (
                              <p dir="auto" className="whitespace-pre-wrap">
                                {searchOpen && searchQuery.trim().length >= 2
                                  ? highlight(m.body, searchQuery, activeMatch === m.id)
                                  : linkify(m.body)}
                              </p>
                            ) : null}
                          </>
                        );
                      })()}
                      {m.expiresAt ? (
                        <span className="mt-0.5 inline-flex items-center gap-1 rounded-full bg-surface-3/80 px-1.5 py-0.5 text-[10px] font-semibold text-muted" title={t.selfdestruct.subtitle}>
                          <Timer className="size-3" />
                          {formatDate(m.expiresAt, lang, { hour: "2-digit", minute: "2-digit" })}
                        </span>
                      ) : null}
                      <span className={cn("mt-0.5 flex items-center justify-end gap-1 text-[10.5px] leading-4", mine ? "opacity-60" : "text-faint")}>
                        <time dateTime={m.createdAt}>{hydrated ? formatDate(m.createdAt, lang, { hour: "2-digit", minute: "2-digit", hour12: lang !== "fa" }) : ""}</time>
                        {/* v2.6.2 — Telegram-style delivery meta: pulsing clock
                           while the server round-trip is in flight, a single
                           check once the message is accepted. */}
                        {mine ? (
                          m.pending ? (
                            <span title={t.chat.sendingHint} aria-label={t.chat.sendingHint}>
                              <Clock className="size-3 animate-pulse" />
                            </span>
                          ) : peerReadAt && peerReadAt >= new Date(m.createdAt).getTime() ? (
                            <span title={t.chat.readHint} aria-label={t.chat.readHint} className="read-ticks">
                              <CheckCheck className="size-3.5" />
                            </span>
                          ) : (
                            <span title={t.chat.sentHint} aria-label={t.chat.sentHint}>
                              <Check className="size-3" />
                            </span>
                          )
                        ) : null}
                      </span>
                    </div>
                    <div
                      className={cn(
                        "z-10 items-center gap-0.5 rounded-xl border border-line bg-surface p-1 shadow-card",
                        active ? "mt-1.5 flex md:flex" : "hidden md:group-hover:flex",
                        "md:absolute md:top-1/2 md:mt-0 md:-translate-y-1/2",
                        mine ? "md:end-full md:me-2" : "md:start-full md:ms-2",
                      )}
                    >
                      <ToolButton label={t.chat.reply} onClick={() => startReply(m)}>
                        <Reply className="size-4 rtl:-scale-x-100" />
                      </ToolButton>
                      <ToolButton label={t.chat.copy} onClick={() => copy(m)}>
                        {copiedId === m.id ? <Check className="size-4 text-mint-ink" /> : <Copy className="size-4" />}
                      </ToolButton>
                      {m.canDelete ? (
                        <ToolButton label={t.chat.delete} onClick={() => remove(m)} danger>
                          <Trash2 className="size-4" />
                        </ToolButton>
                      ) : null}
                    </div>
                  </div>
                </div>
              );
            })}
            {someoneTyping ? (
              <div className="mt-3 flex justify-start gap-2" aria-live="polite">
                <div className="w-8 shrink-0" />
                <div className="typing-bubble flex items-center gap-2 rounded-2xl rounded-es-md border border-line bg-surface px-3 py-2 text-xs font-semibold text-muted shadow-soft">
                  <TypingDots />
                  {room.direct || typingNames.length === 0
                    ? t.chat.typingDm
                    : typingNames.length === 1
                      ? fmt(t.chat.typingOne, { name: typingNames[0] })
                      : fmt(t.chat.typingMany, { n: String(typingNames.length) })}
                </div>
              </div>
            ) : null}
          </div>
        </div>
        {unseen > 0 ? (
          <button
            type="button"
            onClick={() => {
              atBottomRef.current = true;
              scrollToBottom(true);
              setUnseen(0);
            }}
            className="pop-in absolute inset-x-0 bottom-4 mx-auto flex w-fit items-center gap-1.5 rounded-full border border-line bg-surface px-3.5 py-2 text-xs font-bold text-accent-ink shadow-float"
          >
            <ArrowDown className="size-3.5" />
            {t.chat.newMessages} · {formatNumber(unseen, lang)}
          </button>
        ) : null}
      </div>

      {/* Composer */}
      <div className="shrink-0 border-t border-line bg-surface/92 px-3 pb-[max(0.6rem,env(safe-area-inset-bottom))] pt-3 backdrop-blur sm:px-5">
        <div className="mx-auto max-w-3xl">
          {replyTo ? (
            <div className="pop-in mb-2 flex items-center gap-2.5 rounded-xl bg-accent-soft px-3 py-2 text-sm">
              <Reply className="size-4 shrink-0 text-accent-ink rtl:-scale-x-100" />
              <div className="min-w-0 flex-1">
                <p className="text-xs font-extrabold text-accent-ink">{fmt(t.chat.replyingTo, { name: replyTo.authorName })}</p>
                <p className="truncate text-xs text-muted" dir="auto">
                  {replyTo.body || replyTo.file?.name || (replyTo.gifId ? "GIF" : "")}
                </p>
              </div>
              <button type="button" onClick={() => setReplyTo(null)} className="btn btn-ghost btn-icon btn-sm" aria-label={t.chat.cancelReply}>
                <X className="size-4" />
              </button>
            </div>
          ) : null}
          {pendingFile ? (
            <div className="pop-in mb-2 flex items-center gap-2.5 rounded-xl bg-surface-3 px-3 py-2 text-sm">
              {pendingFile.type.startsWith("image/") ? (
                <PendingThumb file={pendingFile} />
              ) : (
                <FileTypeIcon mime={pendingFile.type} className="size-4 shrink-0 text-accent-ink" />
              )}
              <div className="min-w-0 flex-1">
                <p className="truncate text-xs font-bold text-ink" dir="auto">
                  {pendingFile.name.startsWith("voice-") ? t.chat.voiceReady : pendingFile.name}
                </p>
                <p className="text-[11px] text-muted">
                  {uploading
                    ? t.chat.uploading
                    : pendingFile.name.startsWith("voice-")
                      ? (() => {
                          const m = pendingFile.name.match(/^voice-(\d+)s/);
                          return m ? formatSecs(Number(m[1])) : t.chat.voiceReady;
                        })()
                      : formatSize(pendingFile.size)}
                </p>
              </div>
              <button
                type="button"
                onClick={() => {
                  setPendingFile(null);
                  if (fileInputRef.current) fileInputRef.current.value = "";
                }}
                className="btn btn-ghost btn-icon btn-sm"
                aria-label={t.common.cancel}
              >
                <X className="size-4" />
              </button>
            </div>
          ) : null}
          {room.e2eeEnabled && !e2eeUnlocked ? (
            <div className="pop-in mb-2 flex flex-wrap items-center gap-2 rounded-xl border border-accent/40 bg-accent-soft/60 px-3 py-2.5">
              <Unlock className="size-4 shrink-0 text-accent-ink" />
              <div className="min-w-0 flex-1">
                <p className="text-xs font-extrabold text-accent-ink">{t.e2ee.unlock}</p>
                <p className="text-[11px] leading-relaxed text-muted">{t.e2ee.unlockHint}</p>
              </div>
              <input
                type="password"
                className="input h-9 w-40"
                value={e2eePassword}
                onChange={(e) => setE2eePassword(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void unlockE2ee();
                  }
                }}
                placeholder={t.auth.password}
                dir="ltr"
                autoComplete="current-password"
              />
              <button type="button" className="btn btn-primary btn-sm h-9" onClick={() => void unlockE2ee()} disabled={e2eeBusy || !e2eePassword}>
                {e2eeBusy ? <span className="spinner" aria-hidden="true" /> : <Unlock className="size-3.5" />}
                {t.e2ee.unlock}
              </button>
              {e2eeError ? <span className="w-full text-[11px] font-semibold text-rose-ink">{errorText(t, e2eeError)}</span> : null}
            </div>
          ) : null}
          {composerLocked ? (
            <div className="notice notice-amber justify-center">
              <Lock className="mt-0.5 size-4 shrink-0" />
              {t.chat.lockedComposer}
            </div>
          ) : (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void send();
              }}
              data-tutorial="composer"
              className="pc-composer flex items-end gap-2 rounded-2xl border border-line-strong bg-surface p-1.5 ps-2.5 transition focus-within:border-accent focus-within:shadow-[0_0_0_4px_var(--ring)]"
            >
              <input
                ref={fileInputRef}
                type="file"
                hidden
                onChange={(e) => {
                  attachFile(e.target.files?.[0]);
                  e.target.value = ""; // picking the same file again must fire onChange
                }}
              />
              {/* ---- v1.8.0 mobile composer: ONE "+" button instead of the
                 emoji/attach/GIF/TTL row that crowded phones. Telegram-style
                 bottom sheet carries the extras; desktop keeps the old bar. ---- */}
              <div className={cn("relative shrink-0 md:hidden", voice.phase !== "idle" && "hidden")}>
                <button
                  type="button"
                  onClick={() => setSheetOpen((v) => !v)}
                  className="btn btn-ghost btn-icon size-10 rounded-xl"
                  aria-label={t.chat.moreTools}
                  title={t.chat.moreTools}
                  aria-expanded={sheetOpen}
                >
                  <Plus className={cn("size-[22px] transition-transform", sheetOpen && "rotate-45")} />
                </button>
                {sheetOpen ? (
                  <>
                    <button type="button" className="fixed inset-0 z-30 cursor-default" onClick={() => setSheetOpen(false)} aria-hidden="true" tabIndex={-1} />
                    <div className="pop-in absolute bottom-full mb-2 start-0 z-40 w-56 rounded-2xl border border-line bg-surface p-1.5 shadow-float">
                      <SheetItem
                        icon={<Smile className="size-[18px]" />}
                        label="Emoji"
                        onClick={() => {
                          setSheetOpen(false);
                          setEmojiOpen(true);
                        }}
                      />
                      {canSendMedia ? (
                        <SheetItem
                          icon={<Paperclip className="size-[18px]" />}
                          label={t.chat.attach}
                          onClick={() => {
                            setSheetOpen(false);
                            fileInputRef.current?.click();
                          }}
                        />
                      ) : null}
                      {canSendMedia && me.role !== "guest" && !room.e2eeEnabled ? (
                        <SheetItem
                          icon={<ImagePlay className="size-[18px]" />}
                          label="GIF"
                          onClick={() => {
                            setSheetOpen(false);
                            setGifOpen(true);
                          }}
                        />
                      ) : null}
                      <div className="my-1 border-t border-line" />
                      <label className="flex w-full cursor-pointer items-center gap-2.5 rounded-xl px-3 py-2 text-sm font-semibold text-ink transition hover:bg-surface-3">
                        <Timer className="size-[18px] text-muted" />
                        <span className="flex-1 text-start">{t.selfdestruct.title}</span>
                        <select
                          value={ttlChoice}
                          onChange={(e) => setTtlChoice(e.target.value)}
                          className="h-8 cursor-pointer rounded-lg border border-line bg-surface-2 px-1.5 text-[11px] font-semibold text-muted outline-none"
                          aria-label={t.selfdestruct.title}
                        >
                          <option value="default">{room.defaultTtl ? (room.defaultTtl === 3600 ? t.selfdestruct.oneHour : room.defaultTtl === 86400 ? t.selfdestruct.oneDay : t.selfdestruct.oneWeek) : t.selfdestruct.off}</option>
                          {/* v2.5.0 (B-17): "Off" is a real choice only when the
                              room has a default — else it duplicates option 1. */}
                          {room.defaultTtl ? <option value="off">{t.selfdestruct.off}</option> : null}
                          <option value="3600">{t.selfdestruct.oneHour}</option>
                          <option value="86400">{t.selfdestruct.oneDay}</option>
                          <option value="604800">{t.selfdestruct.oneWeek}</option>
                        </select>
                      </label>
                    </div>
                  </>
                ) : null}
              </div>
              {/* Emoji — desktop trigger (mobile uses the "+" sheet). The
                  single controlled picker instance renders further down. */}
              {voice.phase === "idle" ? (
              <>
              <button
                type="button"
                onClick={() => setEmojiOpen((v) => !v)}
                disabled={composerLocked || sending}
                className="btn btn-ghost btn-icon size-10 shrink-0 rounded-xl hidden md:inline-flex"
                aria-label="Emoji"
                title="Emoji"
              >
                <Smile className="size-[18px]" />
              </button>
              {canSendMedia ? (
                <button
                  type="button"
                  onClick={() => fileInputRef.current?.click()}
                  disabled={composerLocked || sending}
                  className="btn btn-ghost btn-icon size-10 shrink-0 rounded-xl hidden md:inline-flex"
                  aria-label={t.chat.attach}
                  title={t.chat.attach}
                >
                  <Paperclip className="size-[18px]" />
                </button>
              ) : null}
              </>
              ) : null}
              {/* GIFs: authenticated members of non-E2EE rooms only (API-side rule mirrored here). */}
              {canSendMedia && me.role !== "guest" && !room.e2eeEnabled && voice.phase === "idle" ? (
                <button
                  type="button"
                  onClick={() => setGifOpen((v) => !v)}
                  disabled={sending}
                  className="btn btn-ghost btn-icon size-10 shrink-0 rounded-xl hidden md:inline-flex"
                  aria-label="GIF"
                  title="GIF"
                >
                  <ImagePlay className="size-[18px]" />
                </button>
              ) : null}
              {/* The single controlled pickers — opened by the desktop
                  triggers above or the mobile "+" sheet below. No trigger of
                  their own; they float above the composer. */}
              <EmojiPicker onPick={insertEmoji} open={emojiOpen} onOpenChange={setEmojiOpen} />
              {canSendMedia && me.role !== "guest" && !room.e2eeEnabled ? (
                <GifPicker onPick={(gifId) => void sendGif(gifId)} disabled={sending} open={gifOpen} onOpenChange={setGifOpen} />
              ) : null}
              {voice.phase === "idle" ? (
              <select
                value={ttlChoice}
                onChange={(e) => setTtlChoice(e.target.value)}
                className="h-9 shrink-0 cursor-pointer rounded-lg border border-line bg-surface-2 px-1.5 text-[11px] font-semibold text-muted outline-none transition hover:border-line-strong hidden md:block"
                aria-label={t.selfdestruct.title}
                title={t.selfdestruct.title}
                data-tutorial="composer"
              >
                <option value="default">{room.defaultTtl ? (room.defaultTtl === 3600 ? t.selfdestruct.oneHour : room.defaultTtl === 86400 ? t.selfdestruct.oneDay : t.selfdestruct.oneWeek) : t.selfdestruct.off}</option>
                {/* v2.5.0 (B-17): same — no duplicate "Off" without a room default. */}
                {room.defaultTtl ? <option value="off">{t.selfdestruct.off}</option> : null}
                <option value="3600">{t.selfdestruct.oneHour}</option>
                <option value="86400">{t.selfdestruct.oneDay}</option>
                <option value="604800">{t.selfdestruct.oneWeek}</option>
              </select>
              ) : null}
              {voice.phase === "recording" || pillClosing ? (
                /* v2.4.1 — Animorio recording pill: overlays the composer, holds
                   discard/timer/live waveform; the mic button morphs to stop. */
                <RecordingPill
                  open
                  closing={pillClosing}
                  elapsed={pillClosing ? pillElapsed : voice.elapsed}
                  getLevel={voice.getLevel}
                  onDiscard={discardRecording}
                  onClosed={pillClosed}
                  reduced={reducedMotionPillRef.current}
                />
              ) : (
                <textarea
                  ref={inputRef}
                  onPaste={onPasteFiles}
                  rows={1}
                  dir="auto"
                  value={draft}
                  maxLength={maxLength}
                  onChange={(e) => {
                    setDraft(e.target.value);
                    signalTyping(e.target.value);
                    if (error) setError(null);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      void send();
                    }
                  }}
                  placeholder={t.chat.placeholder}
                  aria-label={t.chat.placeholder}
                  className="max-h-42 min-h-10 flex-1 resize-none bg-transparent py-2 text-[0.95rem] leading-6 text-ink outline-none placeholder:text-faint"
                />
              )}
              {voice.phase === "recording" || pillClosing ? (
                /* The same mic button becomes STOP (icon morph + spring); the
                   pill collapses on stop/discard and the clip rides send().
                   v2.4.4: ms-auto keeps it at the row's end — during recording
                   the textarea is unmounted and every desktop-only button is
                   hidden, so without it the button fell to the row start and
                   collided with the pill's discard bin. */
                <MicStopButton
                  recording={voice.phase === "recording"}
                  onStop={stopAndSend}
                  onStart={() => void voice.start()}
                  disabled={sending}
                  micLabel={t.chat.micRecord}
                  stopLabel={t.chat.stopRec}
                  className="relative z-20 ms-auto"
                  getLevel={voice.getLevel}
                />
              ) : (draft.trim() || pendingFile) ? (
                <button
                  type="submit"
                  disabled={sending}
                  className="btn btn-primary btn-icon size-10 shrink-0 rounded-xl"
                  aria-label={t.chat.send}
                  title={t.chat.send}
                >
                  {sending ? <span className="spinner" aria-hidden="true" /> : <SendIcon className="size-[19px] rtl:-scale-x-100" />}
                </button>
              ) : (
                <>
                  {/* v2.5.0 (B-25): BOTH buttons stay mounted when the input is
                     empty — the mic starts a voice message (it used to be the
                     only button, so testers read the swap as "send vanished")
                     and the send button sits disabled with an explaining
                     tooltip instead of unmounting from the DOM. */}
                  <MicStopButton
                    recording={false}
                    onStart={() => void voice.start()}
                    onStop={() => undefined}
                    disabled={composerLocked || sending}
                    micLabel={t.chat.micRecord}
                    stopLabel={t.chat.stopRec}
                  />
                  <button
                    type="submit"
                    disabled
                    aria-disabled="true"
                    className="btn btn-primary btn-icon size-10 shrink-0 rounded-xl opacity-45"
                    aria-label={t.chat.send}
                    title={t.chat.sendEmptyTitle}
                  >
                    <SendIcon className="size-[19px] rtl:-scale-x-100" />
                  </button>
                </>
              )}
            </form>
          )}
          <div className="mt-1.5 flex min-h-4 items-center justify-between gap-3 px-1 text-[11px] text-faint">
            <span className="hidden sm:inline">{composerLocked ? "" : t.chat.sendHint}</span>
            {voice.micError ? (
              voice.micError === "denied" ? (
                /* v2.4.2 — NotAllowedError also fires in Telegram/Instagram
                   WebViews and after a dismissed prompt; show the real
                   recovery steps instead of a dead-end message. */
                <MicDeniedGuide onRetry={() => void voice.start()} />
              ) : (
                <span className="font-semibold text-rose-ink">
                  {voice.micError === "busy"
                    ? t.chat.micBusy
                    : voice.micError === "empty"
                      ? t.chat.micEmpty
                      : t.chat.micUnsupported}
                  {voice.micDetail ? (
                    <span className="ms-1 font-mono text-[10px] text-faint" dir="ltr">
                      [{voice.micDetail}]
                    </span>
                  ) : null}
                </span>
              )
            ) : error ? (
              <span className="flex items-center gap-2">
                <span className="font-semibold text-rose-ink">{errorText(t, error)}</span>
                {retryable ? (
                  <button
                    type="button"
                    onClick={() => {
                      setRetryable(false);
                      setError(null);
                      void send();
                    }}
                    className="btn btn-soft btn-sm h-6 px-2 text-[11px]"
                  >
                    <RotateCcw className="size-3" />
                    {t.chat.retry}
                  </button>
                ) : null}
              </span>
            ) : remaining < 200 ? (
              <span>{fmt(t.chat.charsLeft, { n: formatNumber(remaining, lang) })}</span>
            ) : null}
          </div>
        </div>
      </div>

      {/* Access changed */}
      {lost ? (
        <div className="absolute inset-0 z-30 grid place-items-center bg-canvas/75 p-6 backdrop-blur-sm">
          <div className="card pop-in w-full max-w-sm p-7 text-center shadow-float">
            <span className="icon-tile mx-auto bg-amber-soft text-amber-ink">
              <ShieldAlert className="size-5" />
            </span>
            <h2 className="mt-4 text-lg font-extrabold text-ink">{t.chat.lostTitle}</h2>
            <p className="mt-2 text-sm text-muted">{lostText}</p>
            <button
              type="button"
              className="btn btn-primary mt-6"
              onClick={() => {
                setLost(null);
                setEpoch((e) => e + 1);
                refreshPage();
              }}
            >
              {t.chat.lostAction}
            </button>
          </div>
        </div>
      ) : null}

      {/* v2.5.0 (B-09): in-app image lightbox — Esc, backdrop click or X close. */}
      {zoomedFile ? (
        <div
          className="fixed inset-0 z-50 grid place-items-center bg-[#0b0d24]/85 p-6 backdrop-blur-sm"
          role="dialog"
          aria-modal="true"
          aria-label={zoomedFile.name}
          onClick={() => setZoomedFile(null)}
          onKeyDown={(e) => e.key === "Escape" && setZoomedFile(null)}
        >
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img
            src={`/api/files/${zoomedFile.id}`}
            alt={zoomedFile.name}
            className="max-h-[86dvh] max-w-full rounded-2xl object-contain shadow-float"
            onClick={(e) => e.stopPropagation()}
          />
          <button
            type="button"
            className="absolute end-4 top-4 grid size-10 place-items-center rounded-full bg-white/10 text-white transition hover:bg-white/20"
            aria-label={t.common.close}
            onClick={() => setZoomedFile(null)}
          >
            <X className="size-5" />
          </button>
        </div>
      ) : null}
    </div>
  );
}

function ToolButton({
  label,
  onClick,
  danger,
  children,
}: {
  label: string;
  onClick: () => void;
  danger?: boolean;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
      className={cn(
        "grid size-8 place-items-center rounded-lg text-muted transition",
        danger ? "hover:bg-rose-soft hover:text-rose-ink" : "hover:bg-surface-3 hover:text-ink",
      )}
    >
      {children}
    </button>
  );
}

/**
 * v2.4.4 — Telegram-style paper-plane send icon (the user's pick).
 * Telegram's plane is drawn as one filled path with a crisp folded wing;
 * filled geometry keeps it bold and legible at 18–20px, where a stroked
 * lucide-style plane reads thin. Mirrored in RTL via rtl:-scale-x-100.
 */
function SendIcon({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" className={className} aria-hidden="true" fill="currentColor">
      <path d="M3.4 20.4l17.4-7.5c.8-.4.8-1.5 0-1.9L3.4 3.6c-.7-.3-1.4.2-1.4 1L2 9.4c0 .5.4 1 .9 1l12.4 1.6c.2 0 .2.1 0 .2L2.9 13.7c-.5.1-.9.5-.9 1l.1 4.7c-.1.8.7 1.3 1.4 1z" />
    </svg>
  );
}

/** v1.8.0 — one row of the mobile composer's "+" sheet. */
function SheetItem({ icon, label, onClick }: { icon: ReactNode; label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex w-full items-center gap-2.5 rounded-xl px-3 py-2.5 text-sm font-semibold text-ink transition hover:bg-surface-3"
    >
      <span className="text-muted">{icon}</span>
      {label}
    </button>
  );
}

/**
 * §4.11 — faint personalized watermark over the conversation. Browsers cannot
 * block screenshots; a per-user watermark makes every leak traceable to its
 * owner (deterrence, not prevention).
 */
function TypingDots() {
  return (
    <span className="typing-dots" aria-hidden="true">
      <span />
      <span />
      <span />
    </span>
  );
}

function WatermarkOverlay({ username }: { username: string }) {
  const stamp = `${username} · ${new Date().toISOString().slice(0, 10)}`;
  return (
    <div aria-hidden="true" className="pointer-events-none absolute inset-0 z-10 select-none overflow-hidden">
      <div className="absolute inset-0 flex flex-col justify-between py-8" style={{ transform: "rotate(-18deg) scale(1.2)" }}>
        {Array.from({ length: 6 }).map((_, row) => (
          <div key={row} className="flex justify-around gap-10 whitespace-nowrap">
            {Array.from({ length: 3 }).map((_, col) => (
              <span key={col} className="text-[11px] font-bold tracking-wide text-ink/[0.055] dark:text-white/[0.05]">
                {stamp}
              </span>
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}

/** Inline media (sniffed-safe image/video/audio) or a download chip for anything else. */
function FileBubble({ m, expired, onExpired, onZoom }: { m: ChatMessage; expired: boolean; onExpired: () => void; onZoom?: () => void }) {
  const { t } = useI18n();
  const file = m.file!;
  const url = `/api/files/${file.id}`;
  // QA report F11: a media element's onError fires for an expired/missing
  // file AND for bytes the browser can't decode. Ask the server which one it
  // is (HEAD: 404/410 = gone) instead of always claiming "expired".
  const [unplayable, setUnplayable] = useState(false);
  const onMediaError = () => {
    void fetch(url, { method: "HEAD", cache: "no-store" })
      .then((res) => (res.status === 404 || res.status === 410 ? onExpired() : setUnplayable(true)))
      .catch(() => setUnplayable(true));
  };

  if (expired) {
    return (
      /* v2.5.0 (B-10): keep the file's name and size so the placeholder is
         identifiable, and state WHY it no longer opens. */
      <span
        className="mb-1 flex max-w-[min(320px,80vw)] items-center gap-2 rounded-xl border border-line bg-surface-3/70 px-3 py-2.5 text-xs font-semibold text-muted"
        title={t.chat.fileExpiredTitle}
      >
        <FileWarning className="size-4 shrink-0" />
        <span className="min-w-0 flex-1 leading-snug">
          <span className="block truncate font-bold text-ink-2" dir="auto">
            {file.name}
          </span>
          <span className="text-[11px] font-normal">
            {formatSize(file.size)} · {t.chat.fileExpired}
          </span>
        </span>
      </span>
    );
  }

  if (unplayable) {
    return (
      <a
        href={url}
        target="_blank"
        rel="noopener noreferrer nofollow"
        onClick={(e) => e.stopPropagation()}
        title={t.chat.fileUnplayableTitle}
        className="mb-1 flex max-w-[min(320px,80vw)] items-center gap-2.5 rounded-xl border border-line bg-surface-2 px-3 py-2.5 transition hover:border-accent/50"
      >
        <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-surface-3 text-amber-ink">
          <FileWarning className="size-4" />
        </span>
        <span className="min-w-0 flex-1 leading-snug">
          <span className="block truncate text-xs font-bold text-ink" dir="auto">
            {file.name}
          </span>
          <span className="text-[11px] text-muted">
            {formatSize(file.size)} · {t.chat.fileUnplayable}
          </span>
        </span>
        <Download className="size-4 shrink-0 text-muted" />
      </a>
    );
  }

  if (file.mime.startsWith("image/")) {
    return (
      /* v2.5.0 (B-09): in-app lightbox — click zooms the image inside the app
         (full-screen overlay, Esc/click to close) instead of navigating to the
         raw /api/files/<uuid> URL and losing the chat. */
      <button type="button" className="mb-1 block overflow-hidden rounded-xl" onClick={(e) => { e.stopPropagation(); onZoom?.(); }}>
        {/* eslint-disable-next-line @next/next/no-img-element */}
        <img
          src={url}
          alt={file.name}
          loading="lazy"
          onError={onMediaError}
          className="max-h-72 w-auto max-w-full cursor-zoom-in rounded-xl border border-line object-contain"
        />
      </button>
    );
  }

  // v2.3.0 — voice chips render before the video branch too: audio-only WebM
  // uploads were historically sniffed/stored as video/webm.
  if (/^voice-/.test(file.name) && (file.mime.startsWith("audio/") || file.mime === "video/webm" || file.mime === "video/mp4")) {
    return <VoicePlayer src={url} seed={m.id} mine={m.mine} />;
  }

  if (file.mime.startsWith("video/")) {
    return (
      <video
        src={url}
        controls
        preload="metadata"
        onError={onMediaError}
        className="mb-1 max-h-72 w-auto max-w-full rounded-xl border border-line"
      />
    );
  }

  if (file.mime.startsWith("audio/")) {
    // v2.3.0 — voice messages render as a Telegram-style chip; other audio
    // keeps the native player.
    if (/^voice-/.test(file.name)) return <VoicePlayer src={url} seed={m.id} mine={m.mine} />;
    return <audio src={url} controls preload="metadata" onError={onMediaError} className="mb-1 w-64 max-w-full" />;
  }

  return (
    <a
      href={url}
      target="_blank"
      rel="noopener noreferrer nofollow"
      onClick={(e) => e.stopPropagation()}
      className="mb-1 flex items-center gap-2.5 rounded-xl border border-line bg-surface-2 px-3 py-2.5 transition hover:border-accent/50"
    >
      <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-surface-3 text-accent-ink">
        <FileTypeIcon mime={file.mime} className="size-4" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-xs font-bold text-ink" dir="auto">
          {file.name}
        </span>
        <span className="text-[11px] text-muted">{formatSize(file.size)}</span>
      </span>
      <Download className="size-4 shrink-0 text-muted" />
    </a>
  );
}

function FileTypeIcon({ mime, className }: { mime: string; className?: string }) {
  if (mime.startsWith("image/")) return <ImageIcon className={className} />;
  if (mime.startsWith("video/")) return <Video className={className} />;
  if (mime.startsWith("audio/")) return <Music className={className} />;
  return <FileIcon className={className} />;
}

/** Small preview of an image waiting in the composer (object URL, revoked on change). */
function PendingThumb({ file }: { file: File }) {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    const u = URL.createObjectURL(file);
    setUrl(u);
    return () => URL.revokeObjectURL(u);
  }, [file]);
  return url ? (
    <img src={url} alt="" className="size-10 shrink-0 rounded-lg object-cover" />
  ) : (
    <span className="size-10 shrink-0 rounded-lg bg-surface-2" />
  );
}
