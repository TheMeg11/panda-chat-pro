import { act, runAction } from "@/lib/api";
export const publishE2eeKeyAction = act("publishE2eeKey");
export const setRoomE2eeAction = act("setRoomE2ee");
export const setRoomTtlAction = act("setRoomTtl");
export async function verifyRoomE2eeIntegrity(roomId: string): Promise<{ plaintextCount: number }> {
  const res = (await runAction("verifyRoomE2eeIntegrity", { roomId })) as unknown as { plaintextCount?: number };
  return { plaintextCount: Number(res.plaintextCount ?? 0) };
}
