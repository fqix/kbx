// A resource type as a live table: namespace and label filters, refreshed by a watch.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { FilePlus2Icon, LoaderCircleIcon, RadioIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { BrowseService, errorMessage, newOpId, onChanged, type ConnectionView, type TableView } from "@/api";
import { Notice } from "@/components/common";
import { ApplyDialog } from "@/components/dialogs/ApplyDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tip } from "@/components/ui/tooltip";

const ALL = "__all__";

export function ResourceListPage(props: {
  conn: ConnectionView;
  resource: string;
  title: string;
  namespaced: boolean;
  onOpen: (namespace: string, name: string, kind: string) => void;
}) {
  const { conn, resource } = props;
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const [ns, setNs] = useState<string>(conn.default_namespace || ALL);
  const [labelInput, setLabelInput] = useState("");
  const [labels, setLabels] = useState("");
  const [filter, setFilter] = useState("");
  const [table, setTable] = useState<TableView | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [live, setLive] = useState(false);
  const [watchGen, setWatchGen] = useState(0); // bumped to start a new watch after the server ended one
  const [nsError, setNsError] = useState("");
  const [nsInput, setNsInput] = useState(conn.default_namespace ?? "");
  const [applying, setApplying] = useState(false);
  const request = useRef(0); // ignores responses of superseded requests
  const namespace = props.namespaced && ns !== ALL ? ns : "";

  useEffect(() => {
    if (!props.namespaced) return;
    BrowseService.Namespaces(conn.id)
      .then((list) => {
        setNamespaces(list ?? []);
        setNsError("");
      })
      .catch((e) => {
        setNamespaces([]);
        setNsError(errorMessage(e));
      });
  }, [conn.id, props.namespaced]);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
    try {
      const t = await BrowseService.List(conn.id, resource, namespace, labels);
      if (id !== request.current) return;
      setTable(t);
      setError("");
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [conn.id, resource, namespace, labels]);

  // load, then keep the table fresh with a watch while the tab is open
  useEffect(() => {
    void load();
    const watch = newOpId("watch");
    const off = onChanged(watch, (ended) => {
      void load();
      if (ended) setWatchGen((g) => g + 1);
    });
    BrowseService.Watch(watch, conn.id, resource, namespace, labels)
      .then(() => setLive(true))
      .catch(() => setLive(false));
    return () => {
      off();
      setLive(false);
      void BrowseService.StopStream(watch);
    };
  }, [conn.id, resource, namespace, labels, load, watchGen]);

  const rows = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const all = table?.rows ?? [];
    return q ? all.filter((r) => r.name.toLowerCase().includes(q) || r.namespace.toLowerCase().includes(q)) : all;
  }, [table, filter]);
  const showNS = props.namespaced && namespace === "";

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b px-3 py-2">
        <span className="font-semibold">{props.title}</span>
        {props.namespaced && nsError && (
          <Tip label={`Namespaces cannot be listed (${nsError}); type one, or leave empty for all`}>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                setNs(nsInput.trim() || ALL);
              }}
            >
              <Input className="h-8 w-44" placeholder="namespace" value={nsInput} onChange={(e) => setNsInput(e.target.value)} onBlur={() => setNs(nsInput.trim() || ALL)} />
            </form>
          </Tip>
        )}
        {props.namespaced && !nsError && (
          <Select value={ns} onValueChange={setNs}>
            <SelectTrigger className="h-8 w-52">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>All namespaces</SelectItem>
              {namespaces.map((n) => (
                <SelectItem key={n} value={n}>
                  {n}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            setLabels(labelInput.trim());
          }}
        >
          <Input className="h-8 w-56 font-mono text-xs" placeholder="label selector, e.g. app=web" value={labelInput} onChange={(e) => setLabelInput(e.target.value)} />
        </form>
        <div className="flex h-8 items-center gap-1.5 rounded-md border px-2">
          <SearchIcon className="size-3.5 text-muted-foreground" />
          <input className="w-36 bg-transparent text-sm outline-none" placeholder="Filter by name" value={filter} onChange={(e) => setFilter(e.target.value)} />
        </div>
        <div className="flex-1" />
        <Tip label={conn.production ? "Production connections are read-only" : "Create or update objects from YAML"}>
          <span>
            <Button variant="ghost" size="xs" disabled={!!conn.production} onClick={() => setApplying(true)}>
              <FilePlus2Icon /> Apply YAML
            </Button>
          </span>
        </Tip>
        {applying && <ApplyDialog conn={conn} namespace={namespace} onClose={() => setApplying(false)} />}
        {live && (
          <Tip label="Updates live through a watch">
            <span className="flex items-center gap-1 text-xs text-success">
              <RadioIcon className="size-3.5" /> live
            </span>
          </Tip>
        )}
        <Tip label="Reload">
          <Button variant="ghost" size="icon-sm" onClick={() => void load()}>
            {loading ? <LoaderCircleIcon className="animate-spin" /> : <RefreshCwIcon />}
          </Button>
        </Tip>
      </div>
      {error && <Notice kind="error" className="m-3">{error}</Notice>}
      <div className="min-h-0 flex-1 overflow-auto">
        {table && (
          <table className="w-full text-sm">
            <thead className="sticky top-0 z-10 bg-background text-left text-xs text-muted-foreground shadow-[0_1px_0_var(--border)]">
              <tr>
                {showNS && <th className="px-3 py-2 font-medium whitespace-nowrap">Namespace</th>}
                {table.columns?.map((c) => (
                  <th key={c} className="px-3 py-2 font-medium whitespace-nowrap">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.namespace + "/" + r.name} className="cursor-default border-b border-border/60 hover:bg-accent/60" onClick={() => props.onOpen(r.namespace, r.name, table.kind)}>
                  {showNS && <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{r.namespace}</td>}
                  {r.cells?.map((c, i) => (
                    <td key={i} className={`max-w-[420px] truncate px-3 py-1.5 whitespace-nowrap ${i === 0 ? "font-medium" : ""}`} title={c}>
                      {c}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {table && rows.length === 0 && <p className="p-6 text-center text-muted-foreground">No {props.title.toLowerCase()} found.</p>}
      </div>
      <div className="flex h-7 shrink-0 items-center border-t px-3 text-xs text-muted-foreground">
        {table ? `${rows.length}${rows.length !== (table.rows?.length ?? 0) ? ` of ${table.rows?.length ?? 0}` : ""} items` : ""}
        {table?.more && <span className="ml-2 text-warning">only the first 2000 are shown; narrow the namespace or label selector</span>}
      </div>
    </div>
  );
}
