// The local development tab of the side panel: connects this computer to the
// network of one cluster, so that its programs reach Services by name, and lists
// the Services whose requests come here (Intercepts.tsx). It also installs the
// background service that the network needs.
import { useEffect, useState } from "react";
import { System } from "@wailsio/runtime";
import { DevService, UpdateService, errorMessage, onDevNetwork, type ConnectionView, type DevLeftOut, type DevOptions, type DevStatus } from "@/api";
import { Field, Notice } from "@/components/common";
import { Copyable } from "@/components/common/Copy";
import { InterceptSections } from "@/components/layout/Intercepts";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";
import { connLabel, isReadOnly } from "@/utils/connection";
import { namespaceOf } from "@/utils/namespaces";

/**
 * What has not been tried yet where this is experimental. Asked when the panel
 * is drawn, not when this file loads: the runtime learns the operating system
 * once the page has loaded, which on Windows was too late, so the panel there
 * said nothing.
 */
const untried = () => (System.IsWindows() ? "devnet.untriedWindows" : System.IsLinux() ? "devnet.untriedLinux" : null);

const DEFAULT_CIDR = "198.19.0.0/16"; // devnet.DefaultCIDR

const words = (s: string) => s.split(/[\s,，]+/).filter(Boolean);

/**
 * The state of the cluster network, kept current. Theseus tells of what it
 * does itself; the background service can also be installed or removed from a
 * terminal, which shows when the panel opens and when the window is used again.
 */
export function useDevNetwork(shown: boolean): DevStatus | null {
  const [status, setStatus] = useState<DevStatus | null>(null);
  useEffect(() => {
    let asked = 0; // an answer that comes after a later one is out of date
    const load = () => {
      const n = ++asked;
      void DevService.Status().then((s) => n === asked && setStatus(s), () => {});
    };
    load();
    window.addEventListener("focus", load);
    const off = onDevNetwork(load);
    return () => {
      asked++;
      off();
      window.removeEventListener("focus", load);
    };
  }, [shown]);
  return status;
}

export function DevNetworkPanel(props: { status: DevStatus | null; connections: ConnectionView[]; selected?: string; onUninstall: () => void }) {
  const t = useT();
  const { status: st, connections } = props;
  const selected = connections.find((c) => c.id === props.selected);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false); // the background service is being changed
  const [installing, setInstalling] = useState(false);
  const [downloading, setDownloading] = useState(false);
  // whether this copy can fetch a theseus-tun that is missing: one that updates itself, and not on macOS, where it is inside the app
  const [canDownload, setCanDownload] = useState(false);
  useEffect(() => {
    void UpdateService.Status().then((u) => setCanDownload(u.enabled && !System.IsMac()), () => {});
  }, []);
  if (!st) return null;
  const UNTRIED = untried();

  const usable = connections.filter((c) => !isReadOnly(c));
  const change = async (p: Promise<unknown>) => {
    setError("");
    setBusy(true);
    try {
      await p;
    } catch (e) {
      if (errorMessage(e) !== CANCELLED) setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const install = async () => {
    setInstalling(true);
    await change(DevService.InstallService());
    setInstalling(false);
  };

  const download = async () => {
    setDownloading(true);
    await change(UpdateService.CompleteFiles());
    setDownloading(false);
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4 text-[13px]">
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-medium">{t("devnet.title")}</h2>
          {UNTRIED && <Badge variant="warning">{t("devnet.experimental")}</Badge>}
        </div>
        <p className="text-xs text-muted-foreground">{t("devnet.intro")}</p>
        {UNTRIED && <p className="text-xs text-muted-foreground">{t(UNTRIED)}</p>}
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {st.error && <Notice kind="warning">{t("devnet.stopped", { error: st.error })}</Notice>}
      {!!st.left?.length && (
        <Notice kind="warning">
          {st.left.map((l) => (
            <div key={l.conn_id + l.error}>{t("devnet.left", { name: nameOf(connections, l.conn_id, l.name), error: l.error })}</div>
          ))}
          <Button variant="outline" size="xs" className="mt-1.5" disabled={busy} onClick={() => void change(DevService.CleanUp())}>
            {t("devnet.cleanUp")}
          </Button>
        </Notice>
      )}
      {!st.supported ? (
        <Notice kind="info">{t("devnet.unsupported")}</Notice>
      ) : st.service === "unavailable" ? (
        canDownload ? (
          <>
            <Notice kind="info">{t("devnet.service.incomplete")}</Notice>
            <Button size="sm" className="self-start" disabled={busy} onClick={() => void download()}>
              {downloading ? t("devnet.service.downloading") : t("devnet.service.download")}
            </Button>
          </>
        ) : (
          <Notice kind="info">{t("devnet.service.unavailable")}</Notice>
        )
      ) : st.service !== "ready" ? (
        <>
          <Notice kind="info">{t(st.service === "outdated" ? "devnet.service.outdated" : "devnet.service.missing")}</Notice>
          <Button size="sm" className="self-start" disabled={busy} onClick={() => void install()}>
            {installing ? t("devnet.service.waiting") : t(st.service === "outdated" ? "devnet.service.update" : "devnet.service.install")}
          </Button>
        </>
      ) : usable.length === 0 ? (
        <Notice kind="info">{t("devnet.noConnections")}</Notice>
      ) : (
        <>
          {st.state === "on" && <Connected st={st} connections={connections} />}
          {st.next && <Notice kind="info">{t("devnet.checking", { name: nameOf(connections, st.next.conn_id), current: nameOf(connections, st.settings?.conn_id) })}</Notice>}
          {st.state === "on" && !st.next && selected && !isReadOnly(selected) && selected.id !== st.settings?.conn_id && (
            <SwitchTo conn={selected} current={nameOf(connections, st.settings?.conn_id)} onError={setError} />
          )}
          {st.state === "on" ? (
            <details key={st.settings?.conn_id}>
              <summary className="cursor-pointer text-xs text-muted-foreground">{t("devnet.settings")}</summary>
              <div className="mt-3 flex flex-col gap-4">
                <Settings st={st} connections={usable} selected={props.selected} onError={setError} />
              </div>
            </details>
          ) : (
            <Settings st={st} connections={usable} selected={props.selected} onError={setError} />
          )}
          {st.state === "on" && <Traffic st={st} />}
        </>
      )}
      <div className="flex flex-col gap-5 border-t border-border/60 pt-4">
        <InterceptSections connections={connections} selected={selected} />
      </div>
      {(st.service === "ready" || st.service === "outdated") && (
        <Button
          variant="ghost"
          size="xs"
          className="mt-auto self-start text-muted-foreground"
          disabled={busy || st.state === "starting" || !!st.next /* uninstalling would wait for that */}
          onClick={props.onUninstall}
        >
          {t("devnet.service.uninstall")}
        </Button>
      )}
    </div>
  );
}

const CANCELLED = "cancelled"; // the user did not type the password; see DevService.InstallService

/** Asks before the background service is removed, and stays until that is done, also when the panel is closed. */
export function UninstallServiceDialog(props: { status: DevStatus | null; connections: ConnectionView[]; onDone: () => void; onClose: () => void }) {
  const t = useT();
  const { status: st, connections } = props;
  // as it was when the dialog was opened: uninstalling disconnects
  const [connected] = useState(() => (st?.state === "on" ? nameOf(connections, st.settings?.conn_id) : ""));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const uninstall = async () => {
    setBusy(true);
    setError("");
    try {
      await DevService.UninstallService();
      props.onDone();
    } catch (e) {
      if (errorMessage(e) !== CANCELLED) setError(errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>{t("devnet.service.uninstallTitle")}</DialogTitle>
          <DialogDescription>{t("devnet.service.uninstallText")}</DialogDescription>
        </DialogHeader>
        {connected && <Notice kind="warning">{t("devnet.service.uninstallConnected", { name: connected })}</Notice>}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button variant="destructive" disabled={busy} onClick={() => void uninstall()}>
            {t(busy ? "devnet.service.waiting" : "devnet.service.uninstallNow")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function nameOf(connections: ConnectionView[], id: string | undefined, fallback = "?"): string {
  const c = connections.find((x) => x.id === id);
  return c ? connLabel(c) : fallback;
}

/** Offers the network of the cluster that the user looks at, with its last settings. */
function SwitchTo({ conn, current, onError }: { conn: ConnectionView; current: string; onError: (e: string) => void }) {
  const t = useT();
  const go = async () => {
    onError("");
    try {
      const o = await DevService.Options(conn.id);
      await DevService.Start({ ...o.settings, conn_id: conn.id, namespace: o.settings.namespace || namespaceOf(conn) });
    } catch (e) {
      onError(errorMessage(e));
    }
  };
  return (
    <Notice kind="info">
      {t("devnet.looking", { name: connLabel(conn), current })}
      <div className="mt-1.5 flex flex-col items-start gap-1.5">
        <Button variant="outline" size="xs" onClick={() => void go()}>
          {t("devnet.switchTo", { name: connLabel(conn) })}
        </Button>
        <span className="text-xs">{t("devnet.switchHint")}</span>
      </div>
    </Notice>
  );
}

/** What is connected, and how to use it. */
function Connected({ st, connections }: { st: DevStatus; connections: ConnectionView[] }) {
  const t = useT();
  const conn = connections.find((c) => c.id === st.settings?.conn_id);
  const ns = st.settings?.namespace ?? "";
  return (
    <>
      <div className="flex items-start gap-2">
        <Notice kind="success" className="flex-1">
          {t("devnet.on", { name: conn ? connLabel(conn) : "?" })}
        </Notice>
        <Button size="sm" variant="outline" onClick={() => void DevService.Stop()}>
          {t("devnet.disconnect")}
        </Button>
      </div>
      <div className="flex flex-col gap-1.5">
        <span className="text-xs text-muted-foreground">{t("devnet.addresses")}</span>
        {[
          { address: "order", use: t("devnet.bareName", { namespace: ns }) },
          { address: `order.${ns}.svc`, use: t("devnet.fullName") },
        ].map((a) => (
          <div key={a.address} className="flex flex-wrap items-center gap-x-2">
            <Copyable value={a.address}>
              <span className="font-mono text-xs">{a.address}</span>
            </Copyable>
            <span className="text-xs text-muted-foreground">{a.use}</span>
          </div>
        ))}
        {System.IsWindows() && <p className="text-xs text-muted-foreground">{t("devnet.bareNameSlow", { namespace: ns })}</p>}
        <p className="text-xs text-muted-foreground">{t("devnet.browserHint")}</p>
      </div>
      <TakenOver st={st} />
      <Missing st={st} />
      {st.relay.state === "failed" && <Notice kind="warning">{t("devnet.relayFailed", { error: st.relay.error })}</Notice>}
      {st.system_proxy && <Notice kind="warning">{t("devnet.systemProxy")}</Notice>}
      {!!st.skipped?.length && <Notice kind="info">{t("devnet.skipped", { names: st.skipped.join(", ") })}</Notice>}
    </>
  );
}

/** The addresses in the cluster that programs can use as they are, and why others cannot be. */
function TakenOver({ st }: { st: DevStatus }) {
  const t = useT();
  const networks = st.networks ?? [];
  const pods = networks.filter((n) => n.kind === "pod");
  const namespaces = [st.settings?.namespace ?? "", ...(st.settings?.public_namespaces ?? [])].join(", ");
  // the same reason for several networks is one line
  const groups = new Map<string, DevLeftOut[]>();
  for (const l of st.left_out ?? []) {
    const k = [l.reason, l.services, l.detail].join("|");
    groups.set(k, [...(groups.get(k) ?? []), l]);
  }
  const why = (group: DevLeftOut[]) => {
    const l = group[0];
    const p = { network: group.map((x) => x.network?.replace(/\/32$/, "")).join(", "), detail: l.detail ?? "", namespaces };
    switch (l.reason) {
      case "nodes":
      case "needed":
      case "used":
      case "unusable":
        return t(`devnet.leftOut.${l.reason}`, p);
      case "unknown":
        return t("devnet.leftOut.unknown");
      case "forbidden":
        return t(l.services ? "devnet.leftOut.forbiddenServices" : "devnet.leftOut.forbiddenPods", p);
      case "too_many":
        return t("devnet.leftOut.tooMany");
      default:
        return t(l.network ? "devnet.leftOut.failedNetwork" : "devnet.leftOut.failed", p);
    }
  };
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-xs text-muted-foreground">{t("devnet.takenOver")}</span>
      {networks.length === 0 && <span className="text-xs text-muted-foreground">{t("devnet.takenOverNone")}</span>}
      {networks
        .filter((n) => n.kind !== "pod")
        .map((n) => (
          <div key={n.network} className="flex flex-wrap items-center gap-x-2">
            <Copyable value={n.network}>
              <span className="font-mono text-xs">{n.network}</span>
            </Copyable>
            {(n.kind === "pods" || n.kind === "services") && <span className="text-xs text-muted-foreground">{t(`devnet.kind.${n.kind}`)}</span>}
          </div>
        ))}
      {pods.length > 0 && (
        <details>
          <summary className="cursor-pointer text-xs">{t("devnet.kind.pod", { count: pods.reduce((n, p) => n + 2 ** (32 - Number(p.network.split("/")[1])), 0) })}</summary>
          <div className="mt-1 font-mono text-xs break-words text-muted-foreground">{pods.map((p) => p.network.replace(/\/32$/, "")).join(", ")}</div>
        </details>
      )}
      {[...groups].map(([k, l]) => (
        <p key={k} className="text-xs text-muted-foreground">
          {why(l)}
        </p>
      ))}
    </div>
  );
}

/** The permissions without which some connections fail. */
function Missing({ st }: { st: DevStatus }) {
  const t = useT();
  const missing = st.missing ?? [];
  const forward = missing.filter((m) => m.resource === "pods/portforward").map((m) => m.namespace);
  const relay = missing.filter((m) => m.resource === "pods");
  return (
    <>
      {forward.length > 0 && <Notice kind="warning">{t("devnet.missingForward", { namespaces: forward.join(", ") })}</Notice>}
      {relay.length > 0 && st.relay.state !== "failed" && (
        <Notice kind="info">{t("devnet.missingRelay", { namespace: relay[0].namespace, verbs: relay.map((m) => m.verb).join(" / ") })}</Notice>
      )}
    </>
  );
}

function Settings(props: { st: DevStatus; connections: ConnectionView[]; selected?: string; onError: (e: string) => void }) {
  const t = useT();
  const { st, connections, onError } = props;
  const [connID, setConnID] = useState(() => {
    const first = [st.settings?.conn_id, props.selected].find((id) => connections.some((c) => c.id === id));
    return first ?? "";
  });
  const [options, setOptions] = useState<DevOptions | null>(null);
  const [namespace, setNamespace] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [others, setOthers] = useState(""); // what a user who may not list namespaces types instead
  const [manual, setManual] = useState(false);
  const [networks, setNetworks] = useState("");
  const [cidr, setCIDR] = useState("");
  const starting = st.state === "starting" || !!st.next;
  const other = st.state === "on" && connID !== st.settings?.conn_id;

  useEffect(() => {
    setOptions(null);
    if (!connID) return;
    let current = true;
    DevService.Options(connID)
      .then((o) => {
        if (!current) return;
        const s = o.settings;
        setOptions(o);
        setNamespace(s.namespace || namespaceOf(connections.find((c) => c.id === connID)));
        setPicked(s.public_namespaces ?? []);
        setOthers((s.public_namespaces ?? []).join(", "));
        setManual(!!s.manual_networks || !!s.networks?.length);
        setNetworks((s.networks ?? []).join(", "));
        setCIDR(s.cidr ?? "");
      })
      .catch((e) => current && onError(errorMessage(e)));
    return () => {
      current = false;
    };
  }, [connID]); // eslint-disable-line react-hooks/exhaustive-deps -- only another connection loads other settings

  const namespaces = options?.namespaces ?? [];
  const chooseManual = (on: boolean) => {
    setManual(on);
    if (on && !networks && st.state === "on" && connID === st.settings?.conn_id) {
      // start from what was found
      setNetworks((st.networks ?? []).filter((n) => n.kind !== "pod").map((n) => n.network).join(", "));
    }
  };
  const start = () => {
    onError("");
    DevService.Start({
      conn_id: connID,
      namespace: namespace.trim(),
      public_namespaces: namespaces.length > 0 ? picked : words(others).filter((n) => n !== namespace.trim()),
      networks: manual ? words(networks) : [],
      manual_networks: manual,
      cidr: cidr.trim(),
    }).catch((e) => onError(errorMessage(e)));
  };
  const publicNames = (options?.public ?? []).filter((n) => n !== namespace);

  return (
    <>
      <Field label={t("devnet.connection")}>
        <Select value={connID} onValueChange={setConnID} disabled={starting}>
          <SelectTrigger>
            <SelectValue placeholder={t("devnet.chooseConnection")} />
          </SelectTrigger>
          <SelectContent>
            {connections.map((c) => (
              <SelectItem key={c.id} value={c.id}>
                {connLabel(c)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      {options && (
        <>
          <Field label={t("devnet.namespace")} hint={t("devnet.namespaceHint")}>
            {namespaces.length > 0 ? (
              <Select value={namespace} onValueChange={setNamespace} disabled={starting}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {namespaces.map((n) => (
                    <SelectItem key={n} value={n}>
                      {n}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : (
              <Input value={namespace} disabled={starting} onChange={(e) => setNamespace(e.target.value)} />
            )}
          </Field>
          {namespaces.length === 0 && (
            <Field label={t("devnet.others")} hint={t("devnet.othersHint")}>
              <Input value={others} disabled={starting} onChange={(e) => setOthers(e.target.value)} />
            </Field>
          )}
          {publicNames.length > 0 && (
            <Field label={t("devnet.public")} hint={t("devnet.publicHint")}>
              <div className="flex flex-wrap gap-x-4 gap-y-1.5">
                {publicNames.map((n) => (
                  <Label key={n} className="font-normal">
                    <Checkbox checked={picked.includes(n)} disabled={starting} onCheckedChange={(v) => setPicked(v === true ? [...picked, n] : picked.filter((p) => p !== n))} />
                    {n}
                  </Label>
                ))}
              </div>
            </Field>
          )}
          <details open={manual || !!cidr || undefined}>
            <summary className="cursor-pointer text-xs text-muted-foreground">{t("devnet.advanced")}</summary>
            <div className="mt-3 flex flex-col gap-3">
              <Field label={t("devnet.networks")} hint={t(manual ? "devnet.networksManualHint" : "devnet.networksHint")}>
                <Select value={manual ? "manual" : "auto"} onValueChange={(v) => chooseManual(v === "manual")} disabled={starting}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="auto">{t("devnet.networksAuto")}</SelectItem>
                    <SelectItem value="manual">{t("devnet.networksManual")}</SelectItem>
                  </SelectContent>
                </Select>
                {manual && <Input value={networks} disabled={starting} placeholder="10.244.0.0/16, 10.96.0.0/16" onChange={(e) => setNetworks(e.target.value)} />}
              </Field>
              <Field label={t("devnet.cidr")} hint={t("devnet.cidrHint", { default: DEFAULT_CIDR })}>
                <Input value={cidr} disabled={starting} placeholder={DEFAULT_CIDR} onChange={(e) => setCIDR(e.target.value)} />
              </Field>
            </div>
          </details>
        </>
      )}
      <div className="flex gap-2">
        <Button size="sm" variant={st.state === "on" ? "outline" : "default"} disabled={!options || starting || !namespace.trim()} onClick={start}>
          {starting ? t("devnet.connecting") : other ? t("devnet.switchTo", { name: nameOf(connections, connID) }) : t(st.state === "on" ? "devnet.apply" : "devnet.connect")}
        </Button>
        {st.state === "starting" && (
          <Button size="sm" variant="outline" onClick={() => void DevService.Stop()}>
            {t("common.cancel")}
          </Button>
        )}
      </div>
      {other && !starting && <p className="text-xs text-muted-foreground">{t("devnet.switchHint")}</p>}
    </>
  );
}

/** The connections of programs on this computer, and those that failed. */
function Traffic({ st }: { st: DevStatus }) {
  const t = useT();
  const connections = st.connections ?? [];
  const failures = st.failures ?? [];
  // many connections to the same pod are one line
  const groups = new Map<string, number>();
  for (const c of connections) {
    const k = `${c.target}${c.udp ? "/UDP" : ""} → ${c.pod || t("devnet.viaRelay")}`;
    groups.set(k, (groups.get(k) ?? 0) + 1);
  }
  return (
    <>
      <div className="flex flex-col gap-1">
        <span className="text-xs text-muted-foreground">{t("devnet.connections")}</span>
        {groups.size === 0 && <span className="text-xs text-muted-foreground">{t("devnet.noOpen")}</span>}
        {[...groups].map(([k, n]) => (
          <span key={k} className="font-mono text-xs break-all">
            {k}
            {n > 1 && <span className="text-muted-foreground"> ×{n}</span>}
          </span>
        ))}
      </div>
      {failures.length > 0 && (
        <div className="flex flex-col gap-1">
          <span className="text-xs text-muted-foreground">{t("devnet.failures")}</span>
          {failures.map((f, i) => (
            <div key={i} className="text-xs break-words">
              <span className="text-muted-foreground">{new Date(f.time).toLocaleTimeString()}</span> <span className="font-mono">{f.target}{f.udp && "/UDP"}</span>
              <div className="text-warning">{f.error}</div>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
