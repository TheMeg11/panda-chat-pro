import Link from "next/link";
import { KeyRound, Laptop, LogOut, Smartphone, TriangleAlert, UserRound, X } from "lucide-react";
import { changePasswordAction, deleteAccountAction, revokeSessionAction, signOutOthersAction, updateProfileAction } from "@/app/actions/account";
import { logoutAction } from "@/app/actions/auth";
import { useUser, type MeUser } from "@/app-state";
import { Avatar } from "@/components/brand";
import { AvatarForm } from "@/components/dashboard/avatar-form";
import { NotificationsCard } from "@/components/dashboard/notifications-card";
import { ThemeCard } from "@/components/dashboard/theme-card";
import { useI18n } from "@/components/i18n-provider";
import { InstallAppCard } from "@/components/pwa";
import { SecurityCard } from "@/components/security/security-card";
import { TwoFactorCard } from "@/components/security/twofactor-card";
import { ReplayTutorialButton } from "@/components/tutorial/tutorial-gate";
import { ActionForm, LocalTime, PasswordInput, SubmitButton } from "@/components/ui";
import { formatNumber } from "@/lib/i18n";
import { avatarSrc } from "@/lib/rooms";
import { useResource } from "@/lib/use-resource";
import { fmt } from "@/lib/utils";
import { useTitle } from "./common";

type SessionRow = { id: string; persistent: boolean; createdAt: string; lastSeenAt: string; userAgent: string; ip: string; current: boolean };
type AccountData = { sessions: SessionRow[]; twofa: boolean; vault: { hasPin: boolean; panicMode: boolean } };

function describeAgent(ua: string | null) {
  if (!ua) return { label: "Unknown device", mobile: false };
  const browser = /Edg\//.test(ua)
    ? "Edge"
    : /OPR\//.test(ua)
      ? "Opera"
      : /Firefox\//.test(ua)
        ? "Firefox"
        : /Chrome\//.test(ua)
          ? "Chrome"
          : /Safari\//.test(ua)
            ? "Safari"
            : "Browser";
  const os = /iPhone|iPad/.test(ua)
    ? "iOS"
    : /Android/.test(ua)
      ? "Android"
      : /Mac OS X/.test(ua)
        ? "macOS"
        : /Windows/.test(ua)
          ? "Windows"
          : /Linux/.test(ua)
            ? "Linux"
            : "";
  return { label: os ? `${browser} · ${os}` : browser, mobile: /Mobile|Android|iPhone/.test(ua) };
}

/** Avatar + display name + bio editor (shared by Settings and Profile). */
function ProfileEditor({ user }: { user: MeUser }) {
  const { t } = useI18n();
  return (
    <>
      <div className="mt-4">
        <AvatarForm userId={user.id} displayName={user.displayName} avatarVersion={user.avatarVersion} />
      </div>
      {/* key: re-seed the uncontrolled inputs when the saved profile changes */}
      <ActionForm key={`${user.displayName}|${user.bio ?? ""}`} action={updateProfileAction} className="mt-4 space-y-3">
        <div>
          <label className="label" htmlFor="displayName">
            {t.auth.displayName}
          </label>
          <input id="displayName" name="displayName" className="input" defaultValue={user.displayName} required maxLength={40} dir="auto" />
        </div>
        <div>
          <label className="label" htmlFor="bio">
            {t.account.bio}
          </label>
          <textarea id="bio" name="bio" className="input" defaultValue={user.bio ?? ""} maxLength={280} rows={3} dir="auto" />
          <p className="mt-1 text-xs text-faint">{t.account.bioHint}</p>
        </div>
        <SubmitButton className="btn btn-primary btn-sm">{t.common.save}</SubmitButton>
      </ActionForm>
    </>
  );
}

export function SettingsPage() {
  const user = useUser();
  const { t, lang } = useI18n();
  useTitle(t.account.title);
  const account = useResource<AccountData>("/api/account");
  const list = account.data?.sessions ?? [];
  const [sinceBefore, sinceAfter = ""] = t.account.memberSince.split("{date}");

  const anchors = [
    { href: "#theme", label: t.common.theme },
    { href: "#account", label: t.common.account },
    { href: "#notifications", label: t.common.notifications },
    { href: "#security", label: t.common.security },
  ];

  return (
    <div className="mx-auto max-w-3xl px-4 py-8 pb-24 sm:px-6 sm:py-10 md:pb-10">
      <div className="fade-up">
        <h1 className="text-3xl font-extrabold text-ink">{t.account.title}</h1>
        <p className="mt-2 text-muted">{t.account.subtitle}</p>
      </div>

      <nav aria-label={t.common.account} className="sticky top-0 z-10 -mx-1 mb-4 flex flex-wrap gap-1.5 border-b border-line bg-canvas/95 py-2 backdrop-blur">
        {anchors.map((a) => (
          <a
            key={a.href}
            href={a.href}
            onClick={(e) => {
              e.preventDefault();
              document.getElementById(a.href.slice(1))?.scrollIntoView({ behavior: "smooth", block: "start" });
            }}
            className="rounded-full border border-line bg-surface-2 px-3 py-1.5 text-xs font-bold text-ink-2 transition hover:border-line-strong hover:text-ink"
          >
            {a.label}
          </a>
        ))}
      </nav>

      <div className="space-y-5">
        <ThemeCard />

        <section id="account" className="scroll-mt-28 space-y-5">
          <div className="card p-5 sm:p-6">
            <div className="flex items-center gap-4">
              <Avatar name={user.displayName} size={56} src={avatarSrc(user.id, user.avatarVersion)} />
              <div className="min-w-0">
                <p className="truncate text-lg font-extrabold text-ink">{user.displayName}</p>
                <p className="text-sm text-muted" dir="ltr">
                  @{user.username}
                </p>
                <p className="mt-0.5 text-xs text-faint">
                  {sinceBefore}
                  <LocalTime iso={user.createdAt} mode="date" />
                  {sinceAfter}
                </p>
              </div>
            </div>
            <div className="mt-6 border-t border-line pt-5">
              <h2 className="flex items-center gap-2 font-extrabold text-ink">
                <UserRound className="size-4 text-accent-ink" />
                {t.account.profile}
              </h2>
              <p className="mt-1 text-sm text-muted">{t.account.profileText}</p>
              <ProfileEditor user={user} />
            </div>
          </div>

          <div className="card flex flex-wrap items-center justify-between gap-3 p-5 sm:p-6">
            <div>
              <p className="text-sm font-bold text-ink">{t.tutorial.restart}</p>
              <p className="mt-0.5 text-xs leading-relaxed text-muted">{t.tutorial.restartHint}</p>
            </div>
            <ReplayTutorialButton />
          </div>

          <section className="card border-rose/70 p-5 sm:p-6">
            <h2 className="flex items-center gap-2 font-extrabold text-rose-ink">
              <TriangleAlert className="size-4" />
              {t.account.dangerTitle}
            </h2>
            <p className="mt-1 text-sm text-muted">{t.account.dangerText}</p>
            <ActionForm action={deleteAccountAction} confirm={t.account.deleteConfirm} className="mt-4 flex flex-col gap-3 sm:flex-row sm:items-end">
              <div className="sm:flex-1">
                <label className="label" htmlFor="delete-password">
                  {t.account.confirmWithPassword}
                </label>
                <PasswordInput id="delete-password" name="password" autoComplete="current-password" />
              </div>
              <SubmitButton className="btn btn-danger h-11">{t.account.deleteAccount}</SubmitButton>
            </ActionForm>
          </section>
        </section>

        <section id="notifications" className="scroll-mt-28">
          <NotificationsCard />
        </section>

        <section id="security" className="scroll-mt-28 space-y-5">
          <section className="card p-5 sm:p-6">
            <h2 className="flex items-center gap-2 font-extrabold text-ink">
              <KeyRound className="size-4 text-accent-ink" />
              {t.account.passwordTitle}
            </h2>
            <ActionForm action={changePasswordAction} resetOnSuccess className="mt-4 space-y-4">
              <div>
                <label className="label" htmlFor="current">
                  {t.account.currentPassword}
                </label>
                <PasswordInput name="current" autoComplete="current-password" />
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div>
                  <label className="label" htmlFor="password">
                    {t.account.newPassword}
                  </label>
                  <PasswordInput name="password" autoComplete="new-password" minLength={8} />
                </div>
                <div>
                  <label className="label" htmlFor="confirm">
                    {t.account.confirmPassword}
                  </label>
                  <PasswordInput name="confirm" autoComplete="new-password" minLength={8} />
                </div>
              </div>
              <SubmitButton className="btn btn-primary btn-sm">{t.account.changePassword}</SubmitButton>
            </ActionForm>
          </section>

          <section className="card p-5 sm:p-6">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h2 className="flex items-center gap-2 font-extrabold text-ink">
                  <Laptop className="size-4 text-accent-ink" />
                  {t.account.sessionsTitle}
                </h2>
                <p className="mt-1 text-sm text-muted">{fmt(t.account.sessionsText, { n: formatNumber(list.length, lang) })}</p>
              </div>
              {list.length > 1 ? (
                <ActionForm action={signOutOthersAction} showMessage={false}>
                  <SubmitButton className="btn btn-secondary btn-sm">
                    <LogOut className="size-4 rtl:-scale-x-100" />
                    {t.account.signOutOthers}
                  </SubmitButton>
                </ActionForm>
              ) : null}
            </div>
            <ul className="mt-4 divide-y divide-line rounded-2xl border border-line">
              {account.loading && !account.data ? <li className="px-4 py-6 text-center text-sm text-muted">…</li> : null}
              {list.map((s) => {
                const agent = describeAgent(s.userAgent || null);
                const Icon = agent.mobile ? Smartphone : Laptop;
                return (
                  <li key={s.id} className="flex items-center gap-3 px-4 py-3">
                    <span className="grid size-9 shrink-0 place-items-center rounded-xl bg-surface-3 text-muted">
                      <Icon className="size-4" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-sm font-bold text-ink" dir="ltr">
                        {agent.label}
                      </p>
                      <p className="text-xs text-muted">
                        <LocalTime iso={s.lastSeenAt} mode="relative" />
                        {s.ip ? (
                          <span dir="ltr">
                            {" · "}
                            {s.ip}
                          </span>
                        ) : null}
                      </p>
                    </div>
                    <div className="flex flex-col items-end gap-1">
                      {s.current ? <span className="badge badge-mint">{t.account.thisDevice}</span> : null}
                      <span className="badge badge-neutral">{s.persistent ? t.account.remembered : t.account.untilRefresh}</span>
                      {!s.current ? (
                        <ActionForm action={revokeSessionAction} showMessage={false}>
                          <input type="hidden" name="sessionId" value={s.id} />
                          <SubmitButton className="btn btn-ghost btn-sm" title={t.security.revokeSession}>
                            <X className="size-3.5" />
                            {t.security.revokeSession}
                          </SubmitButton>
                        </ActionForm>
                      ) : null}
                    </div>
                  </li>
                );
              })}
            </ul>
            <p className="mt-3 text-xs leading-relaxed text-faint">{t.account.sessionsNote}</p>
          </section>

          {account.data ? <TwoFactorCard key={String(account.data.twofa)} enabled={account.data.twofa} /> : null}

          <SecurityCard />
        </section>

        <InstallAppCard />

        <section className="card flex flex-wrap items-center justify-between gap-3 p-5 sm:p-6">
          <div className="min-w-0">
            <p className="text-sm font-bold text-ink">{t.account.aboutShortcut}</p>
            <p className="mt-0.5 text-xs leading-relaxed text-muted">{t.account.aboutShortcutHint}</p>
          </div>
          <Link href="/dashboard/about" className="btn btn-soft btn-sm shrink-0">
            {t.account.aboutShortcut}
          </Link>
        </section>
      </div>
    </div>
  );
}

export function ProfilePage() {
  const user = useUser();
  const { t } = useI18n();
  useTitle(t.common.profile);
  const [sinceBefore, sinceAfter = ""] = t.account.memberSince.split("{date}");

  return (
    <div className="mx-auto max-w-2xl px-4 py-8 pb-24 sm:px-6 sm:py-10 md:pb-10">
      <div className="fade-up">
        <h1 className="text-3xl font-extrabold text-ink">{t.common.profile}</h1>
        <p className="mt-2 text-muted">{t.account.profileText}</p>
      </div>

      <div className="mt-6 space-y-5">
        <div className="card overflow-hidden">
          <div className="h-24 bg-gradient-to-r from-[#4a2be8] to-[#7d66ff] md:h-28" aria-hidden="true" />
          <div className="px-5 pb-6">
            <div className="-mt-12 flex items-end gap-4">
              <div className="relative shrink-0">
                <Avatar name={user.displayName} size={96} src={avatarSrc(user.id, user.avatarVersion)} className="ring-4 ring-surface" />
              </div>
              <div className="min-w-0 pb-1">
                <p className="truncate text-xl font-extrabold text-ink" dir="auto">
                  {user.displayName}
                </p>
                <p className="text-sm text-muted" dir="ltr">
                  @{user.username}
                </p>
              </div>
            </div>
            {user.bio ? (
              <p className="mt-4 text-sm leading-relaxed text-ink-2" dir="auto">
                {user.bio}
              </p>
            ) : null}
            <p className="mt-3 text-xs text-faint">
              {sinceBefore}
              <LocalTime iso={user.createdAt} mode="date" />
              {sinceAfter}
            </p>
          </div>
        </div>

        <div className="card p-5 sm:p-6">
          <h2 className="flex items-center gap-2 font-extrabold text-ink">{t.account.profile}</h2>
          <ProfileEditor user={user} />
        </div>

        <form action={logoutAction} className="card flex items-center justify-between gap-3 p-5 sm:p-6">
          <div>
            <p className="text-sm font-bold text-ink">{t.common.logout}</p>
            <p className="mt-0.5 text-xs text-muted">{fmt(t.account.subtitle, {})}</p>
          </div>
          <SubmitButton className="btn btn-danger btn-sm">
            <LogOut className="size-4 rtl:-scale-x-100" />
            {t.common.logout}
          </SubmitButton>
        </form>
      </div>
    </div>
  );
}
