// Which connections AI may use; shared by the MCP access and AI chat settings.
import type { ConnPolicy, ConnRef } from "@/api";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { useT } from "@/i18n";
import { connLabel } from "@/utils/connection";

type Policies = { [id: string]: ConnPolicy | undefined };

/** The policies of the connections still allowed: turning one off and on again resets what the config file says about it. */
export const policiesOf = (policies: Policies | null | undefined, allowed: string[]): Policies =>
  Object.fromEntries(Object.entries(policies ?? {}).filter(([id]) => allowed.includes(id)));

export function ConnectionAccess(props: { hint: string; connections: ConnRef[]; allowed: string[]; onAllowed: (ids: string[]) => void }) {
  const t = useT();
  const { allowed } = props;
  return (
    <div>
      <h3 className="font-semibold">{t("settings.access.connections")}</h3>
      <p className="text-xs text-muted-foreground">{props.hint}</p>
      <div className="mt-2 divide-y rounded-lg border">
        {props.connections.length === 0 && <p className="p-4 text-sm text-muted-foreground">{t("settings.access.noConnections")}</p>}
        {props.connections.map((c) => (
          <div key={c.id} className="flex items-center gap-2 p-3">
            <Switch checked={allowed.includes(c.id)} onCheckedChange={(v) => props.onAllowed(v ? [...allowed, c.id] : allowed.filter((x) => x !== c.id))} />
            <span className="font-medium">{connLabel(c)}</span>
            {c.alias && <span className="truncate text-xs text-muted-foreground">{c.name}</span>}
            {c.env && <Badge>{c.env}</Badge>}
            {c.production && <Badge variant="destructive">{t("settings.access.productionBadge")}</Badge>}
          </div>
        ))}
      </div>
    </div>
  );
}
