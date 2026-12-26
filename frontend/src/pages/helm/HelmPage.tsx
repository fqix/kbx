// Helm: releases (the latest revision of each, and a drawer with a revision's
// details, values, manifest and history; upgrade, rollback, uninstall), the
// charts of the added repositories (install), and the repositories. Reading
// uses Helm's release records in the cluster; changes run the helm command
// (see HelmActions). Objects of a release open in the object drawer on top.
import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowUpCircleIcon, EyeIcon, LoaderCircleIcon, RefreshCwIcon, SearchIcon, Trash2Icon, Undo2Icon, XIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type HelmRelease, type HelmReleaseDetail } from "@/api";
import { DiffView, Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tip } from "@/components/ui/tooltip";
import { DrawerPin, DrawerShell, ObjectDrawer } from "@/pages/object/ObjectDrawer";
import { ChartsView, HelmConfirmDialog, ReposView, UpgradeDialog } from "./HelmActions";
import { MiniTable, Mono, Rows, Section, Status } from "@/pages/object/details/parts";
import { NamespacePicker } from "@/pages/resource/ResourceListPage";
import { YamlEditor } from "@/components/common/YamlEditor";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { age, timeWithAge, type ObjectTarget } from "@/utils/k8s";
import { isReadOnly, readOnlyReason } from "@/utils/connection";
import { forgetMissingNamespaces, useNamespaces } from "@/utils/namespaces";

const key = (r: { namespace: string; name: string }) => `${r.namespace}/${r.name}`;

export function HelmPage({ conn, initialView }: { conn: ConnectionView; initialView: "releases" | "charts" }) {
  const t = useT();
  const [view, setView] = useState<"releases" | "charts" | "repos">(initialView);
  const [installing, setInstalling] = useState<{ chart: string; version: string } | null>(null);
  const [changed, setChanged] = useState(0); // bumped after a Helm change, to reload
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const [selectedNS, setSelectedNS] = useNamespaces(conn); // the same on every page of the connection
  const [releases, setReleases] = useState<HelmRelease[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [filter, setFilter] = useState("");
  const [open, setOpen] = useState<HelmRelease | null>(null);
  const [objects, setObjects] = useState<ObjectTarget[]>([]);
  const request = useRef(0);
  const nsKey = selectedNS.join(",");

  useEffect(() => {
    BrowseService.Namespaces(conn.id)
      .then((l) => {
        setNamespaces(l ?? []);
        forgetMissingNamespaces(conn.id, l ?? []);
      })
      .catch(() => setNamespaces([conn.default_namespace || "default"])); // may not list them: the one it is meant for
  }, [conn.id, conn.default_namespace]);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
    try {
      const parts = await Promise.all((selectedNS.length ? selectedNS : [""]).map((ns) => BrowseService.HelmReleases(conn.id, ns)));
      if (id !== request.current) return;
      setReleases(parts.flatMap((p) => p ?? []));
      setError("");
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [conn.id, nsKey]); // eslint-disable-line react-hooks/exhaustive-deps

  // releases load when that view shows, so the Charts tab does not read them
  useEffect(() => {
    if (view === "releases") void load();
  }, [load, changed, view]);

  const q = filter.trim().toLowerCase();
  const rows = (releases ?? []).filter((r) => !q || r.name.toLowerCase().includes(q) || r.chart.toLowerCase().includes(q) || r.namespace.toLowerCase().includes(q));

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border/75 bg-muted/20 px-3.5 py-2">
        <span className="text-[13.5px] font-semibold tracking-tight">Helm</span>
        <div className="flex rounded-lg border border-border/70 bg-muted/65 p-0.5">
          {(["releases", "charts", "repos"] as const).map((v) => (
            <button
              key={v}
              type="button"
              onClick={() => setView(v)}
              className={cn(
                "rounded-md px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-all",
                view === v ? "bg-background text-foreground shadow-2xs ring-1 ring-border/70" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {t(`helm.views.${v}`)}
            </button>
          ))}
        </div>
        {view === "releases" && <NamespacePicker all={namespaces} selected={selectedNS} onChange={setSelectedNS} />}
        {view === "releases" && (
          <div className="flex h-8 items-center gap-1.5 rounded-lg border border-input/90 bg-background/60 px-2.5 shadow-2xs transition-all focus-within:border-primary/60 focus-within:ring-[3px] focus-within:ring-primary/18">
            <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
            <input spellCheck={false} autoCorrect="off" autoCapitalize="off" className="w-44 bg-transparent text-[13px] outline-none placeholder:text-muted-foreground/80" placeholder={t("helm.filter")} value={filter} onChange={(e) => setFilter(e.target.value)} />
          </div>
        )}
        <div className="ml-auto flex items-center gap-2">
          <span className="text-xs text-muted-foreground">{t("helm.runsLocally")}</span>
          <Tip label={t("common.reload")}>
            <Button variant="ghost" size="icon-sm" aria-label={t("common.reload")} onClick={() => void load()}>
              {loading ? <LoaderCircleIcon className="animate-spin text-primary" /> : <RefreshCwIcon />}
            </Button>
          </Tip>
        </div>
      </div>
      {view === "charts" && (
        <div className="min-h-0 flex-1">
          <ChartsView
            onInstall={(c) => {
              if (isReadOnly(conn)) setError(readOnlyReason(conn));
              else setInstalling({ chart: c.name, version: c.version });
            }}
          />
        </div>
      )}
      {view === "repos" && (
        <div className="min-h-0 flex-1">
          <ReposView />
        </div>
      )}
      {installing && (
        <UpgradeDialog
          conn={conn}
          install
          namespace={selectedNS[0] ?? conn.default_namespace ?? "default"}
          chart={installing.chart}
          version={installing.version}
          onClose={() => setInstalling(null)}
          onDone={() => setChanged((n) => n + 1)}
        />
      )}
      {error && <Notice kind="error" className="m-3">{error}</Notice>}
      <div className={cn("relative flex min-h-0 flex-1", view !== "releases" && "hidden")}>
        <div className="h-full min-w-0 flex-1 overflow-auto">
          {releases && (
            <table className="w-full text-[13px]">
              <thead className="sticky top-0 z-10 bg-muted/45 text-left text-[11px] font-semibold tracking-wider text-muted-foreground uppercase backdrop-blur-md shadow-[0_1px_0_var(--border)]">
                <tr>
                  {[t("helm.columns.name"), t("common.namespace"), t("helm.columns.revision"), t("helm.columns.status"), t("helm.columns.chart"), t("helm.columns.appVersion"), t("helm.columns.updated")].map((h) => (
                    <th key={h} className="px-3 py-2 font-semibold whitespace-nowrap">
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr
                    key={key(r)}
                    data-keeps-drawer
                    className={cn(
                      "cursor-default border-b border-border/50 transition-colors hover:bg-primary/[0.045] dark:hover:bg-white/[0.03]",
                      open && key(open) === key(r) && "bg-primary/10 hover:bg-primary/12",
                    )}
                    onClick={() => {
                      setObjects([]);
                      setOpen(r);
                    }}
                  >
                    <td className="px-3 py-1.5 font-medium whitespace-nowrap">{r.name}</td>
                    <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{r.namespace}</td>
                    <td className="px-3 py-1.5 tabular-nums">{r.revision}</td>
                    <td className="px-3 py-1.5 whitespace-nowrap">
                      <Status value={r.status} />
                    </td>
                    <td className="px-3 py-1.5 whitespace-nowrap">
                      {r.chart}-{r.chart_version}
                    </td>
                    <td className="px-3 py-1.5 whitespace-nowrap">{r.app_version}</td>
                    <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground" title={r.updated}>
                      {age(r.updated)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {releases && rows.length === 0 && <p className="p-6 text-center text-muted-foreground">{t("helm.noReleases")}</p>}
        </div>
        {open && (
          // Escape closes the object drawer first when one is open on top
          <DrawerShell onClose={() => objects.length === 0 && setOpen(null)}>
            <ReleaseBody
              key={key(open)}
              conn={conn}
              release={open}
              changed={changed}
              onChanged={() => setChanged((n) => n + 1)}
              onUninstalled={() => {
                setOpen(null);
                setChanged((n) => n + 1);
              }}
              onClose={() => setOpen(null)}
              onOpenObject={(o) => setObjects([o])}
            />
          </DrawerShell>
        )}
        {/* over the release's drawer */}
        <ObjectDrawer conn={conn} stack={objects} version={0} overlay onNavigate={setObjects} />
      </div>
      {view === "releases" && <div className="flex h-7 shrink-0 items-center border-t border-border/75 bg-muted/15 px-3.5 text-xs text-muted-foreground">{releases ? t("helm.releaseCount", { count: rows.length }) : ""}</div>}
    </div>
  );
}

function ReleaseBody(props: {
  conn: ConnectionView;
  release: HelmRelease;
  changed: number;
  onChanged: () => void;
  onUninstalled: () => void;
  onClose: () => void;
  onOpenObject: (t: ObjectTarget) => void;
}) {
  const t = useT();
  const { conn, release } = props;
  const readOnly = isReadOnly(conn);
  const [upgrading, setUpgrading] = useState(false);
  const [confirm, setConfirm] = useState<{ kind: "uninstall" } | { kind: "rollback"; revision: number } | null>(null);
  const [revision, setRevision] = useState(0); // 0 is the latest
  const [showSecrets, setShowSecrets] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [detail, setDetail] = useState<HelmReleaseDetail | null>(null);
  const [error, setError] = useState("");
  const [tab, setTab] = useState("overview");

  useEffect(() => {
    BrowseService.HelmRelease(conn.id, release.namespace, release.name, revision, showSecrets)
      .then((d) => {
        setDetail(d);
        setError("");
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, release.namespace, release.name, revision, showSecrets, props.changed]);

  const d = detail;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-start gap-2 border-b border-border/75 bg-muted/20 px-3.5 py-2">
        <div className="flex min-h-7 min-w-0 flex-1 flex-wrap items-center gap-2">
          <Badge variant="primary">{t("helm.release.badge")}</Badge>
          <span className="selectable min-w-0 truncate text-[13.5px] font-semibold tracking-tight">{release.name}</span>
          <span className="shrink-0 text-xs text-muted-foreground">{t("helm.release.inNamespace", { namespace: release.namespace })}</span>
          <div className="flex-1" />
          {d && (
            <Select value={String(revision)} onValueChange={(v) => setRevision(Number(v))}>
              <SelectTrigger className="h-7 w-40 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="0">{t("helm.release.latest", { revision: d.history?.[0]?.revision ?? release.revision })}</SelectItem>
                {(d.history ?? []).slice(1).map((h) => (
                  <SelectItem key={h.revision} value={String(h.revision)}>
                    {t("helm.release.revision", { revision: h.revision })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <Tip label={readOnly ? readOnlyReason(conn) : t("helm.release.upgradeTip")}>
            <span>
              <Button variant="ghost" size="xs" disabled={readOnly || !d} onClick={() => setUpgrading(true)}>
                <ArrowUpCircleIcon /> {t("helm.release.upgrade")}
              </Button>
            </span>
          </Tip>
          <Tip label={readOnly ? readOnlyReason(conn) : t("helm.release.uninstallTip")}>
            <span>
              <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setConfirm({ kind: "uninstall" })}>
                <Trash2Icon /> {t("helm.release.uninstall")}
              </Button>
            </span>
          </Tip>
        </div>
        <DrawerPin />
        <Tip label={t("helm.release.closeTip")}>
          <Button variant="ghost" size="icon-sm" aria-label={t("common.close")} onClick={props.onClose}>
            <XIcon />
          </Button>
        </Tip>
      </div>
      {upgrading && d && (
        <UpgradeDialog
          conn={conn}
          namespace={release.namespace}
          name={release.name}
          chart={d.chart}
          version={d.chart_version}
          values={d.values}
          onClose={() => setUpgrading(false)}
          onDone={props.onChanged}
        />
      )}
      {confirm && (
        <HelmConfirmDialog
          conn={conn}
          namespace={release.namespace}
          name={release.name}
          action={confirm}
          onClose={() => {
            const uninstalled = confirm.kind === "uninstall";
            setConfirm(null);
            if (uninstalled) props.onUninstalled();
          }}
          onDone={() => confirm.kind !== "uninstall" && props.onChanged()}
        />
      )}
      {error && <Notice kind="error" className="m-3">{error}</Notice>}
      {!d && !error && (
        <div className="flex items-center gap-2 p-4 text-sm text-muted-foreground">
          <LoaderCircleIcon className="size-4 animate-spin" /> {t("common.loading")}
        </div>
      )}
      {d && (
        <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1 gap-0">
          <div className="shrink-0 px-3 pt-2">
            <TabsList>
              <TabsTrigger value="overview">{t("helm.tabs.overview")}</TabsTrigger>
              <TabsTrigger value="values">{t("helm.tabs.values")}</TabsTrigger>
              <TabsTrigger value="manifest">{t("helm.tabs.manifest")}</TabsTrigger>
              <TabsTrigger value="history">{t("helm.tabs.history")}</TabsTrigger>
            </TabsList>
          </div>
          <TabsContent value="overview" className="min-h-0 overflow-y-auto">
            <Section title={t("helm.overview.release")}>
              <Rows
                rows={[
                  [t("helm.columns.status"), <Status value={d.status} />],
                  [t("helm.columns.revision"), d.revision],
                  [t("helm.columns.chart"), `${d.chart} ${d.chart_version}`],
                  [t("helm.columns.appVersion"), d.app_version],
                  [t("helm.columns.updated"), timeWithAge(d.updated)],
                  [t("helm.overview.firstDeployed"), timeWithAge(d.first_deployed)],
                  [t("helm.columns.description"), d.description],
                  [t("helm.overview.chartDescription"), d.chart_info?.description],
                  [t("helm.overview.home"), d.chart_info?.home],
                  [t("helm.overview.sources"), d.chart_info?.sources],
                  [t("helm.overview.kubernetes"), d.chart_info?.kube_version],
                ]}
              />
            </Section>
            {d.notes && (
              <Section title={t("helm.overview.notes")} collapsed>
                <pre className="selectable overflow-x-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap">{d.notes}</pre>
              </Section>
            )}
            <Section title={t("helm.overview.resources", { count: d.resources?.length ?? 0 })}>
              <MiniTable
                head={[t("common.kind"), t("helm.columns.name"), t("common.namespace")]}
                rows={(d.resources ?? []).map((r) => [
                  r.kind,
                  <button className="text-left text-info hover:underline" onClick={() => props.onOpenObject({ resource: r.resource, kind: r.kind, namespace: r.namespace, name: r.name })}>
                    {r.name}
                  </button>,
                  <span className="text-muted-foreground">{r.namespace}</span>,
                ])}
              />
            </Section>
            {(d.hooks?.length ?? 0) > 0 && (
              <Section title={t("helm.overview.hooks")} collapsed>
                <MiniTable head={[t("helm.columns.name"), t("common.kind"), t("helm.overview.events"), t("helm.overview.lastRun")]} rows={(d.hooks ?? []).map((h) => [h.name, h.kind, (h.events ?? []).join(", "), <Status value={h.last_run} />])} />
              </Section>
            )}
          </TabsContent>
          <TabsContent value="values" className="min-h-0">
            <ValuesView values={d.values} defaults={d.default_values} />
          </TabsContent>
          <TabsContent value="manifest" className="min-h-0">
            <div className="flex h-full min-h-0 flex-col">
              <div className="flex shrink-0 items-center gap-2 px-3 py-2">
                {!showSecrets && (
                  <Button variant="ghost" size="xs" onClick={() => setConfirming(true)}>
                    <EyeIcon /> {t("helm.secrets.show")}
                  </Button>
                )}
                <span className="text-xs text-muted-foreground">{showSecrets ? t("helm.secrets.shown") : t("helm.secrets.masked")}</span>
              </div>
              <YamlEditor className="flex-1 border-t" value={d.manifest} connId={conn.id} />
            </div>
          </TabsContent>
          <TabsContent value="history" className="min-h-0 overflow-y-auto">
            <HistoryView
              conn={conn}
              release={release}
              history={d.history ?? []}
              onRollback={readOnly ? undefined : (rev) => setConfirm({ kind: "rollback", revision: rev })}
              onView={(rev) => {
                setRevision(rev);
                setTab("overview");
              }}
            />
          </TabsContent>
        </Tabs>
      )}
      {confirming && (
        <Dialog open onOpenChange={(o) => !o && setConfirming(false)}>
          <DialogContent showClose={false}>
            <DialogHeader>
              <DialogTitle>{t("helm.secrets.confirmTitle")}</DialogTitle>
              <DialogDescription>{t("helm.secrets.confirmText")}</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => setConfirming(false)}>
                {t("common.cancel")}
              </Button>
              <Button
                onClick={() => {
                  setConfirming(false);
                  setShowSecrets(true);
                }}
              >
                {t("helm.secrets.confirm")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function ValuesView({ values, defaults }: { values: string; defaults: string }) {
  const t = useT();
  const [which, setWhich] = useState<"user" | "defaults">("user");
  const text = which === "user" ? values : defaults;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-1 px-3 py-2">
        <Button variant={which === "user" ? "secondary" : "ghost"} size="xs" onClick={() => setWhich("user")}>
          {t("helm.values.user")}
        </Button>
        <Button variant={which === "defaults" ? "secondary" : "ghost"} size="xs" onClick={() => setWhich("defaults")}>
          {t("helm.values.defaults")}
        </Button>
      </div>
      {text ? (
        <YamlEditor className="flex-1 border-t" value={text} />
      ) : (
        <p className="border-t px-4 py-3 text-xs text-muted-foreground">{which === "user" ? t("helm.values.noUser") : t("helm.values.noDefaults")}</p>
      )}
    </div>
  );
}

function HistoryView(props: {
  conn: ConnectionView;
  release: HelmRelease;
  history: HelmRelease[];
  onView: (revision: number) => void;
  onRollback?: (revision: number) => void;
}) {
  const t = useT();
  const { history } = props;
  const [from, setFrom] = useState(history[1]?.revision ?? 0);
  const [to, setTo] = useState(history[0]?.revision ?? 0);
  const [diff, setDiff] = useState<string | null>(null);
  const [error, setError] = useState("");
  const compare = async () => {
    setError("");
    try {
      setDiff(await BrowseService.HelmDiff(props.conn.id, props.release.namespace, props.release.name, from, to));
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const revSelect = (value: number, set: (n: number) => void) => (
    <Select value={String(value)} onValueChange={(v) => set(Number(v))}>
      <SelectTrigger className="h-7 w-28 text-xs">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {history.map((h) => (
          <SelectItem key={h.revision} value={String(h.revision)}>
            {t("helm.release.revision", { revision: h.revision })}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
  return (
    <>
      <Section title={t("helm.history.revisions", { count: history.length })}>
        <MiniTable
          head={[t("helm.columns.revision"), t("helm.columns.updated"), t("helm.columns.status"), t("helm.columns.chart"), t("helm.columns.appVersion"), t("helm.columns.description"), ""]}
          rows={history.map((h, i) => [
            <button className="text-info hover:underline" onClick={() => props.onView(h.revision)}>
              {h.revision}
            </button>,
            <span title={h.updated}>{age(h.updated)}</span>,
            <Status value={h.status} />,
            `${h.chart}-${h.chart_version}`,
            h.app_version,
            <span className="text-xs">{h.description}</span>,
            i > 0 && props.onRollback ? (
              <Button variant="ghost" size="xs" onClick={() => props.onRollback!(h.revision)}>
                <Undo2Icon /> {t("helm.history.rollBack")}
              </Button>
            ) : (
              ""
            ),
          ])}
        />
      </Section>
      {history.length > 1 && (
        <Section title={t("helm.history.compare")}>
          <div className="mb-2 flex items-center gap-2 text-sm">
            {revSelect(from, setFrom)}
            <span className="text-muted-foreground">{t("helm.history.to")}</span>
            {revSelect(to, setTo)}
            <Button variant="outline" size="xs" disabled={from === to} onClick={() => void compare()}>
              {t("helm.history.compareButton")}
            </Button>
          </div>
          {error && <Notice kind="error">{error}</Notice>}
          {diff !== null && (diff ? <DiffView diff={diff} /> : <p className="text-sm text-muted-foreground">{t("helm.history.noDiff")}</p>)}
          {diff !== null && <Mono className="mt-1 block text-muted-foreground">{t("helm.history.masked")}</Mono>}
        </Section>
      )}
    </>
  );
}
