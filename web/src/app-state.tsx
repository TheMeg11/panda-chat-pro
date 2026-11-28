import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { getJSON, setAppHooks } from "@/lib/api";
import type { Lang } from "@/lib/i18n";
import type { OnboardingState } from "@/lib/onboarding";
import { rt } from "@/lib/realtime";

export type MeUser = {
  id: string;
  username: string;
  displayName: string;
  bio: string | null;
  avatarVersion: number;
  createdAt: string;
  persistent: boolean;
  vip?: boolean;
};

export type Me = {
  lang: Lang;
  version: string;
  settings: { registrationOpen: boolean; maintenanceMode: boolean; announcement: string; maxMessageLength: number };
  features: { e2ee: boolean; tutorial: boolean; fileMaxMB?: number; voiceMaxMB?: number; mediaPolicy?: "all" | "vip"; canSendMedia?: boolean };
  user: MeUser | null;
  roomLimit?: number;
  onboarding?: OnboardingState | null;
  adminHost: boolean;
};

type Ctx = { me: Me; reload: () => Promise<void>; setLang: (l: Lang) => void; patchUser: (p: Partial<MeUser>) => void };
const AppCtx = createContext<Ctx | null>(null);

export function useApp(): Ctx {
  const c = useContext(AppCtx);
  if (!c) throw new Error("AppProvider missing");
  return c;
}
export function useMe(): Me {
  return useApp().me;
}
/** The signed-in user — only call below a route that guarantees one. */
export function useUser(): MeUser {
  const u = useApp().me.user;
  if (!u) throw new Error("not signed in");
  return u;
}

export function applyLang(lang: Lang) {
  const el = document.documentElement;
  el.lang = lang;
  el.dir = lang === "fa" ? "rtl" : "ltr";
}

export function AppProvider({ children, fallback }: { children: ReactNode; fallback: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const reload = useCallback(async () => {
    for (let attempt = 0; ; attempt++) {
      try {
        const next = await getJSON<Me>("/api/me");
        setMe(next);
        applyLang(next.lang);
        return;
      } catch {
        if (attempt >= 4) return;
        await new Promise((r) => setTimeout(r, 600 * (attempt + 1)));
      }
    }
  }, []);
  useEffect(() => {
    setAppHooks({ reloadMe: reload });
    void reload();
  }, [reload]);

  // live: settings changed (maintenance, announcement) or forced logout
  useEffect(
    () =>
      rt.on((h) => {
        if (h.t === "settings" || h.t === "logout") void reload();
      }),
    [reload],
  );
  // connect the socket only for signed-in users (guests connect from the invite page)
  const uid = me?.user?.id ?? null;
  useEffect(() => {
    if (uid) rt.start();
    else rt.stopIfIdle();
  }, [uid]);

  const value = useMemo<Ctx | null>(
    () =>
      me
        ? {
            me,
            reload,
            setLang: (lang) => {
              document.cookie = `pc_lang=${lang}; path=/; max-age=31536000; samesite=lax`;
              applyLang(lang);
              setMe((m) => (m ? { ...m, lang } : m));
            },
            patchUser: (p) => setMe((m) => (m && m.user ? { ...m, user: { ...m.user, ...p } } : m)),
          }
        : null,
    [me, reload],
  );
  if (!value) return <>{fallback}</>;
  return <AppCtx.Provider value={value}>{children}</AppCtx.Provider>;
}
