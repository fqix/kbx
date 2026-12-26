// Lists the relays in a cluster, with who uses them, and restores Services.
import { useCallback, useEffect, useState } from "react";
import { DevService, errorMessage, type ConnectionView, type TakenService } from "@/api";
import { Notice, ProgressSteps } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { dateLocale, useT } from "@/i18n";
import { connLabel } from "@/utils/connection";
import { namespaceOf } from "@/utils/namespaces";

const time = (iso: string) => new Date(iso).toLocaleString(dateLocale(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
const keyOf = (s: TakenService) => `${s.namespace}/${s.service}`;

export function InterceptCleanDialog({ conn, onRestored, onClose }: { conn: ConnectionView; onRestored: () => void; onClose: () => void }) {
  const t = useT();
  const [list, setList] = useState<TakenService[] | null>(null);
  const [asking, setAsking] = useState(""); // whose restoring by force is to be confirmed
  const [busy, setBusy] = useState("");
  const [done, setDone] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      // the whole cluster, or what the user may see of it
      const l = await DevService.TakenServices(conn.id, "").catch(() => DevService.TakenServices(conn.id, namespaceOf(conn)));
      setList(l ?? []);
    } catch (e) {
      setList([]);
      setError(errorMessage(e));
    }
  }, [conn.id, conn.default_namespace]);
  useEffect(() => void load(), [load]);

  const restore = async (s: TakenService, force: boolean) => {
    setBusy(keyOf(s));
    setError("");
    setDone("");
    try {
      await DevService.RestoreService(conn.id, s.namespace, s.service, force);
      setDone(s.service);
      onRestored();
      setAsking("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy("");
      await load();
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("intercept.clean.title", { connection: connLabel(conn) })}</DialogTitle>
          <DialogDescription>{t("intercept.clean.text")}</DialogDescription>
        </DialogHeader>
        {done && <Notice kind="success">{t("intercept.clean.restored", { service: done })}</Notice>}
        {error && <Notice kind="error">{error}</Notice>}
        {!list && <ProgressSteps steps={[]} running />}
        {list?.length === 0 && !error && <p className="text-[13px] text-muted-foreground">{t("intercept.clean.none")}</p>}
        {list?.map((s) => {
          const k = keyOf(s);
          const users = s.users ?? [];
          const free = s.broken || (users.length === 0 && !s.error);
          return (
            <div key={k} className="flex flex-col gap-2 rounded-lg border border-border/75 p-3 text-xs">
              <div className="flex items-start gap-3">
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="text-[13px]">
                    <span className="font-medium">{k}</span>{" "}
                    <span className={s.broken ? "text-destructive" : "text-muted-foreground"}>{t(s.broken ? "intercept.clean.broken" : users.length > 0 ? "intercept.clean.used" : s.error ? "intercept.clean.unknown" : "intercept.clean.unused")}</span>
                  </span>
                  {users.map((u) => (
                    <span key={u.id} className="text-muted-foreground">
                      {t(u.value ? "intercept.clean.userHeader" : "intercept.clean.userAll", { user: u.user, time: time(u.since) })}
                    </span>
                  ))}
                  {!s.broken && users.length === 0 && <span className="text-muted-foreground">{t("intercept.clean.created", { user: s.created_by, time: time(s.created) })}</span>}
                  {s.error && <span className="break-words text-muted-foreground">{s.error}</span>}
                </div>
                {free ? (
                  <Button size="xs" disabled={!!busy} onClick={() => void restore(s, false)}>
                    {t(busy === k ? "intercept.panel.stopping" : s.preview ? "intercept.clean.remove" : "intercept.clean.restore")}
                  </Button>
                ) : (
                  asking !== k && (
                    <Button variant="ghost" size="xs" disabled={!!busy} onClick={() => setAsking(k)}>
                      {t("intercept.clean.force")}
                    </Button>
                  )
                )}
              </div>
              {asking === k && (
                <div className="flex flex-col gap-2 border-t border-border/60 pt-2">
                  <span className="text-warning">{users.length > 0 ? t("intercept.clean.forceRisk", { user: users.map((u) => u.user).join(", ") }) : t("intercept.clean.forceRiskUnknown")}</span>
                  <div className="flex gap-2">
                    <Button variant="destructive" size="xs" disabled={!!busy} onClick={() => void restore(s, true)}>
                      {t("intercept.clean.forceConfirm", { service: s.service })}
                    </Button>
                    <Button variant="outline" size="xs" disabled={!!busy} onClick={() => setAsking("")}>
                      {t("common.cancel")}
                    </Button>
                  </div>
                </div>
              )}
            </div>
          );
        })}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("common.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
