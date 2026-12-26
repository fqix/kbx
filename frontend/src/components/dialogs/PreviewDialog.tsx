// Creates a new Service in the cluster that leads to a program on this computer.
import { useEffect, useState } from "react";
import { DevService, errorMessage, type ConnectionView } from "@/api";
import { Field, Notice } from "@/components/common";
import { useLocalPorts } from "@/components/dialogs/InterceptDialog";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";
import { connLabel } from "@/utils/connection";
import { namespaceOf } from "@/utils/namespaces";

export function PreviewDialog(props: { connections: ConnectionView[]; connID?: string; namespace?: string; onStarted: () => void; onClose: () => void }) {
  const t = useT();
  const [connID, setConnID] = useState(props.connID ?? props.connections[0]?.id ?? "");
  const [namespace, setNamespace] = useState(props.namespace ?? "");
  const [protocol, setProtocol] = useState("TCP");
  const [local, setLocal] = useState("");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const udp = protocol === "UDP";

  useEffect(() => {
    if (props.namespace) return;
    setNamespace(namespaceOf(props.connections.find((c) => c.id === connID)));
  }, [connID]); // eslint-disable-line react-hooks/exhaustive-deps -- only another connection has another namespace
  useEffect(() => {
    if (!connID) return;
    DevService.InterceptOptions(connID).then(
      (o) => setName((n) => n || (o.user ? `${o.user.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[^a-z]+|-+$/g, "")}-app` : "")),
      () => {},
    );
  }, [connID]);

  const port = Number(local);
  const valid = !!connID && !!namespace.trim() && /^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$/.test(name) && Number.isInteger(port) && port > 0 && port < 65536;
  const state = useLocalPorts(valid ? [{ local, udp }] : [])[`${local}${udp}`];

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const o = await DevService.InterceptOptions(connID);
      await DevService.StartIntercept({ conn_id: connID, namespace: namespace.trim(), service: name, kind: "preview", ports: [{ port, local: port, udp }], user: o.user });
      props.onStarted();
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("intercept.preview.dialogTitle")}</DialogTitle>
          <DialogDescription>{t("intercept.preview.dialogText")}</DialogDescription>
        </DialogHeader>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("intercept.preview.connection")}>
            <Select value={connID} onValueChange={setConnID} disabled={busy}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {props.connections.map((c) => (
                  <SelectItem key={c.id} value={c.id}>
                    {connLabel(c)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
          <Field label={t("devnet.namespace")}>
            <Input value={namespace} disabled={busy} onChange={(e) => setNamespace(e.target.value)} />
          </Field>
          <Field label={t("intercept.dialog.localPort")}>
            <Input inputMode="numeric" className="font-mono" value={local} disabled={busy} placeholder="8080" onChange={(e) => setLocal(e.target.value.replace(/\D/g, "").slice(0, 5))} />
          </Field>
          <Field label={t("intercept.preview.protocol")}>
            <Select value={protocol} onValueChange={setProtocol} disabled={busy}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="TCP">TCP</SelectItem>
                <SelectItem value="UDP">UDP</SelectItem>
              </SelectContent>
            </Select>
          </Field>
        </div>
        <Field label={t("intercept.preview.name")}>
          <Input className="font-mono" value={name} disabled={busy} onChange={(e) => setName(e.target.value.toLowerCase())} />
        </Field>
        {valid && (
          <div className="flex flex-col gap-1 text-xs">
            <span className="text-muted-foreground">{t("intercept.preview.address")}</span>
            <span className="selectable font-mono break-all">
              {name}.{namespace.trim()}.svc:{port}
              {udp && "/UDP"}
            </span>
            {state?.state === "free" && <span className="text-warning">{t("intercept.dialog.noProgram", { port })}</span>}
          </div>
        )}
        <p className="text-xs text-muted-foreground">{t("intercept.preview.risk")}</p>
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={!valid || busy} onClick={() => void start()}>
            {t(busy ? "intercept.panel.starting" : "intercept.preview.add")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
