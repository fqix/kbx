// Above the pages of a cluster that cannot be reached: what is being done about it.
import { RefreshCwIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { Notice, RetryIn, StatusDot } from "@/components/common";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import type { ConnStatus } from "@/types";
import { connLabel } from "@/utils/connection";

export function ConnectionNotice(props: { conn: ConnectionView; status?: ConnStatus; onConnect: () => void }) {
  const t = useT();
  const { status } = props;
  const name = connLabel(props.conn);
  if (status?.state !== "connecting" && status?.state !== "error") return null;
  return (
    <div className="px-4 pt-3 pb-1" data-keeps-drawer>
      <Notice kind={status.state === "error" ? "warning" : "info"}>
        <div className="flex flex-wrap items-center gap-2" title={status.result?.error}>
          {status.state === "connecting" ? (
            <>
              <StatusDot status="connecting" /> {t("shell.app.connecting", { name })}
            </>
          ) : (
            <>
              {t("shell.app.connectionLost", { name })} {status.retry && <RetryIn at={status.retry.at} />}
              <Button variant="outline" size="xs" className="ml-auto" onClick={props.onConnect}>
                <RefreshCwIcon /> {t("shell.sidebar.reconnect")}
              </Button>
            </>
          )}
        </div>
      </Notice>
    </div>
  );
}
