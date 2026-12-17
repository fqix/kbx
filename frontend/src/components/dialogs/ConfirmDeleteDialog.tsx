// Confirms deleting a connection.
import type { ConnectionView } from "@/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";

export function ConfirmDeleteDialog(props: { conn: ConnectionView; onCancel: () => void; onConfirm: () => void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && props.onCancel()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>Delete {props.conn.name}?</DialogTitle>
          <DialogDescription>This removes the connection, its stored credentials and its MCP settings. It cannot be undone.</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={props.onCancel}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={props.onConfirm}>
            Delete
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
