// Copies a file or directory between this computer and a pod's container, like
// scp. It only starts the transfer: progress is in the side panel (Transfers).
import { useEffect, useRef, useState } from "react";
import { DownloadIcon, UploadIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type ContainerInfo, type TransferStart } from "@/api";
import { Field, Notice } from "@/components/common";
import { ContainerBrowser, type DirRequest } from "@/components/dialogs/ContainerBrowser";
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
  const [dir, setDir] = useState<DirRequest>({ path: "" });
  const [picked, setPicked] = useState(""); // the file clicked in the list
  const workdir = useRef(""); // the container's, which uploads go to unless another path is set
  const shown = useRef(""); // the folder in the list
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

  // An open folder is what to download or where to upload to. The root is not
  // offered for download: all of a container's files are rarely wanted.
  const folder = (path: string, up: boolean) => (path !== "/" ? `${path}/` : up ? "/" : "");
  const openDir = (path: string) => {
    setDir({ path });
    setRemote(folder(path, upload));
  };
  const listed = (path: string) => {
    shown.current = path;
    if (dir.path !== "") return;
    workdir.current = path;
    if (upload) setRemote((r) => r || folder(path, true));
  };
  const turn = (up: boolean) => {
    setUpload(up);
    setLocal(""); // a file to upload is not a folder to save in
    const untouched = folder(workdir.current, true);
    if (!up && (remote === untouched || remote === "/")) setRemote("");
    if (up && !remote && shown.current) setRemote(folder(shown.current, true));
  };
  const changeContainer = (name: string) => {
    setContainer(name);
    setDir({ path: "" });
    setRemote("");
    workdir.current = "";
    shown.current = "";
  };
  // spaces around a typed path are a slip, but a name in the list may have them
  const remotePath = remote === picked ? remote : remote.trim();

  const pick = (folder: boolean) =>
    BrowseService.PickTransferPath(folder)
      .then((p) => p && setLocal(p))
      .catch((e) => setError(errorMessage(e)));

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await BrowseService.StartTransfer({ conn_id: conn.id, namespace, pod, container, upload, local: local.trim(), remote: remotePath, overwrite: !!conflict });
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
      onClick={() => upload !== up && turn(up)}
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
      <Input
        className="font-mono text-xs"
        value={remote}
        disabled={busy}
        placeholder={upload ? "/tmp/" : "/var/log/app.log"}
        onChange={(e) => setRemote(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && !e.nativeEvent.isComposing && remotePath && setDir({ path: remotePath })}
      />
      <ContainerBrowser
        key={container} // not to offer the files of another container while loading
        conn={conn}
        namespace={namespace}
        pod={pod}
        container={container}
        request={dir}
        selected={remote}
        disabled={busy}
        onLoaded={listed}
        onOpen={openDir}
        onPick={(path) => {
          setPicked(path);
          setRemote(path);
        }}
      />
    </Field>
  );

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent className="flex max-h-[calc(100vh-2rem)] flex-col sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("object.transfer.title")}</DialogTitle>
          <DialogDescription>{t("object.transfer.desc", { name: pod })}</DialogDescription>
        </DialogHeader>
        {/* only this part scrolls in a small window: the question and the buttons stay in view */}
        <div className="-mx-1 flex min-h-0 flex-col gap-3 overflow-y-auto px-1 pb-1">
          <div className="flex flex-wrap items-center gap-2">
            {direction(true)}
            {direction(false)}
            <div className="flex-1" />
            {containers.length > 1 && (
              <Select value={container} onValueChange={changeContainer} disabled={busy}>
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
