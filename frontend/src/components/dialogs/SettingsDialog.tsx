// Settings dialog with a sidebar of sections: General (Theseus's own settings),
// AI chat, MCP (the theseus-mcp permissions) and About (DBX settings layout).
import { useEffect, useState } from "react";
import { BotIcon, FolderOpenIcon, InfoIcon, BotMessageSquareIcon, PuzzleIcon, RefreshCwIcon, SlidersHorizontalIcon, Trash2Icon, WrenchIcon } from "lucide-react";
import { AppService, MCPService, PluginService, errorMessage, type PluginView, type MCPPolicy, type MCPStatus, type SyncResult } from "@/api";
import { Notice } from "@/components/common";
import { MCPClientSetup } from "@/components/common/MCPClientSetup";
import { UpdatesPanel } from "@/components/common/Updates";
import { ChatSettingsSection } from "@/components/dialogs/ChatSettingsSection";
import { ConnectionAccess, policiesOf } from "@/components/dialogs/ConnectionAccess";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { useLoad } from "@/hooks";
import { useI18n, useT, type LangSetting, type MessageKey } from "@/i18n";
import { THEMES, type Theme } from "@/styles/themes";
import { cn, splitList } from "@/utils";

export type SettingsSection = "general" | "plugins" | "chat" | "mcp" | "tools" | "about";

const SECTIONS: { id: SettingsSection; label: MessageKey; icon: React.ReactNode }[] = [
  { id: "general", label: "settings.sections.general", icon: <SlidersHorizontalIcon /> },
  { id: "plugins", label: "settings.sections.plugins", icon: <PuzzleIcon /> },
  { id: "chat", label: "settings.sections.chat", icon: <BotMessageSquareIcon /> },
  { id: "mcp", label: "settings.sections.mcp", icon: <BotIcon /> },
  { id: "tools", label: "settings.sections.tools", icon: <WrenchIcon /> },
  { id: "about", label: "settings.sections.about", icon: <InfoIcon /> },
];

export function SettingsDialog(props: { section: SettingsSection; theme: Theme; onTheme: (id: string) => void; onClose: () => void; onSaved: () => void; onMCPChanged: () => void }) {
  const t = useT();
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
      <DialogContent className="h-[640px] gap-0 overflow-hidden p-0 sm:max-w-[900px]">
        <div className="flex min-h-0 flex-1">
          <nav className="flex w-52 shrink-0 flex-col gap-0.5 border-r border-border/75 bg-sidebar p-2.5 pt-4">
            <DialogTitle className="px-2.5 pb-3 text-xs font-semibold tracking-wider text-muted-foreground uppercase">{t("common.settings")}</DialogTitle>
            {SECTIONS.map((s) => (
              <button
                key={s.id}
                onClick={() => setSection(s.id)}
                className={cn(
                  "flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left text-[13px] transition-colors [&_svg]:size-4",
                  section === s.id
                    ? "bg-primary/12 font-medium text-primary [&_svg]:text-primary"
                    : "text-sidebar-foreground/85 hover:bg-sidebar-accent hover:text-foreground [&_svg]:text-muted-foreground",
                )}
              >
                {s.icon}
                {t(s.label)}
              </button>
            ))}
          </nav>
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="min-h-0 flex-1 overflow-y-auto p-6">
              {section === "general" ? (
                <GeneralSection onSaved={props.onSaved} theme={props.theme} onTheme={props.onTheme} />
              ) : section === "plugins" ? (
                <PluginsSection onChanged={props.onSaved} />
              ) : section === "chat" ? (
                <ChatSettingsSection onSaved={props.onSaved} />
              ) : !policy || !settings.data ? (
                settings.error ? <Notice kind="error">{settings.error}</Notice> : <p className="text-muted-foreground">{t("common.loading")}</p>
              ) : section === "mcp" ? (
                <AccessSection policy={policy} settings={settings.data} change={change} />
              ) : section === "tools" ? (
                <ToolsSection policy={policy} allTools={settings.data.all_tools ?? []} writeTools={settings.data.write_tools ?? []} change={change} />
              ) : (
                <AboutSection status={status.data} onChanged={() => {
                    void status.reload();
                    props.onMCPChanged();
                  }} />
              )}
            </div>
            {section !== "about" && section !== "general" && section !== "plugins" && section !== "chat" && (
              <div className="flex items-center gap-2 border-t px-6 py-3">
                {error && <Notice kind="error" className="flex-1 py-1">{error}</Notice>}
                {saved && !error && <span className="flex-1 text-xs text-success">{t("settings.savedMCP")}</span>}
                {!saved && !error && <span className="flex-1 text-xs text-muted-foreground">{dirty ? t("settings.unsaved") : ""}</span>}
                <Button variant="outline" onClick={props.onClose}>
                  {t("common.close")}
                </Button>
                <Button disabled={!dirty} onClick={() => void save()}>
                  {t("common.save")}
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
  const t = useT();
  const { policy, settings, change } = props;

  return (
    <div className="flex flex-col gap-5">
      <div>
        <h3 className="font-semibold">{t("settings.access.mode")}</h3>
        <div className="mt-2 grid grid-cols-2 gap-2">
          {[
            { v: "read_only", t: t("settings.access.readOnly"), d: t("settings.access.readOnlyHint") },
            { v: "read_write", t: t("settings.access.readWrite"), d: t("settings.access.readWriteHint") },
          ].map((o) => {
            const active = (policy.mode || "read_only") === o.v;
            return (
              <button
                key={o.v}
                type="button"
                onClick={() => change({ mode: o.v })}
                className={cn(
                  "rounded-lg border px-3.5 py-2.5 text-left transition-all",
                  active ? "border-primary bg-primary/8 ring-1 ring-primary/20" : "border-border/85 hover:border-border hover:bg-accent/50",
                )}
              >
                <div className="text-sm font-medium">{o.t}</div>
                <div className="text-xs text-muted-foreground">{o.d}</div>
              </button>
            );
          })}
        </div>
      </div>

      <ConnectionAccess
        hint={t("settings.access.connectionsHint")}
        connections={settings.connections ?? []}
        allowed={policy.allowed_connections ?? []}
        onAllowed={(ids) => change({ allowed_connections: ids, connections: policiesOf(policy.connections, ids) })}
      />
    </div>
  );
}

function ToolsSection(props: { policy: MCPPolicy; allTools: string[]; writeTools: string[]; change: (p: Partial<MCPPolicy>) => void }) {
  const t = useT();
  const tools = props.policy.allowed_tools ?? null;
  const readTools = props.allTools.filter((tool) => !props.writeTools.includes(tool));
  const toggle = (tool: string, on: boolean) => {
    const cur = tools ?? [...readTools];
    props.change({ allowed_tools: on ? [...cur, tool] : cur.filter((x) => x !== tool) });
  };
  const writeEnabled = (tools ?? []).some((tool) => props.writeTools.includes(tool));
  const group = (title: string, list: string[]) => (
    <div className="flex flex-col gap-2">
      <h4 className="text-xs font-medium text-muted-foreground">{title}</h4>
      <div className="grid grid-cols-2 gap-2">
        {list.map((tool) => (
          <Label key={tool} className="rounded-md border px-3 py-2 font-mono text-xs font-normal">
            <Checkbox disabled={tools === null} checked={tools === null ? readTools.includes(tool) : tools.includes(tool)} onCheckedChange={(v) => toggle(tool, v === true)} />
            {tool}
          </Label>
        ))}
      </div>
    </div>
  );
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">{t("settings.tools.title")}</h3>
        <p className="text-xs text-muted-foreground">{t("settings.tools.hint")}</p>
      </div>
      <Label className="font-normal">
        <Switch checked={tools === null} onCheckedChange={(v) => props.change({ allowed_tools: v ? null : [...readTools] })} />
        {t("settings.tools.defaultSet")}
      </Label>
      {group(t("settings.tools.read"), readTools)}
      {group(t("settings.tools.write"), props.writeTools)}
      {writeEnabled && (props.policy.mode || "read_only") !== "read_write" && (
        <Notice kind="warning">{t("settings.tools.writeButReadOnly")}</Notice>
      )}
    </div>
  );
}

function AboutSection({ status, onChanged }: { status?: MCPStatus; onChanged: () => void }) {
  const t = useT();
  const [installing, setInstalling] = useState(false);
  const [installError, setInstallError] = useState("");
  if (!status) return <p className="text-muted-foreground">{t("settings.about.checking")}</p>;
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
        <h3 className="font-semibold">Theseus {status.app_version}</h3>
        <UpdatesPanel />
      </div>
      <div className="flex flex-col gap-2 text-sm">
        <div className="flex items-center gap-2">
          theseus-mcp {status.installed ? <Badge variant="success">{t("settings.about.installed", { version: status.version })}</Badge> : <Badge variant="destructive">{t("settings.about.notInstalled")}</Badge>}
          {status.installed && !status.version_matches && <Badge>{t("settings.about.differs")}</Badge>}
          <code className="selectable font-mono text-xs text-muted-foreground">{status.path}</code>
        </div>
        {status.error && <Notice kind="warning">{status.error}</Notice>}
        {status.can_install && needsInstall && (
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={installing} onClick={() => void install()}>
              {status.installed ? t("settings.about.update") : t("settings.about.install")}
            </Button>
            <span className="text-xs text-muted-foreground">{t("settings.about.installHint")}</span>
          </div>
        )}
        {!status.can_install && needsInstall && <p className="text-xs text-muted-foreground">{t("settings.about.devBuild")}</p>}
        {installError && <Notice kind="error">{installError}</Notice>}
      </div>
      <div className="flex flex-col gap-2">
        <p className="text-sm text-muted-foreground">{t("settings.about.register")}</p>
        <MCPClientSetup clients={status.clients ?? []} />
      </div>
    </div>
  );
}

/** Theseus's own settings: the node shell image and the kubeconfigs to keep in sync. */
function GeneralSection({ onSaved, theme, onTheme }: { onSaved: () => void; theme: Theme; onTheme: (id: string) => void }) {
  const t = useT();
  const { setting: langSetting, setLang } = useI18n();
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
  if (!settings.data) return <p className="text-muted-foreground">{t("common.loading")}</p>;
  const langs: { id: LangSetting; label: string }[] = [
    { id: "system", label: t("settings.general.languageSystem") },
    { id: "en", label: "English" },
    { id: "zh-CN", label: "简体中文" },
  ];
  return (
    <div className="flex flex-col gap-6">
      <div>
        <h3 className="font-semibold">{t("settings.general.language")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.languageHint")}</p>
        <div className="mt-2 flex gap-2">
          {langs.map((l) => (
            <Button key={l.id} variant={langSetting === l.id ? "default" : "outline"} size="sm" onClick={() => setLang(l.id)}>
              {l.label}
            </Button>
          ))}
        </div>
      </div>
      <div>
        <h3 className="font-semibold">{t("settings.general.theme")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.themeHint")}</p>
        <div className="mt-2.5 grid grid-cols-5 gap-2">
          {THEMES.map((th) => (
            <ThemeSwatch key={th.id} theme={th} selected={th.id === theme.id} onSelect={() => onTheme(th.id)} />
          ))}
        </div>
      </div>
      <div>
        <h3 className="font-semibold">{t("settings.general.sync")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.syncHint")}</p>
        <Textarea
          className="mt-2 h-24"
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
            <RefreshCwIcon className={cn(syncing && "animate-spin")} /> {t("settings.general.syncNow")}
          </Button>
          {result && (
            <span className="text-xs text-muted-foreground">
              {t("settings.general.syncResult", { added: result.added?.length ?? 0, updated: result.updated?.length ?? 0, removed: result.removed?.length ?? 0 })}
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
        <h3 className="font-semibold">{t("settings.general.nodeShellImage")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.nodeShellImageHint", { image: settings.data.default_node_shell_image })}</p>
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
        {saved && !error && <span className="flex-1 text-xs text-success">{t("common.saved")}</span>}
        {!saved && !error && <span className="flex-1 text-xs text-muted-foreground">{dirty ? t("settings.unsaved") : ""}</span>}
        <Button disabled={!dirty} onClick={() => void save()}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}

/** A theme as a small preview: sidebar, background, text and accent colors. */
function ThemeSwatch({ theme, selected, onSelect }: { theme: Theme; selected: boolean; onSelect: () => void }) {
  // the stylesheet's own Linear-inspired light and dark palettes, for the two themes without one
  const p = theme.palette ?? (theme.dark
    ? { background: "#10121a", sidebar: "#0a0b10", foreground: "#f1f3f9", mutedForeground: "#8b92a8", primary: "#6366f1", border: "#222636", success: "#34d399", info: "#60a5fa" }
    : { background: "#fcfcfd", sidebar: "#f3f4f8", foreground: "#171a26", mutedForeground: "#62667a", primary: "#4f46e5", border: "#e2e4ec", success: "#05773b", info: "#0267c7" });
  return (
    <button
      type="button"
      onClick={onSelect}
      className={cn(
        "overflow-hidden rounded-lg border text-left transition-all",
        selected ? "border-primary ring-2 ring-primary/25" : "border-border/80 hover:border-primary/40",
      )}
    >
      <div className="flex h-13" style={{ background: p.background }}>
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
      <div className="truncate bg-card px-2 py-1 text-[11.5px] font-medium">{theme.name}</div>
    </button>
  );
}

/** Installed plugins: install from a folder, approve their permissions, turn them on or off, remove. */
function PluginsSection({ onChanged }: { onChanged: () => void }) {
  const t = useT();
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
        <h3 className="font-semibold">{t("settings.plugins.title")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.plugins.hint")}</p>
        <Button variant="outline" size="sm" className="mt-2" onClick={() => void install()}>
          <FolderOpenIcon /> {t("settings.plugins.install")}
        </Button>
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {plugins.error && <Notice kind="error">{plugins.error}</Notice>}
      {(plugins.data ?? []).length === 0 && plugins.data && <p className="text-sm text-muted-foreground">{t("settings.plugins.none")}</p>}
      {(plugins.data ?? []).map((p) => (
        <div key={p.name} className="rounded-lg border p-3">
          <div className="flex items-center gap-2">
            <span className="font-medium">{p.name}</span>
            <span className="text-xs text-muted-foreground">{p.version}</span>
            {p.error ? (
              <Badge variant="destructive">{t("settings.plugins.broken")}</Badge>
            ) : p.needs_approval ? (
              <Badge variant="warning">{t("settings.plugins.needsApproval")}</Badge>
            ) : p.enabled ? (
              <Badge variant="success">{t("settings.plugins.on")}</Badge>
            ) : (
              <Badge>{t("settings.plugins.off")}</Badge>
            )}
            <div className="flex-1" />
            {!p.error && p.needs_approval && (
              <Button size="xs" onClick={() => setApproving(p)}>
                {t("settings.plugins.review")}
              </Button>
            )}
            {!p.error && !p.needs_approval && <Switch checked={p.enabled} onCheckedChange={(v) => void act(() => PluginService.SetEnabled(p.name, v))} />}
            <Button variant="ghost" size="xs" onClick={() => void PluginService.Logs(p.name).then((l) => setLogs({ name: p.name, lines: l ?? [] }))}>
              {t("settings.plugins.logs")}
            </Button>
            <Button variant="ghost" size="icon-sm" title={t("common.remove")} onClick={() => void act(() => PluginService.Remove(p.name))}>
              <Trash2Icon className="text-destructive" />
            </Button>
          </div>
          {p.error ? <p className="mt-1 text-xs text-destructive">{p.error}</p> : <p className="mt-1 text-sm text-muted-foreground">{p.description}</p>}
          {logs?.name === p.name && (
            <pre className="mt-2 max-h-40 overflow-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">{logs.lines.join("\n") || t("settings.plugins.noOutput")}</pre>
          )}
        </div>
      ))}
      {approving && (
        <Dialog open onOpenChange={(o) => !o && setApproving(null)}>
          <DialogContent>
            <DialogTitle>{t("settings.plugins.approveTitle", { name: approving.name })}</DialogTitle>
            <div className="flex flex-col gap-2 text-sm">
              <p className="text-muted-foreground">{approving.description}</p>
              <PermList title={t("settings.plugins.mayRead")} items={approving.permissions?.read} />
              <PermList title={t("settings.plugins.mayChange")} items={approving.permissions?.write} />
              <PermList title={t("settings.plugins.panels")} items={(approving.contributes?.details ?? []).map((d) => (d.group ? `${d.group}/` : "") + d.kind)} />
              <PermList title={t("settings.plugins.actions")} items={(approving.contributes?.actions ?? []).map((a) => (a.write ? t("settings.plugins.changesCluster", { title: a.title }) : a.title))} />
              <PermList title={t("settings.plugins.commands")} items={(approving.contributes?.commands ?? []).map((c) => c.title)} />
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setApproving(null)}>
                {t("common.cancel")}
              </Button>
              <Button
                onClick={() =>
                  void act(() => PluginService.Approve(approving.name)).then(() => {
                    setApproving(null);
                  })
                }
              >
                {t("settings.plugins.approve")}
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
