// The health of the clusters of an environment, side by side. Those in use are
// checked when it opens; the others only on request, as connecting may ask for
// a login.
import { useEffect, useRef, useState } from "react";
import { ActivityIcon, ChevronRightIcon, LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type Health } from "@/api";
import { ModeIcon, Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { ALERTS, EVENTS, useCheckLabel, verdict } from "./checks";

interface Result {
  loading?: boolean;
  health?: Health;
  error?: string;
}

export function EnvironmentHealthPage(props: {
  env: string;
  connections: ConnectionView[]; // of the environment
  connected: Set<string>;
  onConnect: (c: ConnectionView) => Promise<string | null>; // why it failed, "" when it worked, null when the user disconnected meanwhile
  onOpen: (c: ConnectionView) => void;
}) {
  const t = useT();
  const { connections, connected } = props;
  const [results, setResults] = useState<Record<string, Result>>({});
  const runs = useRef<Record<string, number>>({}); // per connection; only the latest counts

  const check = async (c: ConnectionView) => {
    const run = (runs.current[c.id] = (runs.current[c.id] ?? 0) + 1);
    const set = (r: Result) => runs.current[c.id] === run && setResults((s) => ({ ...s, [c.id]: r }));
    set({ loading: true });
    if (!connected.has(c.id)) {
      const failed = await props.onConnect(c);
      if (failed !== "") return set({ error: failed ?? undefined });
    }
    try {
      set({ health: await BrowseService.Health(c.id, "") });
    } catch (e) {
      set({ error: errorMessage(e) });
    }
  };
  useEffect(() => {
    for (const c of connections) if (connected.has(c.id)) void check(c);
  }, []); // eslint-disable-line react-hooks/exhaustive-deps -- when it opens; later checks are asked for

  const busy = connections.some((c) => results[c.id]?.loading);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2.5 border-b border-border/75 bg-muted/20 px-4 py-2">
        <span className="truncate text-[13.5px] font-semibold tracking-tight">{t("health.environment", { env: props.env })}</span>
        <div className="flex-1" />
        <Button variant="outline" size="sm" disabled={busy || connections.length === 0} onClick={() => connections.forEach((c) => void check(c))}>
          {busy ? <LoaderCircleIcon className="animate-spin text-primary" /> : <RefreshCwIcon />} {t("health.checkAll")}
        </Button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto p-4">
        {connections.length === 0 && <Notice kind="info">{t("health.noConnections")}</Notice>}
        <div className="flex flex-col gap-3">
          {connections.map((c) => (
            <Cluster key={c.id} conn={c} result={connected.has(c.id) || results[c.id]?.error ? (results[c.id] ?? {}) : { loading: results[c.id]?.loading }} onCheck={() => void check(c)} onOpen={() => props.onOpen(c)} />
          ))}
        </div>
      </div>
    </div>
  );
}

function Verdict({ health }: { health: Health }) {
  const t = useT();
  const v = verdict(health);
  const text = { problems: t("health.found", { count: health.problems }), ok: t("health.ok"), partial: t("health.partialShort"), unchecked: t("health.notChecked") }[v];
  return <span className={cn("text-[13px] font-medium whitespace-nowrap", v === "problems" ? "text-destructive" : v === "ok" ? "text-success" : "text-warning")}>{text}</span>;
}

function Cluster({ conn, result, onCheck, onOpen }: { conn: ConnectionView; result: Result; onCheck: () => void; onOpen: () => void }) {
  const t = useT();
  const label = useCheckLabel();
  const h = result.health;
  const found = (h?.checks ?? []).filter((c) => c.found > 0);
  const firing = h?.alerts?.found ?? 0;
  const parts = [...found.filter((c) => c.kind !== EVENTS).map((c) => ({ kind: c.kind, count: c.found })), ...(firing ? [{ kind: ALERTS, count: firing }] : []), ...found.filter((c) => c.kind === EVENTS).map((c) => ({ kind: c.kind, count: c.found }))];
  const incomplete = (h?.checks ?? []).filter((c) => c.note).length;
  return (
    <div className="rounded-xl border border-border/85 bg-card p-4 shadow-2xs">
      <div className="flex items-center gap-2">
        <ModeIcon mode={conn.mode} className="size-4 shrink-0" />
        <span className="truncate text-[13px] font-semibold">{connLabel(conn)}</span>
        {conn.production && (
          <Badge variant="destructive" className="px-1 py-0 text-[10px] leading-4">
            {t("shell.sidebar.prod")}
          </Badge>
        )}
        {h && <Verdict health={h} />}
        <div className="flex-1" />
        <Button variant="ghost" size="sm" disabled={result.loading} onClick={onCheck}>
          {result.loading ? <LoaderCircleIcon className="animate-spin text-primary" /> : <ActivityIcon />} {h || result.error ? t("health.again") : t("health.check")}
        </Button>
        {h && (
          <Button variant="ghost" size="sm" onClick={onOpen}>
            {t("health.open")} <ChevronRightIcon />
          </Button>
        )}
      </div>
      {result.error && <Notice kind="error" className="mt-2">{result.error}</Notice>}
      {!h && !result.error && <p className="mt-1 text-xs text-muted-foreground">{result.loading ? t("health.checking") : t("health.notConnected")}</p>}
      {parts.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {parts.map((p) => (
            <Badge key={p.kind} variant={p.kind === EVENTS ? "outline" : "warning"}>
              {label(p.kind)} {p.count}
            </Badge>
          ))}
        </div>
      )}
      {incomplete > 0 && <p className="mt-2 text-xs text-muted-foreground">{t("health.incomplete", { count: incomplete })}</p>}
    </div>
  );
}
