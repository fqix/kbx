// Asks how to debug a pod: the image with the tools, the container whose
// processes to share, and what the debug container may do. The container is
// then added by its tab in the terminal panel.
import { useEffect, useState } from "react";
import { AppService, BrowseService, errorMessage, type ConnectionView } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useTerminals } from "@/components/layout/TerminalPanel";
import { useT } from "@/i18n";

export type DebugProfile = "general" | "restricted" | "privileged";
const PROFILES: DebugProfile[] = ["general", "restricted", "privileged"];

const IMAGE_KEY = "theseus.debug.image"; // the last image used
const NO_TARGET = "__none__";

type Obj = Record<string, any>;

export function DebugDialog({ conn, namespace, pod, onClose }: { conn: ConnectionView; namespace: string; pod: string; onClose: () => void }) {
  const t = useT();
  const terminals = useTerminals();
  const [image, setImage] = useState(() => localStorage.getItem(IMAGE_KEY) ?? "");
  const [defaultImage, setDefaultImage] = useState("");
  const [running, setRunning] = useState<string[] | null>(null); // the containers that can be the target
  const [target, setTarget] = useState(NO_TARGET);
  const [profile, setProfile] = useState<DebugProfile>("general");
  const [error, setError] = useState("");

  useEffect(() => {
    AppService.Settings()
      .then((s) => setDefaultImage(s.node_shell_image || s.default_node_shell_image))
      .catch((e) => setError(errorMessage(e)));
    BrowseService.Object({ conn_id: conn.id, resource: "pods", namespace, name: pod })
      .then((o) => {
        const st = (o?.status ?? {}) as Obj;
        const names = [...(st.containerStatuses ?? []), ...(st.initContainerStatuses ?? [])].filter((c: Obj) => c.state?.running).map((c: Obj) => c.name as string);
        // the first in the order of the pod, as statuses are sorted by name
        const first = ((o?.spec?.containers ?? []) as Obj[]).find((c) => names.includes(c.name))?.name ?? names[0];
        setRunning(names);
        setTarget(first ?? NO_TARGET);
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, namespace, pod]);

  const start = () => {
    const chosen = image.trim();
    if (chosen) localStorage.setItem(IMAGE_KEY, chosen);
    else localStorage.removeItem(IMAGE_KEY);
    terminals.openDebug(conn, namespace, pod, { image: chosen, target: target === NO_TARGET ? "" : target, profile });
    onClose();
  };

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("object.debug.title")}</DialogTitle>
          <DialogDescription>{t("object.debug.desc", { pod })}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          <Field label={t("object.debug.image")} hint={t("object.debug.imageHint")}>
            <Input className="font-mono text-xs" value={image} placeholder={defaultImage} onChange={(e) => setImage(e.target.value)} />
          </Field>
          <Field label={t("object.debug.target")} hint={running?.length === 0 ? t("object.debug.noneRunning") : t("object.debug.targetHint")}>
            <Select value={target} onValueChange={setTarget}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {(running ?? []).map((c) => (
                  <SelectItem key={c} value={c}>
                    {c}
                  </SelectItem>
                ))}
                <SelectItem value={NO_TARGET}>{t("object.debug.noTarget")}</SelectItem>
              </SelectContent>
            </Select>
          </Field>
          <Field label={t("object.debug.profile")} hint={t(`object.debug.profiles.${profile}Hint`)}>
            <Select value={profile} onValueChange={(v) => setProfile(v as DebugProfile)}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PROFILES.map((p) => (
                  <SelectItem key={p} value={p}>
                    {t(`object.debug.profiles.${p}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
          {profile === "privileged" && <Notice kind="warning">{t("object.debug.privilegedWarning")}</Notice>}
          <Notice kind="info">{t("object.debug.permanent")}</Notice>
          {error && <Notice kind="error">{error}</Notice>}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={running === null} onClick={start}>
            {t("object.debug.start")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
