// Which connections AI may use and within what limits; shared by the MCP access
// and AI chat settings.
import { useState } from "react";
import type { ConnPolicy, ConnRef } from "@/api";
import { Field } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useT } from "@/i18n";
import { joinList, splitList } from "@/utils";
import { connLabel } from "@/utils/connection";

type Policies = { [id: string]: ConnPolicy | undefined };

export function ConnectionAccess(props: {
  hint: string;
  connections: ConnRef[];
  clusterScoped: string[] | null;
  allowed: string[];
  policies: Policies;
  canWrite?: boolean; // offers the read-only switch
  onChange: (allowed: string[], policies: Policies) => void;
  // the AI chat's counterpart: connections that execute mode may change
  writable?: string[];
  onWritable?: (ids: string[]) => void;
}) {
  const t = useT();
  const { allowed, policies } = props;
  const connPolicy = (id: string): ConnPolicy => policies[id] ?? {};
  const setConn = (id: string, p: Partial<ConnPolicy>) => props.onChange(allowed, { ...policies, [id]: { ...connPolicy(id), ...p } });
  const toggleConn = (id: string, on: boolean) => props.onChange(on ? [...allowed, id] : allowed.filter((x) => x !== id), policies);

  return (
    <div>
      <h3 className="font-semibold">{t("settings.access.connections")}</h3>
      <p className="text-xs text-muted-foreground">{props.hint}</p>
      <div className="mt-2 divide-y rounded-lg border">
        {props.connections.length === 0 && <p className="p-4 text-sm text-muted-foreground">{t("settings.access.noConnections")}</p>}
        {props.connections.map((c) => {
          const on = allowed.includes(c.id);
          const cp = connPolicy(c.id);
          return (
            <div key={c.id} className="p-3">
              <div className="flex items-center gap-2">
                <Switch checked={on} onCheckedChange={(v) => toggleConn(c.id, v)} />
                <span className="font-medium">{connLabel(c)}</span>
                {c.alias && <span className="truncate text-xs text-muted-foreground">{c.name}</span>}
                {c.env && <Badge>{c.env}</Badge>}
                {c.production && <Badge variant="destructive">{t("settings.access.productionBadge")}</Badge>}
              </div>
              {on && (
                <div className="mt-3 grid grid-cols-2 gap-3 pl-11">
                  <Field label={t("settings.access.namespaces")} hint={t("settings.access.namespacesHint")}>
                    <ListInput value={cp.namespaces} placeholder={t("settings.access.namespacesPlaceholder")} onChange={(v) => setConn(c.id, { namespaces: v })} />
                  </Field>
                  <Field label={t("settings.access.denied")} hint={t("settings.access.deniedHint")}>
                    <ListInput value={cp.denied_resources} placeholder={t("settings.access.deniedPlaceholder")} onChange={(v) => setConn(c.id, { denied_resources: v })} />
                  </Field>
                  {props.onWritable && !c.production && (
                      <Label className="font-normal">
                        <Checkbox
                          checked={!!props.writable?.includes(c.id)}
                          onCheckedChange={(v) => props.onWritable?.(v === true ? [...(props.writable ?? []), c.id] : (props.writable ?? []).filter((x) => x !== c.id))}
                        />
                        {t("chat.settings.writable")}
                      </Label>
                    )}
                    {props.canWrite && !c.production && (
                    <Label className="font-normal">
                      <Checkbox checked={!!cp.read_only} onCheckedChange={(v) => setConn(c.id, { read_only: v === true })} />
                      {t("settings.access.connReadOnly")}
                    </Label>
                  )}
                  <Label className="font-normal">
                    <Checkbox checked={!!cp.show_secret_values} onCheckedChange={(v) => setConn(c.id, { show_secret_values: v === true })} />
                    {t("settings.access.showSecrets")}
                  </Label>
                </div>
              )}
            </div>
          );
        })}
      </div>
      <p className="mt-2 text-xs text-muted-foreground">{t("settings.access.clusterScoped", { list: joinList(props.clusterScoped) })}</p>
    </div>
  );
}

/** A comma-separated list input; keeps the raw text so typing commas works. */
function ListInput(props: { value?: string[] | null; placeholder: string; onChange: (v: string[]) => void }) {
  const [text, setText] = useState(() => joinList(props.value));
  return (
    <Input
      value={text}
      placeholder={props.placeholder}
      onChange={(e) => {
        setText(e.target.value);
        props.onChange(splitList(e.target.value));
      }}
    />
  );
}
