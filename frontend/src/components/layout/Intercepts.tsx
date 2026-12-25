// Sending requests to Services to this computer: the list that everything
// shares, the dialogs that start it, and the parts of the side panel that show it.
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { LoaderCircleIcon, PlusIcon, SquareIcon } from "lucide-react";
import { DevService, errorMessage, onIntercepts, type ConnectionView, type InterceptTest, type InterceptView, type TakenService } from "@/api";
import { Notice } from "@/components/common";
import { useCopy } from "@/components/common/Copy";
import { InterceptCleanDialog } from "@/components/dialogs/InterceptCleanDialog";
import { InterceptDialog } from "@/components/dialogs/InterceptDialog";
import { PreviewDialog } from "@/components/dialogs/PreviewDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t, tx, useT } from "@/i18n";
import { connLabel, isReadOnly } from "@/utils/connection";
import { interceptOf, portList, tryCommand } from "@/utils/intercept";

type Dialog = { kind: "start"; conn: ConnectionView; namespace: string; service: string } | { kind: "preview"; connID?: string; namespace?: string } | { kind: "clean"; conn: ConnectionView };

interface Intercepts {
  list: InterceptView[];
  /** Asks how to send a Service's requests here. */
  start: (conn: ConnectionView, namespace: string, service: string) => void;
  preview: (connID?: string, namespace?: string) => void;
  clean: (conn: ConnectionView) => void;
  stop: (id: string) => void;
  /** Changes when Services may have been restored that are not in the list. */
  revision: number;
}

const Ctx = createContext<Intercepts>({ list: [], start: () => {}, preview: () => {}, clean: () => {}, stop: () => {}, revision: 0 });

export const useIntercepts = () => useContext(Ctx);

export function InterceptsProvider(props: { connections: ConnectionView[]; network?: string /* the connection whose network is connected */; onShowPanel: () => void; onError: (e: string) => void; children: ReactNode }) {
  const { onError } = props;
  const [list, setList] = useState<InterceptView[]>([]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const load = () => void DevService.Intercepts().then((l) => setList(l ?? []), () => {});
    load();
    return onIntercepts(load);
  }, []);
  const stop = useCallback((id: string) => void DevService.StopIntercept(id).catch((e) => onError(errorMessage(e))), [onError]);
  const value = useMemo<Intercepts>(
    () => ({
      list,
      stop,
      revision,
      start: (conn, namespace, service) => setDialog({ kind: "start", conn, namespace, service }),
      preview: (connID, namespace) => setDialog({ kind: "preview", connID, namespace }),
      clean: (conn) => setDialog({ kind: "clean", conn }),
    }),
    [list, stop, revision],
  );
  const close = () => setDialog(null);
  return (
    <Ctx.Provider value={value}>
      {props.children}
      {dialog?.kind === "start" && (
        <InterceptDialog
          conn={dialog.conn}
          namespace={dialog.namespace}
          service={dialog.service}
          inNetwork={props.network === dialog.conn.id}
          onBackground={() => {
            close();
            props.onShowPanel();
          }}
          onError={onError}
          onClose={close}
        />
      )}
      {dialog?.kind === "preview" && (
        <PreviewDialog
          connections={props.connections.filter((c) => !isReadOnly(c))}
          connID={dialog.connID}
          namespace={dialog.namespace}
          onStarted={() => {
            close();
            props.onShowPanel();
          }}
          onClose={close}
        />
      )}
      {dialog?.kind === "clean" && <InterceptCleanDialog conn={dialog.conn} onRestored={() => setRevision((r) => r + 1)} onClose={close} />}
    </Ctx.Provider>
  );
}

/** The Services with a relay in some namespaces, by "namespace/name": also those of others. */
export function useTakenServices(conn: ConnectionView, on: boolean, namespaces: string[]): Map<string, TakenService> {
  const { list, revision } = useIntercepts();
  const [taken, setTaken] = useState<Map<string, TakenService>>(new Map());
  const states = list.map((v) => v.id + v.state).join();
  const scope = namespaces.join();
  useEffect(() => {
    if (!on || isReadOnly(conn)) return setTaken(new Map());
    let current = true;
    let timer = 0;
    // a relay removes itself a few seconds after its last user has gone: one that seems unused is looked at again
    const load = (again: boolean) =>
      Promise.all((scope ? scope.split(",") : [""]).map((ns) => DevService.TakenServices(conn.id, ns))).then(
        (l) => {
          if (!current) return;
          const all = l.flatMap((x) => x ?? []);
          const sure = again ? all : all.filter((s) => s.broken || !!s.users?.length || !!s.error);
          setTaken(new Map(sure.map((s) => [`${s.namespace}/${s.service}`, s])));
          if (sure.length < all.length) timer = window.setTimeout(() => void load(true), 8000);
        },
        () => {}, // not everybody may look for them, and the list is of use without
      );
    void load(false);
    return () => {
      current = false;
      window.clearTimeout(timer);
    };
  }, [conn, on, scope, states, revision]);
  return taken;
}

/** Whether something of local development is on: the network, or requests that come to this computer. */
export function useDeveloping(networkOn: boolean): boolean {
  const { list } = useIntercepts();
  return networkOn || list.some((v) => v.state !== "ended");
}

/** What a Service's row says about it, or null. */
export function InterceptTag(props: { connID: string; namespace: string; service: string; taken?: TakenService }) {
  const t = useT();
  const { list } = useIntercepts();
  const mine = interceptOf(list, props.connID, props.namespace, props.service);
  if (mine) {
    const s = stateTag(mine);
    return <Badge variant={s.tone}>{s.text}</Badge>;
  }
  const s = props.taken;
  if (!s) return null;
  if (s.broken) return <Badge variant="destructive">{t("intercept.tag.left")}</Badge>;
  const users = s.users ?? [];
  const all = users.find((u) => !u.value);
  if (all) return <Badge variant="warning">{t("intercept.tag.otherAll", { user: all.user })}</Badge>;
  if (users.length > 0) return <Badge variant="info">{t("intercept.tag.other", { user: users.map((u) => u.user).join(", ") })}</Badge>;
  return s.error ? null : <Badge>{t("intercept.tag.left")}</Badge>;
}

function stateTag(v: InterceptView): { text: string; tone: "primary" | "warning" | "outline" } {
  if (v.state === "starting" || v.state === "stopping" || v.state === "reconnecting") return { text: t(`intercept.tag.${v.state}`), tone: "outline" };
  if (v.silent) return { text: t("intercept.tag.noProgram"), tone: "warning" };
  if (v.kind === "preview") return { text: t("intercept.tag.preview"), tone: "primary" };
  return v.kind === "all" ? { text: t("intercept.tag.all"), tone: "warning" } : { text: t("intercept.tag.header"), tone: "primary" };
}

/** Sends a request where others in the cluster would, and says what became of it. */
export function useTest(id: string | undefined) {
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<InterceptTest | null>(null);
  const [error, setError] = useState("");
  const send = async () => {
    if (!id) return;
    setBusy(true);
    setError("");
    setResult(null);
    try {
      setResult(await DevService.TestIntercept(id));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return { busy, result, error, send };
}

export function TestResult({ result, error }: { result: InterceptTest | null; error: string }) {
  const t = useT();
  if (error) return <span className="text-xs break-words text-destructive">{error}</span>;
  if (!result) return null;
  return result.reached ? (
    <span className="text-xs text-success">{result.status ? t("intercept.test.reached", { status: result.status }) : t("intercept.test.reachedRaw")}</span>
  ) : (
    <span className="text-xs text-warning">{t("intercept.test.missed", { status: result.status })}</span>
  );
}

/** Minutes and seconds until a relay that lost this computer puts the Service back. */
function useGraceLeft(lost: string | undefined): string {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!lost) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [lost]);
  if (!lost) return "";
  const s = Math.max(0, Math.round((new Date(lost).getTime() + GRACE_MS - now) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

const GRACE_MS = 10 * 60_000; // service.relayGrace

/** The parts of the side panel about requests that come to this computer. */
export function InterceptSections(props: { connections: ConnectionView[]; selected?: ConnectionView }) {
  const t = useT();
  const { list, preview, clean } = useIntercepts();
  const [error, setError] = useState("");
  const services = list.filter((v) => v.kind !== "preview");
  const previews = list.filter((v) => v.kind === "preview");
  const conn = props.selected && !isReadOnly(props.selected) ? props.selected : undefined;
  const stopAll = () => {
    setError("");
    DevService.StopIntercepts().catch((e) => setError(errorMessage(e)));
  };
  return (
    <>
      <section className="flex flex-col gap-2.5">
        <div className="flex h-7 items-center gap-2">
          <h2 className="flex-1 text-sm font-medium">{t("intercept.panel.title")}</h2>
          {list.length > 1 && (
            <Button variant="outline" size="xs" onClick={stopAll}>
              <SquareIcon /> {t("intercept.panel.stopAll")}
            </Button>
          )}
        </div>
        {error && <Notice kind="error">{error}</Notice>}
        {services.length === 0 && <p className="text-xs text-muted-foreground">{t("intercept.panel.none")}</p>}
        {services.map((v) => (
          <Item key={v.id} v={v} connections={props.connections} />
        ))}
      </section>
      <section className="flex flex-col gap-2.5">
        <div className="flex h-7 items-center gap-2">
          <h2 className="flex-1 text-sm font-medium">{t("intercept.preview.title")}</h2>
          <Button variant="outline" size="xs" onClick={() => preview(conn?.id)}>
            <PlusIcon /> {t("intercept.preview.add")}
          </Button>
        </div>
        {previews.length === 0 && <p className="text-xs text-muted-foreground">{t("intercept.preview.none")}</p>}
        {previews.map((v) => (
          <Item key={v.id} v={v} connections={props.connections} />
        ))}
      </section>
      {conn && (
        <div className="flex flex-col items-start gap-1">
          <Button variant="ghost" size="xs" className="text-muted-foreground" onClick={() => clean(conn)}>
            {t("intercept.clean.open")}
          </Button>
          <Revoke conn={conn} onError={setError} />
        </div>
      )}
    </>
  );
}

/** Takes back that requests may be sent here from a connection's cluster. */
function Revoke({ conn, onError }: { conn: ConnectionView; onError: (e: string) => void }) {
  const t = useT();
  const { list } = useIntercepts();
  const [allowed, setAllowed] = useState(false);
  const states = list.map((v) => v.id + v.state).join();
  useEffect(() => {
    let current = true;
    DevService.InterceptOptions(conn.id).then(
      (o) => current && setAllowed(o.allowed),
      () => {},
    );
    return () => {
      current = false;
    };
  }, [conn.id, states]);
  if (!allowed) return null;
  const revoke = () =>
    DevService.AllowIntercepts(conn.id, false).then(
      () => setAllowed(false),
      (e) => onError(errorMessage(e)),
    );
  return (
    <Button variant="ghost" size="xs" className="text-muted-foreground" title={t("intercept.panel.revokeHint")} onClick={() => void revoke()}>
      {t("intercept.panel.revoke", { connection: connLabel(conn) })}
    </Button>
  );
}

function Item({ v, connections }: { v: InterceptView; connections: ConnectionView[] }) {
  const t = useT();
  const { stop } = useIntercepts();
  const [copied, copy] = useCopy();
  const test = useTest(v.id);
  const left = useGraceLeft(v.lost);
  const conn = connections.find((c) => c.id === v.conn_id);
  const ended = v.state === "ended";
  const busy = v.state === "starting" || v.state === "stopping";
  const command = tryCommand(v);
  const header = <span className="font-mono">{`${v.header}: ${v.value}`}</span>;
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-border/75 bg-background/50 p-3 text-xs">
      <div className="flex items-center gap-2">
        <span className="min-w-0 truncate text-[13px] font-medium">{v.service}</span>
        {v.kind !== "preview" && <Badge variant={ended ? "outline" : v.kind === "all" ? "warning" : "primary"}>{t(ended ? "intercept.panel.ended" : v.kind === "all" ? "intercept.panel.all" : "intercept.panel.header")}</Badge>}
        <div className="flex-1" />
        {busy && (
          <span className="flex items-center gap-1.5 text-muted-foreground">
            <LoaderCircleIcon className="size-3.5 animate-spin" />
            {t(v.state === "starting" ? "intercept.panel.starting" : "intercept.panel.stopping")}
          </span>
        )}
        {v.state !== "stopping" && (
          <Button variant="ghost" size="xs" onClick={() => stop(v.id)}>
            {t(ended ? "intercept.panel.dismiss" : v.state === "starting" ? "common.cancel" : "intercept.panel.stop")}
          </Button>
        )}
      </div>
      <span className="text-muted-foreground">{t("intercept.dialog.where", { connection: conn ? connLabel(conn) : "?", namespace: v.namespace })}</span>
      {!ended &&
        v.ports?.map((p) => (
          <span key={`${p.port}${p.udp}`} className="font-mono break-all">
            {v.service}.{v.namespace}:{portList([p])} → localhost:{p.local}
          </span>
        ))}
      {ended && <Notice kind="warning">{v.error}</Notice>}
      {(v.state === "on" || v.state === "reconnecting") && (
        <span className="text-muted-foreground tabular-nums" title={t("intercept.panel.countsHint")}>
          {t("intercept.panel.counts", { hits: v.hits, others: v.others })}
        </span>
      )}
      {v.state === "reconnecting" && (
        <Notice kind="warning">
          {v.kind === "preview" ? t("intercept.panel.lostPreview") : t("intercept.panel.lost")} {v.kind === "preview" ? "" : v.restores ? t("intercept.panel.lostRestores", { time: left }) : t("intercept.panel.lostNoRestore")}
          {v.error && <div className="mt-1 opacity-80">{v.error}</div>}
        </Notice>
      )}
      {v.state === "on" && !!v.silent && <Notice kind="warning">{t(v.kind === "header" ? "intercept.panel.noProgramHeader" : "intercept.panel.noProgramAll", { port: v.silent })}</Notice>}
      {v.state === "on" && v.kind === "header" && v.hits === 0 && !v.silent && <p className="text-muted-foreground">{tx("intercept.panel.noHits", { header })}</p>}
      {v.state === "on" && (
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="xs" onClick={() => copy(command)}>
            {t(copied === command ? "common.copied" : "intercept.panel.copyCurl")}
          </Button>
          {v.ports?.some((p) => !p.udp) && (
            <Button variant="ghost" size="xs" disabled={test.busy} onClick={() => void test.send()}>
              {t(test.busy ? "intercept.test.sending" : "intercept.test.send")}
            </Button>
          )}
          <TestResult result={test.result} error={test.error} />
        </div>
      )}
    </div>
  );
}
