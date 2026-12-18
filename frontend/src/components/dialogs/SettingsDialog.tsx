// Settings dialog with a sidebar of sections: General (kbx's own settings),
// MCP (the kbx-mcp permissions) and About (DBX settings layout).
import { useEffect, useState } from "react";
import { BotIcon, CopyIcon, FolderOpenIcon, InfoIcon, PuzzleIcon, RefreshCwIcon, SlidersHorizontalIcon, Trash2Icon, WrenchIcon } from "lucide-react";
import { Clipboard } from "@wailsio/runtime";
import { AppService, MCPService, PluginService, errorMessage, type PluginView, type ConnPolicy, type MCPPolicy, type MCPStatus, type SyncResult } from "@/api";
import { Field, Notice } from "@/components/common";
import { UpdatesPanel } from "@/components/common/Updates";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useLoad } from "@/hooks";
import { THEMES, type Theme } from "@/styles/themes";
import { cn, joinList, splitList } from "@/utils";

export type SettingsSection = "general" | "plugins" | "mcp" | "tools" | "about";

const SECTIONS: { id: SettingsSection; label: string; icon: React.ReactNode }[] = [
  { id: "general", label: "General", icon: <SlidersHorizontalIcon /> },
  { id: "plugins", label: "Plugins", icon: <PuzzleIcon /> },
  { id: "mcp", label: "MCP access", icon: <BotIcon /> },
  { id: "tools", label: "MCP tools", icon: <WrenchIcon /> },
  { id: "about", label: "About", icon: <InfoIcon /> },
];

export function SettingsDialog(props: { section: SettingsSection; theme: Theme; onTheme: (id: string) => void; onClose: () => void; onSaved: () => void }) {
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
              {section === "general" ? (
                <GeneralSection onSaved={props.onSaved} theme={props.theme} onTheme={props.onTheme} />
              ) : section === "plugins" ? (
                <PluginsSection onChanged={props.onSaved} />
              ) : !policy || !settings.data ? (
                settings.error ? <Notice kind="error">{settings.error}</Notice> : <p className="text-muted-foreground">Loading…</p>
              ) : section === "mcp" ? (
                <AccessSection policy={policy} settings={settings.data} change={change} />
              ) : section === "tools" ? (
                <ToolsSection policy={policy} allTools={settings.data.all_tools ?? []} writeTools={settings.data.write_tools ?? []} change={change} />
              ) : (
                <AboutSection status={status.data} onChanged={() => void status.reload()} />
              )}
            </div>
            {section !== "about" && section !== "general" && section !== "plugins" && (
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
      <div className="flex flex-col gap-2">
        <h3 className="font-semibold">kbx {status.app_version}</h3>
        <UpdatesPanel />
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

/** kbx's own settings: the node shell image and the kubeconfigs to keep in sync. */
function GeneralSection({ onSaved, theme, onTheme }: { onSaved: () => void; theme: Theme; onTheme: (id: string) => void }) {
  const settings = useLoad(() => AppService.Settings());
  const [image, setImage] = useState("");
  const [paths, setPaths] = useState("");
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [result, setResult] = useState<SyncResult | null>(null);

  useEffect(() => {
    if (!settings.data) return;
    setImage(settings.data.node_shell_image ?? "");
    setPaths((settings.data.kubeconfig_sync ?? []).join("\n"));
  }, [settings.data]);

  const save = async () => {
    setError("");
    try {
      await AppService.SaveSettings({ node_shell_image: image.trim(), kubeconfig_sync: splitList(paths) });
      setDirty(false);
      setSaved(true);
      onSaved();
      return true;
    } catch (e) {
      setError(errorMessage(e));
      return false;
    }
  };
  const sync = async () => {
    if (dirty && !(await save())) return;
    setSyncing(true);
    setResult(null);
    try {
      setResult(await AppService.SyncKubeconfigs());
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSyncing(false);
    }
  };

  if (settings.error) return <Notice kind="error">{settings.error}</Notice>;
  if (!settings.data) return <p className="text-muted-foreground">Loading…</p>;
  return (
    <div className="flex flex-col gap-6">
      <div>
        <h3 className="font-semibold">Theme</h3>
        <p className="mt-1 text-sm text-muted-foreground">Colors the whole app, the charts, the terminals and the logs. It applies at once.</p>
        <div className="mt-2 grid grid-cols-4 gap-2">
          {THEMES.map((t) => (
            <ThemeSwatch key={t.id} theme={t} selected={t.id === theme.id} onSelect={() => onTheme(t.id)} />
          ))}
        </div>
      </div>
      <div>
        <h3 className="font-semibold">Kubeconfig sync</h3>
        <p className="mt-1 text-sm text-muted-foreground">
          Files or folders (one per line). Every context in them becomes a connection, kept up to date every 30 seconds: new contexts are added, changed ones updated,
          removed ones removed. Connections you created or imported yourself are not touched.
        </p>
        <textarea
          className="mt-2 h-24 w-full rounded-md border bg-transparent px-3 py-2 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
          placeholder={"~/.kube/config\n~/.kube/clusters"}
          value={paths}
          onChange={(e) => {
            setPaths(e.target.value);
            setDirty(true);
            setSaved(false);
          }}
        />
        <div className="mt-2 flex items-center gap-2">
          <Button variant="outline" size="sm" disabled={syncing} onClick={() => void sync()}>
            <RefreshCwIcon className={cn(syncing && "animate-spin")} /> Sync now
          </Button>
          {result && (
            <span className="text-xs text-muted-foreground">
              {result.added?.length ?? 0} added, {result.updated?.length ?? 0} updated, {result.removed?.length ?? 0} removed
            </span>
          )}
        </div>
        {(result?.errors ?? []).map((e) => (
          <Notice key={e} kind="warning" className="mt-2">
            {e}
          </Notice>
        ))}
      </div>
      <div>
        <h3 className="font-semibold">Node shell image</h3>
        <p className="mt-1 text-sm text-muted-foreground">The image of the privileged pod a node shell runs in; it needs sh and nsenter. Empty uses {settings.data.default_node_shell_image}.</p>
        <Input
          className="mt-2 font-mono text-xs"
          placeholder={settings.data.default_node_shell_image}
          value={image}
          onChange={(e) => {
            setImage(e.target.value);
            setDirty(true);
            setSaved(false);
          }}
        />
      </div>
      <div className="flex items-center gap-2 border-t pt-4">
        {error && <Notice kind="error" className="flex-1 py-1">{error}</Notice>}
        {saved && !error && <span className="flex-1 text-xs text-success">Saved.</span>}
        {!saved && !error && <span className="flex-1 text-xs text-muted-foreground">{dirty ? "Unsaved changes" : ""}</span>}
        <Button disabled={!dirty} onClick={() => void save()}>
          Save
        </Button>
      </div>
    </div>
  );
}

/** A theme as a small preview: sidebar, background, text and accent colors. */
function ThemeSwatch({ theme, selected, onSelect }: { theme: Theme; selected: boolean; onSelect: () => void }) {
  // the stylesheet's own light and dark palettes, for the two themes without one
  const p = theme.palette ?? (theme.dark
    ? { background: "#0a0a0a", sidebar: "#171717", foreground: "#fafafa", mutedForeground: "#a3a3a3", primary: "#e5e5e5", border: "#262626", success: "#22c55e", info: "#60a5fa" }
    : { background: "#ffffff", sidebar: "#fafafa", foreground: "#0a0a0a", mutedForeground: "#737373", primary: "#171717", border: "#e5e5e5", success: "#16a34a", info: "#2563eb" });
  return (
    <button onClick={onSelect} className={cn("overflow-hidden rounded-lg border-2 text-left transition-colors", selected ? "border-ring" : "border-transparent hover:border-border")}>
      <div className="flex h-14" style={{ background: p.background }}>
        <div className="w-4 border-r" style={{ background: p.sidebar, borderColor: p.border }} />
        <div className="flex flex-1 flex-col justify-center gap-1 px-2">
          <div className="h-1.5 w-3/4 rounded" style={{ background: p.foreground }} />
          <div className="h-1.5 w-1/2 rounded" style={{ background: p.mutedForeground }} />
          <div className="flex gap-1">
            <div className="size-2 rounded-full" style={{ background: p.primary }} />
            <div className="size-2 rounded-full" style={{ background: p.success }} />
            <div className="size-2 rounded-full" style={{ background: p.info }} />
          </div>
        </div>
      </div>
      <div className="px-2 py-1 text-xs">{theme.name}</div>
    </button>
  );
}

/** Installed plugins: install from a folder, approve their permissions, turn them on or off, remove. */
function PluginsSection({ onChanged }: { onChanged: () => void }) {
  const plugins = useLoad(() => PluginService.List());
  const [error, setError] = useState("");
  const [approving, setApproving] = useState<PluginView | null>(null);
  const [logs, setLogs] = useState<{ name: string; lines: string[] } | null>(null);
  const act = async (f: () => Promise<unknown>) => {
    setError("");
    try {
      await f();
      await plugins.reload();
      onChanged();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const install = () =>
    act(async () => {
      const name = await PluginService.Install();
      if (!name) return;
      const list = (await PluginService.List()) ?? [];
      const p = list.find((x) => x.name === name);
      if (p?.needs_approval) setApproving(p);
    });
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">Plugins</h3>
        <p className="mt-1 text-sm text-muted-foreground">
          Plugins are programs that add details panels, actions and commands. They reach the cluster only through kbx, within the permissions you approve, never on
          production connections for changes, and never see credentials. They run as you on this computer, so install only plugins you trust.
        </p>
        <Button variant="outline" size="sm" className="mt-2" onClick={() => void install()}>
          <FolderOpenIcon /> Install from a folder
        </Button>
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {plugins.error && <Notice kind="error">{plugins.error}</Notice>}
      {(plugins.data ?? []).length === 0 && plugins.data && <p className="text-sm text-muted-foreground">No plugins installed.</p>}
      {(plugins.data ?? []).map((p) => (
        <div key={p.name} className="rounded-lg border p-3">
          <div className="flex items-center gap-2">
            <span className="font-medium">{p.name}</span>
            <span className="text-xs text-muted-foreground">{p.version}</span>
            {p.error ? (
              <Badge variant="destructive">broken</Badge>
            ) : p.needs_approval ? (
              <Badge variant="warning">needs approval</Badge>
            ) : p.enabled ? (
              <Badge variant="success">on</Badge>
            ) : (
              <Badge>off</Badge>
            )}
            <div className="flex-1" />
            {!p.error && p.needs_approval && (
              <Button size="xs" onClick={() => setApproving(p)}>
                Review and approve
              </Button>
            )}
            {!p.error && !p.needs_approval && <Switch checked={p.enabled} onCheckedChange={(v) => void act(() => PluginService.SetEnabled(p.name, v))} />}
            <Button variant="ghost" size="xs" onClick={() => void PluginService.Logs(p.name).then((l) => setLogs({ name: p.name, lines: l ?? [] }))}>
              Logs
            </Button>
            <Button variant="ghost" size="icon-sm" title="Remove" onClick={() => void act(() => PluginService.Remove(p.name))}>
              <Trash2Icon className="text-destructive" />
            </Button>
          </div>
          {p.error ? <p className="mt-1 text-xs text-destructive">{p.error}</p> : <p className="mt-1 text-sm text-muted-foreground">{p.description}</p>}
          {logs?.name === p.name && (
            <pre className="mt-2 max-h-40 overflow-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">{logs.lines.join("\n") || "(no output)"}</pre>
          )}
        </div>
      ))}
      {approving && (
        <Dialog open onOpenChange={(o) => !o && setApproving(null)}>
          <DialogContent>
            <DialogTitle>Approve {approving.name}?</DialogTitle>
            <div className="flex flex-col gap-2 text-sm">
              <p className="text-muted-foreground">{approving.description}</p>
              <PermList title="It may read" items={approving.permissions?.read} />
              <PermList title="It may change (only in actions you confirm, never on production)" items={approving.permissions?.write} />
              <PermList title="It adds panels for" items={(approving.contributes?.details ?? []).map((d) => (d.group ? `${d.group}/` : "") + d.kind)} />
              <PermList title="Actions" items={(approving.contributes?.actions ?? []).map((a) => `${a.title}${a.write ? " (changes the cluster)" : ""}`)} />
              <PermList title="Commands" items={(approving.contributes?.commands ?? []).map((c) => c.title)} />
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setApproving(null)}>
                Cancel
              </Button>
              <Button
                onClick={() =>
                  void act(() => PluginService.Approve(approving.name)).then(() => {
                    setApproving(null);
                  })
                }
              >
                Approve and turn on
              </Button>
            </div>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function PermList({ title, items }: { title: string; items?: string[] | null }) {
  if (!items || items.length === 0) return null;
  return (
    <div>
      <div className="text-xs font-medium text-muted-foreground">{title}</div>
      <div className="mt-1 flex flex-wrap gap-1">
        {items.map((i) => (
          <Badge key={i} variant="secondary" className="font-mono font-normal">
            {i}
          </Badge>
        ))}
      </div>
    </div>
  );
}
