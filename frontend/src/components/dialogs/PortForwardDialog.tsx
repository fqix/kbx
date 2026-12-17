// Starts a port forward to a pod or Service: picks one of its ports (or any
// number) and a local port, then shows the local address.
import { useEffect, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { CopyIcon, ExternalLinkIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type PortForwardView } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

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
      out.push({ port: p.containerPort, label: `${p.containerPort}${p.name ? ` (${p.name})` : ""} in ${c.name}` });
    }
  }
  return out;
}

export function forwardURL(f: PortForwardView): string {
  return `http://${f.address}`;
}

export function PortForwardDialog(props: { conn: ConnectionView; kind: "Pod" | "Service"; resource: string; namespace: string; name: string; onClose: () => void }) {
  const [choices, setChoices] = useState<PortChoice[]>([]);
  const [port, setPort] = useState("");
  const [local, setLocal] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [started, setStarted] = useState<PortForwardView | null>(null);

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
      setStarted(await BrowseService.StartPortForward({ conn_id: props.conn.id, namespace: props.namespace, kind: props.kind, name: props.name, port: portNum, local_port: localNum }));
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
          <DialogTitle>Port forward</DialogTitle>
          <DialogDescription>
            Forwards a port on this computer (127.0.0.1 only) to {props.kind === "Service" ? "a ready pod behind service" : "pod"} {props.name}. It runs until you stop it in the
            status bar or quit kbx.
          </DialogDescription>
        </DialogHeader>
        {started ? (
          <div className="flex flex-col gap-3">
            <Notice kind="success">
              Forwarding <span className="font-mono">{started.address}</span> to port {started.port}.
            </Notice>
            <div className="flex gap-2">
              <Button variant="outline" size="sm" onClick={() => void Browser.OpenURL(forwardURL(started))}>
                <ExternalLinkIcon /> Open in browser
              </Button>
              <Button variant="outline" size="sm" onClick={() => void navigator.clipboard.writeText(started.address)}>
                <CopyIcon /> Copy address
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
              <Field label={props.kind === "Service" ? "Service port" : "Pod port"}>
                <Input value={port} onChange={(e) => setPort(e.target.value)} placeholder="8080" />
              </Field>
              <Field label="Local port" hint="Empty picks a free port">
                <Input value={local} onChange={(e) => setLocal(e.target.value)} placeholder="auto" />
              </Field>
            </div>
          </div>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          {started ? (
            <Button onClick={props.onClose}>Done</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                Cancel
              </Button>
              <Button disabled={!valid || busy} onClick={() => void start()}>
                {busy ? "Starting…" : "Start"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
