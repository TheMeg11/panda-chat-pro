import { navigate, refreshPage } from "@/compat/navigation";
import type { ActionState } from "./utils";

export type ActionResult = ActionState & { redirect?: string; reload?: boolean; refresh?: boolean };

type Hooks = { reloadMe: () => Promise<void> };
const hooks: Hooks = { reloadMe: async () => {} };
export function setAppHooks(h: Partial<Hooks>) {
  Object.assign(hooks, h);
}
export function reloadMe() {
  return hooks.reloadMe();
}

/**
 * POST /api/actions/<name>. Mirrors the old server actions' contract:
 * `{ok,error,message,data}` plus navigation hints the client applies.
 * `reload` re-reads the session (/api/me) instead of a hard reload — a hard
 * reload would end "don't remember me" sessions by design.
 */
export async function runAction(name: string, data?: FormData | Record<string, string>, opts: { navigate?: boolean; onResult?: (res: ActionResult) => void } = {}): Promise<ActionResult> {
  let body: FormData | URLSearchParams | undefined;
  if (data instanceof FormData) {
    const hasFile = Array.from(data.values()).some((v) => typeof v !== "string");
    if (hasFile) body = data;
    else {
      const p = new URLSearchParams();
      data.forEach((v, k) => p.append(k, String(v)));
      body = p;
    }
  } else if (data) {
    body = new URLSearchParams(data);
  }
  let res: ActionResult;
  try {
    const r = await fetch(`/api/actions/${name}`, { method: "POST", body, credentials: "same-origin" });
    if (r.status === 429) return { error: "rateLimited" };
    res = (await r.json()) as ActionResult;
  } catch {
    return { error: "network" };
  }
  opts.onResult?.(res); // runs before /api/me is re-read (route guards react to it)
  if (res.reload) await hooks.reloadMe();
  if (res.redirect && opts.navigate !== false) navigate(res.redirect);
  else if (res.refresh) refreshPage();
  return res;
}

/** Factory with the `(prevState, formData)` signature `useActionState` expects. */
export function act(name: string) {
  return (_prev: ActionState, formData?: FormData) => runAction(name, formData);
}

export class HttpError extends Error {
  constructor(public status: number, public code: string) {
    super(code);
  }
}

export async function getJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin", signal, headers: { accept: "application/json" } });
  if (!r.ok) {
    let code = "unknown";
    try {
      code = ((await r.json()) as { error?: string }).error ?? code;
    } catch {
      /* not json */
    }
    throw new HttpError(r.status, code);
  }
  return (await r.json()) as T;
}
