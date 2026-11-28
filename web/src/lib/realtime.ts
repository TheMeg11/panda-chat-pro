/**
 * WebSocket client for the realtime protocol (server/ws.go): new messages and
 * chat-list changes arrive WITH their data; anything else is a hint to pull.
 * One socket per tab, auto-reconnect with jittered backoff, re-subscribes after
 * every reconnect and emits {t:"reconnect"} so views re-pull anything missed.
 */
import type { ChatMessage } from "./chat";

export type Hint = {
  t: string;
  room?: string;
  member?: string;
  name?: string;
  on?: boolean;
  user?: string;
  online?: boolean;
  /** "msg": state version + previous newest id + the message itself (v3.1).
   *  "chats": the chat-list patch {id, at, uid, system, last}. */
  sv?: number;
  prev?: number;
  m?: ChatMessage & {
    at?: string;
    uid?: string;
    system?: boolean;
    last?: { author: string; body: string; fileName: string | null };
  };
  /** "chats": the viewer's own read marker advanced */
  read?: boolean;
  /** "read": when the member read the room */
  at?: string;
  /** "online": members online in the room */
  n?: number;
};

type Listener = (h: Hint) => void;

class Realtime {
  private ws: WebSocket | null = null;
  private listeners = new Set<Listener>();
  private statusListeners = new Set<() => void>();
  private sub: { room?: string; token?: string } | null = null;
  private wanted = false;
  private retry = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private everOpened = false;
  status: "idle" | "connecting" | "open" | "closed" = "idle";

  constructor() {
    if (typeof window === "undefined") return;
    window.addEventListener("online", () => this.kick());
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") this.kick();
    });
  }

  private setStatus(s: Realtime["status"]) {
    this.status = s;
    this.statusListeners.forEach((l) => l());
  }

  onStatus(l: () => void) {
    this.statusListeners.add(l);
    return () => {
      this.statusListeners.delete(l);
    };
  }

  on(l: Listener) {
    this.listeners.add(l);
    return () => {
      this.listeners.delete(l);
    };
  }

  private emit(h: Hint) {
    this.listeners.forEach((l) => {
      try {
        l(h);
      } catch (e) {
        console.error(e);
      }
    });
  }

  start() {
    this.wanted = true;
    if (!this.ws) this.connect();
  }

  /** Drop the socket when nothing needs it (signed out, no guest room open). */
  stopIfIdle() {
    if (this.sub) return;
    this.wanted = false;
    if (this.timer) clearTimeout(this.timer);
    this.ws?.close();
    this.ws = null;
    this.setStatus("idle");
  }

  /** Reconnect immediately (network back / tab visible again). */
  kick() {
    if (!this.wanted) return;
    if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
      this.send({ t: "ping" });
      return;
    }
    if (this.timer) clearTimeout(this.timer);
    this.retry = 0;
    this.connect();
  }

  private connect() {
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    let ws: WebSocket;
    try {
      ws = new WebSocket(`${proto}//${location.host}/ws`);
    } catch {
      this.schedule();
      return;
    }
    this.ws = ws;
    this.setStatus("connecting");
    ws.onopen = () => {
      this.retry = 0;
      this.setStatus("open");
      if (this.sub) this.send({ t: "sub", ...this.sub });
      if (this.everOpened) this.emit({ t: "reconnect" });
      this.everOpened = true;
    };
    ws.onmessage = (ev) => {
      let h: Hint;
      try {
        h = JSON.parse(String(ev.data)) as Hint;
      } catch {
        return;
      }
      this.emit(h);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.setStatus("closed");
      if (this.wanted) this.schedule();
    };
    ws.onerror = () => ws.close();
  }

  private schedule() {
    const base = Math.min(15_000, 800 * 2 ** this.retry);
    this.retry = Math.min(this.retry + 1, 6);
    this.timer = setTimeout(() => this.connect(), base / 2 + Math.random() * base / 2);
  }

  send(v: unknown) {
    const ws = this.ws;
    if (ws && ws.readyState === 1 /* OPEN */) ws.send(JSON.stringify(v));
  }

  subscribe(target: { room?: string; token?: string }) {
    this.sub = target;
    this.start();
    this.send({ t: "sub", ...target });
    return () => {
      if (this.sub === target) {
        this.sub = null;
        this.send({ t: "unsub" });
      }
    };
  }

  typing(on: boolean) {
    this.send({ t: "typing", on });
  }
}

export const rt = new Realtime();
