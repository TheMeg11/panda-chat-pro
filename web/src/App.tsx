import { lazy, Suspense, useEffect } from "react";
import { useLocation } from "next/navigation";
import { useMe } from "@/app-state";
import { PandaMark } from "@/components/brand";
import { I18nProvider } from "@/components/i18n-provider";
import { ServiceWorkerRegister } from "@/components/pwa";
import { ThemeSync } from "@/components/theme-sync";
import { ErrorBoundary, NotFoundPage, NotFoundPane, Redirect, Spinner } from "@/pages/common";
import { ForgotPage, LandingPage, LoginPage, RegisterPage } from "@/pages/public";

const AdminApp = lazy(() => import("@/pages/admin"));
// QA report F14 — the signed-in app (chat, settings) and the guest room are
// split out of the entry chunk, so the landing and auth pages ship only what
// they render. Each chunk is fetched once on first navigation.
const dashboardChunk = () => import("@/pages/dashboard");
const accountChunk = () => import("@/pages/account");
const DashboardLayout = lazy(() => dashboardChunk().then((m) => ({ default: m.DashboardLayout })));
const DashboardHome = lazy(() => dashboardChunk().then((m) => ({ default: m.DashboardHome })));
const RoomPage = lazy(() => dashboardChunk().then((m) => ({ default: m.RoomPage })));
const AboutSitePage = lazy(() => dashboardChunk().then((m) => ({ default: m.AboutSitePage })));
const ProfilePage = lazy(() => accountChunk().then((m) => ({ default: m.ProfilePage })));
const SettingsPage = lazy(() => accountChunk().then((m) => ({ default: m.SettingsPage })));
const GuestPage = lazy(() => import("@/pages/guest").then((m) => ({ default: m.GuestPage })));

/** First paint while /api/me loads (and the fallback for lazy chunks). */
export function BootSplash() {
  return (
    <div className="grid min-h-dvh place-items-center" aria-busy="true">
      <PandaMark size={64} className="float-slow opacity-90" />
    </div>
  );
}

function dashboardChild(rest: string[]) {
  if (rest.length === 0) return <DashboardHome />;
  if (rest[0] === "rooms" && rest.length === 2) return <RoomPage key={rest[1]} id={decodeURIComponent(rest[1])} />;
  if (rest.length === 1 && rest[0] === "settings") return <SettingsPage />;
  if (rest.length === 1 && rest[0] === "profile") return <ProfilePage />;
  if (rest.length === 1 && rest[0] === "about") return <AboutSitePage />;
  return <NotFoundPane />;
}

function Routes() {
  const me = useMe();
  const { pathname } = useLocation();
  const boot = window.__PC_BOOT;

  if (boot?.admin) {
    return (
      <Suspense fallback={<BootSplash />}>
        <AdminApp base={boot.admin.base} authed={boot.admin.authed} />
      </Suspense>
    );
  }

  const path = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const seg = path.split("/").filter(Boolean);

  if (path === "/") return <LandingPage />;
  if (path === "/login") return <LoginPage />;
  if (path === "/register") return <RegisterPage />;
  if (path === "/forgot-password" || path === "/forgot") return <ForgotPage />;
  if (seg[0] === "r" && seg.length === 2) {
    return (
      <Suspense fallback={<BootSplash />}>
        <GuestPage key={seg[1]} token={decodeURIComponent(seg[1])} />
      </Suspense>
    );
  }
  if (seg[0] === "dashboard") {
    if (!me.user) return <Redirect to="/login" />;
    return (
      <Suspense fallback={<BootSplash />}>
        <DashboardLayout>
          <ErrorBoundary resetKey={path}>
            <Suspense fallback={<Spinner />}>{dashboardChild(seg.slice(1))}</Suspense>
          </ErrorBoundary>
        </DashboardLayout>
      </Suspense>
    );
  }
  return <NotFoundPage />;
}

export function App() {
  const me = useMe();
  const { pathname } = useLocation();
  // the server's boot status only describes the FIRST document
  useEffect(() => {
    if (window.__PC_BOOT) window.__PC_BOOT.status = 200;
  }, [pathname]);
  return (
    <I18nProvider lang={me.lang}>
      <ErrorBoundary resetKey={pathname}>
        <Routes />
      </ErrorBoundary>
      <ThemeSync />
      <ServiceWorkerRegister />
    </I18nProvider>
  );
}
