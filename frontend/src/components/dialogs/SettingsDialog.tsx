// Settings dialog with a sidebar of sections; MCP holds the kbx-mcp permissions (DBX settings layout).
import { useEffect, useState } from "react";
import { BotIcon, CopyIcon, InfoIcon, WrenchIcon } from "lucide-react";
import { Clipboard } from "@wailsio/runtime";
import { MCPService, errorMessage, type ConnPolicy, type MCPPolicy, type MCPStatus } from "@/api";
import { Field, Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useLoad } from "@/hooks";
import { cn, joinList, splitList } from "@/utils";

export type SettingsSection = "mcp" | "tools" | "about";

const SECTIONS: { id: SettingsSection; label: string; icon: React.ReactNode }[] = [
  { id: "mcp", label: "MCP access", icon: <BotIcon /> },
  { id: "tools", label: "MCP tools", icon: <WrenchIcon /> },
  { id: "about", label: "About", icon: <InfoIcon /> },
];

export function SettingsDialog(props: { section: SettingsSection; onClose: () => void; onSaved: () => void }) {
  const [section, setSection] = useState<SettingsSection>(props.section);
  const settings = useLoad(() => MCPService.Settings());
  const status = useLoad(() => MCPService.Status());
  const [policy, setPolicy] = useState<MCPPolicy | null>(null);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [dirty, setDirty] = useState(false);

  useEffect(() => {
    if (settings.data) setPolicy(structuredClone(settings.data.policy));
  }, [settings.data]);

  const change = (p: Partial<MCPPolicy>) => {
    setSaved(false);
    setDirty(true);
    setPolicy((cur) => (cur ? { ...cur, ...p } : cur));
  };

  const save = async () => {
    if (!policy) return;
    setError("");
    try {
      await MCPService.SaveSettings(policy);
      setSaved(true);
      setDirty(false);
      props.onSaved();
      await settings.reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="h-[620px] gap-0 p-0 sm:max-w-[880px]">
        <div className="flex min-h-0 flex-1">
          <nav className="flex w-48 shrink-0 flex-col gap-0.5 border-r bg-sidebar p-2 pt-4">
            <DialogTitle className="px-2 pb-3 text-sm">Settings</DialogTitle>
            {SECTIONS.map((s) => (
              <button
                key={s.id}
                onClick={() => setSection(s.id)}
                className={cn("flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-sidebar-accent [&_svg]:size-4 [&_svg]:text-muted-foreground", section === s.id && "bg-sidebar-accent font-medium")}
              >
                {s.icon}
                {s.label}
              </button>
            ))}
          </nav>
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="min-h-0 flex-1 overflow-y-auto p-6">
              {!policy || !settings.data ? (
                settings.error ? <Notice kind="error">{settings.error}</Notice> : <p className="text-muted-foreground">Loading…</p>
              ) : section === "mcp" ? (
                <AccessSection policy={policy} settings={settings.data} change={change} />
              ) : section === "tools" ? (
                <ToolsSection policy={policy} allTools={settings.data.all_tools ?? []} writeTools={settings.data.write_tools ?? []} change={change} />
              ) : (
                <AboutSection status={status.data} onChanged={() => void status.reload()} />
              )}
            </div>
            {section !== "about" && (
              <div className="flex items-center gap-2 border-t px-6 py-3">
                {error && <Notice kind="error" className="flex-1 py-1">{error}</Notice>}
                {saved && !error && <span className="flex-1 text-xs text-success">Saved. kbx-mcp applies it on its next call; tool changes need a reconnect in the client.</span>}
                {!saved && !error && <span className="flex-1 text-xs text-muted-foreground">{dirty ? "Unsaved changes" : ""}</span>}
                <Button variant="outline" onClick={props.onClose}>
                  Close
                </Button>
                <Button disabled={!dirty} onClick={() => void save()}>
                  Save
                </Button>
              </div>
            )}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function AccessSection(props: { policy: MCPPolicy; settings: NonNullable<ReturnType<typeof useLoad<Awaited<ReturnType<typeof MCPService.Settings>>>>["data"]>; change: (p: Partial<MCPPolicy>) => void }) {
  const { policy, settings, change } = props;
  const allowed = policy.allowed_connections ?? [];
  const connPolicy = (id: string): ConnPolicy => policy.connections?.[id] ?? {};
  const setConn = (id: string, p: Partial<ConnPolicy>) => change({ connections: { ...(policy.connections ?? {}), [id]: { ...connPolicy(id), ...p } } });
  const toggleConn = (id: string, on: boolean) => change({ allowed_connections: on ? [...allowed, id] : allowed.filter((x) => x !== id) });

  return (
    <div className="flex flex-col gap-5">
      <div>
        <h3 className="font-semibold">Access mode</h3>
        <div className="mt-2 grid grid-cols-2 gap-2">
          {[
            { v: "read_only", t: "Read-only", d: "Recommended. Every tool is read-only." },
            { v: "read_write", t: "Read-write", d: "Lets the write tools you enable under Tools change clusters. Production and read-only connections stay read-only." },
          ].map((o) => {
            const active = (policy.mode || "read_only") === o.v;
            return (
              <button key={o.v} onClick={() => change({ mode: o.v })} className={cn("rounded-lg border px-3 py-2 text-left", active ? "border-primary bg-accent" : "hover:bg-accent/50")}>
                <div className="text-sm font-medium">{o.t}</div>
                <div className="text-xs text-muted-foreground">{o.d}</div>
              </button>
            );
          })}
        </div>
      </div>

      <div>
        <h3 className="font-semibold">Connections</h3>
        <p className="text-xs text-muted-foreground">Only enabled connections are visible to MCP clients. New connections are never exposed automatically.</p>
        <div className="mt-2 divide-y rounded-lg border">
          {(settings.connections ?? []).length === 0 && <p className="p-4 text-sm text-muted-foreground">No connections yet.</p>}
          {(settings.connections ?? []).map((c) => {
            const on = allowed.includes(c.id);
            const cp = connPolicy(c.id);
            return (
              <div key={c.id} className="p-3">
                <div className="flex items-center gap-2">
                  <Switch checked={on} onCheckedChange={(v) => toggleConn(c.id, v)} />
                  <span className="font-medium">{c.name}</span>
                  {c.env && <Badge>{c.env}</Badge>}
                  {c.production && <Badge variant="destructive">production · read-only</Badge>}
                </div>
                {on && (
                  <div className="mt-3 grid grid-cols-2 gap-3 pl-11">
                    <Field label="Namespaces" hint="Comma separated; empty allows all.">
                      <ListInput value={cp.namespaces} placeholder="all" onChange={(v) => setConn(c.id, { namespaces: v })} />
                    </Field>
                    <Field label="Denied resources" hint="e.g. secrets, widgets.example.com">
                      <ListInput value={cp.denied_resources} placeholder="none" onChange={(v) => setConn(c.id, { denied_resources: v })} />
                    </Field>
                    {!c.production && (
                      <Label className="font-normal">
                        <Checkbox checked={!!cp.read_only} onCheckedChange={(v) => setConn(c.id, { read_only: v === true })} />
                        Read-only
                      </Label>
                    )}
                    <Label className="font-normal">
                      <Checkbox checked={!!cp.show_secret_values} onCheckedChange={(v) => setConn(c.id, { show_secret_values: v === true })} />
                      Show Secret values (masked by default)
                    </Label>
                  </div>
                )}
              </div>
            );
          })}
        </div>
        <p className="mt-2 text-xs text-muted-foreground">With namespaces set, cluster-scoped reads are limited to {joinList(settings.default_cluster_scoped)}.</p>
      </div>
    </div>
  );
}

/** A comma-separated list input; keeps the raw text so typing commas works. */
function ListInput(props: { value?: string[] | null; placeholder: string; onChange: (v: string[]) => void }) {
  const [text, setText] = useState(() => joinList(props.value));
  return (
    <Input
      value={text}
      placeholder={props.placeholder}
      onChange={(e) => {
        setText(e.target.value);
        props.onChange(splitList(e.target.value));
      }}
    />
  );
}

function ToolsSection(props: { policy: MCPPolicy; allTools: string[]; writeTools: string[]; change: (p: Partial<MCPPolicy>) => void }) {
  const tools = props.policy.allowed_tools ?? null;
  const readTools = props.allTools.filter((t) => !props.writeTools.includes(t));
  const toggle = (t: string, on: boolean) => {
    const cur = tools ?? [...readTools];
    props.change({ allowed_tools: on ? [...cur, t] : cur.filter((x) => x !== t) });
  };
  const writeEnabled = (tools ?? []).some((t) => props.writeTools.includes(t));
  const group = (title: string, list: string[]) => (
    <div className="flex flex-col gap-2">
      <h4 className="text-xs font-medium text-muted-foreground">{title}</h4>
      <div className="grid grid-cols-2 gap-2">
        {list.map((t) => (
          <Label key={t} className="rounded-md border px-3 py-2 font-mono text-xs font-normal">
            <Checkbox disabled={tools === null} checked={tools === null ? readTools.includes(t) : tools.includes(t)} onCheckedChange={(v) => toggle(t, v === true)} />
            {t}
          </Label>
        ))}
      </div>
    </div>
  );
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">Tools</h3>
        <p className="text-xs text-muted-foreground">Tools that are switched off are not offered to MCP clients at all.</p>
      </div>
      <Label className="font-normal">
        <Switch checked={tools === null} onCheckedChange={(v) => props.change({ allowed_tools: v ? null : [...readTools] })} />
        Default tool set (all read-only tools)
      </Label>
      {group("Read", readTools)}
      {group("Write: change clusters, on connections that are not read-only", props.writeTools)}
      {writeEnabled && (props.policy.mode || "read_only") !== "read_write" && (
        <Notice kind="warning">Write tools are enabled but the access mode is read-only, so every write is refused. Switch to read-write under MCP access.</Notice>
      )}
    </div>
  );
}

function AboutSection({ status, onChanged }: { status?: MCPStatus; onChanged: () => void }) {
  const [installing, setInstalling] = useState(false);
  const [installError, setInstallError] = useState("");
  if (!status) return <p className="text-muted-foreground">Checking…</p>;
  const needsInstall = !status.installed || !status.version_matches;
  const install = async () => {
    setInstalling(true);
    setInstallError("");
    try {
      await MCPService.Install();
      onChanged();
    } catch (e) {
      setInstallError(errorMessage(e));
    } finally {
      setInstalling(false);
    }
  };
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">kbx {status.app_version}</h3>
      </div>
      <div className="flex flex-col gap-2 text-sm">
        <div className="flex items-center gap-2">
          kbx-mcp {status.installed ? <Badge variant="success">installed {status.version}</Badge> : <Badge variant="destructive">not installed</Badge>}
          {status.installed && !status.version_matches && <Badge>differs from this app</Badge>}
          <code className="selectable font-mono text-xs text-muted-foreground">{status.path}</code>
        </div>
        <div className="flex items-center gap-2">
          Agent packages {status.agents_found ? <Badge variant="success">found</Badge> : <Badge variant="destructive">missing</Badge>}
          <code className="selectable font-mono text-xs text-muted-foreground">{status.agent_dir}</code>
        </div>
        {status.error && <Notice kind="warning">{status.error}</Notice>}
        {status.can_install && needsInstall && (
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={installing} onClick={() => void install()}>
              {status.installed ? "Update kbx-mcp" : "Install kbx-mcp"}
            </Button>
            <span className="text-xs text-muted-foreground">Copies kbx-mcp to ~/.kbx/bin and the agent packages to ~/.kbx/agent.</span>
          </div>
        )}
        {!status.can_install && needsInstall && <p className="text-xs text-muted-foreground">This is a development build without a bundled kbx-mcp; build it with scripts/package-macos.sh.</p>}
        {installError && <Notice kind="error">{installError}</Notice>}
      </div>
      <div className="flex flex-col gap-2">
        <p className="text-sm text-muted-foreground">To use kbx from Claude Code, run this in a terminal (kbx does not change your Claude Code settings itself):</p>
        <div className="flex items-center gap-2">
          <code className="selectable min-w-0 flex-1 truncate rounded-md bg-muted px-2 py-1.5 font-mono text-xs">{status.command}</code>
          <Button variant="outline" size="sm" onClick={() => void Clipboard.SetText(status.command)}>
            <CopyIcon /> Copy
          </Button>
        </div>
      </div>
    </div>
  );
}
