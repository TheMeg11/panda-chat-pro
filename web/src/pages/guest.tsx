import type { ReactNode } from "react";
import Link from "next/link";
import type { LucideIcon } from "lucide-react";
import { Ban, Link2Off, UserX, WifiOff, Wrench } from "lucide-react";
import { Logo } from "@/components/brand";
import { ChatView } from "@/components/chat/chat-view";
import { GateForm, GuestActions, JoinForm } from "@/components/chat/invite-forms";
import { useI18n } from "@/components/i18n-provider";
import { LangToggle, ThemeToggle } from "@/components/ui";
import type { ChatSnapshot } from "@/lib/chat";
import { useResource } from "@/lib/use-resource";
import { Redirect, Spinner, useTitle } from "./common";

type InviteState =
  | { state: "maintenance" | "invalid" | "disabled" | "banned" | "password" }
  | { state: "redirect"; to: string }
  | { state: "join"; roomName: string; description: string; memberCount: number; loggedIn: boolean }
  | { state: "chat"; nickname: string; snapshot: ChatSnapshot; maxLength: number };

function InviteShell({ children }: { children: ReactNode }) {
  return (
    <div className="relative flex min-h-dvh flex-col overflow-hidden">
      <div className="hero-glow pointer-events-none absolute inset-0" aria-hidden="true" />
      <div className="grid-fade pointer-events-none absolute inset-0 opacity-60" aria-hidden="true" />
      <header className="relative flex items-center justify-between px-5 py-5 sm:px-8">
        <Logo />
        <div className="flex items-center gap-0.5">
          <LangToggle compact />
          <ThemeToggle />
        </div>
      </header>
      <main className="relative flex flex-1 items-center justify-center px-5 pb-16 pt-4">{children}</main>
    </div>
  );
}

function StateCard({ icon: Icon, title, text, tone = "amber", action }: { icon: LucideIcon; title: string; text: string; tone?: "amber" | "rose"; action?: ReactNode }) {
  const { t } = useI18n();
  return (
    <div className="card fade-up w-full max-w-md p-8 text-center shadow-card">
      <span className={`icon-tile mx-auto ${tone === "rose" ? "bg-rose-soft text-rose-ink" : "bg-amber-soft text-amber-ink"}`}>
        <Icon className="size-5" />
      </span>
      <h1 className="mt-5 text-xl font-extrabold text-ink">{title}</h1>
      <p className="mt-2 text-sm leading-relaxed text-muted">{text}</p>
      {action ?? (
        <Link href="/" className="btn btn-secondary mt-7">
          {t.common.backHome}
        </Link>
      )}
    </div>
  );
}

/** /r/<token> — the invite flow: gate → join → live chat. */
export function GuestPage({ token }: { token: string }) {
  const { t } = useI18n();
  // Never leak the room name through the tab title before access is granted.
  useTitle(t.meta.roomTitle, { absolute: true });
  const res = useResource<InviteState>(`/api/r/${encodeURIComponent(token)}`);
  const d = res.data;

  if (!d) {
    if (res.error) {
      return (
        <InviteShell>
          <StateCard
            icon={WifiOff}
            title={t.chat.lostTitle}
            text={t.chat.reconnecting}
            action={
              <button type="button" className="btn btn-secondary mt-7" onClick={res.reload}>
                {t.chat.lostAction}
              </button>
            }
          />
        </InviteShell>
      );
    }
    return (
      <InviteShell>
        <Spinner />
      </InviteShell>
    );
  }

  switch (d.state) {
    case "redirect":
      return <Redirect to={d.to} />;
    case "maintenance":
      return (
        <InviteShell>
          <StateCard icon={Wrench} title={t.common.maintenanceTitle} text={t.common.maintenanceText} />
        </InviteShell>
      );
    case "invalid":
      return (
        <InviteShell>
          <StateCard icon={Link2Off} tone="rose" title={t.invite.invalidTitle} text={t.invite.invalidText} />
        </InviteShell>
      );
    case "disabled":
      return (
        <InviteShell>
          <StateCard icon={Ban} title={t.invite.disabledTitle} text={t.invite.disabledText} />
        </InviteShell>
      );
    case "banned":
      return (
        <InviteShell>
          <StateCard icon={UserX} tone="rose" title={t.invite.removedTitle} text={t.invite.removedText} />
        </InviteShell>
      );
    case "password":
      return (
        <InviteShell>
          <GateForm token={token} />
        </InviteShell>
      );
    case "join":
      return (
        <InviteShell>
          <JoinForm token={token} roomName={d.roomName} description={d.description} memberCount={d.memberCount} />
        </InviteShell>
      );
    case "chat":
      return (
        <div className="h-dvh">
          <ChatView
            key={d.snapshot.room.id}
            endpoint={`/api/r/${encodeURIComponent(token)}/messages`}
            initial={d.snapshot}
            maxLength={d.maxLength}
            headerActions={<GuestActions token={token} nickname={d.nickname} />}
          />
        </div>
      );
  }
}
