// Shows ssh prompts (passwords, OTP codes, host key confirmations) raised
// through Theseus's SSH_ASKPASS and sends the answer back.
import { useEffect, useState } from "react";
import { KeyRoundIcon, ShieldQuestionIcon } from "lucide-react";
import { AskpassService, errorMessage, onAskpass, type AskpassEvent } from "@/api";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useT } from "@/i18n";

export function AskpassDialog() {
  const t = useT();
  const [queue, setQueue] = useState<AskpassEvent[]>([]);
  const [answer, setAnswer] = useState("");
  const [error, setError] = useState("");

  useEffect(() => onAskpass((req) => setQueue((q) => [...q, req])), []);

  const current = queue[0];
  if (!current) return null;

  const reply = async (text: string, ok: boolean) => {
    try {
      await AskpassService.Answer(current.id, text, ok);
      setError("");
    } catch (e) {
      setError(errorMessage(e)); // usually: the prompt timed out
    }
    setAnswer("");
    setQueue((q) => q.slice(1));
  };

  const confirm = current.kind === "confirm";
  return (
    <Dialog open onOpenChange={(o) => !o && void reply("", false)}>
      <DialogContent className="sm:max-w-[560px]" onInteractOutside={(e) => e.preventDefault()}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            {confirm ? <ShieldQuestionIcon className="size-4" /> : <KeyRoundIcon className="size-4" />}
            {confirm ? t("connection.askpass.unknownHost") : t("connection.askpass.input")}
          </DialogTitle>
          <DialogDescription>{confirm ? t("connection.askpass.unknownHostHint") : t("connection.askpass.inputHint")}</DialogDescription>
        </DialogHeader>
        {error && <Notice kind="error">{error}</Notice>}
        <pre className="selectable rounded-md bg-muted p-3 font-mono text-xs whitespace-pre-wrap">{current.prompt}</pre>
        {!confirm && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void reply(answer, true);
            }}
          >
            <Input type="password" autoFocus value={answer} onChange={(e) => setAnswer(e.target.value)} />
          </form>
        )}
        <DialogFooter>
          {confirm ? (
            <>
              <Button variant="outline" onClick={() => void reply("no", true)}>
                {t("connection.askpass.reject")}
              </Button>
              <Button onClick={() => void reply("yes", true)}>{t("connection.askpass.trust")}</Button>
            </>
          ) : (
            <>
              <Button variant="outline" onClick={() => void reply("", false)}>
                {t("common.cancel")}
              </Button>
              <Button onClick={() => void reply(answer, true)}>{t("connection.askpass.send")}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
