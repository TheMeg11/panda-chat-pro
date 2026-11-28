import { act, runAction } from "@/lib/api";
import type { ActionState } from "@/lib/utils";
export const updateProfileAction = act("updateProfile");
export const uploadAvatarAction = act("uploadAvatar");
export const removeAvatarAction = act("removeAvatar");
export const changePasswordAction = act("changePassword");
export const signOutOthersAction = act("signOutOthers");
export const revokeSessionAction = act("revokeSession");
export const twoFactorConfirmAction = act("twoFactorConfirm");
export const twoFactorDisableAction = act("twoFactorDisable");
export const deleteAccountAction = act("deleteAccount");
/** The server returns the otpauth URL; the QR code is rendered locally so the secret never leaves the page as an image request. */
export async function twoFactorStartAction(_prev: ActionState): Promise<ActionState> {
  const res = await runAction("twoFactorStart");
  const url = res.data?.otpauthUrl;
  if (res.ok && typeof url === "string") {
    const { default: QRCode } = await import("qrcode");
    const qrDataUrl = await QRCode.toDataURL(url, { margin: 1, width: 220 });
    return { ok: true, data: { ...res.data, qrDataUrl } };
  }
  return res;
}
