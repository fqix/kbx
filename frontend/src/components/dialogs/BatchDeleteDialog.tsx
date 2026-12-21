// Deletes several objects picked in a list, one by one, and shows how each went.
// The objects are taken when the dialog opens: the list drops the deleted
// rows (and with them the picked ones) while the results are still shown.
import { useState } from "react";
import { CheckIcon, LoaderCircleIcon, XIcon } from "lucide-react";
import { BrowseService, errorMessage, type ObjectRef } from "@/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/i18n";

type Result = { state: "pending" | "running" | "ok" | "error"; error?: string };

export function BatchDeleteDialog(props: { kind: string; refs: ObjectRef[]; onClose: () => void; onDone: () => void }) {
  const t = useT();
  const [refs] = useState(props.refs);
  const [results, setResults] = useState<Result[]>(() => refs.map(() => ({ state: "pending" })));
  const [running, setRunning] = useState(false);
  const started = results.some((r) => r.state !== "pending");
  const finished = started && !running;
  const failed = results.filter((r) => r.state === "error").length;

  const run = async () => {
    setRunning(true);
    for (let i = 0; i < refs.length; i++) {
      setResults((rs) => rs.map((r, j) => (j === i ? { state: "running" } : r)));
      try {
        await BrowseService.Delete(refs[i]);
        setResults((rs) => rs.map((r, j) => (j === i ? { state: "ok" } : r)));
      } catch (e) {
        setResults((rs) => rs.map((r, j) => (j === i ? { state: "error", error: errorMessage(e) } : r)));
      }
    }
    setRunning(false);
    props.onDone();
  };

  return (
    <Dialog open onOpenChange={(o) => !o && !running && props.onClose()}>
      <DialogContent className="sm:max-w-xl" showClose={false}>
        <DialogHeader>
          <DialogTitle>{t("resource.batchDelete.title", { count: refs.length, kind: props.kind })}</DialogTitle>
          <DialogDescription>{t("resource.batchDelete.description")}</DialogDescription>
        </DialogHeader>
        <ul className="max-h-72 overflow-y-auto rounded-lg border border-border/85 text-[13px]">
          {refs.map((r, i) => {
            const res = results[i];
            return (
              <li key={r.namespace + "/" + r.name} className="flex items-start gap-2 border-b px-3 py-1.5 last:border-b-0">
                <span className="mt-0.5 size-4 shrink-0">
                  {res.state === "running" && <LoaderCircleIcon className="size-4 animate-spin text-muted-foreground" />}
                  {res.state === "ok" && <CheckIcon className="size-4 text-success" />}
                  {res.state === "error" && <XIcon className="size-4 text-destructive" />}
                </span>
                <span className="min-w-0 flex-1">
                  {r.namespace && <span className="text-muted-foreground">{r.namespace}/</span>}
                  {r.name}
                  {res.error && <span className="block text-xs break-words text-destructive">{res.error}</span>}
                </span>
              </li>
            );
          })}
        </ul>
        <DialogFooter>
          {finished ? (
            <>
              {failed > 0 && <span className="mr-auto self-center text-sm text-destructive">{t("resource.batchDelete.failed", { count: failed })}</span>}
              <Button onClick={props.onClose}>{t("common.close")}</Button>
            </>
          ) : (
            <>
              <Button variant="outline" disabled={running} onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button variant="destructive" disabled={running} onClick={() => void run()}>
                {running ? t("resource.batchDelete.deleting") : t("common.delete")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
