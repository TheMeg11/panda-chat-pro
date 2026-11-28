import { runAction } from "@/lib/api";
import { navigate } from "@/compat/navigation";
import type { ActionState } from "@/lib/utils";

export function adminBase(): string {
  return window.__PC_BOOT?.admin?.base ?? "";
}
export async function adminLoginAction(_prev: ActionState, formData: FormData): Promise<ActionState> {
  const res = await runAction("adminLogin", formData, { navigate: false });
  if (res.ok) window.dispatchEvent(new Event("pc:admin-auth"));
  return res;
}
export async function adminLogoutAction(): Promise<void> {
  await runAction("adminLogout", undefined, { navigate: false });
  window.dispatchEvent(new Event("pc:admin-auth"));
}
export async function adminAction(_prev: ActionState, formData: FormData): Promise<ActionState> {
  const res = await runAction("admin", formData, { navigate: false });
  if (res.redirect) navigate(`${adminBase()}/${res.redirect}`);
  return res;
}
