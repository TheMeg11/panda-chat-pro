"use client";

import { useEffect, useRef, useState } from "react";
import { useApp } from "@/app-state";
import { ImagePlus, Trash2 } from "lucide-react";
import { removeAvatarAction, uploadAvatarAction } from "@/app/actions/account";
import { Avatar } from "@/components/brand";
import { useI18n } from "@/components/i18n-provider";
import { errorText } from "@/lib/i18n";
import { ActionButton, ActionForm, useFormState } from "@/components/ui";
import { cn, type ActionState } from "@/lib/utils";

/**
 * Avatar picker for the settings page: shows the current picture (or the
 * initials fallback), uploads a replacement via a hidden file input that
 * auto-submits, and removes the stored picture. The version prop busts the
 * browser cache; a local nonce handles same-version replacements.
 */
export function AvatarForm({
  userId,
  displayName,
  avatarVersion,
}: {
  userId: string;
  displayName: string;
  avatarVersion: number;
}) {
  const { t } = useI18n();
  const { patchUser } = useApp();
  const removeAvatarAndPatch = async (prev: ActionState, fd: FormData) => {
    const res = await removeAvatarAction(prev, fd);
    if (res.ok) patchUser({ avatarVersion: 0 });
    return res;
  };
  // Bumped after a successful upload so a *replacement* picture (same
  // server-side version number) still re-fetches instead of hitting cache.
  const [nonce, setNonce] = useState(0);
  // v2.4.0 — undecodable picks (HEIC on old Android, etc.) surface inline.
  const [pickError, setPickError] = useState<string | null>(null);
  useEffect(() => {
    const onErr = (e: Event) => setPickError((e as CustomEvent<string>).detail ?? "avatarInvalid");
    window.addEventListener("pc-avatar-error", onErr);
    return () => window.removeEventListener("pc-avatar-error", onErr);
  }, []);
  const src =
    avatarVersion > 0 ? `/api/users/${userId}/avatar?v=${avatarVersion}${nonce > 0 ? `&_=${nonce}` : ""}` : undefined;

  return (
    <div className="rounded-2xl border border-line bg-surface-2/50 p-4">
      <p className="text-sm font-bold text-ink">{t.account.avatar}</p>
      <p className="mt-0.5 text-xs leading-relaxed text-muted">{t.account.avatarUploadHint}</p>
      {pickError ? <p className="mt-2 text-xs font-semibold text-rose-ink">{errorText(t, pickError)}</p> : null}
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <Avatar name={displayName} size={64} src={src} />
        <ActionForm action={uploadAvatarAction}>
          <UploadButton onUploaded={() => setNonce((n) => n + 1)} />
        </ActionForm>
        {avatarVersion > 0 ? (
          <ActionButton action={removeAvatarAndPatch} fields={{}} className="btn btn-ghost btn-sm text-rose-ink">
            <Trash2 className="size-4" />
            {t.account.avatarRemove}
          </ActionButton>
        ) : null}
      </div>
    </div>
  );
}

/**
 * The file-picker button; lives inside <ActionForm> to read its state.
 *
 * The success effect must depend ONLY on `state`: `onUploaded` is an inline
 * arrow with a new identity on every render, and depending on it made the
 * effect re-run after its own re-render — an infinite loop of avatar
 * refetches + RSC refreshes (~50 req/s) that also swallowed every *further*
 * upload attempt. The callback is read through a ref instead.
 */
function UploadButton({ onUploaded }: { onUploaded: () => void }) {
  const { t } = useI18n();
  const { state, pending } = useFormState();
  const { patchUser } = useApp();
  const uploadedRef = useRef(onUploaded);
  uploadedRef.current = onUploaded;

  useEffect(() => {
    if (!state.ok) return;
    uploadedRef.current();
    const v = Number(state.data?.avatarVersion ?? 0);
    if (v > 0) patchUser({ avatarVersion: v });
  }, [state, patchUser]);

  return (
    <label className={cn("btn btn-secondary cursor-pointer", pending && "pointer-events-none opacity-60")}>
      {pending ? <span className="spinner" aria-hidden="true" /> : <ImagePlus className="size-4" />}
      {pending ? t.account.avatarUploading : t.account.avatarUpload}
      <input
        type="file"
        hidden
        accept="image/*"
        name="avatar"
        disabled={pending}
        onChange={onPickFile}
      />
    </label>
  );
}

/**
 * v3 — every picked picture is CENTER-CROPPED to a square and re-encoded as a
 * 256×256 WebP (JPEG where WebP encoding is unavailable, e.g. old Safari)
 * before it leaves the browser. A 6 MB phone photo becomes ~8–15 KB, so
 * avatars cost almost nothing on disk or on the wire. HEIC and other exotic
 * formats work wherever the browser can decode them; when it cannot, an
 * honest inline error replaces a doomed upload.
 */
const AVATAR_SIDE = 256;

async function decodeImage(file: File): Promise<CanvasImageSource & { width: number; height: number }> {
  if ("createImageBitmap" in window) {
    try {
      return await createImageBitmap(file, { imageOrientation: "from-image" } as ImageBitmapOptions);
    } catch {
      /* fall back to <img> */
    }
  }
  const url = URL.createObjectURL(file);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error("decode failed"));
      el.src = url;
    });
    return Object.assign(img, { width: img.naturalWidth, height: img.naturalHeight });
  } finally {
    URL.revokeObjectURL(url);
  }
}

function toBlob(canvas: HTMLCanvasElement, type: string, quality: number): Promise<Blob | null> {
  return new Promise((resolve) => canvas.toBlob(resolve, type, quality));
}

export async function cropAndCompressAvatar(file: File): Promise<{ file: File; error?: string }> {
  let img: CanvasImageSource & { width: number; height: number };
  try {
    img = await decodeImage(file);
  } catch {
    return { file, error: "avatarInvalid" };
  }
  const side = Math.min(img.width, img.height);
  if (!side) return { file, error: "avatarInvalid" };
  const out = Math.min(AVATAR_SIDE, side);
  const canvas = document.createElement("canvas");
  canvas.width = out;
  canvas.height = out;
  const ctx = canvas.getContext("2d");
  if (!ctx) return { file, error: "avatarInvalid" };
  ctx.fillStyle = "#fff"; // transparent PNGs flatten onto white
  ctx.fillRect(0, 0, out, out);
  ctx.imageSmoothingEnabled = true;
  ctx.imageSmoothingQuality = "high";
  const sx = (img.width - side) / 2;
  const sy = (img.height - side) / 2;
  ctx.drawImage(img, sx, sy, side, side, 0, 0, out, out);
  if ("close" in img && typeof (img as ImageBitmap).close === "function") (img as ImageBitmap).close();
  let blob = await toBlob(canvas, "image/webp", 0.72);
  if (!blob || blob.type !== "image/webp") blob = await toBlob(canvas, "image/jpeg", 0.78);
  if (!blob) return { file, error: "avatarInvalid" };
  const ext = blob.type === "image/webp" ? "webp" : "jpg";
  return { file: new File([blob], `avatar.${ext}`, { type: blob.type }) };
}

/** File-pick handler: normalize (downscale/convert), then auto-submit. */
async function onPickFile(event: React.ChangeEvent<HTMLInputElement>) {
  const input = event.currentTarget;
  const file = input.files?.[0];
  if (!file) return;
  const { file: normalized, error } = await cropAndCompressAvatar(file);
  if (error) {
    input.value = "";
    window.dispatchEvent(new CustomEvent("pc-avatar-error", { detail: error }));
    return;
  }
  if (normalized !== file) {
    const dt = new DataTransfer();
    dt.items.add(normalized);
    input.files = dt.files;
  }
  input.form?.requestSubmit();
}
