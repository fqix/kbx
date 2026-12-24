// Starts a port forward to a pod or Service: picks one of its ports (or any
// number) and a local port, then shows the local address.
import { useEffect, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { CheckIcon, CopyIcon, ExternalLinkIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type PortForwardView } from "@/api";
import { Field, Notice } from "@/components/common";
import { useCopy } from "@/components/common/Copy";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { t, tx, useT } from "@/i18n";

interface PortChoice {
  port: number;
  label: string;
}

type Obj = Record<string, any>;

/** The ports a pod's containers or a Service declare. */
function portsOf(kind: string, obj: Obj): PortChoice[] {
  if (kind === "Service") {
    return ((obj.spec?.ports ?? []) as Obj[]).map((p) => ({
      port: p.port,
      label: `${p.port}${p.name ? ` (${p.name})` : ""} → ${p.targetPort ?? p.port}/${p.protocol ?? "TCP"}`,
    }));
  }
  const out: PortChoice[] = [];
  for (const c of [...(obj.spec?.containers ?? []), ...(obj.spec?.initContainers ?? [])] as Obj[]) {
    for (const p of (c.ports ?? []) as Obj[]) {
      out.push({ port: p.containerPort, label: t("object.portForward.portInContainer", { port: `${p.containerPort}${p.name ? ` (${p.name})` : ""}`, container: c.name }) });
    }
  }
  return out;
}

export function forwardURL(f: PortForwardView): string {
  return `http://${f.address}`;
}

export function PortForwardDialog(props: { conn: ConnectionView; kind: "Pod" | "Service"; resource: string; namespace: string; name: string; onClose: () => void }) {
  useT();
  const [choices, setChoices] = useState<PortChoice[]>([]);
  const [port, setPort] = useState("");
  const [local, setLocal] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [started, setStarted] = useState<PortForwardView | null>(null);
  const [copied, copy] = useCopy();
  const [keep, setKeep] = useState(false); // save it, to start again later
  const [autoStart, setAutoStart] = useState(false);
  const [savedAs, setSavedAs] = useState(""); // the workload a pod's forward was saved as

  useEffect(() => {
    BrowseService.Object({ conn_id: props.conn.id, resource: props.resource, namespace: props.namespace, name: props.name })
      .then((o) => {
        const ps = portsOf(props.kind, o ?? {});
        setChoices(ps);
        if (ps.length > 0) setPort(String(ps[0].port));
      })
      .catch((e) => setError(errorMessage(e)));
  }, [props.conn.id, props.resource, props.namespace, props.name, props.kind]);

  const portNum = Number(port);
  const localNum = local.trim() === "" ? 0 : Number(local);
  const valid = Number.isInteger(portNum) && portNum > 0 && portNum <= 65535 && Number.isInteger(localNum) && localNum >= 0 && localNum <= 65535;

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const f = await BrowseService.StartPortForward({ conn_id: props.conn.id, namespace: props.namespace, kind: props.kind, name: props.name, port: portNum, local_port: localNum });
      setStarted(f);
      if (keep) {
        // the forward runs either way; a failure here only means it is not saved
        try {
          const s = await BrowseService.SaveForward(
            { id: "", conn_id: f.conn_id, namespace: f.namespace, kind: f.kind, name: f.name, port: f.port, local_port: f.local_port, auto_start: autoStart },
            f.id,
          );
          setSavedAs(s.kind !== f.kind ? `${s.kind} ${s.name}` : "-");
        } catch (e) {
          setError(t("object.portForward.notSaved", { error: errorMessage(e) }));
        }
      }
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("object.portForward.title")}</DialogTitle>
          <DialogDescription>{t(props.kind === "Service" ? "object.portForward.descService" : "object.portForward.descPod", { name: props.name })}</DialogDescription>
        </DialogHeader>
        {started ? (
          <div className="flex flex-col gap-3">
            <Notice kind="success">
              {tx("object.portForward.forwarding", { address: <span className="font-mono">{started.address}</span>, port: started.port })}
            </Notice>
            {savedAs && <p className="text-sm text-muted-foreground">{savedAs === "-" ? t("object.portForward.saved") : t("object.portForward.savedAs", { target: savedAs })}</p>}
            <div className="flex gap-2">
              <Button variant="outline" size="sm" onClick={() => void Browser.OpenURL(forwardURL(started))}>
                <ExternalLinkIcon /> {t("object.portForward.openInBrowser")}
              </Button>
              <Button variant="outline" size="sm" onClick={() => copy(started.address)}>
                {copied ? <CheckIcon className="text-success" /> : <CopyIcon />} {t(copied ? "common.copied" : "object.portForward.copyAddress")}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-col gap-3">
            {choices.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {choices.map((c) => (
                  <Button key={c.label} variant={String(c.port) === port ? "default" : "outline"} size="xs" onClick={() => setPort(String(c.port))}>
                    {c.label}
                  </Button>
                ))}
              </div>
            )}
            <div className="grid grid-cols-2 gap-3">
              <Field label={props.kind === "Service" ? t("object.portForward.servicePort") : t("object.portForward.podPort")}>
                <Input value={port} onChange={(e) => setPort(e.target.value)} placeholder="8080" />
              </Field>
              <Field label={t("object.portForward.localPort")} hint={t("object.portForward.localPortHint")}>
                <Input value={local} onChange={(e) => setLocal(e.target.value)} placeholder={t("object.portForward.auto")} />
              </Field>
            </div>
            <div className="flex flex-col gap-2 text-sm">
              <Label className="font-normal">
                <Checkbox checked={keep} onCheckedChange={(v) => setKeep(v === true)} />
                {t("object.portForward.keep")}
              </Label>
              <Label className={keep ? "font-normal" : "font-normal text-muted-foreground"}>
                <Checkbox checked={keep && autoStart} disabled={!keep} onCheckedChange={(v) => setAutoStart(v === true)} />
                {t("object.portForward.autoStart")}
              </Label>
            </div>
          </div>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          {started ? (
            <Button onClick={props.onClose}>{t("object.portForward.done")}</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button disabled={!valid || busy} onClick={() => void start()}>
                {busy ? t("object.portForward.starting") : t("object.portForward.start")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
