import { useCallback, useEffect, useRef, useState } from "react";
import { getJSON, HttpError } from "@/lib/api";

export type Resource<T> = {
  data: T | null;
  error: HttpError | null;
  loading: boolean;
  reload: () => void;
};

/**
 * Fetches a JSON view and keeps it fresh: re-fetches on `pc:refresh`
 * (router.refresh() in the ported components), on `deps` change and when
 * `reload()` is called. Stale responses from an older request are dropped.
 */
export function useResource<T>(url: string | null, opts: { refreshOn?: string[] } = {}): Resource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<HttpError | null>(null);
  const [loading, setLoading] = useState(Boolean(url));
  const seq = useRef(0);
  const urlRef = useRef(url);
  urlRef.current = url;

  const load = useCallback(async (soft: boolean) => {
    const u = urlRef.current;
    if (!u) return;
    const my = ++seq.current;
    if (!soft) setLoading(true);
    try {
      const next = await getJSON<T>(u);
      if (my !== seq.current) return;
      setData(next);
      setError(null);
    } catch (e) {
      if (my !== seq.current) return;
      setError(e instanceof HttpError ? e : new HttpError(0, "network"));
    } finally {
      if (my === seq.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    setData(null);
    setError(null);
    void load(false);
  }, [url, load]);

  const events = (opts.refreshOn ?? []).join("|");
  useEffect(() => {
    const on = () => void load(true);
    const names = ["pc:refresh", ...events.split("|").filter(Boolean)];
    names.forEach((n) => window.addEventListener(n, on));
    return () => names.forEach((n) => window.removeEventListener(n, on));
  }, [load, events]);

  return { data, error, loading, reload: () => void load(true) };
}
