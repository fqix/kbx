// How a connection reaches its cluster: the mode and its fields, shared by the
// dialogs that create and edit a connection.
import { useState } from "react";
import { ConnectionService, type Connection, type TestResult } from "@/api";
import { Field, Notice, ProgressSteps, SuggestInput } from "@/components/common";
import { Input } from "@/components/ui/input";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useLoad } from "@/hooks";
import { useT, type MessageKey } from "@/i18n";
import { MODES, MODE_LABELS, type Mode } from "@/types";
import { splitArgs } from "@/utils";

const HINTS: Record<Mode, MessageKey> = {
  direct: "connection.modes.directHint",
  "ssh-tunnel": "connection.modes.sshTunnelHint",
};

/** One of a few ways to reach the cluster, with a hint for the chosen one. */
export function RoutePicker<T extends string>({ value, onChange, options }: { value: T; onChange: (v: T) => void; options: { value: T; label: string; hint: string }[] }) {
  return (
    <div className="flex flex-col gap-1.5">
      <Tabs value={value} onValueChange={(v) => onChange(v as T)}>
        <TabsList className="w-full">
          {options.map((o) => (
            <TabsTrigger key={o.value} value={o.value}>
              {o.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <p className="text-xs text-muted-foreground">{options.find((o) => o.value === value)?.hint}</p>
    </div>
  );
}

/** The modes as options of a RoutePicker. */
export function useModeOptions(): { value: Mode; label: string; hint: string }[] {
  const t = useT();
  return MODES.map((m) => ({ value: m, label: MODE_LABELS[m], hint: t(HINTS[m]) }));
}

/** The SSH host of an SSH tunnel. */
export function HostFields({ conn, set }: { conn: Connection; set: (patch: Partial<Connection>) => void }) {
  const t = useT();
  const sshHosts = useLoad(() => ConnectionService.SSHHosts());
  const [typed, setTyped] = useState(""); // splitting drops the space being typed
  const saved = (conn.ssh?.extra_args ?? []).join(" ");
  const args = splitArgs(typed).join(" ") === saved ? typed : saved; // they also change in the YAML view
  if (conn.mode === "direct") return null;
  return (
    <div className="grid grid-cols-2 gap-4">
      <Field label={t("connection.dialog.sshHost")} hint={t("connection.dialog.sshHostHint")}>
        <SuggestInput id="ssh-hosts" value={conn.ssh?.host ?? ""} options={sshHosts.data ?? []} onChange={(v) => set({ ssh: { ...conn.ssh!, host: v } })} />
      </Field>
      <Field label={t("connection.dialog.port")} hint={t("connection.dialog.portHint")}>
        <Input inputMode="numeric" value={conn.ssh?.port || ""} onChange={(e) => set({ ssh: { ...conn.ssh!, port: Number(e.target.value) || 0 } })} />
      </Field>
      <Field label={t("connection.dialog.proxyCommand")} hint={t("connection.dialog.proxyCommandHint")} className="col-span-2">
        <Input
          className="font-mono text-xs"
          placeholder="nc -X 5 -x 127.0.0.1:1080 %h %p"
          value={conn.ssh?.proxy_command ?? ""}
          onChange={(e) => set({ ssh: { ...conn.ssh!, proxy_command: e.target.value } })}
        />
      </Field>
      <Field label={t("connection.dialog.sshArgs")} hint={t("connection.dialog.sshArgsHint")} className="col-span-2">
        <Input
          value={args}
          onChange={(e) => {
            setTyped(e.target.value);
            set({ ssh: { ...conn.ssh!, extra_args: splitArgs(e.target.value) } });
          }}
        />
      </Field>
    </div>
  );
}

/** The steps and result of testing a connection before it is saved. */
export function DraftTest({ steps, running, result }: { steps: string[]; running: boolean; result: TestResult | null }) {
  const t = useT();
  if (!running && steps.length === 0 && !result) return null;
  return (
    <div className="flex flex-col gap-2 rounded-md border p-3">
      <ProgressSteps steps={steps} running={running} />
      {result?.ok && <Notice kind="success">{t("connection.dialog.connected", { version: result.version, platform: result.platform })}</Notice>}
      {result && !result.ok && (
        <Notice kind="error">
          <pre className="selectable max-h-24 overflow-auto font-mono text-xs whitespace-pre-wrap">{result.error}</pre>
        </Notice>
      )}
    </div>
  );
}
