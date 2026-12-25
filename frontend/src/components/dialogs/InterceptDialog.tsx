// Asks how the requests to a Service should come to this computer, says what
// that changes, starts it, and shows how to try it.
import { useEffect, useRef, useState } from "react";
import { ArrowRightIcon, CheckCircle2Icon, CircleAlertIcon, CircleHelpIcon } from "lucide-react";
import { DevService, errorMessage, newOpId, onProgress, type ConnectionView, type InterceptOptions, type InterceptPlan, type InterceptView, type LocalPort, type TakenService } from "@/api";
import { Notice, ProgressSteps } from "@/components/common";
import { CopyButton } from "@/components/common/Copy";
import { TestResult, useIntercepts, useTest } from "@/components/layout/Intercepts";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, tx, useT, type MessageKey } from "@/i18n";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { notHTTP, portList, tryCommand, type InterceptKind } from "@/utils/intercept";

interface PortRow {
  port: number;
  name: string;
  udp: boolean;
  target: number;
  on: boolean;
  local: string;
}

const validPort = (s: string) => /^\d+$/.test(s) && Number(s) > 0 && Number(s) < 65536;

export function InterceptDialog(props: {
  conn: ConnectionView;
  namespace: string;
  service: string;
  inNetwork: boolean; // this computer is connected to the cluster's network
  onBackground: () => void;
  onError: (e: string) => void;
  onClose: () => void;
}) {
  useT();
  const { conn, namespace, service } = props;
  const [plan, setPlan] = useState<InterceptPlan | null>(null);
  const [options, setOptions] = useState<InterceptOptions | null>(null);
  const [taken, setTaken] = useState<TakenService | undefined>();
  const [kind, setKind] = useState<Exclude<InterceptKind, "preview">>("header");
  const [rows, setRows] = useState<PortRow[]>([]);
  const [header, setHeader] = useState("");
  const [value, setValue] = useState("");
  const [allow, setAllow] = useState(false);
  const [steps, setSteps] = useState<string[]>([]);
  const [running, setRunning] = useState(false);
  const [started, setStarted] = useState<InterceptView | null>(null);
  const [error, setError] = useState("");
  const inBackground = useRef(false);
  const cancelled = useRef(false);
  const test = useTest(started?.id);
  // what was started may end while this is open: stopped elsewhere, or by itself, which stays in the list with why
  const { list } = useIntercepts();
  const now = started && list.find((v) => v.id === started.id);
  const over = !!started && (!now || now.state === "ended" || now.state === "stopping");

  useEffect(() => {
    let current = true;
    Promise.all([
      DevService.PlanIntercept(conn.id, namespace, service),
      DevService.InterceptOptions(conn.id),
      DevService.TakenServices(conn.id, namespace).then(
        (l) => l?.find((s) => s.service === service),
        () => undefined, // starting tells if somebody is in the way
      ),
    ])
      .then(([p, o, s]) => {
        if (!current || !p) return;
        setPlan(p);
        setOptions(o);
        setTaken(s);
        setHeader(o.header);
        setValue(o.value);
        const ports = (p.ports ?? []).map((x) => ({ port: x.port, name: x.name ?? "", udp: !!x.udp, target: x.target, on: false, local: String(x.target) }));
        const tcp = ports.findIndex((x) => !x.udp);
        if (ports.length > 0) ports[Math.max(tcp, 0)].on = true;
        setRows(ports);
        if (tcp < 0) setKind("all");
      })
      .catch((e) => current && setError(errorMessage(e)));
    return () => {
      current = false;
    };
  }, [conn.id, namespace, service]);

  const byHeader = kind === "header";
  const used = rows.filter((r) => r.on && !(byHeader && r.udp));
  const local = useLocalPorts(rows.filter((r) => validPort(r.local)));
  const stateOf = (r: PortRow): LocalPort | undefined => local[`${r.local}${r.udp}`];
  const users = taken?.users ?? [];
  const allUser = users.find((u) => !u.value);
  const headerUsers = users.filter((u) => u.value);
  const onlyUDP = rows.length > 0 && rows.every((r) => r.udp);
  const odd = byHeader ? used.find(notHTTP) : rows.find((r) => !r.udp && notHTTP(r));
  const needsAllow = !!options && !options.allowed;
  const ready =
    !!plan &&
    used.length > 0 &&
    used.every((r) => validPort(r.local)) &&
    (!needsAllow || allow) &&
    (byHeader ? !!header.trim() && !!value.trim() : !allUser && used.every((r) => stateOf(r) && stateOf(r)?.state !== "free"));

  const start = async () => {
    setError("");
    setSteps([]);
    setRunning(true);
    const op = newOpId("intercept");
    const off = onProgress(op, (s) => setSteps((l) => [...l, s]));
    try {
      if (needsAllow) {
        await DevService.AllowIntercepts(conn.id, true);
        setOptions((o) => o && { ...o, allowed: true });
      }
      if (cancelled.current) return;
      const v = await DevService.StartIntercept({
        conn_id: conn.id,
        namespace,
        service,
        kind,
        ports: used.map((r) => ({ port: r.port, local: Number(r.local), udp: r.udp })),
        user: options?.user ?? "",
        header: byHeader ? header.trim() : "",
        value: byHeader ? value.trim() : "",
        op,
      });
      if (cancelled.current) {
        if (v.id) await DevService.StopIntercept(v.id);
      } else if (!inBackground.current && v.id) setStarted(v);
    } catch (e) {
      if (inBackground.current || cancelled.current) props.onError(`${service}: ${errorMessage(e)}`);
      else setError(errorMessage(e));
    } finally {
      off();
      setRunning(false);
    }
  };
  const abort = async () => {
    cancelled.current = true;
    const v = (await DevService.Intercepts())?.find((x) => x.conn_id === conn.id && x.namespace === namespace && x.service === service && x.state !== "ended");
    if (v) await DevService.StopIntercept(v.id).catch((e) => props.onError(errorMessage(e)));
    props.onClose();
  };
  const background = () => {
    inBackground.current = true;
    props.onBackground();
  };
  const setRow = (r: PortRow, c: Partial<PortRow>) => setRows((l) => l.map((x) => (x === r ? { ...x, ...c } : x)));
  const headerText = <span className="font-mono">{`${header}: ${value}`}</span>;

  return (
    <Dialog open onOpenChange={(o) => !o && (running ? background() : props.onClose())}>
      <DialogContent className="max-h-[88vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("intercept.dialog.title", { service })}</DialogTitle>
          <DialogDescription>{t("intercept.dialog.where", { connection: connLabel(conn), namespace })}</DialogDescription>
        </DialogHeader>
        {over ? (
          <Notice kind="warning">
            {t("intercept.dialog.over", { service })}
            {now?.error && <div className="mt-1 opacity-80">{now.error}</div>}
          </Notice>
        ) : started ? (
          <Started v={started} header={headerText} conn={conn} inNetwork={props.inNetwork} test={test} />
        ) : running ? (
          <ProgressSteps steps={steps} running />
        ) : (
          plan &&
          options && (
            <div className="flex flex-col gap-3.5 text-[13px]">
              {allUser ? (
                <Notice kind="info">{t("intercept.dialog.othersAll", { user: allUser.user, service })}</Notice>
              ) : (
                headerUsers.length > 0 && <Notice kind="info">{t("intercept.dialog.othersHeader", { user: headerUsers.map((u) => u.user).join(", "), service })}</Notice>
              )}
              <div role="radiogroup" className="flex flex-col gap-2">
                <Choice
                  on={byHeader}
                  disabled={onlyUDP}
                  onPick={() => setKind("header")}
                  title={t("intercept.dialog.header")}
                  note={onlyUDP ? "" : t(odd ? "intercept.dialog.mayNotWork" : "intercept.dialog.recommended")}
                >
                  {onlyUDP ? t("intercept.dialog.headerUDP") : odd ? t("intercept.dialog.headerNotHTTP", { port: odd.port }) : tx("intercept.dialog.headerText", { header: headerText })}
                </Choice>
                <Choice on={!byHeader} disabled={!!allUser} onPick={() => setKind("all")} title={t("intercept.dialog.all")}>
                  {allUser ? t("intercept.dialog.allTaken", { user: allUser.user }) : t("intercept.dialog.allText", { service })}
                </Choice>
              </div>
              <div className="flex flex-col gap-2">
                <div className="grid grid-cols-[1fr_16px_1fr] gap-3 text-xs text-muted-foreground">
                  <span>{t("intercept.dialog.servicePort")}</span>
                  <span />
                  <span>{t("intercept.dialog.localPort")}</span>
                </div>
                {rows.map((r) => {
                  const locked = byHeader && r.udp;
                  const label = `${portList([r])}${r.name ? ` (${r.name})` : ""}`;
                  return (
                    <div key={`${r.port}${r.udp}`} className="flex flex-col gap-1">
                      <div className="grid grid-cols-[1fr_16px_1fr] items-center gap-3">
                        <Label className="font-mono text-xs font-normal">
                          {rows.length > 1 && <Checkbox checked={r.on && !locked} disabled={locked} onCheckedChange={(v) => setRow(r, { on: v === true })} />}
                          {label}
                        </Label>
                        <ArrowRightIcon className="size-4 text-muted-foreground" />
                        <Input inputMode="numeric" className="font-mono" value={r.local} disabled={!r.on || locked} aria-label={`${t("intercept.dialog.localPort")} ${label}`} onChange={(e) => setRow(r, { local: e.target.value.trim() })} />
                      </div>
                      {locked ? <p className="text-xs text-muted-foreground">{t("intercept.dialog.udpLocked")}</p> : r.on && validPort(r.local) && <PortState r={r} state={stateOf(r)} all={!byHeader} />}
                    </div>
                  );
                })}
              </div>
              {!!plan.warnings?.length && (
                <Notice kind="warning">
                  <div className="font-medium">{t("intercept.dialog.warnings")}</div>
                  {plan.warnings.map((w) => (
                    <div key={w.code}>{t(`intercept.dialog.warning.${w.code}` as MessageKey, { detail: w.detail, namespace })}</div>
                  ))}
                </Notice>
              )}
              {!byHeader && <Notice kind="warning">{t("intercept.dialog.allRisk", { service })}</Notice>}
              {plan.restores ? <p className="text-xs text-muted-foreground">{t("intercept.dialog.restores")}</p> : <Notice kind="warning">{t("intercept.dialog.noRestore")}</Notice>}
              <details>
                <summary className="cursor-pointer text-xs text-muted-foreground">{t("intercept.dialog.changes")}</summary>
                <ul className="mt-2 flex list-disc flex-col gap-1 pl-5 text-xs text-muted-foreground">
                  {plan.joins ? (
                    <li>{t("intercept.dialog.changeJoin", { service })}</li>
                  ) : (
                    <>
                      <li>{t("intercept.dialog.changeRelay", { name: `${service}-theseus-relay` })}</li>
                      <li>{t("intercept.dialog.changeOrigin", { name: `${service}-theseus-origin` })}</li>
                      <li>{t("intercept.dialog.changeSelector", { service })}</li>
                      {plan.restores && <li>{t("intercept.dialog.changeRole")}</li>}
                    </>
                  )}
                  <li>{t("intercept.dialog.changeCrash")}</li>
                </ul>
              </details>
              {byHeader && (
                <details>
                  <summary className="cursor-pointer text-xs text-muted-foreground">{t("intercept.dialog.otherHeader")}</summary>
                  <div className="mt-2 grid grid-cols-2 gap-3">
                    <Label className="flex-col items-start gap-1.5 text-xs font-normal">
                      {t("intercept.dialog.headerName")}
                      <Input className="font-mono" value={header} onChange={(e) => setHeader(e.target.value)} />
                    </Label>
                    <Label className="flex-col items-start gap-1.5 text-xs font-normal">
                      {t("intercept.dialog.headerValue")}
                      <Input className="font-mono" value={value} onChange={(e) => setValue(e.target.value)} />
                    </Label>
                  </div>
                </details>
              )}
              {needsAllow && (
                <Label className="items-start font-normal">
                  <Checkbox className="mt-0.5" checked={allow} onCheckedChange={(v) => setAllow(v === true)} />
                  <span>
                    {t("intercept.dialog.allow", { connection: connLabel(conn) })}
                    <span className="block text-xs text-muted-foreground">{t("intercept.dialog.allowHint")}</span>
                  </span>
                </Label>
              )}
            </div>
          )
        )}
        {!plan && !error && <ProgressSteps steps={[]} running />}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          {started ? (
            <Button onClick={props.onClose}>{t("intercept.dialog.done")}</Button>
          ) : running ? (
            <>
              <Button variant="outline" onClick={() => void abort()}>
                {t("intercept.dialog.abort")}
              </Button>
              <Button variant="outline" onClick={background}>
                {t("intercept.dialog.background")}
              </Button>
            </>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button variant={byHeader ? "default" : "destructive"} disabled={!ready} onClick={() => void start()}>
                {t(byHeader ? "intercept.dialog.start" : "intercept.dialog.startAll")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function Choice(props: { on: boolean; disabled?: boolean; onPick: () => void; title: string; note?: string; children: React.ReactNode }) {
  return (
    <label className={cn("flex gap-2.5 rounded-lg border p-3", props.on ? "border-primary/60 bg-primary/5" : "border-border/80", props.disabled ? "opacity-60" : "cursor-pointer")}>
      <input type="radio" name="intercept-kind" className="mt-0.5 accent-primary" checked={props.on} disabled={props.disabled} onChange={props.onPick} />
      <span className="min-w-0">
        <span className="font-medium">{props.title}</span>
        {props.note && <span className="ml-2 text-xs text-muted-foreground">{props.note}</span>}
        <span className="block text-xs break-words text-muted-foreground">{props.children}</span>
      </span>
    </label>
  );
}

function PortState({ r, state, all }: { r: PortRow; state?: LocalPort; all: boolean }) {
  if (!state) return null;
  const [Icon, tone, text] =
    state.state === "listening"
      ? [CheckCircle2Icon, "text-success", state.process ? t("intercept.dialog.listening", { process: state.process, port: r.local }) : t("intercept.dialog.listeningUnknown", { port: r.local })]
      : state.state === "free"
        ? [CircleAlertIcon, all ? "text-destructive" : "text-warning", t(all ? "intercept.dialog.noProgramAll" : "intercept.dialog.noProgram", { port: r.local })]
        : [CircleHelpIcon, "text-muted-foreground", t("intercept.dialog.unknown", { port: r.local })];
  return (
    <p className={cn("flex items-center gap-1.5 text-xs", tone)}>
      <Icon className="size-3.5 shrink-0" /> {text}
    </p>
  );
}

/** Whether programs listen on local ports, looked up again while the dialog is open. */
export function useLocalPorts(ports: { local: string; udp: boolean }[]): Record<string, LocalPort> {
  const [states, setStates] = useState<Record<string, LocalPort>>({});
  const key = ports.map((p) => `${p.local}${p.udp ? "u" : "t"}`).join();
  useEffect(() => {
    if (!key) return;
    let current = true;
    const load = () => {
      const ask = key.split(",").map((k) => ({ port: 0, local: Number(k.slice(0, -1)), udp: k.endsWith("u") }));
      DevService.LocalPorts(ask).then(
        (l) => current && setStates(Object.fromEntries((l ?? []).map((p) => [`${p.port}${!!p.udp}`, p]))),
        () => {},
      );
    };
    const first = window.setTimeout(load, 200); // not for every key that is typed
    const timer = window.setInterval(load, 2000);
    return () => {
      current = false;
      window.clearTimeout(first);
      window.clearInterval(timer);
    };
  }, [key]);
  return states;
}

function Started(props: { v: InterceptView; header: React.ReactNode; conn: ConnectionView; inNetwork: boolean; test: ReturnType<typeof useTest> }) {
  const { v, test } = props;
  const command = tryCommand(v);
  const ports = (v.ports ?? []).map((p) => `${p.local}${p.udp ? "/UDP" : ""}`).join(", ");
  return (
    <div className="flex flex-col gap-3.5 text-[13px]">
      <Notice kind="success">{v.kind === "header" ? tx("intercept.dialog.doneHeader", { header: props.header, ports }) : t("intercept.dialog.doneAll", { service: v.service, ports })}</Notice>
      <div className="flex flex-col gap-1.5">
        <span className="text-xs text-muted-foreground">{t("intercept.dialog.try")}</span>
        <div className="flex items-center gap-2 rounded-md border bg-muted/30 px-3 py-2">
          <code className="selectable min-w-0 flex-1 font-mono text-xs break-all">{command}</code>
          <CopyButton value={command} />
        </div>
        <span className="text-xs text-muted-foreground">{props.inNetwork ? t("intercept.dialog.tryLocal") : t("intercept.dialog.tryCluster", { connection: connLabel(props.conn) })}</span>
      </div>
      {v.ports?.some((p) => !p.udp) && (
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" disabled={test.busy} onClick={() => void test.send()}>
            {t(test.busy ? "intercept.test.sending" : "intercept.test.send")}
          </Button>
          <TestResult result={test.result} error={test.error} />
        </div>
      )}
      {v.kind === "header" && <p className="text-xs text-muted-foreground">{t("intercept.dialog.passOn")}</p>}
      <p className="text-xs text-muted-foreground">{t("intercept.dialog.longConnections")}</p>
    </div>
  );
}
