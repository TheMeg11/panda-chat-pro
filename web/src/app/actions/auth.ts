import { act, runAction } from "@/lib/api";
import { navigate } from "@/compat/navigation";
import type { ActionState } from "@/lib/utils";
export const loginAction = act("login");
export const login2faAction = act("login2fa");
/** Register: hands the one-time recovery codes to the dashboard banner via
    sessionStorage (never through the URL), then follows the redirect. */
export async function registerAction(_prev: ActionState, formData: FormData): Promise<ActionState> {
  const res = await runAction("register", formData, {
    navigate: false,
    onResult: (r) => {
      const codes = (r.data as { recoveryCodes?: string[] } | undefined)?.recoveryCodes;
      if (!r.ok || !Array.isArray(codes)) return;
      try {
        sessionStorage.setItem("pc-welcome-codes", JSON.stringify(codes));
      } catch {
        /* storage unavailable */
      }
    },
  });
  if (res.redirect) navigate(res.redirect);
  return res;
}
export async function logoutAction(): Promise<void> {
  await runAction("logout");
}
