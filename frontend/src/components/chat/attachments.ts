// Reads files the user attaches to a message: images and text. The limits are
// those of checkAttachments in Go.
import type { ChatAttachment } from "@/api";
import type { t as translate } from "@/i18n";

const IMAGES = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const MAX_IMAGES = 4;
const MAX_IMAGE_BYTES = 5 << 20;
const MAX_IMAGES_SIZE = 12 << 20;
const MAX_TEXTS = 8;
const MAX_TEXT_BYTES = 200_000; // of all text files

export function bytesOf(a: ChatAttachment): number {
  return a.media_type ? Math.floor((a.data.length * 3) / 4) : new Blob([a.data]).size;
}

/** Adds files to list; what cannot be attached is named in errors. */
export async function addFiles(t: typeof translate, list: ChatAttachment[], files: File[], images: boolean): Promise<{ list: ChatAttachment[]; errors: string[] }> {
  const errors: string[] = [];
  const out = [...list];
  for (const f of files) {
    const name = f.name || "image.png";
    const fail = (why: string) => errors.push(`${name}: ${why}`);
    const same = out.filter((a) => !!a.media_type === f.type.startsWith("image/"));
    const used = same.reduce((n, a) => n + bytesOf(a), 0);
    if (f.type.startsWith("image/")) {
      if (!images) fail(t("chat.attach.noImages"));
      else if (!IMAGES.includes(f.type)) fail(t("chat.attach.imageType"));
      else if (same.length >= MAX_IMAGES) fail(t("chat.attach.tooManyImages", { n: MAX_IMAGES }));
      else if (f.size > MAX_IMAGE_BYTES || used + f.size > MAX_IMAGES_SIZE) fail(t("chat.attach.imageSize", { one: MAX_IMAGE_BYTES >> 20, all: MAX_IMAGES_SIZE >> 20 }));
      else out.push({ name, media_type: f.type, data: await base64(f) });
      continue;
    }
    const room = MAX_TEXT_BYTES - used;
    if (same.length >= MAX_TEXTS || room <= 0) {
      fail(t("chat.attach.tooManyTexts", { n: MAX_TEXTS, kb: MAX_TEXT_BYTES / 1000 }));
      continue;
    }
    try {
      const bytes = new Uint8Array(await f.slice(0, room).arrayBuffer());
      if (bytes.includes(0)) throw new Error("binary");
      const data = new TextDecoder("utf-8", { fatal: true }).decode(bytes, { stream: true }); // stream: the cut may split a character
      out.push({ name, data, truncated: f.size > room });
    } catch {
      fail(t("chat.attach.notText"));
    }
  }
  return { list: out, errors };
}

function base64(f: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result).split(",", 2)[1] ?? "");
    r.onerror = () => reject(r.error ?? new Error("read failed"));
    r.readAsDataURL(f);
  });
}
