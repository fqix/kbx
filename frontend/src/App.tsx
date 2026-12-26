// App shell in a Linear / Raycast workspace layout: full-height ambient navigation
// rail on the left, and a floating inset workspace card on the right hosting the
// unified tab/action header, main view, and the side panel (AI chat, terminals, port forwards, transfers).
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CpuIcon, BotIcon, FileInputIcon, FilePlusIcon, HeartPulseIcon, LanguagesIcon, LayoutDashboardIcon, BotMessageSquareIcon, MoonIcon, PackageIcon, PaletteIcon, PuzzleIcon, PlusIcon, ServerIcon, SettingsIcon, SquareTerminalIcon } from "lucide-react";
import { BrowseService, ConnectionService, MCPService, PluginService, errorMessage, isUnreachable, onConnections, type ConnectionView, type Environment, type PluginCommand, type PluginPage as PluginPageInfo, type ResourceType } from "@/api";
import { Browser, System } from "@wailsio/runtime";
import { Notice } from "@/components/common";
import { AskpassDialog } from "@/components/dialogs/AskpassDialog";
import { ConfirmDeleteDialog } from "@/components/dialogs/ConfirmDeleteDialog";
import { ConnectionDialog } from "@/components/dialogs/ConnectionDialog";
import { EnvironmentDialog } from "@/components/dialogs/EnvironmentDialog";
import { ImportDialog } from "@/components/dialogs/ImportDialog";
import { SettingsDialog, type SettingsSection } from "@/components/dialogs/SettingsDialog";
import { UpdateCenter } from "@/components/dialogs/UpdateCenter";
import { AppSidebar, type TypesState } from "@/components/layout/AppSidebar";
import { AppToolbar } from "@/components/layout/AppToolbar";
import { ConnectionNotice } from "@/components/layout/ConnectionNotice";
import { ChatPanel } from "@/components/chat/ChatPanel";
import { CommandPalette, type Command } from "@/components/layout/CommandPalette";
import { DevNetworkPanel, UninstallServiceDialog, useDevNetwork } from "@/components/layout/DevNetwork";
import { InterceptsProvider } from "@/components/layout/Intercepts";
import { ForwardsList, useForwards } from "@/components/layout/PortForwards";
import { ASK_AI_EVENT } from "@/utils/askAI";
import { PANEL_VIEWS, SidePanel, type PanelView } from "@/components/layout/SidePanel";
import { TransfersList, useTransfers } from "@/components/layout/Transfers";
import { TerminalContext, TerminalPanel, type TerminalEntry, type TerminalOpener } from "@/components/layout/TerminalPanel";
import { TooltipProvider } from "@/components/ui/tooltip";
import { useLoad, useProgressOp, useTheme } from "@/hooks";
import { useI18n, useT, type LangSetting } from "@/i18n";
import { THEMES } from "@/styles/themes";
import { ConnectionPage } from "@/pages/connection/ConnectionPage";
import { EnvironmentHealthPage } from "@/pages/health/EnvironmentHealthPage";
import { HealthPage } from "@/pages/health/HealthPage";
import { GPUPage } from "@/pages/gpu/GPUPage";
import { HelmPage } from "@/pages/helm/HelmPage";
import { OverviewPage } from "@/pages/overview/OverviewPage";
import { PluginPage } from "@/pages/plugin/PluginPage";
import { ResourceListPage } from "@/pages/resource/ResourceListPage";
import { WelcomePage } from "@/pages/welcome/WelcomePage";
import type { ConnStatus, Tab } from "@/types";
import { cn } from "@/utils";
import { resourceIcon } from "@/utils/resourceIcons";
import { connLabel, isReadOnly } from "@/utils/connection";
import { envOf, findEnv } from "@/utils/environment";
import { chooseNamespaces } from "@/utils/namespaces";
import { loadWorkspace, saveWorkspace } from "@/utils/workspace";

const isMac = System.IsMac();

const FOCUS_KEY = "theseus.sidebar.focus";
const PANEL_OPEN_KEY = "theseus.panel.open";
const PANEL_VIEW_KEY = "theseus.panel.view";
const PANEL_MAX_KEY = "theseus.panel.maximized";
const TERM_MAX_KEY = "theseus.terminal.maximized";

type DialogState =
  | { kind: "connection"; conn?: ConnectionView; env?: string }
  | { kind: "environment"; env?: Environment }
  | { kind: "import" }
  | { kind: "updates" }
  | { kind: "settings"; section: SettingsSection }
  | { kind: "delete"; conn: ConnectionView }
  | null;

const RETRY_DELAYS = [2, 5, 10, 20, 30, 60]; // seconds; the last one repeats

/** The status after a failure, with the next attempt if one may help. */
function failed(error: string, unreachable: boolean, before?: ConnStatus): ConnStatus {
  const attempt = (before?.retry?.attempt ?? 0) + 1;
  const delay = RETRY_DELAYS[Math.min(attempt, RETRY_DELAYS.length) - 1];
  return { state: "error", result: { ok: false, error, seconds: 0 }, retry: unreachable ? { attempt, at: Date.now() + delay * 1000 } : undefined };
}

export default function App() {
  const t = useT();
  const { lang, setting: langSetting, setLang } = useI18n();
  const { dark, toggle, theme, setTheme } = useTheme();
  const list = useLoad(() => ConnectionService.List());
  const envs = useLoad(() => ConnectionService.Environments());
  const secrets = useLoad(() => ConnectionService.Secrets());
  const mcp = useLoad(() => MCPService.Status());
  const pluginPages = useLoad(() => PluginService.Pages());
  // the tabs of the last session come back; until one is shown it does not count as using its cluster
  const [restored] = useState(loadWorkspace);
  const [dormant, setDormant] = useState(() => new Set(restored.tabs.map((t) => t.id).filter((id) => id !== restored.active)));
  const [selectedId, setSelectedId] = useState<string | null>(() => restored.tabs.find((t) => t.id === restored.active)?.connId ?? null);
  const [statuses, setStatuses] = useState<Record<string, ConnStatus>>({});
  const statusesRef = useRef(statuses);
  statusesRef.current = statuses;
  const [reconnects, setReconnects] = useState<Record<string, number>>({}); // by connection, for pages to load again
  const [types, setTypes] = useState<Record<string, TypesState>>({});
  const [tabs, setTabs] = useState<Tab[]>(restored.tabs);
  const [activeTab, setActiveTab] = useState<string | null>(restored.active);
  useEffect(() => saveWorkspace({ tabs, active: activeTab }), [tabs, activeTab]);
  useEffect(() => {
    if (activeTab && dormant.has(activeTab))
      setDormant((d) => {
        const n = new Set(d);
        n.delete(activeTab);
        return n;
      });
  }, [activeTab, dormant]);
  const [dialog, setDialog] = useState<DialogState>(null);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [pluginCommands, setPluginCommands] = useState<PluginCommand[]>([]);
  const [notice, setNotice] = useState("");
  const [terms, setTerms] = useState<TerminalEntry[]>([]);
  const [activeTerm, setActiveTerm] = useState<string | null>(null);
  // the side panel: whether it is shown, which of its tabs, and whether it takes the place of the main area
  const [panelOpen, setPanelOpen] = useState(() => localStorage.getItem(PANEL_OPEN_KEY) === "1");
  useEffect(() => localStorage.setItem(PANEL_OPEN_KEY, panelOpen ? "1" : "0"), [panelOpen]);
  const [panelView, setPanelView] = useState<PanelView>(() => {
    const v = localStorage.getItem(PANEL_VIEW_KEY) as PanelView;
    return PANEL_VIEWS.includes(v) ? v : "chat";
  });
  useEffect(() => localStorage.setItem(PANEL_VIEW_KEY, panelView), [panelView]);
  const [panelMax, setPanelMax] = useState(() => localStorage.getItem(PANEL_MAX_KEY) === "1");
  useEffect(() => localStorage.setItem(PANEL_MAX_KEY, panelMax ? "1" : "0"), [panelMax]);
  // the terminal panel below the main area: whether it is open (else only its tab bar shows) and whether it takes the whole main area
  const [termOpen, setTermOpen] = useState(false);
  const [termMax, setTermMax] = useState(() => localStorage.getItem(TERM_MAX_KEY) === "1");
  useEffect(() => localStorage.setItem(TERM_MAX_KEY, termMax ? "1" : "0"), [termMax]);
  const showPanel = (v: PanelView) => {
    setPanelView(v);
    setPanelOpen(true);
  };
  const showDevPanel = useCallback(() => {
    setPanelView("devnet");
    setPanelOpen(true);
  }, []);
  // a question handed to the AI (askAI) shows the chat, which takes it
  useEffect(() => {
    const show = () => {
      setPanelView("chat");
      setPanelOpen(true);
    };
    window.addEventListener(ASK_AI_EVENT, show);
    return () => window.removeEventListener(ASK_AI_EVENT, show);
  }, []);
  const forwards = useForwards();
  const transfers = useTransfers();
  const devnet = useDevNetwork(panelOpen && panelView === "devnet");
  const [uninstalling, setUninstalling] = useState(false); // the background service of the cluster network
  const [settingsRev, setSettingsRev] = useState(0); // counts saved settings
  useEffect(() => {
    if (!notice) return;
    const t = window.setTimeout(() => setNotice(""), 6000);
    return () => window.clearTimeout(t);
  }, [notice]);
  useEffect(() => {
    if (paletteOpen) PluginService.Commands().then((c) => setPluginCommands(c ?? [])).catch(() => setPluginCommands([]));
  }, [paletteOpen]);
  const [error, setError] = useState("");
  const testOp = useProgressOp();
  const [testingId, setTestingId] = useState<string | null>(null);
  const [lastTestedId, setLastTestedId] = useState<string | null>(null); // owner of testOp.steps

  const conns = list.data ?? [];
  const connById = (id: string) => conns.find((c) => c.id === id);
  const active = tabs.find((t) => t.id === activeTab) ?? null;
  const selected = active ? connById(active.connId) : connById(selectedId ?? "");
  useEffect(() => {
    if (active?.connId) setSelectedId(active.connId);
  }, [active?.connId]);
  // whether a cluster is entered: the sidebar and the tab bar show only what is of the cluster in view
  const [focused, setFocused] = useState(() => localStorage.getItem(FOCUS_KEY) === "1");
  useEffect(() => localStorage.setItem(FOCUS_KEY, focused ? "1" : "0"), [focused]);
  const focus = focused ? (selected ?? null) : null;
  // the page of an environment belongs to no cluster, and an entered one may be deleted
  useEffect(() => {
    if (list.data && focused && !focus) setFocused(false);
  }, [list.data, focused, focus]);

  const reload = useCallback(() => {
    void list.reload();
    void envs.reload();
    void mcp.reload();
    void pluginPages.reload();
  }, [list, envs, mcp, pluginPages]);

  // drop selection and tabs of connections that are gone
  useEffect(() => {
    if (!list.data) return;
    const ids = new Set(list.data.map((c) => c.id));
    if (selectedId && !ids.has(selectedId)) setSelectedId(null);
    const kept = (t: Tab) => t.kind === "environment" || ids.has(t.connId);
    setTabs((ts) => (ts.every(kept) ? ts : ts.filter(kept)));
    setTerms((ts) => (ts.some((t) => !ids.has(t.connId)) ? ts.filter((t) => ids.has(t.connId)) : ts));
  }, [list.data, selectedId]);
  // and those of environments that are gone
  useEffect(() => {
    if (!envs.data) return;
    const names = new Set(envs.data.map((e) => e.name));
    const kept = (t: Tab) => t.kind !== "environment" || names.has(t.env);
    setTabs((ts) => (ts.every(kept) ? ts : ts.filter(kept)));
  }, [envs.data]);
  useEffect(() => {
    if (activeTerm && !terms.some((t) => t.id === activeTerm)) setActiveTerm(terms.length ? terms[terms.length - 1].id : null);
  }, [terms, activeTerm]);
  useEffect(() => {
    if (activeTab && !tabs.some((t) => t.id === activeTab)) setActiveTab(tabs.length ? tabs[tabs.length - 1].id : null);
  }, [tabs, activeTab]);

  const openTab = (t: Tab) => {
    setTabs((ts) => (ts.some((x) => x.id === t.id) ? ts : [...ts, t]));
    setActiveTab(t.id);
  };
  const shown = (t: Tab) => !focus || t.connId === focus.id; // in the tab bar
  const connectionTab = (id: string): Tab => ({ id: `conn:${id}`, kind: "connection", connId: id });
  // closeTabs closes the given tabs. If the active one goes, the anchor (the tab
  // the action came from) takes over when it stays open, else its neighbour; an
  // entered cluster without others gets its connection page.
  const closeTabs = (ids: string[], anchor?: string) => {
    const drop = new Set(ids);
    setTabs((ts) => {
      const next = ts.filter((t) => !drop.has(t.id));
      if (!activeTab || !drop.has(activeTab)) return next;
      const left = next.filter(shown);
      if (focus && left.length === 0) {
        const home = connectionTab(focus.id);
        setActiveTab(home.id);
        return [...next, home];
      }
      const i = ts.filter(shown).findIndex((t) => t.id === activeTab);
      const keep = left.find((t) => t.id === anchor) ?? left[Math.min(i, left.length - 1)];
      setActiveTab(keep?.id ?? null);
      return next;
    });
  };

  const disconnects = useRef<Record<string, number>>({}); // per connection; results from before one are dropped
  const reconnected = (id: string) => setReconnects((s) => ({ ...s, [id]: (s[id] ?? 0) + 1 }));
  // returns why it failed, "" when it worked, null when the user disconnected meanwhile
  // again: an attempt after a failure, which leaves the menu as it was
  const loadTypes = async (c: ConnectionView, again = false): Promise<string | null> => {
    const before = disconnects.current[c.id];
    const stale = () => disconnects.current[c.id] !== before;
    setTypes((s) => ({ ...s, [c.id]: { loading: true, items: again ? s[c.id]?.items : undefined } }));
    setStatuses((s) => (s[c.id]?.state === "ok" || s[c.id]?.state === "testing" ? s : { ...s, [c.id]: { state: "connecting", retry: s[c.id]?.retry } }));
    try {
      const items = (await BrowseService.ResourceTypes(c.id)) ?? [];
      if (stale()) return null;
      setTypes((s) => ({ ...s, [c.id]: { loading: false, items } }));
      if (statusesRef.current[c.id]?.state !== "ok") reconnected(c.id);
      setStatuses((s) => (s[c.id]?.state === "testing" ? s : { ...s, [c.id]: { state: "ok", result: s[c.id]?.result } }));
      return "";
    } catch (e) {
      if (stale()) return null;
      setTypes((s) => ({ ...s, [c.id]: { loading: false, error: errorMessage(e), items: again ? s[c.id]?.items : undefined } }));
      setStatuses((s) => ({ ...s, [c.id]: failed(errorMessage(e), isUnreachable(e), s[c.id]) }));
      return errorMessage(e);
    }
  };

  // what keeps a connection in use: loaded types, pages that read the cluster, and shells
  const usesCluster = (t: Tab) => t.kind !== "connection" && t.kind !== "environment" && !dormant.has(t.id);
  const isShell = (t: TerminalEntry) => t.kind !== "create"; // an editor only holds text, which may be unsaved
  // port forwards too: saved ones can be started from a connection's page, with no other tab open
  const connected = new Set([
    ...Object.keys(types),
    ...tabs.filter(usesCluster).map((t) => t.connId),
    ...terms.filter(isShell).map((t) => t.connId),
    ...forwards.running.map((f) => f.conn_id),
  ]);
  // a connection that comes into use starts its saved port forwards that are set to start with it
  const autoStarted = useRef(new Set<string>());
  const connectedKey = [...connected].sort().join(",");
  useEffect(() => {
    for (const id of autoStarted.current) if (!connected.has(id)) autoStarted.current.delete(id);
    for (const id of connected) {
      if (autoStarted.current.has(id)) continue;
      autoStarted.current.add(id);
      BrowseService.AutoStartForwards(id).catch((e) => setError(t("shell.portForwards.autoStartFailed", { error: errorMessage(e) })));
    }
  }, [connectedKey]); // eslint-disable-line react-hooks/exhaustive-deps
  // a cluster in use that cannot be reached is tried again by itself, right away
  // when the network is back; a refused login is left to the user
  useEffect(() => {
    const online = () => setStatuses((s) => Object.fromEntries(Object.entries(s).map(([id, v]) => [id, v.retry ? { ...v, retry: { ...v.retry, at: Date.now() } } : v])));
    window.addEventListener("online", online);
    return () => window.removeEventListener("online", online);
  }, []);
  useEffect(() => {
    const timers = conns.flatMap((c) => {
      const s = statuses[c.id];
      if (s?.state !== "error" || !s.retry || !connected.has(c.id)) return [];
      return [window.setTimeout(() => void loadTypes(c, true), Math.max(0, s.retry.at - Date.now()))];
    });
    return () => timers.forEach((id) => window.clearTimeout(id));
  }, [statuses, conns, connectedKey]); // eslint-disable-line react-hooks/exhaustive-deps
  // a page could not reach the cluster of a connection that worked until now; not
  // a request that ended because the user disconnected
  const connectedRef = useRef(connected);
  connectedRef.current = connected;
  const lost = (c: ConnectionView, error: string) => {
    if (connectedRef.current.has(c.id)) setStatuses((s) => (s[c.id] && s[c.id].state !== "ok" ? s : { ...s, [c.id]: failed(error, true) }));
  };
  // the tab each connection was left at; not its connection page, which a click in the sidebar opens
  const lastTabs = useRef<Record<string, string>>({});
  useEffect(() => {
    if (active?.connId && active.kind !== "connection") lastTabs.current[active.connId] = active.id;
  }, [active]);
  // entering a cluster goes back to where it was left, and shows its menu, for which it connects
  const enter = (c: ConnectionView) => {
    setFocused(true);
    const own = tabs.filter((t) => t.connId === c.id && t.kind !== "connection");
    openTab(own.find((t) => t.id === lastTabs.current[c.id]) ?? own[own.length - 1] ?? connectionTab(c.id));
    if (!types[c.id]?.items && !types[c.id]?.loading) void loadTypes(c);
  };
  // the entered cluster may come into use by a tab, also by one of the last session
  const needsMenu = !!focus && !!active && usesCluster(active) && !types[focus.id];
  useEffect(() => {
    if (needsMenu && focus) void loadTypes(focus);
  }, [needsMenu, focus?.id]); // eslint-disable-line react-hooks/exhaustive-deps
  const disconnect = async (c: ConnectionView) => {
    disconnects.current[c.id] = (disconnects.current[c.id] ?? 0) + 1;
    closeTabs(
      tabs.filter((t) => t.connId === c.id && usesCluster(t)).map((t) => t.id),
      `conn:${c.id}`,
    );
    const left = terms.filter((t) => t.connId !== c.id || !isShell(t));
    setTerms(left);
    if (left.length === 0) setTermOpen(false);
    const drop = <T,>(s: Record<string, T>) => {
      const n = { ...s };
      delete n[c.id];
      return n;
    };
    setTypes(drop);
    setStatuses(drop);
    try {
      await BrowseService.Disconnect(c.id);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const openList = (c: ConnectionView, resource: string, title: string, namespaced: boolean) =>
    openTab({ id: `list:${c.id}:${resource}`, kind: "list", connId: c.id, resource, title, namespaced });
  const openResource = (c: ConnectionView, rt: ResourceType) => openList(c, rt.resource, rt.name, rt.namespaced);
  const openOverview = (c: ConnectionView) => openTab({ id: `overview:${c.id}`, kind: "overview", connId: c.id });
  const openGPUs = (c: ConnectionView) => openTab({ id: `gpu:${c.id}`, kind: "gpu", connId: c.id });
  const openHealth = (c: ConnectionView) => openTab({ id: `health:${c.id}`, kind: "health", connId: c.id });
  const openEnvironmentHealth = (env: string) => openTab({ id: `environment:${env}`, kind: "environment", connId: "", env });
  const openPluginPage = (c: ConnectionView, p: PluginPageInfo) =>
    openTab({ id: `plugin:${c.id}:${p.plugin}:${p.id}`, kind: "plugin", connId: c.id, plugin: p.plugin, page: p.id, title: p.title });
  const openHelm = (c: ConnectionView, view: "releases" | "charts" = "releases") =>
    openTab({ id: view === "charts" ? `helm:${c.id}:charts` : `helm:${c.id}`, kind: "helm", connId: c.id, view });
  // terminals in the panel; a pod or node already open is shown again, not opened
  // twice, and its shell reconnects if it had ended (e.g. the pod was recreated)
  const addTerm = (t: TerminalEntry) => {
    setTerms((ts) =>
      ts.some((x) => x.id === t.id) ? ts.map((x) => (x.id === t.id && (x.kind === "pod" || x.kind === "node") ? { ...x, reopen: x.reopen + 1 } : x)) : [...ts, t],
    );
    setActiveTerm(t.id);
    setTermOpen(true);
  };
  const terminals = useRef(0); // numbers local terminals; a ref, so memoized commands see the latest
  const openTerminal = (c: ConnectionView) => {
    const n = ++terminals.current;
    addTerm({ id: `term:${c.id}:${n}`, kind: "local", connId: c.id, n });
  };
  const creates = useRef(0); // numbers Create resource tabs
  const openCreate = (c: ConnectionView, manifest?: string) => {
    const n = ++creates.current;
    addTerm({ id: `create:${c.id}:${n}`, kind: "create", connId: c.id, n, manifest });
  };
  const closeTerm = (id: string) => {
    setTerms((ts) => {
      const i = ts.findIndex((t) => t.id === id);
      const next = ts.filter((t) => t.id !== id);
      if (id === activeTerm) setActiveTerm(next.length ? next[Math.min(i, next.length - 1)].id : null);
      if (next.length === 0) setTermOpen(false);
      return next;
    });
  };
  const debugs = useRef(0); // numbers debug tabs: each adds a container of its own
  const opener = useMemo<TerminalOpener>(
    () => ({
      openPodShell: (c, namespace, pod) => addTerm({ id: `pod:${c.id}/${namespace}/${pod}`, kind: "pod", connId: c.id, namespace, pod, reopen: 0 }),
      openDebug: (c, namespace, pod, options) => addTerm({ id: `debug:${c.id}/${namespace}/${pod}:${++debugs.current}`, kind: "debug", connId: c.id, namespace, pod, options }),
      // one tab per node and image: the same node can be open with another image's tools
      openNodeShell: (c, node, image) => addTerm({ id: `node:${c.id}/${node}${image ? `#${image}` : ""}`, kind: "node", connId: c.id, node, image, reopen: 0 }),
    }),
    [], // eslint-disable-line react-hooks/exhaustive-deps -- addTerm only uses state setters
  );
  // shows a tab of the side panel, or hides the panel if it shows that tab;
  // showing the terminals with none open opens one for the current connection
  const togglePanel = (v: PanelView) => {
    if (panelOpen && panelView === v) return setPanelOpen(false);
    showPanel(v);
  };
  const togglePanelRef = useRef(togglePanel);
  togglePanelRef.current = togglePanel;
  // showing an empty terminal panel opens a terminal for the current connection
  const toggleTerminal = () => {
    if (termOpen) return setTermOpen(false);
    if (terms.length === 0 && selected) openTerminal(selected);
    else setTermOpen(true);
  };
  const toggleTerminalRef = useRef(toggleTerminal);
  toggleTerminalRef.current = toggleTerminal;

  const runTest = async (c: ConnectionView) => {
    openTab({ id: `conn:${c.id}`, kind: "connection", connId: c.id });
    setTestingId(c.id);
    setLastTestedId(c.id);
    const before = statusesRef.current[c.id]?.state;
    setStatuses((s) => ({ ...s, [c.id]: { state: "testing" } }));
    try {
      const result = await testOp.run("test", (op) => ConnectionService.Test(op, c.id));
      setStatuses((s) => ({ ...s, [c.id]: result.ok ? { state: "ok", result } : { ...failed("", !!result.unreachable), result } }));
      if (result.ok && before !== "ok" && connectedRef.current.has(c.id)) {
        // it was in use, and works again
        reconnected(c.id);
        void loadTypes(c, true);
      }
    } catch (e) {
      setStatuses((s) => ({ ...s, [c.id]: { state: "error", result: { ok: false, error: errorMessage(e), seconds: 0 } } }));
    } finally {
      setTestingId(null);
    }
  };

  const remove = async (c: ConnectionView) => {
    setDialog(null);
    try {
      await ConnectionService.Delete(c.id);
      if (focus?.id === c.id) setFocused(false); // not into the cluster of the tab that comes next
      reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const deleteEnvironment = async (name: string) => {
    try {
      await ConnectionService.DeleteEnvironment(name);
      reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const orderEnvironments = async (names: string[]) => {
    try {
      await ConnectionService.OrderEnvironments(names);
      void envs.reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const moveConnection = async (c: ConnectionView, env: string) => {
    try {
      await ConnectionService.MoveConnection(c.id, env);
      const production = (name: string) => findEnv(envs.data ?? [], name)?.production;
      if (production(env) && !c.production) setNotice(t("shell.environment.nowProduction", { name: connLabel(c), env }));
      if (production(envOf(c)) && !production(env)) setNotice(t("shell.environment.staysProduction", { name: connLabel(c) }));
      reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const onConnectionSaved = async (id: string) => {
    // a new connection must be in the list first, or its tab is dropped as one
    // that is gone; the dialog stays until then, so that nothing else is opened meanwhile
    await list.reload();
    setDialog(null);
    setTypes((s) => {
      const n = { ...s };
      delete n[id]; // settings may have changed: reload types on next expand
      return n;
    });
    openTab({ id: `conn:${id}`, kind: "connection", connId: id });
    void envs.reload();
    void mcp.reload();
  };

  const onSettingsSaved = () => {
    reload();
    setSettingsRev((r) => r + 1);
  };
  const openSettings = (section: SettingsSection) => setDialog({ kind: "settings", section });

  // a kubeconfig sync may add, change or remove connections
  useEffect(() => onConnections(() => void list.reload()), []); // eslint-disable-line react-hooks/exhaustive-deps

  // Cmd/Ctrl+K opens the command palette
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((o) => !o);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // Ctrl+` shows or hides the terminal panel; captured before a focused terminal takes the key
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey && !e.metaKey && !e.altKey && e.code === "Backquote") {
        e.preventDefault();
        e.stopPropagation();
        toggleTerminalRef.current();
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, []);

  // Cmd/Ctrl+Shift+L shows or hides the AI chat; captured like the terminal's shortcut
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && !e.altKey && e.code === "KeyL") {
        e.preventDefault();
        e.stopPropagation();
        togglePanelRef.current("chat");
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, []);

  // Cmd/Ctrl+A selects only the text block last clicked into (a .selectable
  // element) instead of every selectable text on the page; fields, editors and
  // terminals keep their own select-all.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey || (e.key.toLowerCase() !== "a" && e.code !== "KeyA")) return;
      const el = e.target as HTMLElement | null;
      if (el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable || el.closest(".xterm, .monaco-editor"))) return;
      e.preventDefault();
      const sel = window.getSelection();
      const node = sel?.anchorNode;
      const block = (node instanceof Element ? node : node?.parentElement)?.closest(".selectable");
      // with a dialog open, only text inside the topmost one counts
      const dialog = [...document.querySelectorAll("[role=dialog]")].pop();
      if (sel && block?.isConnected && (!dialog || dialog.contains(block))) sel.selectAllChildren(block);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const commands = useMemo<Command[]>(() => {
    const out: Command[] = [
      { id: "new", label: t("shell.commands.newConnection"), group: t("shell.commands.groups.command"), icon: <PlusIcon />, run: () => setDialog({ kind: "connection" }) },
      { id: "import", label: t("shell.toolbar.importKubeconfig"), group: t("shell.commands.groups.command"), icon: <FileInputIcon />, run: () => setDialog({ kind: "import" }) },
      { id: "chat", label: t("chat.title"), group: t("shell.commands.groups.command"), icon: <BotMessageSquareIcon />, run: () => showPanel("chat") },
      { id: "mcp", label: t("shell.commands.mcpSettings"), group: t("shell.commands.groups.command"), icon: <BotIcon />, run: () => openSettings("mcp") },
      { id: "settings", label: t("common.settings"), group: t("shell.commands.groups.command"), icon: <SettingsIcon />, run: () => openSettings("general") },
      { id: "theme", label: dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme"), group: t("shell.commands.groups.command"), icon: <MoonIcon />, run: toggle },
      ...pluginCommands.map((pc) => ({
        id: `plugin:${pc.plugin}:${pc.id}`,
        label: pc.title,
        hint: pc.plugin,
        group: t("shell.commands.groups.plugin"),
        icon: <PuzzleIcon />,
        run: () =>
          void PluginService.RunCommand(pc.plugin, pc.id, selected?.id ?? "")
            .then((r) => {
              if (r.open_url) void Browser.OpenURL(r.open_url);
              if (r.message) setNotice(r.message);
            })
            .catch((e) => setError(errorMessage(e))),
      })),
      ...THEMES.map((th) => ({ id: `theme:${th.id}`, label: th.name, hint: th.id === theme.id ? t("shell.commands.current") : undefined, group: t("shell.commands.groups.theme"), icon: <PaletteIcon />, run: () => setTheme(th.id) })),
      ...([
        ["system", t("settings.general.languageSystem")],
        ["en", "English"],
        ["zh-CN", "简体中文"],
      ] as [LangSetting, string][]).map(([id, label]) => ({ id: `lang:${id}`, label, hint: id === langSetting ? t("shell.commands.current") : undefined, group: t("shell.commands.groups.language"), icon: <LanguagesIcon />, run: () => setLang(id) })),
    ];
    for (const c of conns) {
      out.push(
        { id: `conn:${c.id}`, label: connLabel(c), group: t("shell.commands.groups.connection"), icon: <ServerIcon />, run: () => openTab({ id: `conn:${c.id}`, kind: "connection", connId: c.id }) },
        { id: `ov:${c.id}`, label: t("shell.menu.overview"), hint: connLabel(c), group: t("shell.commands.groups.overview"), icon: <LayoutDashboardIcon />, run: () => openOverview(c) },
        { id: `health:${c.id}`, label: t("shell.menu.health"), hint: connLabel(c), group: t("shell.commands.groups.overview"), icon: <HeartPulseIcon />, run: () => openHealth(c) },
        { id: `gpu:${c.id}`, label: "GPU", hint: connLabel(c), group: t("shell.commands.groups.overview"), icon: <CpuIcon />, run: () => openGPUs(c) },
        { id: `helm:${c.id}`, label: "Helm", hint: connLabel(c), group: t("shell.commands.groups.helm"), icon: <PackageIcon />, run: () => openHelm(c) },
        { id: `term:${c.id}`, label: t("shell.sidebar.openTerminal"), hint: connLabel(c), group: t("shell.commands.groups.terminal"), icon: <SquareTerminalIcon />, run: () => openTerminal(c) },
      );
      if (!isReadOnly(c)) out.push({ id: `create:${c.id}`, label: t("shell.terminal.createResource"), hint: connLabel(c), group: t("shell.commands.groups.resource"), icon: <FilePlusIcon />, run: () => openCreate(c) });
      for (const rt of types[c.id]?.items ?? []) {
        if (!rt.allowed) continue;
        const Icon = resourceIcon(rt.name, rt.group);
        out.push({ id: `rt:${c.id}:${rt.resource}`, label: rt.name, hint: t("shell.commands.resourceHint", { kind: rt.kind, conn: connLabel(c) }), group: t("shell.commands.groups.resource"), icon: <Icon />, run: () => openResource(c, rt) });
      }
    }
    return out;
  }, [conns, types, dark, theme, pluginCommands, selected, lang, langSetting]); // eslint-disable-line react-hooks/exhaustive-deps

  const renderTab = (t: Tab) => {
    if (t.kind === "environment")
      return (
        <EnvironmentHealthPage
          key={t.id}
          env={t.env}
          connections={conns.filter((c) => envOf(c) === t.env)}
          connected={connected}
          onConnect={loadTypes}
          onOpen={(c) => {
            chooseNamespaces(c.id, []); // the problems counted here are those of the whole cluster
            openHealth(c);
          }}
        />
      );
    const c = connById(t.connId);
    if (!c) return null;
    switch (t.kind) {
      case "connection":
        return (
          <div className="h-full overflow-y-auto">
            <ConnectionPage
              conn={c}
              status={statuses[c.id]}
              steps={lastTestedId === c.id ? testOp.steps : []}
              testing={testingId === c.id}
              connected={connected.has(c.id)}
              entered={focus?.id === c.id}
              onConnect={() => void loadTypes(c, true)}
              onDisconnect={() => void disconnect(c)}
              onTest={() => void runTest(c)}
              onEdit={() => setDialog({ kind: "connection", conn: c })}
              onDelete={() => setDialog({ kind: "delete", conn: c })}
            />
          </div>
        );
      case "list":
        return (
          <ResourceListPage
            key={t.id}
            conn={c}
            resource={t.resource}
            title={t.title}
            namespaced={t.namespaced}
            reconnects={reconnects[c.id] ?? 0}
            onLost={(error) => lost(c, error)}
          />
        );
      case "overview":
        return <OverviewPage key={t.id} conn={c} onOpenList={(resource, title) => openList(c, resource, title, resource !== "nodes")} onOpenGPUs={() => openGPUs(c)} />;
      case "health":
        return <HealthPage key={t.id} conn={c} />;
      case "plugin":
        return <PluginPage key={t.id} conn={c} plugin={t.plugin} page={t.page} title={t.title} />;
      case "gpu":
        return <GPUPage key={t.id} conn={c} />;
      case "helm":
        return <HelmPage key={t.id} conn={c} initialView={t.view} />;
    }
  };

  return (
    <TooltipProvider delayDuration={300}>
      <TerminalContext.Provider value={opener}>
        <InterceptsProvider connections={conns} network={devnet?.state === "on" ? devnet.settings?.conn_id : undefined} onShowPanel={showDevPanel} onError={setError}>
          <div className="flex h-full overflow-hidden bg-sidebar text-foreground">
            <AppSidebar
              open={sidebarOpen}
              connections={conns}
              environments={envs.data ?? []}
              activeTab={active}
              dark={dark}
              onToggleTheme={toggle}
              onMCP={() => openSettings("mcp")}
              onSettings={() => openSettings("general")}
              onNewConnection={(env) => setDialog({ kind: "connection", env })}
              onNewEnvironment={() => setDialog({ kind: "environment" })}
              onEditEnvironment={(env) => setDialog({ kind: "environment", env })}
              onDeleteEnvironment={(env) => void deleteEnvironment(env)}
              onOrderEnvironments={(names) => void orderEnvironments(names)}
              onMoveConnection={(c, env) => void moveConnection(c, env)}
              statuses={statuses}
              selectedId={selected?.id ?? null}
              onSelect={(id) => openTab({ id: `conn:${id}`, kind: "connection", connId: id })}
              focus={focus}
              onEnter={enter}
              onLeave={() => setFocused(false)}
              onTest={(c) => void runTest(c)}
              onEdit={(c) => setDialog({ kind: "connection", conn: c })}
              onDelete={(c) => setDialog({ kind: "delete", conn: c })}
              onImport={() => setDialog({ kind: "import" })}
              onRefresh={reload}
              onCollapse={() => setSidebarOpen(false)}
              types={types}
              connected={connected}
              onExpand={(c) => void loadTypes(c)}
              onDisconnect={(c) => void disconnect(c)}
              onOpenResource={openResource}
              onOpenOverview={openOverview}
              onOpenHealth={openHealth}
              onOpenEnvironmentHealth={openEnvironmentHealth}
              pluginPages={pluginPages.data ?? []}
              onOpenPluginPage={openPluginPage}
              onOpenHelm={openHelm}
              onOpenTerminal={openTerminal}
            />

            <div
              className={cn(
                "flex min-w-0 flex-1 flex-col overflow-hidden bg-background",
                sidebarOpen
                  ? "my-1.5 mr-1.5 rounded-xl border border-border/85 shadow-sm"
                  : !isMac && "m-1.5 rounded-xl border border-border/85 shadow-sm",
              )}
            >
              <AppToolbar
                sidebarOpen={sidebarOpen}
                onShowSidebar={() => setSidebarOpen(true)}
                tabs={tabs.filter(shown)}
                home={focus?.id}
                activeTabId={activeTab}
                connections={conns}
                environments={envs.data ?? []}
                onActivateTab={setActiveTab}
                onCloseTabs={closeTabs}
                onOpenPalette={() => setPaletteOpen(true)}
                panelOpen={panelOpen}
                panelView={panelView}
                termOpen={termOpen}
                termCount={terms.length}
                onToggleTerminal={toggleTerminal}
                activity={forwards.running.length + transfers.filter((v) => v.state === "running").length}
                networkOn={devnet?.state === "on"}
                onTogglePanel={togglePanel}
                dark={dark}
                onToggleTheme={toggle}
                onNewConnection={() => setDialog({ kind: "connection" })}
                onImport={() => setDialog({ kind: "import" })}
                onSettings={() => openSettings("general")}
                mcp={mcp.data}
                onUpdates={() => setDialog({ kind: "updates" })}
              />
              <div className="flex min-h-0 flex-1">
                <main className={panelOpen && panelMax ? "hidden" : "flex min-w-0 flex-1 flex-col"}>
                  {(secrets.data && !secrets.data.available) || error || notice || list.error ? (
                    <div className="flex flex-col gap-2 px-4 pt-3">
                      {secrets.data && !secrets.data.available && (
                        <Notice kind="warning">{t("shell.app.secretsUnavailable", { error: secrets.data.error })}</Notice>
                      )}
                      {list.error && <Notice kind="error">{list.error}</Notice>}
                      {error && <Notice kind="error">{error}</Notice>}
                      {notice && <Notice kind="info">{notice}</Notice>}
                    </div>
                  ) : null}
                  {active && active.kind !== "connection" && selected && <ConnectionNotice conn={selected} status={statuses[selected.id]} onConnect={() => void loadTypes(selected, true)} />}
                  <div hidden={termOpen && termMax} data-closes-drawer className="relative min-h-0 flex-1">
                    {active ? (
                      renderTab(active)
                    ) : (
                      <div className="h-full overflow-y-auto">
                        <WelcomePage
                          connections={conns}
                          statuses={statuses}
                          mcp={mcp.data}
                          onOpen={(id) => openTab({ id: `conn:${id}`, kind: "connection", connId: id })}
                          onNewConnection={() => setDialog({ kind: "connection" })}
                          onImport={() => setDialog({ kind: "import" })}
                          onMCP={() => openSettings("mcp")}
                          onSettings={() => openSettings("about")}
                        />
                      </div>
                    )}
                  </div>
                  <TerminalPanel
                    open={termOpen}
                    maximized={termMax}
                    entries={terms}
                    activeId={activeTerm}
                    connections={conns}
                    newFor={selected}
                    onActivate={(id) => {
                      setActiveTerm(id);
                      setTermOpen(true);
                    }}
                    onClose={closeTerm}
                    onNewTerminal={() => selected && openTerminal(selected)}
                    onCreateResource={() => selected && openCreate(selected)}
                    onToggle={toggleTerminal}
                    onToggleMaximized={() => setTermMax((m) => !m)}
                  />
                </main>
                <SidePanel
                  open={panelOpen}
                  view={panelView}
                  maximized={panelMax}
                  counts={{ forwards: forwards.running.length, transfers: transfers.length }}
                  connected={devnet?.state === "on"}
                  busy={transfers.some((v) => v.state === "running")}
                  onView={setPanelView}
                  onToggleMaximized={() => setPanelMax((m) => !m)}
                  onClose={() => setPanelOpen(false)}
                >
                  <ChatPanel
                    open={panelOpen && panelView === "chat"}
                    connections={conns}
                    selected={selected}
                    settingsRev={settingsRev}
                    onSettings={() => openSettings("chat")}
                    onCreateResource={(c, manifest) => openCreate(c, manifest)}
                  />
                  {panelView === "forwards" && <ForwardsList connections={conns} running={forwards.running} saved={forwards.saved} />}
                  {panelView === "transfers" && <TransfersList list={transfers} connections={conns} />}
                  {panelView === "devnet" && <DevNetworkPanel status={devnet} connections={conns} selected={selected?.id} onUninstall={() => setUninstalling(true)} />}
                </SidePanel>
              </div>
            </div>
          </div>
        </InterceptsProvider>
        {uninstalling && (
          <UninstallServiceDialog
            status={devnet}
            connections={conns}
            onDone={() => {
              setUninstalling(false);
              setNotice(t("devnet.service.uninstalled"));
            }}
            onClose={() => setUninstalling(false)}
          />
        )}

        {dialog?.kind === "connection" && (
          <ConnectionDialog initial={dialog.conn} env={dialog.env} envs={envs.data ?? []} onClose={() => setDialog(null)} onSaved={onConnectionSaved} />
        )}
        {dialog?.kind === "environment" && (
          <EnvironmentDialog
            env={dialog.env}
            connections={conns}
            onClose={() => setDialog(null)}
            onSaved={() => {
              setDialog(null);
              reload();
            }}
          />
        )}
        {dialog?.kind === "import" && (
          <ImportDialog
            envs={envs.data ?? []}
            onClose={() => setDialog(null)}
            onImported={() => {
              setDialog(null);
              reload();
            }}
          />
        )}
        {dialog?.kind === "updates" && <UpdateCenter mcp={mcp.data} onMCPChanged={() => void mcp.reload()} onClose={() => setDialog(null)} />}
        {dialog?.kind === "settings" && <SettingsDialog section={dialog.section} theme={theme} onTheme={setTheme} onClose={() => setDialog(null)} onSaved={onSettingsSaved} onMCPChanged={() => void mcp.reload()} />}
        {dialog?.kind === "delete" && <ConfirmDeleteDialog conn={dialog.conn} onCancel={() => setDialog(null)} onConfirm={() => void remove(dialog.conn)} />}
        <AskpassDialog />
        <CommandPalette open={paletteOpen} onClose={() => setPaletteOpen(false)} commands={commands} />
      </TerminalContext.Provider>
    </TooltipProvider>
  );
}
