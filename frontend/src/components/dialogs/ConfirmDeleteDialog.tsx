// Confirms deleting a connection.
import type { ConnectionView } from "@/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/i18n";
import { connLabel } from "@/utils/connection";

export function ConfirmDeleteDialog(props: { conn: ConnectionView; onCancel: () => void; onConfirm: () => void }) {
  const t = useT();
  return (
    <Dialog open onOpenChange={(o) => !o && props.onCancel()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>{t("connection.delete.title", { name: connLabel(props.conn) })}</DialogTitle>
          <DialogDescription>{t("connection.delete.description")}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={props.onCancel}>
            {t("common.cancel")}
          </Button>
          <Button variant="destructive" onClick={props.onConfirm}>
            {t("common.delete")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
