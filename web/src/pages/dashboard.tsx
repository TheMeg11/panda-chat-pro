import { lazy, Suspense, type ReactNode } from "react";
import { Megaphone, Wrench } from "lucide-react";
import { useMe, useUser } from "@/app-state";
import { PandaMark } from "@/components/brand";
import { ChatListPanel } from "@/components/dashboard/chat-list";
import { DashboardShell } from "@/components/dashboard/dashboard-shell";
import { DmWorkspace } from "@/components/dashboard/dm-workspace";
import { RoomWorkspace } from "@/components/dashboard/room-workspace";
import { WelcomeCodesBanner } from "@/components/dashboard/welcome-codes-banner";
import { useI18n } from "@/components/i18n-provider";
import { NotifyManager } from "@/components/notify-manager";
import { TutorialGate } from "@/components/tutorial/tutorial-gate";
import type { ChatSnapshot } from "@/lib/chat";
import { useResource } from "@/lib/use-resource";
import { NotFoundPane, Spinner, useTitle } from "./common";

const AboutPage = lazy(() => import("@/components/about/about-page").then((m) => ({ default: m.AboutPage })));

/**
 * Telegram-style dashboard shell. The chat list stays mounted across every
 * /dashboard/* navigation (it owns the realtime subscription for the list).
 */
export function DashboardLayout({ children }: { children: ReactNode }) {
  const me = useMe();
  const user = useUser();
  const { t } = useI18n();

  if (me.settings.maintenanceMode) {
    return (
      <div className="flex h-dvh flex-col">
        <div className="grid h-full place-items-center px-6 py-16">
          <div className="card max-w-md p-8 text-center">
            <span className="icon-tile mx-auto bg-amber-soft text-amber-ink">
              <Wrench className="size-5" />
            </span>
            <h1 className="mt-4 text-xl font-extrabold text-ink">{t.common.maintenanceTitle}</h1>
            <p className="mt-2 text-sm text-muted">{t.common.maintenanceText}</p>
          </div>
        </div>
      </div>
    );
  }

  const announcement = me.settings.announcement ? (
    <div className="shrink-0 border-b border-line bg-accent-soft px-4 py-2 text-center text-sm font-semibold text-accent-ink">
      <Megaphone className="me-2 inline size-4 align-[-3px]" />
      {me.settings.announcement}
    </div>
  ) : null;

  const onboarding = me.features.tutorial ? (me.onboarding ?? null) : null;

  return (
    <div className="flex h-dvh flex-col">
      <DashboardShell
        panel={
          <ChatListPanel
            chats={[]}
            user={{ displayName: user.displayName, username: user.username, id: user.id, bio: user.bio, avatarVersion: user.avatarVersion }}
            roomLimit={me.roomLimit ?? 0}
            totalRooms={0}
          />
        }
        announcement={announcement}
      >
        <WelcomeCodesBanner />
        {children}
      </DashboardShell>
      {onboarding ? <TutorialGate key={`${onboarding.status}`} state={onboarding} /> : null}
      <NotifyManager />
    </div>
  );
}

export function DashboardHome() {
  const { t } = useI18n();
  useTitle(t.dash.title);
  return (
    <div className="grid h-full place-items-center px-6 py-16">
      <div className="text-center">
        <PandaMark size={72} className="float-slow" />
        <p className="mt-6 font-extrabold text-ink">{t.dm.selectChatTitle}</p>
        <p className="mt-1.5 text-sm text-muted">{t.dm.selectChatText}</p>
      </div>
    </div>
  );
}

type DmPage = {
  type: "dm";
  roomId: string;
  peer: { displayName: string; username: string; bio: string | null; lastSeenAt: string | null; avatarSrc: string | null; id: string | null; online: boolean };
  blocked: boolean;
  blockedByMe: boolean;
  snapshot: ChatSnapshot;
  maxLength: number;
  e2ee: { enabled: boolean; meHasKey: boolean; peerHasKey: boolean; featureEnabled: boolean };
};
type RoomPageData = {
  type: "room";
  room: {
    id: string;
    name: string;
    description: string;
    inviteUrl: string;
    hasPassword: boolean;
    isLocked: boolean;
    isDisabled: boolean;
    defaultTtl: number | null;
  };
  isOwner: boolean;
  snapshot: ChatSnapshot;
  owner: { nickname: string };
  members: Array<{ id: string; shortId: string; nickname: string; status: string; lastSeenAt: string }>;
  maxLength: number;
};

export function RoomPage({ id }: { id: string }) {
  const { t } = useI18n();
  const res = useResource<DmPage | RoomPageData>(`/api/rooms/${encodeURIComponent(id)}`);
  const d = res.data;
  useTitle(d ? (d.type === "dm" ? d.peer.displayName : d.room.name) : t.common.rooms);
  if (res.error) {
    if (res.error.status === 503) {
      return (
        <div className="grid h-full place-items-center p-6">
          <p className="notice notice-amber">{t.common.maintenanceText}</p>
        </div>
      );
    }
    if (res.error.status === 0 && !d) {
      return (
        <div className="grid h-full place-items-center p-6 text-center">
          <div>
            <p className="text-sm text-muted">{t.chat.reconnecting}</p>
            <button type="button" className="btn btn-secondary btn-sm mt-4" onClick={res.reload}>
              {t.chat.lostAction}
            </button>
          </div>
        </div>
      );
    }
    if (!d) return <NotFoundPane />;
  }
  if (!d) return <Spinner className="h-full" />;
  if (d.type === "dm") {
    return (
      <DmWorkspace
        key={d.roomId}
        roomId={d.roomId}
        peer={{
          displayName: d.peer.displayName,
          username: d.peer.username,
          bio: d.peer.bio,
          lastSeenAt: d.peer.lastSeenAt,
          avatarSrc: d.peer.avatarSrc ?? undefined,
        }}
        blocked={d.blocked}
        snapshot={d.snapshot}
        maxLength={d.maxLength}
        e2ee={d.e2ee}
      />
    );
  }
  return (
    <RoomWorkspace
      key={d.room.id}
      room={d.room}
      isOwner={d.isOwner}
      snapshot={d.snapshot}
      owner={d.owner}
      members={d.members}
      maxLength={d.maxLength}
    />
  );
}

export function AboutSitePage() {
  useTitle("درباره سایت — پاندا چت", { absolute: true });
  return (
    <Suspense fallback={<Spinner />}>
      <AboutPage />
    </Suspense>
  );
}
