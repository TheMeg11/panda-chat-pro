import { useEffect, useState, type FormEvent } from "react";
import Link from "next/link";
import { navigate, useLocation } from "next/navigation";
import {
  Activity,
  Crown,
  Database,
  Download,
  FileArchive,
  Globe,
  History,
  KeyRound,
  LogOut,
  Megaphone,
  MessageCircle,
  MessagesSquare,
  RefreshCw,
  Search,
  ServerCog,
  Settings2,
  ShieldCheck,
  SlidersHorizontal,
  Trash2,
  TriangleAlert,
  Upload,
  Users,
  Wifi,
} from "lucide-react";
import { adminAction } from "@/app/actions/admin";
import { useMe } from "@/app-state";
import { EmptyRow, PageHeader, Section, StatCard, TableWrap } from "@/components/admin/parts";
import { AdminLogin, AdminShell } from "@/components/admin/shell";
import { Avatar } from "@/components/brand";
import { useI18n } from "@/components/i18n-provider";
import { ActionButton, ActionForm, CopyButton, LocalTime, PasswordInput, SubmitButton } from "@/components/ui";
import { getJSON } from "@/lib/api";
import { formatNumber } from "@/lib/i18n";
import { avatarSrc } from "@/lib/rooms";
import { useResource } from "@/lib/use-resource";
import { cn, fmt } from "@/lib/utils";
import { NotFoundPane, Spinner, useTitle } from "./common";

/* ------------------------------------------------------------------ */
/* wire types (server/admin.go)                                        */
/* ------------------------------------------------------------------ */
type AUser = {
  id: string;
  username: string;
  displayName: string;
  status: "active" | "suspended";
  maxRooms: number | null;
  createdAt: string;
  lastLoginAt: string | null;
  avatarVersion: number;
  bio: string | null;
  vip?: boolean;
  roomCount?: number;
};
type ARoom = {
  id: string;
  name: string;
  type: string;
  description: string;
  hasPassword: boolean;
  isLocked: boolean;
  isDisabled: boolean;
  createdAt: string;
  lastActivityAt: string;
  owner: string;
  ownerId: string;
  e2eeEnabled: boolean;
  members?: number;
  messages?: number;
  inviteUrl?: string;
};
type Audit = { id: number; actor: string; action: string; targetType: string; targetId: string; details: string; createdAt: string };

/* ------------------------------------------------------------------ */
/* root: login gate + router                                           */
/* ------------------------------------------------------------------ */
export default function AdminApp({ base, authed: initialAuthed }: { base: string; authed: boolean }) {
  const [authed, setAuthed] = useState(initialAuthed);
  const { pathname } = useLocation();
  useTitle("Super Admin", { absolute: true });

  // login / logout: re-probe the admin session
  useEffect(() => {
    const probe = () => {
      getJSON("/api/admin/backup")
        .then(() => setAuthed(true))
        .catch(() => setAuthed(false));
    };
    window.addEventListener("pc:admin-auth", probe);
    return () => window.removeEventListener("pc:admin-auth", probe);
  }, []);

  useEffect(() => {
    const meta = document.createElement("meta");
    meta.name = "robots";
    meta.content = "noindex, nofollow";
    document.head.appendChild(meta);
    return () => meta.remove();
  }, []);

  if (!authed) return <AdminLogin />;

  const rest = (base && pathname.startsWith(base) ? pathname.slice(base.length) : pathname).replace(/\/+$/, "");
  const seg = rest.split("/").filter(Boolean);
  let page;
  if (seg.length === 0) page = <Overview base={base} />;
  else if (seg[0] === "users" && seg.length === 1) page = <UsersPage base={base} />;
  else if (seg[0] === "users" && seg.length === 2) page = <UserDetail base={base} id={seg[1]} />;
  else if (seg[0] === "rooms" && seg.length === 1) page = <RoomsPage base={base} />;
  else if (seg[0] === "rooms" && seg.length === 2) page = <RoomDetail base={base} id={seg[1]} />;
  else if (seg[0] === "settings" && seg.length === 1) page = <PlatformPage />;
  else if (seg[0] === "system" && seg.length === 1) page = <SystemPage base={base} />;
  else if (seg[0] === "backup" && seg.length === 1) page = <BackupPage />;
  else page = <NotFoundPane />;

  return <AdminShell base={base}>{page}</AdminShell>;
}

/** Admin view loader: a 401 means the admin session ended → back to login. */
function useAdminView<T>(view: string, params: Record<string, string> = {}) {
  const qs = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString();
  const res = useResource<T>(`/api/admin/${view}${qs ? `?${qs}` : ""}`);
  useEffect(() => {
    if (res.error?.status === 401) window.dispatchEvent(new Event("pc:admin-auth"));
  }, [res.error]);
  return res;
}

function SearchForm({ action, initial, placeholder, extra }: { action: string; initial: string; placeholder: string; extra?: Record<string, string> }) {
  const { t } = useI18n();
  const [q, setQ] = useState(initial);
  useEffect(() => setQ(initial), [initial]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const sp = new URLSearchParams();
    if (q.trim()) sp.set("q", q.trim().slice(0, 64));
    for (const [k, v] of Object.entries(extra ?? {})) if (v) sp.set(k, v);
    const s = sp.toString();
    navigate(`${action}${s ? `?${s}` : ""}`);
  };
  return (
    <form onSubmit={submit} className="mb-5 flex gap-2">
      <div className="relative flex-1">
        <Search className="pointer-events-none absolute start-3.5 top-1/2 size-4 -translate-y-1/2 text-faint" />
        <input name="q" value={q} onChange={(e) => setQ(e.target.value)} className="input ps-10" placeholder={placeholder} />
      </div>
      <button type="submit" className="btn btn-secondary h-11">
        {t.common.search}
      </button>
    </form>
  );
}

function RoomFlags({ r }: { r: Pick<ARoom, "hasPassword" | "isLocked" | "isDisabled" | "type"> }) {
  const { t } = useI18n();
  return (
    <div className="flex flex-wrap gap-1">
      {r.hasPassword ? <span className="badge badge-accent">{t.admin.filterProtected}</span> : null}
      {r.isLocked ? <span className="badge badge-amber">{t.admin.filterLocked}</span> : null}
      {r.isDisabled ? <span className="badge badge-rose">{t.admin.filterDisabled}</span> : null}
      {r.type === "dm" ? <span className="badge badge-mint">{t.admin.dmBadge}</span> : null}
    </div>
  );
}

type AdminAlert = { kind: string; at: string; count?: number; limit?: number } | null;

/** Registration-surge alert raised by the sign-up breaker (signup_guard.go). */
function AlertBanner({ alert }: { alert?: AdminAlert }) {
  const { t, lang } = useI18n();
  if (!alert || alert.kind !== "registrationSurge") return null;
  return (
    <div role="alert" className="notice notice-rose mb-6 flex flex-wrap items-start gap-3">
      <TriangleAlert className="mt-0.5 size-4 shrink-0" />
      <div className="min-w-0 flex-1">
        <p className="font-bold">{t.admin.surgeTitle}</p>
        <p className="mt-0.5 text-xs leading-relaxed">
          {fmt(t.admin.surgeText, { n: formatNumber(alert.count ?? 0, lang), limit: formatNumber(alert.limit ?? 0, lang) })}{" "}
          <LocalTime iso={alert.at} mode="relative" />
        </p>
      </div>
      <ActionButton action={adminAction} fields={{ op: "alert.dismiss" }} className="btn btn-secondary btn-sm">
        {t.admin.surgeDismiss}
      </ActionButton>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* overview                                                             */
/* ------------------------------------------------------------------ */
type OverviewData = {
  users: { total: number; suspended: number };
  rooms: { total: number; disabled: number };
  messages: { total: number; day: number };
  sessions: number;
  online: number;
  connections: number;
  recentUsers: AUser[];
  recentRooms: ARoom[];
  audit: Audit[];
  alert?: AdminAlert;
  vipUsers?: number;
};

function Overview({ base }: { base: string }) {
  const { t, lang } = useI18n();
  const res = useAdminView<OverviewData>("overview");
  const d = res.data;
  if (!d) return <Spinner />;
  const n = (v: number) => formatNumber(v, lang);
  return (
    <>
      <PageHeader title={t.admin.overviewTitle} subtitle={t.admin.overviewSubtitle} />
      <AlertBanner alert={d.alert} />
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        <StatCard icon={Users} label={t.admin.statUsers} value={n(d.users.total)} hint={fmt(t.admin.statSuspended, { n: n(d.users.suspended) })} />
        <StatCard icon={MessagesSquare} label={t.admin.statRooms} value={n(d.rooms.total)} hint={fmt(t.admin.statDisabled, { n: n(d.rooms.disabled) })} tone="bg-lavender-soft text-accent-ink" />
        <StatCard icon={MessageCircle} label={t.admin.statMessages} value={n(d.messages.total)} hint={fmt(t.admin.statMessages24, { n: n(d.messages.day) })} tone="bg-mint-soft text-mint-ink" />
        <StatCard icon={Wifi} label={t.admin.statOnline} value={n(d.online)} hint={`${n(d.connections)} WebSocket`} tone="bg-mint-soft text-mint-ink" />
        <StatCard icon={Activity} label={t.admin.statSessions} value={n(d.sessions)} tone="bg-amber-soft text-amber-ink" />
        <StatCard icon={Crown} label={t.admin.statVip} value={n(d.vipUsers ?? 0)} tone="bg-amber-soft text-amber-ink" />
      </div>

      <div className="mt-6 grid gap-6 lg:grid-cols-2">
        <Section
          title={t.admin.newestUsers}
          icon={Users}
          actions={
            <Link href={`${base}/users`} className="btn btn-ghost btn-sm">
              {t.admin.viewAll}
            </Link>
          }
        >
          <ul className="divide-y divide-line">
            {d.recentUsers.length === 0 ? <li className="px-5 py-8 text-center text-sm text-muted">{t.admin.empty}</li> : null}
            {d.recentUsers.map((user) => (
              <li key={user.id}>
                <Link href={`${base}/users/${user.id}`} className="flex items-center gap-3 px-5 py-3 transition hover:bg-surface-2">
                  <Avatar name={user.displayName} size={34} src={avatarSrc(user.id, user.avatarVersion)} />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm font-bold text-ink">{user.displayName}</p>
                    <p className="text-xs text-muted" dir="ltr">
                      @{user.username}
                    </p>
                  </div>
                  <LocalTime iso={user.createdAt} mode="relative" className="text-xs text-faint" />
                </Link>
              </li>
            ))}
          </ul>
        </Section>
        <Section
          title={t.admin.activeRooms}
          icon={MessagesSquare}
          tone="bg-lavender-soft text-accent-ink"
          actions={
            <Link href={`${base}/rooms`} className="btn btn-ghost btn-sm">
              {t.admin.viewAll}
            </Link>
          }
        >
          <ul className="divide-y divide-line">
            {d.recentRooms.length === 0 ? <li className="px-5 py-8 text-center text-sm text-muted">{t.admin.empty}</li> : null}
            {d.recentRooms.map((room) => (
              <li key={room.id}>
                <Link href={`${base}/rooms/${room.id}`} className="flex items-center gap-3 px-5 py-3 transition hover:bg-surface-2">
                  <Avatar name={room.name} size={34} square />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm font-bold text-ink" dir="auto">
                      {room.name}
                    </p>
                    <p className="text-xs text-muted" dir="ltr">
                      @{room.owner}
                    </p>
                  </div>
                  <LocalTime iso={room.lastActivityAt} mode="relative" className="text-xs text-faint" />
                </Link>
              </li>
            ))}
          </ul>
        </Section>
      </div>

      <Section
        title={t.admin.recentActivity}
        icon={Activity}
        tone="bg-amber-soft text-amber-ink"
        className="mt-6"
        actions={
          <Link href={`${base}/system`} className="btn btn-ghost btn-sm">
            {t.admin.viewAll}
          </Link>
        }
      >
        <ul className="divide-y divide-line">
          {d.audit.length === 0 ? <li className="px-5 py-8 text-center text-sm text-muted">{t.admin.noAudit}</li> : null}
          {d.audit.map((a) => (
            <li key={a.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3 text-sm">
              <code className="rounded-md bg-surface-3 px-2 py-0.5 font-mono text-xs font-bold text-ink-2" dir="ltr">
                {a.action}
              </code>
              <span className="min-w-0 flex-1 truncate text-xs text-muted" dir="ltr">
                {[a.targetType, a.targetId, a.details].filter(Boolean).join(" · ")}
              </span>
              <LocalTime iso={a.createdAt} mode="relative" className="text-xs text-faint" />
            </li>
          ))}
        </ul>
      </Section>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* users                                                                */
/* ------------------------------------------------------------------ */
function UsersPage({ base }: { base: string }) {
  const { t, lang } = useI18n();
  const { search } = useLocation();
  const term = (new URLSearchParams(search).get("q") ?? "").trim().slice(0, 64);
  const res = useAdminView<{ users: AUser[] }>("users", { q: term });
  const list = res.data?.users;
  return (
    <>
      <PageHeader title={t.admin.usersTitle} subtitle={t.admin.usersSubtitle} />
      <SearchForm action={`${base}/users`} initial={term} placeholder={t.admin.searchUsers} />
      <div className="card overflow-hidden">
        <TableWrap>
          <table className="table">
            <thead>
              <tr>
                <th>{t.admin.colUser}</th>
                <th>{t.admin.colStatus}</th>
                <th>{t.admin.colRooms}</th>
                <th>{t.admin.colJoined}</th>
                <th>{t.admin.colLastLogin}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {!list ? (
                <tr>
                  <td colSpan={6}>
                    <Spinner className="py-8" />
                  </td>
                </tr>
              ) : null}
              {list && list.length === 0 ? <EmptyRow colSpan={6} text={t.admin.empty} /> : null}
              {list?.map((user) => (
                <tr key={user.id}>
                  <td>
                    <div className="flex items-center gap-3">
                      <Avatar name={user.displayName} size={34} src={avatarSrc(user.id, user.avatarVersion)} />
                      <div className="min-w-0">
                        <p className="flex max-w-52 items-center gap-1.5 truncate font-bold text-ink">
                          <span className="truncate">{user.displayName}</span>
                          {user.vip ? <span className="badge badge-amber">VIP</span> : null}
                        </p>
                        <p className="text-xs text-muted" dir="ltr">
                          @{user.username}
                        </p>
                      </div>
                    </div>
                  </td>
                  <td>
                    <span className={`badge ${user.status === "active" ? "badge-mint" : "badge-rose"}`}>
                      {user.status === "active" ? t.admin.statusActive : t.admin.statusSuspended}
                    </span>
                  </td>
                  <td className="font-bold text-ink-2">{formatNumber(user.roomCount ?? 0, lang)}</td>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={user.createdAt} mode="date" />
                  </td>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={user.lastLoginAt ?? undefined} mode="relative" />
                  </td>
                  <td className="text-end">
                    <Link href={`${base}/users/${user.id}`} className="btn btn-secondary btn-sm">
                      {t.admin.manage}
                    </Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      </div>
    </>
  );
}

type UserDetailData = { user: AUser; rooms: ARoom[]; sessions: number; twofa: boolean; online: boolean; defaultMaxRooms: number };

function UserDetail({ base, id }: { base: string; id: string }) {
  const { t, lang } = useI18n();
  const res = useAdminView<UserDetailData>("user", { id });
  const d = res.data;
  if (res.error?.status === 404) return <NotFoundPane />;
  if (!d) return <Spinner />;
  const { user } = d;
  return (
    <>
      <PageHeader
        back={{ href: `${base}/users`, label: t.admin.usersTitle }}
        title={
          <span className="flex items-center gap-3">
            <Avatar name={user.displayName} size={44} src={avatarSrc(user.id, user.avatarVersion)} online={d.online} />
            <span className="min-w-0">
              <span className="block truncate">{user.displayName}</span>
              <span className="block text-sm font-semibold text-muted" dir="ltr">
                @{user.username}
              </span>
            </span>
          </span>
        }
        actions={
          <div className="flex flex-wrap gap-1.5">
            {d.twofa ? <span className="badge badge-accent">2FA</span> : null}
            {user.vip ? <span className="badge badge-amber">VIP</span> : null}
            <span className={`badge ${user.status === "active" ? "badge-mint" : "badge-rose"}`}>
              {user.status === "active" ? t.admin.statusActive : t.admin.statusSuspended}
            </span>
          </div>
        }
      />

      <div className="grid gap-6 lg:grid-cols-2">
        <Section title={t.admin.userPermissions} icon={ShieldCheck}>
          <ActionForm key={`${user.status}|${user.maxRooms}|${user.vip ? 1 : 0}`} action={adminAction} className="space-y-4 p-5">
            <input type="hidden" name="op" value="user.update" />
            <input type="hidden" name="id" value={user.id} />
            <div>
              <label className="label" htmlFor="status">
                {t.admin.accountStatus}
              </label>
              <select id="status" name="status" className="input" defaultValue={user.status}>
                <option value="active">{t.admin.statusActive}</option>
                <option value="suspended">{t.admin.statusSuspended}</option>
              </select>
            </div>
            <div>
              <label className="label" htmlFor="maxRooms">
                {t.admin.roomLimit}
              </label>
              <input
                id="maxRooms"
                name="maxRooms"
                type="number"
                min={0}
                max={10000}
                className="input"
                defaultValue={user.maxRooms ?? ""}
                placeholder={String(d.defaultMaxRooms)}
              />
              <p className="hint">{fmt(t.admin.roomLimitHint, { n: formatNumber(d.defaultMaxRooms, lang) })}</p>
            </div>
            <label className="flex cursor-pointer items-center justify-between gap-6 rounded-xl border border-line bg-surface-2 p-3.5">
              <span>
                <span className="flex items-center gap-1.5 text-sm font-bold text-ink">
                  <Crown className="size-4 text-amber-ink" />
                  {t.admin.vipLabel}
                </span>
                <span className="mt-0.5 block text-xs leading-relaxed text-muted">{t.admin.vipHint}</span>
              </span>
              <input type="checkbox" name="vip" className="switch" defaultChecked={Boolean(user.vip)} />
            </label>
            <SubmitButton className="btn btn-primary btn-sm">{t.admin.savePermissions}</SubmitButton>
          </ActionForm>
        </Section>

        <div className="space-y-6">
          <Section title={t.admin.resetPassword} icon={KeyRound} tone="bg-lavender-soft text-accent-ink">
            <ActionForm action={adminAction} resetOnSuccess className="space-y-3 p-5">
              <input type="hidden" name="op" value="user.password" />
              <input type="hidden" name="id" value={user.id} />
              <p className="text-sm text-muted">{t.admin.resetPasswordHint}</p>
              <PasswordInput id="new-user-password" name="password" autoComplete="new-password" minLength={8} placeholder={t.admin.newPassword} />
              <SubmitButton className="btn btn-secondary btn-sm">{t.admin.resetPassword}</SubmitButton>
            </ActionForm>
          </Section>
          <Section title={t.admin.sessionsTitle} icon={LogOut} tone="bg-amber-soft text-amber-ink">
            <div className="flex flex-wrap items-center justify-between gap-3 p-5">
              <p className="text-sm text-muted">{fmt(t.admin.sessionsCount, { n: formatNumber(d.sessions, lang) })}</p>
              <div className="flex flex-wrap gap-2">
                <ActionButton action={adminAction} fields={{ op: "user.revoke", id: user.id }} className="btn btn-secondary btn-sm">
                  <LogOut className="size-4 rtl:-scale-x-100" />
                  {t.admin.revokeSessions}
                </ActionButton>
                <ActionButton action={adminAction} fields={{ op: "user.delete", id: user.id }} confirm={t.admin.deleteUserConfirm} className="btn btn-danger btn-sm">
                  <Trash2 className="size-4" />
                  {t.admin.deleteUser}
                </ActionButton>
              </div>
            </div>
          </Section>
        </div>
      </div>

      <Section title={t.admin.userRooms} icon={MessagesSquare} className="mt-6" tone="bg-sky-soft text-sky-ink">
        <TableWrap>
          <table className="table">
            <thead>
              <tr>
                <th>{t.admin.colRoom}</th>
                <th>{t.admin.colFlags}</th>
                <th>{t.common.owner}</th>
                <th>{t.admin.colActivity}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {d.rooms.length === 0 ? <EmptyRow colSpan={5} text={t.admin.empty} /> : null}
              {d.rooms.map((room) => (
                <tr key={room.id}>
                  <td className="max-w-64 truncate font-bold text-ink" dir="auto">
                    {room.name}
                  </td>
                  <td>
                    <RoomFlags r={room} />
                  </td>
                  <td className="text-muted" dir="ltr">
                    @{user.username}
                  </td>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={room.lastActivityAt} mode="relative" />
                  </td>
                  <td className="text-end">
                    <Link href={`${base}/rooms/${room.id}`} className="btn btn-secondary btn-sm">
                      {t.admin.manage}
                    </Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      </Section>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* rooms                                                                */
/* ------------------------------------------------------------------ */
function RoomsPage({ base }: { base: string }) {
  const { t, lang } = useI18n();
  const { search } = useLocation();
  const sp = new URLSearchParams(search);
  const term = (sp.get("q") ?? "").trim().slice(0, 64);
  const known = ["protected", "locked", "disabled"];
  const f = known.includes(sp.get("f") ?? "") ? (sp.get("f") as string) : "all";
  const res = useAdminView<{ rooms: ARoom[] }>("rooms", { q: term, f: f === "all" ? "" : f });
  const list = res.data?.rooms;
  const filters: Array<[string, string]> = [
    ["all", t.admin.filterAll],
    ["protected", t.admin.filterProtected],
    ["locked", t.admin.filterLocked],
    ["disabled", t.admin.filterDisabled],
  ];
  const filterHref = (key: string) => {
    const p = new URLSearchParams();
    if (term) p.set("q", term);
    if (key !== "all") p.set("f", key);
    const qs = p.toString();
    return `${base}/rooms${qs ? `?${qs}` : ""}`;
  };
  return (
    <>
      <PageHeader title={t.admin.roomsTitle} subtitle={t.admin.roomsSubtitle} />
      <SearchForm action={`${base}/rooms`} initial={term} placeholder={t.admin.searchRooms} extra={{ f: f === "all" ? "" : f }} />
      <div className="-mt-1 mb-5 flex flex-wrap gap-1.5">
        {filters.map(([key, label]) => (
          <Link key={key} href={filterHref(key)} className={cn("btn btn-sm", f === key ? "btn-soft" : "btn-ghost")}>
            {label}
          </Link>
        ))}
      </div>
      <div className="card overflow-hidden">
        <TableWrap>
          <table className="table">
            <thead>
              <tr>
                <th>{t.admin.colRoom}</th>
                <th>{t.admin.colOwner}</th>
                <th>{t.admin.colMembers}</th>
                <th>{t.admin.colMessages}</th>
                <th>{t.admin.colFlags}</th>
                <th>{t.admin.colActivity}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {!list ? (
                <tr>
                  <td colSpan={7}>
                    <Spinner className="py-8" />
                  </td>
                </tr>
              ) : null}
              {list && list.length === 0 ? <EmptyRow colSpan={7} text={t.admin.empty} /> : null}
              {list?.map((room) => (
                <tr key={room.id}>
                  <td>
                    <div className="flex items-center gap-3">
                      <Avatar name={room.name} size={34} square />
                      <span className="max-w-56 truncate font-bold text-ink" dir="auto">
                        {room.name}
                      </span>
                    </div>
                  </td>
                  <td>
                    <Link href={`${base}/users/${room.ownerId}`} className="font-semibold text-accent-ink hover:underline" dir="ltr">
                      @{room.owner}
                    </Link>
                  </td>
                  <td className="font-bold text-ink-2">{formatNumber(room.members ?? 0, lang)}</td>
                  <td className="font-bold text-ink-2">{formatNumber(room.messages ?? 0, lang)}</td>
                  <td>
                    <RoomFlags r={room} />
                  </td>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={room.lastActivityAt} mode="relative" />
                  </td>
                  <td className="text-end">
                    <Link href={`${base}/rooms/${room.id}`} className="btn btn-secondary btn-sm">
                      {t.admin.manage}
                    </Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      </div>
    </>
  );
}

type RoomDetailData = {
  room: ARoom;
  members: Array<{ id: string; nickname: string; role: string; status: string; lastSeenAt: string; userId: string | null }>;
  messages: Array<{ id: number; authorName: string; authorRole: string; body: string; encrypted: boolean; fileName: string | null; gifId: string | null; createdAt: string }>;
};

function RoomDetail({ base, id }: { base: string; id: string }) {
  const { t } = useI18n();
  const res = useAdminView<RoomDetailData>("room", { id });
  const d = res.data;
  if (res.error?.status === 404) return <NotFoundPane />;
  if (!d) return <Spinner />;
  const { room } = d;
  const isDm = room.type === "dm";
  return (
    <>
      <PageHeader
        back={{ href: `${base}/rooms`, label: t.admin.roomsTitle }}
        title={
          <span className="flex items-center gap-3">
            <Avatar name={room.name} size={44} square={!isDm} />
            <span className="min-w-0">
              <span className="block truncate" dir="auto">
                {room.name}
              </span>
              <Link href={`${base}/users/${room.ownerId}`} className="block text-sm font-semibold text-accent-ink hover:underline" dir="ltr">
                @{room.owner}
              </Link>
            </span>
          </span>
        }
        actions={<RoomFlags r={room} />}
      />

      <div className="grid gap-6 lg:grid-cols-2">
        <Section title={t.admin.roomSettings} icon={Settings2}>
          <ActionForm key={`${room.name}|${room.description}|${room.isLocked}|${room.isDisabled}`} action={adminAction} className="space-y-4 p-5">
            <input type="hidden" name="op" value="room.update" />
            <input type="hidden" name="id" value={room.id} />
            <div>
              <label className="label" htmlFor="name">
                {t.admin.roomName}
              </label>
              <input id="name" name="name" className="input" defaultValue={room.name} required maxLength={60} dir="auto" />
            </div>
            <div>
              <label className="label" htmlFor="description">
                {t.admin.roomDescription}
              </label>
              <textarea id="description" name="description" className="input" rows={2} maxLength={280} defaultValue={room.description} dir="auto" />
            </div>
            <label className="flex items-center justify-between gap-3 rounded-xl border border-line bg-surface-2 px-4 py-3">
              <span className="text-sm font-bold text-ink">{t.admin.roomLocked}</span>
              <input type="checkbox" name="isLocked" className="switch" defaultChecked={room.isLocked} />
            </label>
            <label className="flex items-center justify-between gap-3 rounded-xl border border-line bg-surface-2 px-4 py-3">
              <span className="text-sm font-bold text-ink">{t.admin.roomDisabled}</span>
              <input type="checkbox" name="isDisabled" className="switch" defaultChecked={room.isDisabled} />
            </label>
            <SubmitButton className="btn btn-primary btn-sm">{t.common.save}</SubmitButton>
          </ActionForm>
        </Section>

        {!isDm ? (
          <Section title={t.admin.roomAccess} icon={KeyRound} tone="bg-lavender-soft text-accent-ink">
            <div className="space-y-5 p-5">
              <div>
                <p className="label">{t.admin.inviteLink}</p>
                <div className="break-all rounded-xl border border-line bg-surface-2 p-3 font-mono text-xs text-ink-2" dir="ltr">
                  {room.inviteUrl}
                </div>
                <div className="mt-3 flex flex-wrap gap-2">
                  <CopyButton value={room.inviteUrl ?? ""} />
                  <ActionButton action={adminAction} fields={{ op: "room.rotate", id: room.id }} confirm={t.room.rotateConfirm} className="btn btn-soft btn-sm">
                    <RefreshCw className="size-4" />
                    {t.admin.rotateLink}
                  </ActionButton>
                </div>
              </div>
              <div className="border-t border-line pt-5">
                <p className="label flex items-center justify-between">
                  {t.admin.passwordProtected}
                  <span className={`badge ${room.hasPassword ? "badge-mint" : "badge-neutral"}`}>{room.hasPassword ? t.common.enabled : t.admin.noPassword}</span>
                </p>
                <ActionForm action={adminAction} resetOnSuccess className="mt-2 flex flex-col gap-2 sm:flex-row">
                  <input type="hidden" name="op" value="room.password" />
                  <input type="hidden" name="id" value={room.id} />
                  <div className="sm:flex-1">
                    <PasswordInput id="admin-room-password" name="password" autoComplete="new-password" minLength={4} placeholder={t.room.newPassword} />
                  </div>
                  <SubmitButton className="btn btn-secondary h-11">{t.admin.setPassword}</SubmitButton>
                </ActionForm>
                {room.hasPassword ? (
                  <div className="mt-3">
                    <ActionButton action={adminAction} fields={{ op: "room.removePassword", id: room.id }} confirm={t.room.removePasswordConfirm} className="btn btn-danger btn-sm">
                      {t.admin.removePassword}
                    </ActionButton>
                  </div>
                ) : null}
              </div>
            </div>
          </Section>
        ) : null}
      </div>

      <Section title={t.admin.roomMembers} icon={Users} tone="bg-mint-soft text-mint-ink" className="mt-6">
        <TableWrap>
          <table className="table">
            <thead>
              <tr>
                <th>{t.admin.colUser}</th>
                <th>{t.admin.colStatus}</th>
                <th>{t.admin.colActivity}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {d.members.length === 0 ? <EmptyRow colSpan={4} text={t.admin.empty} /> : null}
              {d.members.map((m) => (
                <tr key={m.id}>
                  <td>
                    <div className="flex items-center gap-2.5">
                      <Avatar name={m.nickname || "?"} size={30} />
                      <span className="font-bold text-ink" dir="auto">
                        {m.nickname}
                      </span>
                      {m.role === "owner" ? <span className="badge badge-accent">{t.common.owner}</span> : null}
                      <code className="font-mono text-xs text-faint" dir="ltr">
                        #{m.id.replace(/-/g, "").slice(0, 8)}
                      </code>
                    </div>
                  </td>
                  <td>
                    <span className={`badge ${m.status === "active" ? "badge-mint" : "badge-rose"}`}>{m.status === "active" ? t.admin.statusActive : t.room.removed}</span>
                  </td>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={m.lastSeenAt} mode="relative" />
                  </td>
                  <td className="text-end">
                    {m.role === "guest" ? (
                      <ActionButton
                        action={adminAction}
                        fields={{ op: m.status === "active" ? "member.ban" : "member.unban", id: m.id, roomId: room.id }}
                        className={`btn btn-sm ${m.status === "active" ? "btn-danger" : "btn-secondary"}`}
                      >
                        {m.status === "active" ? t.admin.ban : t.admin.unban}
                      </ActionButton>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      </Section>

      <Section
        title={t.admin.recentMessages}
        icon={MessageCircle}
        tone="bg-amber-soft text-amber-ink"
        className="mt-6"
        actions={
          <ActionButton action={adminAction} fields={{ op: "room.clear", id: room.id }} confirm={t.admin.clearConfirm} className="btn btn-danger btn-sm">
            {t.admin.clearMessages}
          </ActionButton>
        }
      >
        <ul className="divide-y divide-line">
          {d.messages.length === 0 ? <li className="px-5 py-8 text-center text-sm text-muted">{t.admin.empty}</li> : null}
          {d.messages.map((msg) => (
            <li key={msg.id} className="flex items-start gap-3 px-5 py-3">
              <Avatar name={msg.authorName} size={30} />
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-xs">
                  <b className="text-ink" dir="auto">
                    {msg.authorName}
                  </b>
                  {msg.authorRole === "owner" ? <span className="badge badge-accent">{t.common.owner}</span> : null}
                  <LocalTime iso={msg.createdAt} className="text-faint" />
                </p>
                <p className="mt-1 whitespace-pre-wrap break-words text-sm text-ink-2" dir="auto">
                  {msg.encrypted ? <span className="italic text-faint">🔒 E2EE</span> : msg.body || (msg.fileName ? `📎 ${msg.fileName}` : msg.gifId ? "GIF" : "")}
                </p>
              </div>
              <ActionButton action={adminAction} fields={{ op: "message.delete", id: String(msg.id), roomId: room.id }} className="btn btn-ghost btn-icon btn-sm" title={t.common.delete}>
                <Trash2 className="size-4" />
              </ActionButton>
            </li>
          ))}
        </ul>
      </Section>

      <div className="mt-6 flex justify-end">
        <ActionButton action={adminAction} fields={{ op: "room.delete", id: room.id }} confirm={t.admin.deleteRoomConfirm} className="btn btn-danger">
          <Trash2 className="size-4" />
          {t.admin.deleteRoom}
        </ActionButton>
      </div>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* platform settings                                                    */
/* ------------------------------------------------------------------ */
type SettingsData = {
  settings: { registrationOpen: boolean; maintenanceMode: boolean; announcement: string; defaultMaxRooms: number; maxMessageLength: number; publicUrl: string; mediaPolicy?: "all" | "vip" };
  giphyConfigured: boolean;
  giphyFromEnv: boolean;
  alert?: AdminAlert;
  guard?: { powBits: number; minSeconds: number; ipHourly: number; ipDaily: number; subnetHourly: number; globalHourly: number };
  voiceMaxMB?: number;
};

function PlatformPage() {
  const { t, lang } = useI18n();
  const res = useAdminView<SettingsData>("settings");
  const d = res.data;
  if (!d) return <Spinner />;
  const s = d.settings;
  const toggles: Array<[string, string, string, boolean]> = [
    ["registrationOpen", t.admin.registrationOpen, t.admin.registrationHint, s.registrationOpen],
    ["maintenanceMode", t.admin.maintenanceMode, t.admin.maintenanceHint, s.maintenanceMode],
  ];
  return (
    <>
      <PageHeader title={t.admin.platformTitle} subtitle={t.admin.platformSubtitle} />
      <AlertBanner alert={d.alert} />
      <ActionForm key={JSON.stringify(s)} action={adminAction} className="space-y-6">
        <input type="hidden" name="op" value="settings.update" />
        <Section title={t.admin.navPlatform} icon={SlidersHorizontal}>
          <div className="divide-y divide-line">
            {toggles.map(([name, label, hint, checked]) => (
              <label key={name} className="flex cursor-pointer items-center justify-between gap-6 px-5 py-4">
                <span>
                  <span className="block text-sm font-bold text-ink">{label}</span>
                  <span className="mt-0.5 block text-xs leading-relaxed text-muted">{hint}</span>
                </span>
                <input type="checkbox" name={name} className="switch" defaultChecked={checked} />
              </label>
            ))}
            <div className="grid gap-5 px-5 py-5 sm:grid-cols-2">
              <div>
                <label className="label" htmlFor="defaultMaxRooms">
                  {t.admin.defaultMaxRooms}
                </label>
                <input id="defaultMaxRooms" name="defaultMaxRooms" type="number" min={0} max={10000} className="input" defaultValue={s.defaultMaxRooms} required />
              </div>
              <div>
                <label className="label" htmlFor="maxMessageLength">
                  {t.admin.maxMessageLength}
                </label>
                <input id="maxMessageLength" name="maxMessageLength" type="number" min={50} max={10000} className="input" defaultValue={s.maxMessageLength} required />
              </div>
            </div>
          </div>
        </Section>
        <Section title={t.admin.mediaPolicy} icon={Crown} tone="bg-amber-soft text-amber-ink">
          <div className="p-5">
            <select name="mediaPolicy" className="input" defaultValue={s.mediaPolicy ?? "vip"}>
              <option value="vip">{t.admin.mediaPolicyVip}</option>
              <option value="all">{t.admin.mediaPolicyAll}</option>
            </select>
            <p className="hint">{fmt(t.admin.mediaPolicyHint, { mb: formatNumber(d.voiceMaxMB ?? 3, lang) })}</p>
          </div>
        </Section>
        <Section title={t.admin.announcement} icon={Megaphone} tone="bg-amber-soft text-amber-ink">
          <div className="p-5">
            <textarea name="announcement" className="input" rows={2} maxLength={280} defaultValue={s.announcement} dir="auto" />
            <p className="hint">{t.admin.announcementHint}</p>
          </div>
        </Section>
        <Section title={t.admin.publicUrl} icon={Globe} tone="bg-sky-soft text-sky-ink">
          <div className="p-5">
            <input name="publicUrl" type="url" className="input" defaultValue={s.publicUrl} placeholder="https://chat.example.com" dir="ltr" />
            <p className="hint">{t.admin.publicUrlHint}</p>
          </div>
        </Section>
        <SubmitButton className="btn btn-primary">{t.admin.saveSettings}</SubmitButton>
      </ActionForm>

      {d.guard ? (
        <Section title={t.admin.guardTitle} icon={ShieldCheck} tone="bg-sky-soft text-sky-ink" className="mt-6">
          <dl className="grid grid-cols-2 gap-px bg-line sm:grid-cols-3">
            {(
              [
                ["POW_BITS", d.guard.powBits],
                ["REGISTER_MIN_SECONDS", d.guard.minSeconds],
                ["REGISTER_IP_HOURLY", d.guard.ipHourly],
                ["REGISTER_IP_DAILY", d.guard.ipDaily],
                ["REGISTER_SUBNET_HOURLY", d.guard.subnetHourly],
                ["REGISTER_GLOBAL_HOURLY", d.guard.globalHourly],
              ] as Array<[string, number]>
            ).map(([k, v]) => (
              <div key={k} className="bg-surface px-5 py-3">
                <dt className="font-mono text-[10px] text-muted">{k}</dt>
                <dd className="mt-0.5 text-lg font-extrabold text-ink">{v === 0 && k === "REGISTER_GLOBAL_HOURLY" ? "off" : formatNumber(v, lang)}</dd>
              </div>
            ))}
          </dl>
          <p className="hint px-5 pb-4">{t.admin.guardHint}</p>
        </Section>
      ) : null}

      <Section title="GIPHY" icon={MessageCircle} tone="bg-mint-soft text-mint-ink" className="mt-6">
        <ActionForm action={adminAction} resetOnSuccess className="space-y-3 p-5">
          <input type="hidden" name="op" value="giphy.update" />
          <p className="flex items-center gap-2 text-sm text-muted">
            <span className={`badge ${d.giphyConfigured ? "badge-mint" : "badge-neutral"}`}>{d.giphyConfigured ? t.common.enabled : "—"}</span>
            {d.giphyFromEnv ? <code className="font-mono text-xs">GIPHY_API_KEY</code> : null}
          </p>
          <input name="giphyKey" className="input" autoComplete="off" placeholder="API key" dir="ltr" disabled={d.giphyFromEnv} />
          <SubmitButton className="btn btn-secondary btn-sm">{t.common.save}</SubmitButton>
        </ActionForm>
      </Section>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* system                                                               */
/* ------------------------------------------------------------------ */
type SystemData = {
  counts: Record<string, number>;
  audit: Audit[];
  runtime: { version: string; connections: number; onlineUsers: number; storageBytes: number; quotaMB: number; dbBytes: number };
  config: { adminHost: string; e2ee: boolean; tutorial: boolean; fileTtlHours: number; fileMaxMB: number };
};

function SystemPage({ base }: { base: string }) {
  const { t, lang } = useI18n();
  const me = useMe();
  const res = useAdminView<SystemData>("system");
  const d = res.data;
  if (!d) return <Spinner />;
  const n = (v: number) => formatNumber(v, lang);
  const mb = (b: number) => `${(b / 1048576).toFixed(1)} MB`;
  const env: Array<[string, string]> = [
    [t.admin.envAdminPath, me.adminHost ? d.config.adminHost || "/" : base],
    [t.admin.envRuntime, `Go · SQLite · v${d.runtime.version}`],
    ["WebSocket", `${n(d.runtime.connections)} · ${n(d.runtime.onlineUsers)} online`],
    ["Storage", `${mb(d.runtime.storageBytes)} / ${n(d.runtime.quotaMB)} MB · DB ${mb(d.runtime.dbBytes)}`],
    ["Files", `≤ ${d.config.fileMaxMB} MB · ${d.config.fileTtlHours} h`],
    ["E2EE / Tutorial", `${d.config.e2ee ? "on" : "off"} / ${d.config.tutorial ? "on" : "off"}`],
  ];
  const tables: Array<[string, number]> = [
    ["users", d.counts.users ?? 0],
    ["rooms", d.counts.rooms ?? 0],
    ["messages", d.counts.messages ?? 0],
    ["room_members", d.counts.members ?? 0],
    ["files", d.counts.files ?? 0],
    ["audit_logs", d.counts.audit ?? 0],
  ];
  return (
    <>
      <PageHeader title={t.admin.systemTitle} subtitle={t.admin.systemSubtitle} />
      <div className="grid gap-6 lg:grid-cols-3">
        <Section title={t.admin.sessionsTitle} icon={KeyRound} tone="bg-amber-soft text-amber-ink">
          <div className="space-y-4 p-5">
            <div className="space-y-1 text-sm">
              <p className="font-bold text-ink">{fmt(t.admin.activeUserSessions, { n: n(d.counts.sessions ?? 0) })}</p>
              <p className="text-muted">{fmt(t.admin.activeAdminSessions, { n: n(d.counts.adminSessions ?? 0) })}</p>
            </div>
            <div className="flex flex-wrap gap-2">
              <ActionButton action={adminAction} fields={{ op: "system.revokeAll" }} confirm={t.admin.revokeAllConfirm} className="btn btn-danger btn-sm">
                <LogOut className="size-4 rtl:-scale-x-100" />
                {t.admin.revokeAll}
              </ActionButton>
              <ActionButton action={adminAction} fields={{ op: "system.purge" }} className="btn btn-secondary btn-sm">
                <Trash2 className="size-4" />
                {t.admin.purgeExpired}
              </ActionButton>
            </div>
          </div>
        </Section>
        <Section title={t.admin.environment} icon={ServerCog} className="lg:col-span-2">
          <dl className="divide-y divide-line">
            {env.map(([label, value]) => (
              <div key={label} className="flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-sm">
                <dt className="font-bold text-muted">{label}</dt>
                <dd className="font-mono text-xs text-ink-2" dir="ltr">
                  {value}
                </dd>
              </div>
            ))}
          </dl>
        </Section>
      </div>

      <Section title={t.admin.database} icon={Database} tone="bg-sky-soft text-sky-ink" className="mt-6">
        <div className="grid grid-cols-2 gap-px bg-line sm:grid-cols-3 lg:grid-cols-6">
          {tables.map(([name, value]) => (
            <div key={name} className="bg-surface px-5 py-4">
              <p className="font-mono text-[11px] text-muted">{name}</p>
              <p className="mt-1 text-xl font-extrabold text-ink">{n(value)}</p>
            </div>
          ))}
        </div>
      </Section>

      <Section title={t.admin.auditTitle} icon={History} tone="bg-lavender-soft text-accent-ink" className="mt-6">
        <TableWrap>
          <table className="table">
            <thead>
              <tr>
                <th>{t.admin.colTime}</th>
                <th>{t.admin.colAction}</th>
                <th>{t.admin.colTarget}</th>
                <th>{t.admin.colDetails}</th>
              </tr>
            </thead>
            <tbody>
              {d.audit.length === 0 ? <EmptyRow colSpan={4} text={t.admin.noAudit} /> : null}
              {d.audit.map((a) => (
                <tr key={a.id}>
                  <td className="whitespace-nowrap text-muted">
                    <LocalTime iso={a.createdAt} />
                  </td>
                  <td>
                    <code className="rounded-md bg-surface-3 px-2 py-0.5 font-mono text-xs font-bold text-ink-2" dir="ltr">
                      {a.action}
                    </code>
                  </td>
                  <td className="font-mono text-xs text-muted" dir="ltr">
                    {[a.targetType, a.targetId].filter(Boolean).join(":") || "—"}
                  </td>
                  <td className="max-w-80 truncate text-xs text-muted" dir="ltr" title={a.details || undefined}>
                    {a.details || "—"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      </Section>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* backup                                                               */
/* ------------------------------------------------------------------ */
type BackupData = {
  last: { ok: boolean; at: string; bytes?: number; sha256?: string; counts?: Record<string, number>; error?: string } | null;
  keyHint: string;
};

function BackupPage() {
  const { t, lang } = useI18n();
  const { search } = useLocation();
  const res = useAdminView<BackupData>("backup");
  const n = (v: number) => formatNumber(v, lang);
  const sp = new URLSearchParams(search);
  const restore = sp.get("restore") ?? "";
  const restoreUsers = Number(sp.get("users") ?? 0) || 0;
  const restoreRooms = Number(sp.get("rooms") ?? 0) || 0;
  const restoreDetail = sp.get("detail") ?? "";
  const d = res.data;
  const last = d?.last ?? null;
  return (
    <>
      <PageHeader title={t.admin.backupsTitle} subtitle={t.admin.backupsSubtitle} />

      {restore === "ok" ? (
        <div className="notice notice-mint mb-6">
          <ShieldCheck className="mt-0.5 size-4 shrink-0" />
          <span>{fmt(t.admin.backupsRestoreDone, { users: n(restoreUsers), rooms: n(restoreRooms) })}</span>
        </div>
      ) : null}
      {restore === "failed" || restore === "badrequest" || restore === "toobig" ? (
        <div className="notice notice-rose mb-6">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" />
          <span>
            {t.admin.backupsRestoreFail}
            {restoreDetail ? ` — ${restoreDetail}` : restore === "toobig" ? " — too big" : ""}
          </span>
        </div>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-3">
        <Section title={t.admin.backupsDownloadTitle} icon={Download} tone="bg-mint-soft text-mint-ink" className="lg:col-span-2">
          <div className="space-y-4 p-5">
            <p className="text-sm leading-relaxed text-muted">{t.admin.backupsDownloadText}</p>
            <div className="flex flex-wrap items-center gap-3 rounded-xl border border-line bg-surface-2 p-3 text-xs">
              <span className="badge badge-mint">AES-256-GCM</span>
              <span className="text-faint" dir="ltr">
                key <span className="font-mono">{d?.keyHint ?? "…"}</span>
              </span>
            </div>
            <a href="/api/admin-backup" className="btn btn-primary btn-sm w-fit" download>
              <Download className="size-4" />
              {t.admin.backupsDownload}
            </a>
            <p className="hint">{t.admin.backupsDownloadHint}</p>
          </div>
        </Section>

        <Section title={t.admin.backupsLastTitle} icon={FileArchive}>
          <div className="space-y-3 p-5 text-sm">
            {last ? (
              last.ok ? (
                <>
                  <p>
                    ✅ <b>{t.admin.backupsLastOk}</b> — <LocalTime iso={last.at} />
                  </p>
                  <p className="text-muted">{fmt(t.admin.backupsLastMeta, { mb: ((last.bytes ?? 0) / 1048576).toFixed(2) })}</p>
                  {last.sha256 ? (
                    <p className="break-all font-mono text-xs text-faint" dir="ltr">
                      sha256: {last.sha256}
                    </p>
                  ) : null}
                  {last.counts ? (
                    <p className="text-xs text-muted" dir="ltr">
                      {Object.entries(last.counts)
                        .map(([k, v]) => `${k}=${n(v)}`)
                        .join(" · ")}
                    </p>
                  ) : null}
                </>
              ) : (
                <p className="font-semibold text-rose-ink">
                  ❌ <b>{t.admin.backupsLastFail}</b> — {last.error}
                </p>
              )
            ) : (
              <p className="text-muted">{d ? t.admin.backupsLastNone : "…"}</p>
            )}
          </div>
        </Section>
      </div>

      <div className="mt-6">
        <Section title={t.admin.backupsRestoreTitle} icon={Upload} tone="bg-amber-soft text-amber-ink">
          {/* plain multipart POST: the server answers 303 → …/backup?restore=… */}
          <form action="/api/admin-backup" method="post" encType="multipart/form-data" className="space-y-4 p-5">
            <p className="text-sm leading-relaxed text-muted">{t.admin.backupsRestoreText1}</p>
            <ol className="ms-4 list-decimal space-y-1.5 text-sm text-muted">
              <li>{t.admin.backupsRestoreStep1}</li>
              <li>{t.admin.backupsRestoreStep2}</li>
              <li>{t.admin.backupsRestoreStep3}</li>
            </ol>
            <div className="flex flex-wrap items-center gap-3">
              <input
                type="file"
                name="file"
                required
                accept=".pcbak,.pcbak.enc,.enc,application/octet-stream"
                className="file:btn file:btn-secondary file:btn-sm file:me-3 text-sm text-muted"
              />
              <button type="submit" className="btn btn-danger btn-sm">
                <Upload className="size-4" />
                {t.admin.backupsRestoreUpload}
              </button>
            </div>
            <p className="notice notice-amber text-xs">{t.admin.backupsRestoreNote}</p>
          </form>
        </Section>
      </div>
    </>
  );
}
