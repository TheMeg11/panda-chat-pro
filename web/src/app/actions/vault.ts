import { act, runAction } from "@/lib/api";
import type { DashboardChat } from "@/lib/rooms";
export type VaultChat = Pick<DashboardChat, "id" | "name" | "type" | "lastMessage" | "lastActivityAt" | "hasUnread" | "hasPassword" | "isDisabled" | "peerId" | "avatarVersion">;
export async function vaultStatusAction(): Promise<{ hasPin: boolean; panicMode: boolean }> {
  const res = (await runAction("vaultStatus")) as unknown as { hasPin?: boolean; panicMode?: boolean };
  return { hasPin: Boolean(res.hasPin), panicMode: Boolean(res.panicMode) };
}
export const hideChatAction = act("hideChat");
export const unhideChatAction = act("unhideChat");
export const setVaultPinAction = act("setVaultPin");
export const changeVaultPinAction = act("changeVaultPin");
export const verifyVaultAction = act("verifyVault");
export const setDecoyPinAction = act("setDecoyPin");
export const setPanicModeAction = act("setPanicMode");
export const panicWipeAction = act("panicWipe");
