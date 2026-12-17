// Helm changes, run with the helm command through kbx's local proxy:
// upgrade or install (with a values editor and a dry run), rollback,
// uninstall; plus the chart search and the repositories.
import { useEffect, useState } from "react";
import { LoaderCircleIcon, PlusIcon, RefreshCwIcon, SearchIcon, Trash2Icon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type HelmChart, type HelmRepo } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";

function Output({ text }: { text: string }) {
  if (!text) return null;
  return <pre className="selectable max-h-64 overflow-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap">{text}</pre>;
}

/**
 * Upgrades a release, or installs a chart (install). The chart reference and
 * version come from the added repositories; values start from the release's
 * own (or the chart's defaults when installing).
 */
export function UpgradeDialog(props: {
  conn: ConnectionView;
  install?: boolean;
  namespace: string;
  name?: string;
  chart: string; // repo/chart, or the bare chart name of a release to look up
  version?: string;
  values?: string;
  onClose: () => void;
  onDone: () => void;
}) {
  const [name, setName] = useState(props.name ?? "");
  const [namespace, setNamespace] = useState(props.namespace);
  const [chart, setChart] = useState(props.chart.includes("/") ? props.chart : "");
  const [candidates, setCandidates] = useState<string[]>([]);
  const [versions, setVersions] = useState<HelmChart[]>([]);
  const [version, setVersion] = useState(props.version ?? "");
  const [values, setValues] = useState(props.values ?? "");
  const [createNS, setCreateNS] = useState(false);
  const [busy, setBusy] = useState(false);
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);

  // a release only knows its chart's name: find the repositories that have it
  useEffect(() => {
    if (props.chart.includes("/")) return;
    BrowseService.HelmSearch(props.chart, false)
      .then((cs) => {
        const names = (cs ?? []).map((c) => c.name).filter((n) => n.endsWith("/" + props.chart));
        setCandidates(names);
        if (names.length > 0) setChart((c) => c || names[0]);
      })
      .catch((e) => setError(errorMessage(e)));
  }, [props.chart]);

  useEffect(() => {
    if (!chart.includes("/") || chart.startsWith("oci://")) {
      setVersions([]);
      return;
    }
    BrowseService.HelmSearch(chart, true)
      .then((cs) => setVersions((cs ?? []).filter((c) => c.name === chart)))
      .catch(() => setVersions([]));
  }, [chart]);

  // installing: start from the chart's default values
  useEffect(() => {
    if (!props.install || !chart || props.values) return;
    BrowseService.HelmShowValues(chart, version)
      .then((v) => setValues(v))
      .catch(() => {});
  }, [props.install, chart, version, props.values]);

  const run = async (dryRun: boolean) => {
    setBusy(true);
    setError("");
    setOutput("");
    try {
      const out = await BrowseService.HelmUpgrade({
        conn_id: props.conn.id,
        namespace,
        name,
        chart,
        version,
        values,
        install: !!props.install,
        create_namespace: createNS,
        dry_run: dryRun,
      });
      setOutput(out);
      if (!dryRun) {
        setDone(true);
        props.onDone();
      }
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const title = props.install ? `Install ${chart || "a chart"}` : `Upgrade ${props.name}`;
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            Runs helm on this computer against {props.conn.name}. Preview renders the chart and validates it with the API server without changing anything.
          </DialogDescription>
        </DialogHeader>
        {!done && (
          <div className="flex max-h-[60vh] flex-col gap-3 overflow-y-auto">
            <div className="grid grid-cols-2 gap-3">
              {props.install && (
                <Field label="Release name">
                  <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="my-release" />
                </Field>
              )}
              {props.install && (
                <Field label="Namespace">
                  <Input value={namespace} onChange={(e) => setNamespace(e.target.value)} />
                </Field>
              )}
              <Field label="Chart" hint={candidates.length > 1 ? `Found in ${candidates.length} repositories` : "repo/chart or an oci:// reference"}>
                {candidates.length > 1 ? (
                  <Select value={chart} onValueChange={setChart}>
                    <SelectTrigger className="h-9">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {candidates.map((c) => (
                        <SelectItem key={c} value={c}>
                          {c}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : (
                  <Input value={chart} onChange={(e) => setChart(e.target.value.trim())} placeholder="bitnami/nginx" />
                )}
              </Field>
              <Field label="Version" hint="Empty is the latest">
                {versions.length > 0 ? (
                  <Select value={version || "__latest__"} onValueChange={(v) => setVersion(v === "__latest__" ? "" : v)}>
                    <SelectTrigger className="h-9">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__latest__">Latest</SelectItem>
                      {versions.map((v) => (
                        <SelectItem key={v.version} value={v.version}>
                          {v.version} {v.app_version ? `(app ${v.app_version})` : ""}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : (
                  <Input value={version} onChange={(e) => setVersion(e.target.value.trim())} />
                )}
              </Field>
            </div>
            {!props.install && !chart && !error && (
              <Notice kind="warning">No added repository has a chart named {props.chart}. Add its repository (Repositories), or type an oci:// reference.</Notice>
            )}
            {props.install && (
              <Label className="font-normal">
                <Checkbox checked={createNS} onCheckedChange={(v) => setCreateNS(v === true)} />
                Create the namespace if it does not exist
              </Label>
            )}
            <Field label="Values" hint={props.install ? "The chart's defaults; change what you need." : "The release's values; they replace the current ones."}>
              <Textarea rows={12} className="font-mono text-xs" value={values} onChange={(e) => setValues(e.target.value)} />
            </Field>
          </div>
        )}
        {error && <Notice kind="error" className="whitespace-pre-wrap">{error}</Notice>}
        {done && <Notice kind="success">{props.install ? "Installed." : "Upgraded."}</Notice>}
        <Output text={output} />
        <DialogFooter>
          {done ? (
            <Button onClick={props.onClose}>Close</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                Cancel
              </Button>
              <Button variant="outline" disabled={busy || !chart || !name} onClick={() => void run(true)}>
                Preview
              </Button>
              <Button disabled={busy || !chart || !name} onClick={() => void run(false)}>
                {busy && <LoaderCircleIcon className="animate-spin" />}
                {props.install ? "Install" : "Upgrade"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Confirms and runs an uninstall or a rollback. */
export function HelmConfirmDialog(props: {
  conn: ConnectionView;
  namespace: string;
  name: string;
  action: { kind: "uninstall" } | { kind: "rollback"; revision: number };
  onClose: () => void;
  onDone: () => void;
}) {
  const [keepHistory, setKeepHistory] = useState(false);
  const [busy, setBusy] = useState(false);
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  const a = props.action;
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      setOutput(
        a.kind === "uninstall"
          ? await BrowseService.HelmUninstall(props.conn.id, props.namespace, props.name, keepHistory)
          : await BrowseService.HelmRollback(props.conn.id, props.namespace, props.name, a.revision),
      );
      setDone(true);
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>{a.kind === "uninstall" ? `Uninstall ${props.name}?` : `Roll ${props.name} back to revision ${a.revision}?`}</DialogTitle>
          <DialogDescription>
            {a.kind === "uninstall"
              ? "Deletes everything the release installed. This cannot be undone, except by installing it again."
              : "Installs that revision's chart and values again as a new revision."}
          </DialogDescription>
        </DialogHeader>
        {a.kind === "uninstall" && !done && (
          <Label className="font-normal">
            <Checkbox checked={keepHistory} onCheckedChange={(v) => setKeepHistory(v === true)} />
            Keep the release history (helm uninstall --keep-history)
          </Label>
        )}
        {error && <Notice kind="error" className="whitespace-pre-wrap">{error}</Notice>}
        <Output text={output} />
        <DialogFooter>
          {done ? (
            <Button onClick={props.onClose}>Close</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                Cancel
              </Button>
              <Button variant={a.kind === "uninstall" ? "destructive" : "default"} disabled={busy} onClick={() => void run()}>
                {busy && <LoaderCircleIcon className="animate-spin" />}
                {a.kind === "uninstall" ? "Uninstall" : "Roll back"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Searches the added repositories; a chart opens the install dialog. */
export function ChartsView({ onInstall }: { onInstall: (c: HelmChart) => void }) {
  const [query, setQuery] = useState("");
  const [charts, setCharts] = useState<HelmChart[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const search = async (q: string) => {
    setBusy(true);
    setError("");
    try {
      setCharts((await BrowseService.HelmSearch(q, false)) ?? []);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    void search("");
  }, []);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <form
        className="flex shrink-0 items-center gap-2 border-b px-3 py-2"
        onSubmit={(e) => {
          e.preventDefault();
          void search(query.trim());
        }}
      >
        <div className="flex h-8 items-center gap-1.5 rounded-md border px-2">
          <SearchIcon className="size-3.5 text-muted-foreground" />
          <input className="w-64 bg-transparent text-sm outline-none" placeholder="Search charts in your repositories" value={query} onChange={(e) => setQuery(e.target.value)} />
        </div>
        {busy && <LoaderCircleIcon className="size-4 animate-spin text-muted-foreground" />}
      </form>
      {error && <Notice kind="error" className="m-3 whitespace-pre-wrap">{error}</Notice>}
      <div className="min-h-0 flex-1 overflow-auto">
        {charts && charts.length === 0 && <p className="p-6 text-center text-muted-foreground">No charts. Add a repository first.</p>}
        {charts && charts.length > 0 && (
          <table className="w-full text-sm">
            <thead className="sticky top-0 bg-background text-left text-xs text-muted-foreground shadow-[0_1px_0_var(--border)]">
              <tr>
                {["Chart", "Version", "App version", "Description"].map((h) => (
                  <th key={h} className="px-3 py-2 font-medium">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {charts.map((c) => (
                <tr key={c.name} className="cursor-default border-b border-border/60 align-top hover:bg-accent/60" onClick={() => onInstall(c)} title="Install">
                  <td className="px-3 py-1.5 font-medium whitespace-nowrap">{c.name}</td>
                  <td className="px-3 py-1.5 whitespace-nowrap">{c.version}</td>
                  <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{c.app_version}</td>
                  <td className="px-3 py-1.5 text-xs text-muted-foreground">{c.description}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}

/** Helm's chart repositories: add, remove, update. */
export function ReposView() {
  const [repos, setRepos] = useState<HelmRepo[] | null>(null);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [output, setOutput] = useState("");
  const load = () =>
    BrowseService.HelmRepos()
      .then((r) => setRepos(r ?? []))
      .catch((e) => setError(errorMessage(e)));
  useEffect(() => {
    void load();
  }, []);
  const act = async (f: () => Promise<string>) => {
    setBusy(true);
    setError("");
    setOutput("");
    try {
      setOutput(await f());
      await load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex h-full min-h-0 flex-col gap-3 overflow-y-auto p-4">
      <p className="text-sm text-muted-foreground">These are helm's own repositories on this computer, the same as helm repo list.</p>
      <form
        className="flex items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void act(() => BrowseService.HelmRepoAdd(name.trim(), url.trim())).then(() => {
            setName("");
            setUrl("");
          });
        }}
      >
        <Field label="Name">
          <Input className="w-40" value={name} onChange={(e) => setName(e.target.value)} placeholder="bitnami" />
        </Field>
        <Field label="URL" className="flex-1">
          <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://charts.bitnami.com/bitnami" />
        </Field>
        <Button type="submit" disabled={busy || !name.trim() || !url.trim()}>
          <PlusIcon /> Add
        </Button>
        <Button type="button" variant="outline" disabled={busy} onClick={() => void act(() => BrowseService.HelmRepoUpdate())}>
          <RefreshCwIcon className={busy ? "animate-spin" : ""} /> Update all
        </Button>
      </form>
      {error && <Notice kind="error" className="whitespace-pre-wrap">{error}</Notice>}
      <Output text={output} />
      {repos && (
        <table className="w-full text-sm">
          <tbody>
            {repos.map((r) => (
              <tr key={r.name} className="border-b border-border/60">
                <td className="py-1.5 pr-3 font-medium">{r.name}</td>
                <td className="py-1.5 pr-3 font-mono text-xs text-muted-foreground">{r.url}</td>
                <td className="w-10 py-1.5">
                  <Button variant="ghost" size="icon-sm" disabled={busy} title="Remove" onClick={() => void act(() => BrowseService.HelmRepoRemove(r.name))}>
                    <Trash2Icon className="text-destructive" />
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {repos && repos.length === 0 && <p className="text-sm text-muted-foreground">No repositories yet.</p>}
    </div>
  );
}
