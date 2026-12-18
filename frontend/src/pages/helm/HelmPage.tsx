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
import { DrawerShell, ObjectDrawer, PRODUCTION_TIP } from "@/pages/object/ObjectDrawer";
import { ChartsView, HelmConfirmDialog, ReposView, UpgradeDialog } from "./HelmActions";
import { MiniTable, Mono, Rows, Section, Status } from "@/pages/object/details/parts";
import { NamespacePicker } from "@/pages/resource/ResourceListPage";
import { YamlEditor } from "@/components/common/YamlEditor";
import { cn } from "@/utils";
import { age, timeWithAge, type ObjectTarget } from "@/utils/k8s";

const key = (r: { namespace: string; name: string }) => `${r.namespace}/${r.name}`;

export function HelmPage({ conn, initialView }: { conn: ConnectionView; initialView: "releases" | "charts" }) {
  const [view, setView] = useState<"releases" | "charts" | "repos">(initialView);
  const [installing, setInstalling] = useState<{ chart: string; version: string } | null>(null);
  const [changed, setChanged] = useState(0); // bumped after a Helm change, to reload
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const [selectedNS, setSelectedNS] = useState<string[]>([]);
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
      .then((l) => setNamespaces(l ?? []))
      .catch(() => setNamespaces([]));
  }, [conn.id]);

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
      <div className="flex shrink-0 items-center gap-2 border-b px-3 py-2">
        <span className="font-semibold">Helm</span>
        <div className="flex rounded-md border p-0.5">
          {(["releases", "charts", "repos"] as const).map((v) => (
            <Button key={v} variant={view === v ? "secondary" : "ghost"} size="xs" onClick={() => setView(v)}>
              {v === "releases" ? "Releases" : v === "charts" ? "Charts" : "Repositories"}
            </Button>
          ))}
        </div>
        {view === "releases" && <NamespacePicker all={namespaces} selected={selectedNS} onChange={setSelectedNS} />}
        {view === "releases" && (
          <div className="flex h-8 items-center gap-1.5 rounded-md border px-2">
            <SearchIcon className="size-3.5 text-muted-foreground" />
            <input className="w-44 bg-transparent text-sm outline-none" placeholder="Filter by name or chart" value={filter} onChange={(e) => setFilter(e.target.value)} />
          </div>
        )}
        <div className="flex-1" />
        <span className="text-xs text-muted-foreground">changes run helm on this computer</span>
        <Tip label="Reload">
          <Button variant="ghost" size="icon-sm" onClick={() => void load()}>
            {loading ? <LoaderCircleIcon className="animate-spin" /> : <RefreshCwIcon />}
          </Button>
        </Tip>
      </div>
      {view === "charts" && (
        <div className="min-h-0 flex-1">
          <ChartsView
            onInstall={(c) => {
              if (conn.production) setError(PRODUCTION_TIP);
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
      <div className={cn("relative min-h-0 flex-1", view !== "releases" && "hidden")}>
        <div className="h-full overflow-auto">
          {releases && (
            <table className="w-full text-sm">
              <thead className="sticky top-0 z-10 bg-background text-left text-xs text-muted-foreground shadow-[0_1px_0_var(--border)]">
                <tr>
                  {["Name", "Namespace", "Revision", "Status", "Chart", "App version", "Updated"].map((h) => (
                    <th key={h} className="px-3 py-2 font-medium whitespace-nowrap">
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr
                    key={key(r)}
                    className={cn("cursor-default border-b border-border/60 hover:bg-accent/60", open && key(open) === key(r) && "bg-accent")}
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
          {releases && rows.length === 0 && <p className="p-6 text-center text-muted-foreground">No Helm releases found.</p>}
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
              onOpenObject={(t) => setObjects([t])}
            />
          </DrawerShell>
        )}
        <ObjectDrawer conn={conn} stack={objects} version={0} onNavigate={setObjects} />
      </div>
      {view === "releases" && <div className="flex h-7 shrink-0 items-center border-t px-3 text-xs text-muted-foreground">{releases ? `${rows.length} releases` : ""}</div>}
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
  const { conn, release } = props;
  const readOnly = !!conn.production;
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
      <div className="flex shrink-0 items-center gap-2 border-b px-3 py-2">
        <Badge>Helm release</Badge>
        <span className="selectable min-w-0 truncate font-semibold">{release.name}</span>
        <span className="shrink-0 text-xs text-muted-foreground">in {release.namespace}</span>
        <div className="flex-1" />
        {d && (
          <Select value={String(revision)} onValueChange={(v) => setRevision(Number(v))}>
            <SelectTrigger className="h-7 w-40 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="0">Latest (revision {d.history?.[0]?.revision ?? release.revision})</SelectItem>
              {(d.history ?? []).slice(1).map((h) => (
                <SelectItem key={h.revision} value={String(h.revision)}>
                  Revision {h.revision}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        <Tip label={readOnly ? PRODUCTION_TIP : "Upgrade with another chart version or values"}>
          <span>
            <Button variant="ghost" size="xs" disabled={readOnly || !d} onClick={() => setUpgrading(true)}>
              <ArrowUpCircleIcon /> Upgrade
            </Button>
          </span>
        </Tip>
        <Tip label={readOnly ? PRODUCTION_TIP : "Uninstall the release"}>
          <span>
            <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setConfirm({ kind: "uninstall" })}>
              <Trash2Icon /> Uninstall
            </Button>
          </span>
        </Tip>
        <Tip label="Close (Esc)">
          <Button variant="ghost" size="icon-sm" onClick={props.onClose}>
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
          <LoaderCircleIcon className="size-4 animate-spin" /> Loading…
        </div>
      )}
      {d && (
        <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1 gap-0">
          <div className="shrink-0 px-3 pt-2">
            <TabsList>
              <TabsTrigger value="overview">Overview</TabsTrigger>
              <TabsTrigger value="values">Values</TabsTrigger>
              <TabsTrigger value="manifest">Manifest</TabsTrigger>
              <TabsTrigger value="history">History</TabsTrigger>
            </TabsList>
          </div>
          <TabsContent value="overview" className="min-h-0 overflow-y-auto">
            <Section title="Release">
              <Rows
                rows={[
                  ["Status", <Status value={d.status} />],
                  ["Revision", d.revision],
                  ["Chart", `${d.chart} ${d.chart_version}`],
                  ["App version", d.app_version],
                  ["Updated", timeWithAge(d.updated)],
                  ["First deployed", timeWithAge(d.first_deployed)],
                  ["Description", d.description],
                  ["Chart description", d.chart_info?.description],
                  ["Home", d.chart_info?.home],
                  ["Sources", d.chart_info?.sources],
                  ["Kubernetes", d.chart_info?.kube_version],
                ]}
              />
            </Section>
            {d.notes && (
              <Section title="Notes" collapsed>
                <pre className="selectable overflow-x-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap">{d.notes}</pre>
              </Section>
            )}
            <Section title={`Resources (${d.resources?.length ?? 0})`}>
              <MiniTable
                head={["Kind", "Name", "Namespace"]}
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
              <Section title="Hooks" collapsed>
                <MiniTable head={["Name", "Kind", "Events", "Last run"]} rows={(d.hooks ?? []).map((h) => [h.name, h.kind, (h.events ?? []).join(", "), <Status value={h.last_run} />])} />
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
                    <EyeIcon /> Show Secret values
                  </Button>
                )}
                <span className="text-xs text-muted-foreground">{showSecrets ? "Secret values shown" : "Secret values masked"}</span>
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
              <DialogTitle>Show Secret values?</DialogTitle>
              <DialogDescription>The decoded values of the release's Secrets will be on screen. Make sure nobody is looking over your shoulder or sharing your screen.</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => setConfirming(false)}>
                Cancel
              </Button>
              <Button
                onClick={() => {
                  setConfirming(false);
                  setShowSecrets(true);
                }}
              >
                Show values
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function ValuesView({ values, defaults }: { values: string; defaults: string }) {
  const [which, setWhich] = useState<"user" | "defaults">("user");
  const text = which === "user" ? values : defaults;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-1 px-3 py-2">
        <Button variant={which === "user" ? "secondary" : "ghost"} size="xs" onClick={() => setWhich("user")}>
          Your values
        </Button>
        <Button variant={which === "defaults" ? "secondary" : "ghost"} size="xs" onClick={() => setWhich("defaults")}>
          Chart defaults
        </Button>
      </div>
      {text ? (
        <YamlEditor className="flex-1 border-t" value={text} />
      ) : (
        <p className="border-t px-4 py-3 text-xs text-muted-foreground">{which === "user" ? "No values were given; the chart defaults apply." : "The chart has no default values."}</p>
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
            Revision {h.revision}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
  return (
    <>
      <Section title={`Revisions (${history.length})`}>
        <MiniTable
          head={["Revision", "Updated", "Status", "Chart", "App version", "Description", ""]}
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
                <Undo2Icon /> Roll back
              </Button>
            ) : (
              ""
            ),
          ])}
        />
      </Section>
      {history.length > 1 && (
        <Section title="Compare">
          <div className="mb-2 flex items-center gap-2 text-sm">
            {revSelect(from, setFrom)}
            <span className="text-muted-foreground">to</span>
            {revSelect(to, setTo)}
            <Button variant="outline" size="xs" disabled={from === to} onClick={() => void compare()}>
              Compare values and manifest
            </Button>
          </div>
          {error && <Notice kind="error">{error}</Notice>}
          {diff !== null && (diff ? <DiffView diff={diff} /> : <p className="text-sm text-muted-foreground">No differences.</p>)}
          {diff !== null && <Mono className="mt-1 block text-muted-foreground">Secret values are masked in the comparison.</Mono>}
        </Section>
      )}
    </>
  );
}
