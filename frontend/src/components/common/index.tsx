// Small building blocks shared by pages and dialogs.
import { ReactNode, useEffect, useState } from "react";
import { AlertCircleIcon, CableIcon, CheckCircle2Icon, LoaderCircleIcon, ServerIcon, SquareTerminalIcon, TriangleAlertIcon } from "lucide-react";
import { Label } from "@/components/ui/label";
import { ColoredLine, useTokens } from "@/components/common/HighlightedText";
import { t, useT } from "@/i18n";
import { cn } from "@/utils";
import type { Change } from "@/api";
import type { ConnStatus, Mode } from "@/types";

/** A labelled form row with an optional hint below the control. */
export function Field(props: { label: string; hint?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn("flex flex-col gap-1.5", props.className)}>
      <Label>{props.label}</Label>
      {props.children}
      {props.hint && <p className="text-xs text-muted-foreground">{props.hint}</p>}
    </div>
  );
}

/** Inline message bar with subtle tinted border. */
export function Notice(props: { kind: "error" | "warning" | "success" | "info"; children: ReactNode; className?: string }) {
  const Icon = { error: AlertCircleIcon, warning: TriangleAlertIcon, success: CheckCircle2Icon, info: AlertCircleIcon }[props.kind];
  return (
    <div
      className={cn(
        "flex items-start gap-2.5 rounded-lg border px-3 py-2 text-[13px]",
        props.kind === "error" && "border-destructive/25 bg-destructive/8 text-destructive",
        props.kind === "warning" && "border-warning/25 bg-warning/8 text-warning",
        props.kind === "success" && "border-success/25 bg-success/8 text-success",
        props.kind === "info" && "border-border/70 bg-muted/45 text-muted-foreground",
        props.className,
      )}
    >
      <Icon className="mt-0.5 size-4 shrink-0" />
      <div className="min-w-0 flex-1 break-words">{props.children}</div>
    </div>
  );
}

/** Lists the steps of a running or finished operation. */
export function ProgressSteps(props: { steps: string[]; running: boolean }) {
  useT();
  if (props.steps.length === 0 && !props.running) return null;
  return (
    <ol className="space-y-1 text-xs text-muted-foreground">
      {props.steps.map((s, i) => (
        <li key={i} className="flex items-center gap-2">
          <CheckCircle2Icon className="size-3.5 text-success" />
          {s}
        </li>
      ))}
      {props.running && (
        <li className="flex items-center gap-2">
          <LoaderCircleIcon className="size-3.5 animate-spin text-primary" />
          {t("common.working")}
        </li>
      )}
    </ol>
  );
}

/** The icon for a connection mode. */
export function ModeIcon({ mode, className }: { mode: string; className?: string }) {
  const Icon = { direct: ServerIcon, "ssh-tunnel": CableIcon, "ssh-kubectl": SquareTerminalIcon }[mode as Mode] ?? ServerIcon;
  return <Icon className={cn("size-4 text-muted-foreground", className)} />;
}

/** Connection status dot: glowing emerald when it works, coral after a failure, turning while it is tried. */
export function StatusDot({ status }: { status?: ConnStatus["state"] }) {
  if (!status) return null;
  if (status === "testing" || status === "connecting") return <LoaderCircleIcon className="size-3 shrink-0 animate-spin text-primary" />;
  return (
    <span
      className={cn(
        "inline-block size-2 shrink-0 rounded-full",
        status === "ok"
          ? "bg-success shadow-[0_0_6px_color-mix(in_oklab,var(--success)_65%,transparent)]"
          : "bg-destructive shadow-[0_0_6px_color-mix(in_oklab,var(--destructive)_65%,transparent)]",
      )}
    />
  );
}

/** Counts down to the next automatic attempt to connect. */
export function RetryIn({ at }: { at: number }) {
  const t = useT();
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 500);
    return () => window.clearInterval(timer);
  }, []);
  return <>{t("shell.sidebar.retryIn", { seconds: Math.max(1, Math.ceil((at - now) / 1000)) })}</>;
}

/** A text input with suggestions; free text is allowed. */
export function SuggestInput(props: { id: string; value: string; options: string[]; placeholder?: string; onChange: (v: string) => void; className?: string }) {
  return (
    <>
      <input
        spellCheck={false}
        autoCorrect="off"
        autoCapitalize="off"
        list={props.id}
        value={props.value}
        placeholder={props.placeholder}
        onChange={(e) => props.onChange(e.target.value)}
        className={cn(
          "h-8.5 w-full rounded-lg border border-input/90 bg-background/60 px-3 text-[13px] shadow-2xs transition-[color,border-color,box-shadow] outline-none placeholder:text-muted-foreground/80 focus-visible:border-primary/60 focus-visible:ring-[3px] focus-visible:ring-primary/18",
          props.className,
        )}
      />
      <datalist id={props.id}>
        {props.options.map((o) => (
          <option key={o} value={o} />
        ))}
      </datalist>
    </>
  );
}

/** A unified diff of YAML: added and removed lines are marked, their text has the colors of the YAML editor. */
export function DiffView(props: { diff: string; className?: string }) {
  const tokens = useTokens(props.diff, "diff");
  return (
    <pre className={cn("selectable overflow-auto rounded-md border bg-muted/30 py-2 font-mono text-xs leading-relaxed [font-variant-ligatures:none]", props.className)}>
      {props.diff.split("\n").map((line, i) => {
        const color = line.startsWith("+") ? "text-success" : line.startsWith("-") ? "text-destructive" : line.startsWith("@@") ? "text-muted-foreground" : "";
        const yaml = tokens?.[i];
        return (
          <div key={i} className={cn("px-3", line.startsWith("+") && "bg-success/10", line.startsWith("-") && "bg-destructive/10", !yaml && color)}>
            {yaml ? (
              <>
                <span className={color}>{line[0]}</span>
                <ColoredLine line={line.slice(1)} tokens={yaml} />
              </>
            ) : (
              line || " "
            )}
          </div>
        );
      })}
    </pre>
  );
}

/** What a write did (or would do, in a dry run) to each object. */
export function ChangeList(props: { changes: Change[] }) {
  useT();
  return (
    <div className="flex flex-col gap-3">
      {props.changes.map((c, i) => (
        <div key={i} className="flex flex-col gap-1">
          <div className="text-sm">
            <span className="font-medium">
              {c.kind}/{c.name}
            </span>
            {c.namespace && <span className="text-muted-foreground">{t("shell.change.inNamespace", { namespace: c.namespace })}</span>}
            <span className="text-muted-foreground">: {c.action}{c.dry_run ? t("shell.change.preview") : ""}</span>
          </div>
          {c.diff && <DiffView diff={c.diff} className="max-h-72" />}
        </div>
      ))}
    </div>
  );
}
