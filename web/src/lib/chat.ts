/** Wire types shared with the Go API (server/chat.go). */
export type ChatFile = { id: string; name: string; mime: string; size: number };

export type ChatMessage = {
  id: number;
  body: string;
  authorName: string;
  authorRole: "owner" | "guest" | "system";
  source: "web" | "system";
  memberId: string | null;
  createdAt: string;
  mine: boolean;
  canDelete: boolean;
  file: ChatFile | null;
  gifId: string | null;
  replyTo: { id: number; authorName: string; body: string; deleted: boolean } | null;
  encrypted: boolean;
  expiresAt: string | null;
  /** echo of the client-generated id — lets the optimistic bubble be reconciled IN PLACE */
  clientId?: string;
  /** optimistic local echo until the server confirms */
  pending?: boolean;
};

export type ChatRoomInfo = {
  id: string;
  name: string;
  description: string;
  isLocked: boolean;
  hasPassword: boolean;
  memberCount: number;
  onlineCount: number;
  e2eeEnabled: boolean;
  defaultTtl: number | null;
  subtitle?: string;
  direct?: boolean;
  peerId?: string;
  peerAvatarVersion?: number;
  peerLastSeenAt?: string | null;
  peerOnline?: boolean;
  peerLastReadAt?: string | null;
};

export type Viewer = { memberId: string; nickname: string; role: "owner" | "guest"; markRead?: boolean };

export type ChatSnapshot = {
  messages: ChatMessage[];
  stateVersion: number;
  reset: boolean;
  room: ChatRoomInfo;
  me: Viewer;
};
