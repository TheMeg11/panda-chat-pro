import { Component, useEffect, type ErrorInfo, type ReactNode } from "react";
import Link from "next/link";
import { navigate } from "next/navigation";
import { PandaMark } from "@/components/brand";
import { useI18n } from "@/components/i18n-provider";

/** Sets document.title while mounted (Next's generateMetadata). */
export function useTitle(title: string | null | undefined, opts: { absolute?: boolean } = {}) {
  useEffect(() => {
    if (!title) return;
    document.title = opts.absolute ? title : `${title} · Panda Chat`;
  }, [title, opts.absolute]);
}

export function Redirect({ to }: { to: string }) {
  useEffect(() => {
    navigate(to, { replace: true });
  }, [to]);
  return null;
}

export function Spinner({ className = "" }: { className?: string }) {
  return (
    <div className={`grid place-items-center py-16 ${className}`} role="status" aria-live="polite">
      <span className="size-8 animate-spin rounded-full border-[3px] border-accent/25 border-t-accent" />
    </div>
  );
}

export function NotFoundPage() {
  const { t } = useI18n();
  useTitle(t.common.notFoundTitle);
  return (
    <main className="relative grid min-h-dvh place-items-center overflow-hidden px-6">
      <div className="hero-glow pointer-events-none absolute inset-0" aria-hidden="true" />
      <div className="relative text-center fade-up">
        <PandaMark size={72} className="mx-auto mb-6 float-slow" />
        <p className="text-sm font-extrabold tracking-[0.2em] text-accent-ink">404</p>
        <h1 className="mt-2 text-3xl font-extrabold text-ink">{t.common.notFoundTitle}</h1>
        <p className="mx-auto mt-3 max-w-sm text-muted">{t.common.notFoundText}</p>
        <Link href="/" className="btn btn-primary btn-lg mt-8">
          {t.common.backHome}
        </Link>
      </div>
    </main>
  );
}

/** In-pane 404 (inside the dashboard shell). */
export function NotFoundPane() {
  const { t } = useI18n();
  return (
    <div className="grid h-full place-items-center px-6 py-16">
      <div className="text-center">
        <PandaMark size={64} className="mx-auto float-slow" />
        <p className="mt-5 font-extrabold text-ink">{t.common.notFoundTitle}</p>
        <p className="mt-1.5 text-sm text-muted">{t.common.notFoundText}</p>
        <Link href="/dashboard" className="btn btn-secondary btn-sm mt-6">
          {t.common.backHome}
        </Link>
      </div>
    </div>
  );
}

const STALE_CHUNK_RE =
  /Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed|dynamically imported module/i;

function recoverOnce(): boolean {
  try {
    const key = "pc-chunk-recovery";
    const last = Number(sessionStorage.getItem(key) ?? 0);
    if (Date.now() - last < 20_000) return false;
    sessionStorage.setItem(key, String(Date.now()));
  } catch {
    /* private mode */
  }
  window.location.reload();
  return true;
}

type EBState = { error: Error | null };
/** Route error boundary — a stale chunk after a redeploy heals with one reload. */
export class ErrorBoundary extends Component<{ children: ReactNode; resetKey?: string }, EBState> {
  state: EBState = { error: null };
  static getDerivedStateFromError(error: Error): EBState {
    return { error };
  }
  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(error, info.componentStack);
    if (STALE_CHUNK_RE.test(`${error.message} ${error.stack ?? ""}`)) recoverOnce();
  }
  componentDidUpdate(prev: { resetKey?: string }) {
    if (prev.resetKey !== this.props.resetKey && this.state.error) this.setState({ error: null });
  }
  render() {
    if (!this.state.error) return this.props.children;
    return <ErrorScreen onRetry={() => this.setState({ error: null })} />;
  }
}

function ErrorScreen({ onRetry }: { onRetry: () => void }) {
  const fa = document.documentElement.lang === "fa";
  return (
    <main className="relative grid min-h-dvh place-items-center overflow-hidden px-6">
      <div className="hero-glow pointer-events-none absolute inset-0" aria-hidden="true" />
      <div className="relative text-center fade-up">
        <PandaMark size={72} className="mx-auto mb-6 float-slow" />
        <h1 className="mt-2 text-2xl font-extrabold text-ink">{fa ? "مشکلی پیش آمد" : "Something went wrong"}</h1>
        <p className="mx-auto mt-3 max-w-sm text-sm text-muted">
          {fa ? "دوباره تلاش کنید؛ اگر درست نشد لحظه‌ای بعد برگردید." : "Try again — if it keeps happening, come back in a moment."}
        </p>
        <div className="mt-8 flex items-center justify-center gap-2">
          <button type="button" onClick={onRetry} className="btn btn-primary btn-lg">
            {fa ? "تلاش مجدد" : "Try again"}
          </button>
          <Link href="/dashboard" className="btn btn-secondary btn-lg" onClick={onRetry}>
            {fa ? "چت‌ها" : "Chats"}
          </Link>
        </div>
      </div>
    </main>
  );
}
