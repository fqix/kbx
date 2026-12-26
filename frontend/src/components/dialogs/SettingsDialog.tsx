// Settings dialog with a sidebar of sections: General (Theseus's own settings),
// AI chat, MCP (the theseus-mcp permissions) and About (DBX settings layout).
import { useEffect, useRef, useState } from "react";
import { BotIcon, ChevronDownIcon, DownloadIcon, FolderOpenIcon, InfoIcon, LoaderCircleIcon, BotMessageSquareIcon, PlusIcon, PuzzleIcon, RefreshCwIcon, SlidersHorizontalIcon, Trash2Icon, WrenchIcon } from "lucide-react";
import { AppService, MCPService, PluginService, errorMessage, type PluginView, type MCPPolicy, type MCPStatus, type Platform, type SyncResult } from "@/api";
import { Notice } from "@/components/common";
import { MCPClientSetup } from "@/components/common/MCPClientSetup";
import { UpdatesPanel } from "@/components/common/Updates";
import { ChatSettingsSection } from "@/components/dialogs/ChatSettingsSection";
import { ConnectionAccess, policiesOf } from "@/components/dialogs/ConnectionAccess";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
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
                <ToolsSection policy={policy} allTools={settings.data.all_tools ?? []} writeTools={settings.data.write_tools ?? []} defaultTools={settings.data.default_tools ?? []} platforms={settings.data.platforms ?? []} change={change} />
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
        {policy.mode === "read_write" && (
          <Label className="mt-3 items-start font-normal">
            <Switch checked={!policy.skip_confirm} onCheckedChange={(v) => change({ skip_confirm: !v })} />
            <span>
              {t("settings.access.confirm")}
              <span className="block text-xs text-muted-foreground">{t("settings.access.confirmHint")}</span>
            </span>
          </Label>
        )}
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

function ToolsSection(props: { policy: MCPPolicy; allTools: string[]; writeTools: string[]; defaultTools: string[]; platforms: Platform[]; change: (p: Partial<MCPPolicy>) => void }) {
  const t = useT();
  const tools = props.policy.allowed_tools ?? null;
  const ofPlatform = (p: Platform) => [...(p.read ?? []), ...(p.write ?? [])];
  const platformTools = props.platforms.flatMap(ofPlatform);
  const writeTools = [...props.writeTools, ...props.platforms.flatMap((p) => p.write ?? [])];
  const readTools = props.allTools.filter((tool) => !props.writeTools.includes(tool) && !platformTools.includes(tool));
  const toggle = (tool: string, on: boolean) => {
    const cur = tools ?? props.defaultTools;
    props.change({ allowed_tools: on ? [...cur, tool] : cur.filter((x) => x !== tool) });
  };
  const writeEnabled = (tools ?? []).some((tool) => writeTools.includes(tool));
  const boxes = (list: string[]) => (
    <div className="grid grid-cols-2 gap-2">
      {list.map((tool) => (
        <Label key={tool} className="rounded-md border px-3 py-2 font-mono text-xs font-normal break-all">
          <Checkbox disabled={tools === null} checked={(tools ?? props.defaultTools).includes(tool)} onCheckedChange={(v) => toggle(tool, v === true)} />
          {tool}
        </Label>
      ))}
    </div>
  );
  const group = (title: string, list: string[]) => (
    <div className="flex flex-col gap-2">
      <h4 className="text-xs font-medium text-muted-foreground">{title}</h4>
      {boxes(list)}
    </div>
  );
  const platform = (p: Platform) => {
    const list = ofPlatform(p);
    const on = (tools ?? []).some((tool) => list.includes(tool));
    const others = (tools ?? props.defaultTools).filter((tool) => !list.includes(tool));
    return (
      <div key={p.name} className="flex flex-col gap-2">
        <Label className="items-start font-normal">
          <Switch disabled={tools === null} checked={on} onCheckedChange={(v) => props.change({ allowed_tools: v ? [...others, ...list] : others })} />
          <span>
            {t(`settings.tools.platform.${p.name as "tekton" | "kubevirt" | "kiali" | "loki" | "tempo"}`)}
            <span className="block text-xs text-muted-foreground">{t("settings.tools.platformCount", { read: p.read?.length ?? 0, write: p.write?.length ?? 0 })}</span>
          </span>
        </Label>
        {on && boxes(list)}
      </div>
    );
  };
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">{t("settings.tools.title")}</h3>
        <p className="text-xs text-muted-foreground">{t("settings.tools.hint")}</p>
      </div>
      <Label className="font-normal">
        <Switch checked={tools === null} onCheckedChange={(v) => props.change({ allowed_tools: v ? null : [...props.defaultTools] })} />
        {t("settings.tools.defaultSet")}
      </Label>
      {group(t("settings.tools.read"), readTools)}
      {group(t("settings.tools.write"), props.writeTools)}
      <div className="flex flex-col gap-3">
        <div>
          <h4 className="text-xs font-medium text-muted-foreground">{t("settings.tools.platforms")}</h4>
          <p className="text-xs text-muted-foreground">{t("settings.tools.platformsHint")}</p>
        </div>
        {props.platforms.map(platform)}
      </div>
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

/** Theseus's own settings: the kubeconfigs to keep in sync, the node shell images and the relay's image. */
function GeneralSection({ onSaved, theme, onTheme }: { onSaved: () => void; theme: Theme; onTheme: (id: string) => void }) {
  const t = useT();
  const { setting: langSetting, setLang } = useI18n();
  const settings = useLoad(() => AppService.Settings());
  const [images, setImages] = useState<string[]>([]); // node shell images, the default first
  const [paths, setPaths] = useState("");
  const [relayImage, setRelayImage] = useState(""); // empty: the one of this version
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [result, setResult] = useState<SyncResult | null>(null);

  useEffect(() => {
    if (!settings.data) return;
    setImages(settings.data.shell_images ?? []);
    setPaths((settings.data.kubeconfig_sync ?? []).join("\n"));
    setRelayImage(settings.data.relay_image ?? "");
  }, [settings.data]);

  const save = async () => {
    setError("");
    try {
      await AppService.SaveSettings({ node_shell_images: images.map((s) => s.trim()).filter(Boolean), kubeconfig_sync: splitList(paths), relay_image: relayImage.trim() });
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
  const mirror = settings.data.relay_image_mirror;
  const changeRelayImage = (image: string) => {
    setRelayImage(image);
    setDirty(true);
    setSaved(false);
  };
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
        <Select value={langSetting} onValueChange={(v) => setLang(v as LangSetting)}>
          <SelectTrigger className="mt-2 w-48" aria-label={t("settings.general.language")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {langs.map((l) => (
              <SelectItem key={l.id} value={l.id}>
                {l.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <div>
        <h3 className="font-semibold">{t("settings.general.theme")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.themeHint")}</p>
        <Select value={theme.id} onValueChange={onTheme}>
          <SelectTrigger className="mt-2 w-60" aria-label={t("settings.general.theme")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {THEMES.map((th) => (
              <SelectItem key={th.id} value={th.id}>
                <span className="flex items-center gap-2">
                  <ThemeChip theme={th} />
                  {th.name}
                </span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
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
        <h3 className="font-semibold">{t("settings.general.nodeShellImages")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.nodeShellImagesHint", { image: settings.data.default_node_shell_image })}</p>
        <ShellImageList
          images={images}
          placeholder={settings.data.default_node_shell_image}
          onChange={(next) => {
            setImages(next);
            setDirty(true);
            setSaved(false);
          }}
        />
      </div>
      <div>
        <h3 className="font-semibold">{t("settings.general.relayImage")}</h3>
        <p className="mt-1 text-sm text-muted-foreground">{t("settings.general.relayImageHint", { image: settings.data.default_relay_image })}</p>
        <div className="mt-2 flex gap-1.5">
          <Input
            className="font-mono text-xs"
            aria-label={t("settings.general.relayImage")}
            placeholder={settings.data.default_relay_image}
            value={relayImage}
            onChange={(e) => changeRelayImage(e.target.value)}
          />
          <Button variant="outline" disabled={relayImage.trim() === mirror} onClick={() => changeRelayImage(mirror)}>
            {t("settings.general.relayImageMirror")}
          </Button>
        </div>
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

/** A small sample of a theme's colors: its background with its primary, success and info colors. */
function ThemeChip({ theme }: { theme: Theme }) {
  const p = theme.palette;
  return (
    <span className="flex h-4 shrink-0 items-center gap-0.5 rounded border px-1" style={{ background: p.background, borderColor: p.border }}>
      {[p.primary, p.success, p.info].map((c, i) => (
        <span key={i} className="size-1.5 rounded-full" style={{ background: c }} />
      ))}
    </span>
  );
}

/** Installed plugins, and those released with Theseus: install, approve their permissions, turn them on or off, remove. */
function PluginsSection({ onChanged }: { onChanged: () => void }) {
  const t = useT();
  const plugins = useLoad(() => PluginService.List());
  const official = useLoad(() => PluginService.Official());
  const [installing, setInstalling] = useState(""); // name of the one being downloaded
  const [error, setError] = useState("");
  const [approving, setApproving] = useState<PluginView | null>(null);
  const [logs, setLogs] = useState<{ name: string; lines: string[] } | null>(null);
  const act = async (f: () => Promise<unknown>) => {
    setError("");
    try {
      await f();
      await plugins.reload();
      void official.reload(); // says which versions are installed
      onChanged();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const askApproval = async (name: string) => {
    const list = (await PluginService.List()) ?? [];
    const p = list.find((x) => x.name === name);
    if (p?.needs_approval) setApproving(p);
  };
  const install = () =>
    act(async () => {
      const name = await PluginService.Install();
      if (name) await askApproval(name);
    });
  const installOfficial = async (name: string) => {
    setInstalling(name);
    await act(async () => {
      await PluginService.InstallOfficial(name);
      await askApproval(name);
    });
    setInstalling("");
  };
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
      {(official.error || (official.data ?? []).length > 0) && (
        <div className="flex flex-col gap-2">
          <h4 className="text-sm font-semibold">{t("settings.plugins.official")}</h4>
          {official.error && <Notice kind="warning">{t("settings.plugins.officialError", { error: official.error })}</Notice>}
          {(official.data ?? []).map((p) => (
            <div key={p.name} className="rounded-lg border p-3">
              <div className="flex items-center gap-2">
                <span className="font-medium">{p.name}</span>
                <span className="text-xs text-muted-foreground">{p.version}</span>
                <div className="flex-1" />
                {p.installed === p.version ? (
                  <span className="text-xs text-muted-foreground">{t("settings.plugins.installed")}</span>
                ) : (
                  <Button size="xs" disabled={installing !== ""} onClick={() => void installOfficial(p.name)}>
                    {installing === p.name ? <LoaderCircleIcon className="animate-spin" /> : <DownloadIcon />}
                    {p.installed ? t("settings.plugins.updateTo", { version: p.version }) : t("settings.plugins.installOfficial")}
                  </Button>
                )}
              </div>
              <p className="mt-1 text-sm text-muted-foreground">{p.description}</p>
            </div>
          ))}
        </div>
      )}
      {approving && (
        <Dialog open onOpenChange={(o) => !o && setApproving(null)}>
          <DialogContent>
            <DialogTitle>{t("settings.plugins.approveTitle", { name: approving.name })}</DialogTitle>
            <div className="flex flex-col gap-2 text-sm">
              <p className="text-muted-foreground">{approving.description}</p>
              <PermList title={t("settings.plugins.mayRead")} items={approving.permissions?.read} />
              <PermList title={t("settings.plugins.mayChange")} items={approving.permissions?.write} />
              <PermList title={t("settings.plugins.pages")} items={(approving.contributes?.pages ?? []).map((p) => p.title)} />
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

/** The node shell images as a dropdown: the one chosen is the default (first); others can be removed, and new ones added. */
function ShellImageList(props: { images: string[]; placeholder: string; onChange: (images: string[]) => void }) {
  const t = useT();
  const { images, onChange } = props;
  const [adding, setAdding] = useState(false);
  const [draft, setDraft] = useState("");
  // the menu gives the focus back to its button as it closes: after Add image, the field takes it
  const field = useRef<HTMLInputElement>(null);
  const toField = useRef(false);
  const add = () => {
    const img = draft.trim();
    if (img && !images.includes(img)) onChange([...images, img]);
    setDraft("");
    setAdding(false);
  };
  return (
    <div className="mt-2 flex flex-col gap-1.5">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="outline" className="w-full justify-between font-mono text-xs font-normal">
            <span className="truncate">{images[0] ?? props.placeholder}</span>
            <ChevronDownIcon className="text-muted-foreground" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          className="w-(--radix-dropdown-menu-trigger-width)"
          onCloseAutoFocus={(e) => {
            if (!toField.current) return;
            toField.current = false;
            e.preventDefault();
            field.current?.focus();
          }}
        >
          {images.map((img, i) => (
            <DropdownMenuItem key={img} onSelect={() => onChange([img, ...images.filter((_, j) => j !== i)])}>
              <span className="min-w-0 flex-1 truncate font-mono text-xs">{img}</span>
              {i === 0 ? (
                <span className="text-[10px] text-muted-foreground">{t("settings.general.defaultImage")}</span>
              ) : (
                <button
                  className="rounded p-0.5 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                  aria-label={t("common.delete")}
                  // removing does not choose it, and leaves the menu open
                  onClick={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    onChange(images.filter((_, j) => j !== i));
                  }}
                >
                  <Trash2Icon className="size-3.5" />
                </button>
              )}
            </DropdownMenuItem>
          ))}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            onSelect={() => {
              toField.current = true;
              setAdding(true);
            }}
          >
            <PlusIcon /> {t("settings.general.addImage")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {adding && (
        <div className="flex gap-1.5">
          <Input
            ref={field}
            className="font-mono text-xs"
            placeholder="registry.example.com/team/netshoot:latest"
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") add();
              if (e.key === "Escape") {
                e.stopPropagation();
                setAdding(false);
              }
            }}
          />
          <Button variant="outline" disabled={!draft.trim()} onClick={add}>
            {t("settings.general.add")}
          </Button>
          <Button variant="ghost" onClick={() => setAdding(false)}>
            {t("common.cancel")}
          </Button>
        </div>
      )}
    </div>
  );
}
