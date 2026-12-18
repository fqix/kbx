// Copies a file or directory between this computer and a pod's container, like
// scp. It only starts the transfer: progress is in the status bar (Transfers).
import { useEffect, useState } from "react";
import { DownloadIcon, UploadIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type ContainerInfo, type TransferStart } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";

export function TransferDialog(props: { conn: ConnectionView; namespace: string; pod: string; onClose: () => void }) {
  const t = useT();
  const { conn, namespace, pod } = props;
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [container, setContainer] = useState("");
  const [upload, setUpload] = useState(true);
  const [local, setLocal] = useState("");
  const [remote, setRemote] = useState("");
  const [conflict, setConflict] = useState<TransferStart | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    BrowseService.Containers(conn.id, namespace, pod)
      .then((list) => {
        const all = list ?? [];
        setContainers(all);
        setContainer(all.find((c) => !c.init)?.name || all[0]?.name || "");
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, namespace, pod]);

  // the answer to a conflict is only about what was asked
  useEffect(() => {
    setConflict(null);
    setError("");
  }, [container, upload, local, remote]);

  const pick = (folder: boolean) =>
    BrowseService.PickTransferPath(folder)
      .then((p) => p && setLocal(p))
      .catch((e) => setError(errorMessage(e)));

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await BrowseService.StartTransfer({ conn_id: conn.id, namespace, pod, container, upload, local: local.trim(), remote: remote.trim(), overwrite: !!conflict });
      if (r.conflict) setConflict(r);
      else props.onClose();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const direction = (up: boolean) => (
    <Button
      variant={upload === up ? "default" : "outline"}
      size="sm"
      aria-pressed={upload === up}
      disabled={busy}
      onClick={() => {
        if (upload === up) return;
        setUpload(up);
        setLocal(""); // a file to upload is not a folder to save in
      }}
    >
      {up ? <UploadIcon /> : <DownloadIcon />} {up ? t("object.transfer.upload") : t("object.transfer.download")}
    </Button>
  );

  const localField = (
    <Field label={upload ? t("object.transfer.localSource") : t("object.transfer.localTarget")}>
      <div className="flex gap-2">
        <Input className="min-w-0 flex-1 font-mono text-xs" value={local} disabled={busy} onChange={(e) => setLocal(e.target.value)} />
        {upload && (
          <Button variant="outline" disabled={busy} onClick={() => void pick(false)}>
            {t("object.transfer.chooseFile")}
          </Button>
        )}
        <Button variant="outline" disabled={busy} onClick={() => void pick(true)}>
          {t("object.transfer.chooseFolder")}
        </Button>
      </div>
    </Field>
  );
  const remoteField = (
    <Field label={upload ? t("object.transfer.remoteTarget") : t("object.transfer.remoteSource")} hint={upload ? t("object.transfer.remoteTargetHint") : t("object.transfer.remoteSourceHint")}>
      <Input className="font-mono text-xs" value={remote} disabled={busy} placeholder={upload ? "/tmp/" : "/var/log/app.log"} onChange={(e) => setRemote(e.target.value)} />
    </Field>
  );

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("object.transfer.title")}</DialogTitle>
          <DialogDescription>{t("object.transfer.desc", { name: pod })}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            {direction(true)}
            {direction(false)}
            <div className="flex-1" />
            {containers.length > 1 && (
              <Select value={container} onValueChange={setContainer} disabled={busy}>
                <SelectTrigger className="h-8 w-52" aria-label={t("object.transfer.container")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {containers.map((c) => (
                    <SelectItem key={c.name} value={c.name}>
                      {c.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </div>
          {upload ? localField : remoteField}
          {upload ? remoteField : localField}
        </div>
        {conflict && (
          <Notice kind="warning">
            {conflict.conflict === "dir"
              ? upload
                ? t("object.transfer.conflictDirUpload", { path: conflict.target })
                : t("object.transfer.conflictDirDownload", { path: conflict.target })
              : conflict.conflict === "file"
                ? t("object.transfer.conflictFile", { path: conflict.target })
                : t("object.transfer.conflictUnknown", { path: conflict.target })}
          </Notice>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button variant={conflict ? "destructive" : "default"} disabled={busy || !container || !local.trim() || !remote.trim()} onClick={() => void start()}>
            {busy
              ? t("object.transfer.checking")
              : conflict
                ? conflict.conflict === "dir"
                  ? t("object.transfer.merge")
                  : conflict.conflict === "file"
                    ? t("object.transfer.replace")
                    : t("object.transfer.copyAnyway")
                : upload
                  ? t("object.transfer.upload")
                  : t("object.transfer.download")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
