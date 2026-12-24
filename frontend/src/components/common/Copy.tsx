// Copying a value: the button for it, and a value with the button beside it.
import { useEffect, useState, type ReactNode } from "react";
import { Clipboard } from "@wailsio/runtime";
import { CheckIcon, CopyIcon } from "lucide-react";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";

/** Copies text; what was copied is returned for a moment, to say so. */
export function useCopy(): [copied: string, copy: (text: string) => void] {
  const [copied, setCopied] = useState("");
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(""), 1500);
    return () => window.clearTimeout(timer);
  }, [copied]);
  return [copied, (text) => void Clipboard.SetText(text).then(() => setCopied(text))];
}

/** name says what is copied where the value itself is too long to read out. */
export function CopyButton({ value, name = value }: { value: string; name?: string }) {
  const t = useT();
  const [last, copy] = useCopy();
  const copied = last === value;
  return (
    <Tip label={t(copied ? "common.copied" : "common.copy")}>
      <button
        className="shrink-0 rounded p-0.5 align-middle text-muted-foreground transition-colors outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
        aria-label={copied ? t("common.copied") : t("common.copyValue", { value: name })}
        onClick={() => copy(value)}
      >
        {copied ? <CheckIcon className="size-3 text-success" /> : <CopyIcon className="size-3" />}
      </button>
    </Tip>
  );
}

/** A value, shown as children if it has a look of its own, with a button to copy it. */
export function Copyable({ value, children }: { value: string; children?: ReactNode }) {
  return (
    <span>
      {children ?? value} <CopyButton value={value} />
    </span>
  );
}
