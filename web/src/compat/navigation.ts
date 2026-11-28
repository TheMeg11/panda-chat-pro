/**
 * Tiny client router with a `next/navigation`-compatible surface, so the
 * components ported from the Next.js build keep working unchanged
 * (`useRouter`, `usePathname`, `useSearchParams`).
 */
import { useSyncExternalStore } from "react";

type Loc = { pathname: string; search: string; key: number };
let loc: Loc = { pathname: location.pathname, search: location.search, key: 0 };
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

function sync() {
  loc = { pathname: location.pathname, search: location.search, key: loc.key + 1 };
  emit();
}
window.addEventListener("popstate", sync);

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

export function useLocation(): Loc {
  return useSyncExternalStore(subscribe, () => loc);
}

/** Navigation guards (e.g. unsaved composer) can veto by returning false. */
export function navigate(to: string, opts: { replace?: boolean; scroll?: boolean } = {}) {
  const url = new URL(to, location.href);
  if (url.origin !== location.origin) {
    location.href = url.href;
    return;
  }
  const next = url.pathname + url.search + url.hash;
  if (next === location.pathname + location.search + location.hash && !opts.replace) {
    refreshPage();
    return;
  }
  if (opts.replace) history.replaceState(null, "", next);
  else history.pushState(null, "", next);
  const samePath = url.pathname === loc.pathname;
  sync();
  if (url.hash) {
    // let the target page render, then honour the #anchor
    const id = decodeURIComponent(url.hash.slice(1));
    let tries = 0;
    const seek = () => {
      const el = document.getElementById(id);
      if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
      else if (tries++ < 20) setTimeout(seek, 100);
    };
    setTimeout(seek, 0);
  } else if (opts.scroll !== false && !samePath) window.scrollTo(0, 0);
}

/** Ask mounted pages to re-fetch their data (Next's router.refresh()). */
export function refreshPage() {
  window.dispatchEvent(new Event("pc:refresh"));
}

export function useRouter() {
  return {
    push: (to: string, opts?: { scroll?: boolean }) => navigate(to, opts),
    replace: (to: string, opts?: { scroll?: boolean }) => navigate(to, { ...opts, replace: true }),
    back: () => history.back(),
    forward: () => history.forward(),
    refresh: refreshPage,
    prefetch: (_to: string) => {},
  };
}

export function usePathname(): string {
  return useLocation().pathname;
}

export function useSearchParams(): URLSearchParams {
  const { search } = useLocation();
  return new URLSearchParams(search);
}

export function useParams<T extends Record<string, string>>(): T {
  return {} as T;
}

export function redirect(to: string): never {
  navigate(to, { replace: true });
  throw new Error("redirect");
}

export function notFound(): never {
  throw new Error("notFound");
}
