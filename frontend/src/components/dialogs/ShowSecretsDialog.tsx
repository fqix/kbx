import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/i18n";

/** Asks before the values of a Secret come on screen. */
export function ShowSecretsDialog(props: { onClose: () => void; onConfirm: () => void }) {
  const t = useT();
  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>{t("object.yaml.showSecretsTitle")}</DialogTitle>
          <DialogDescription>{t("object.yaml.showSecretsDesc")}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={props.onConfirm}>{t("object.yaml.showValues")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
