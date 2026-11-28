export type DashboardChat = {
  id: string;
  type: "room" | "dm";
  name: string;
  username: string | null;
  peerId: string | null;
  /** 0 = no avatar; otherwise appended as ?v= to bust caches */
  avatarVersion: number;
  description: string;
  isOwner: boolean;
  hasPassword: boolean;
  isLocked: boolean;
  isDisabled: boolean;
  messagesCount: number;
  hasUnread: boolean;
  unreadCount: number;
  lastMessage: { author: string; body: string; fileName: string | null } | null;
  lastActivityAt: string;
  inviteUrl: string | null;
  e2ee: boolean;
  peerOnline: boolean;
};

export function avatarSrc(userId: string | null | undefined, version: number | null | undefined): string | undefined {
  return userId && version && version > 0 ? `/api/users/${userId}/avatar?v=${version}` : undefined;
}
