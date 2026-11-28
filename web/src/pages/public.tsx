import { DoorClosed, Megaphone } from "lucide-react";
import Link from "next/link";
import { useMe } from "@/app-state";
import { AuthShell } from "@/components/auth-shell";
import { ForgotPasswordForm, LoginForm, RegisterForm } from "@/components/auth-forms";
import { useI18n } from "@/components/i18n-provider";
import LandingShell from "@/components/landing-shell";
import { Redirect, useTitle } from "./common";

export function LandingPage() {
  const me = useMe();
  const { t, lang } = useI18n();
  useTitle(t.meta.title, { absolute: true });
  return (
    <>
      {me.settings.announcement ? (
        <div className="relative z-50 border-b border-line bg-accent-soft px-5 py-2.5 text-center text-sm font-semibold text-accent-ink">
          <Megaphone className="me-2 inline size-4 align-[-3px]" />
          {me.settings.announcement}
        </div>
      ) : null}
      <LandingShell user={me.user ? { name: me.user.username } : null} lang={lang} />
    </>
  );
}

export function LoginPage() {
  const me = useMe();
  const { t } = useI18n();
  useTitle(t.common.login);
  if (me.user) return <Redirect to="/dashboard" />;
  return (
    <AuthShell title={t.auth.loginTitle} subtitle={t.auth.loginSubtitle}>
      {me.settings.maintenanceMode ? <div className="notice notice-amber mb-6">{t.common.maintenanceText}</div> : null}
      <LoginForm />
    </AuthShell>
  );
}

export function RegisterPage() {
  const me = useMe();
  const { t } = useI18n();
  useTitle(t.common.signup);
  if (me.user) return <Redirect to="/dashboard" />;
  const s = me.settings;
  return (
    <AuthShell title={t.auth.registerTitle} subtitle={t.auth.registerSubtitle}>
      {s.registrationOpen && !s.maintenanceMode ? (
        <RegisterForm />
      ) : (
        <div className="card p-6 text-center">
          <span className="icon-tile mx-auto bg-amber-soft text-amber-ink">
            <DoorClosed className="size-5" />
          </span>
          <h2 className="mt-4 text-lg font-extrabold text-ink">{s.maintenanceMode ? t.common.maintenanceTitle : t.auth.closedTitle}</h2>
          <p className="mt-2 text-sm text-muted">{s.maintenanceMode ? t.common.maintenanceText : t.auth.closedText}</p>
          <Link href="/login" className="btn btn-secondary mt-6">
            {t.common.login}
          </Link>
        </div>
      )}
    </AuthShell>
  );
}

export function ForgotPage() {
  const { t } = useI18n();
  useTitle(t.auth.resetTitle);
  return (
    <AuthShell title={t.auth.resetTitle} subtitle={t.auth.resetSubtitle}>
      <ForgotPasswordForm />
    </AuthShell>
  );
}
