// Details of configuration and policy objects: ConfigMaps and Secrets (values
// stay masked until shown), autoscalers, quotas, limit ranges, disruption budgets and
// priority classes.
import { useRef, useState, type ReactNode } from "react";
import { CheckIcon, CopyIcon, EyeIcon, EyeOffIcon } from "lucide-react";
import { BrowseService, errorMessage, type SecretValue } from "@/api";
import { Notice } from "@/components/common";
import { CopyButton, useCopy } from "@/components/common/Copy";
import { HighlightedText, languageOf } from "@/components/common/HighlightedText";
import { ShowSecretsDialog } from "@/components/dialogs/ShowSecretsDialog";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { dateLocale, t, useT } from "@/i18n";
import { kindResource } from "@/utils/k8s";
import { labelSelectorText } from "./network";
import { Conditions, list, MiniTable, Mono, ObjectLink, Rows, Section, type DetailProps, type K8sObject } from "./parts";

export function ConfigMapDetails({ obj }: DetailProps) {
  const t = useT();
  const data: Record<string, string> = obj.data ?? {};
  const binary: Record<string, string> = obj.binaryData ?? {};
  const keys = Object.keys(data);
  return (
    <Section title={t("details.config.data", { n: keys.length + Object.keys(binary).length })}>
      <div className="flex flex-col gap-2">
        {keys.map((k) => (
          <DataValue key={k} name={k} value={data[k]} />
        ))}
        {Object.entries(binary).map(([k, v]) => (
          <div key={k} className="text-sm">
            <span className="font-medium">{k}</span> <span className="text-muted-foreground">{t("details.config.binary", { n: Math.floor((v.length * 3) / 4) })}</span>
          </div>
        ))}
        {keys.length === 0 && Object.keys(binary).length === 0 && <p className="text-sm text-muted-foreground">{t("common.noData")}</p>}
      </div>
    </Section>
  );
}

/** A value in full, with colors if its key says that it is YAML, JSON or TOML. */
function ValueText({ name, value }: { name: string; value: string }) {
  const language = languageOf(name);
  return (
    <pre className="selectable max-h-80 overflow-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap [font-variant-ligatures:none]">
      {language ? <HighlightedText text={value} language={language} /> : value}
    </pre>
  );
}

function DataValue({ name, value }: { name: string; value: string }) {
  const t = useT();
  const [open, setOpen] = useState(value.length <= 400);
  return (
    <div className="min-w-0">
      <div className="mb-1 flex items-center gap-2 text-sm">
        <span className="font-medium">{name}</span>
        {value && <CopyButton value={value} name={name} />}
        <span className="text-xs text-muted-foreground">{t("details.config.chars", { n: value.length })}</span>
        {!open && (
          <button className="text-xs text-info hover:underline" onClick={() => setOpen(true)}>
            {t("common.show")}
          </button>
        )}
      </div>
      {open && <ValueText name={name} value={value} />}
    </div>
  );
}

/** A value of a Secret: masked until the user shows it. Copying does not put it on screen. */
function SecretEntry(props: { name: string; masked: string; load: () => Promise<SecretValue>; confirm: (then: () => void) => void }) {
  const t = useT();
  const { name } = props;
  const [value, setValue] = useState<SecretValue | null>(null); // while shown
  const [error, setError] = useState("");
  const [last, copy] = useCopy();
  const run = (use: (v: SecretValue) => void) =>
    props
      .load()
      .then((v) => {
        setError("");
        use(v);
      })
      .catch((e) => setError(errorMessage(e)));
  const latest = useRef(0); // a value that arrives after the user has hidden it stays hidden
  const show = () => {
    const id = ++latest.current;
    void run((v) => id === latest.current && setValue(v));
  };
  const hide = () => {
    latest.current++;
    setValue(null);
  };
  return (
    <div className="min-w-0">
      <div className="mb-1 flex items-center gap-1 text-sm">
        <span className="mr-1 font-medium">{name}</span>
        <Tip label={t(value ? "common.hide" : "common.show")}>
          <Button
            variant="ghost"
            size="icon-sm"
            className="size-6 [&_svg]:size-3.5"
            aria-label={`${t(value ? "common.hide" : "common.show")} ${name}`}
            onClick={() => (value ? hide() : props.confirm(show))}
          >
            {value ? <EyeOffIcon /> : <EyeIcon />}
          </Button>
        </Tip>
        <Tip label={t(last ? "common.copied" : "common.copy")}>
          <Button variant="ghost" size="icon-sm" className="size-6 [&_svg]:size-3.5" aria-label={last ? t("common.copied") : t("common.copyValue", { value: name })} onClick={() => void run((v) => copy(v.text))}>
            {last ? <CheckIcon className="text-success" /> : <CopyIcon />}
          </Button>
        </Tip>
        {!value && <Mono className="text-muted-foreground">{props.masked}</Mono>}
        {value?.binary && <span className="text-xs text-muted-foreground">{t("details.config.base64")}</span>}
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {value && <ValueText name={name} value={value.text} />}
    </div>
  );
}

export function SecretDetails({ obj, connId }: DetailProps) {
  const t = useT();
  const [confirmed, setConfirmed] = useState(false); // asked once while the details are open
  const [asking, setAsking] = useState<(() => void) | null>(null); // what to do once confirmed
  const data: Record<string, string> = obj.data ?? {};
  const keys = Object.keys(data);
  return (
    <>
      <Section title="Secret">
        <Rows
          rows={[
            [t("details.shared.type"), obj.type ?? "Opaque"],
            [t("details.config.immutable"), obj.immutable ? t("common.yes") : ""],
          ]}
        />
      </Section>
      <Section title={t("details.config.data", { n: keys.length })}>
        {keys.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("common.noData")}</p>
        ) : (
          <div className="flex flex-col gap-2">
            {keys.map((k) => (
              <SecretEntry
                key={`${k} ${obj.metadata?.resourceVersion}`} // masked again once the Secret has changed
                name={k}
                masked={data[k]}
                load={() => BrowseService.SecretValue({ conn_id: connId, resource: "secrets", namespace: obj.metadata?.namespace ?? "", name: obj.metadata?.name ?? "" }, k)}
                confirm={(then) => (confirmed ? then() : setAsking(() => then))}
              />
            ))}
          </div>
        )}
        <p className="mt-2 text-xs text-muted-foreground">{t("details.config.masked")}</p>
      </Section>
      {asking && (
        <ShowSecretsDialog
          onClose={() => setAsking(null)}
          onConfirm={() => {
            setConfirmed(true);
            setAsking(null);
            asking();
          }}
        />
      )}
    </>
  );
}

/** One autoscaling/v2 metric source as "resource cpu: 50% utilization". */
function metricText(m: K8sObject | undefined, current: boolean): string {
  if (!m) return "";
  const src = m.resource ?? m.containerResource ?? m.pods ?? m.object ?? m.external ?? {};
  const name = src.name ?? src.metric?.name ?? "";
  const v = current ? src.current : src.target;
  if (!v) return name;
  const value =
    v.averageUtilization !== undefined
      ? `${v.averageUtilization}%`
      : v.averageValue !== undefined
        ? t("details.hpa.average", { value: v.averageValue })
        : v.value !== undefined
          ? `${v.value}`
          : "";
  return current ? value : `${m.type?.toLowerCase() ?? ""} ${name}${src.container ? ` (${src.container})` : ""}: ${value}`;
}

export function HPADetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const target = spec.scaleTargetRef;
  const metrics: K8sObject[] = spec.metrics ?? [];
  const currents: K8sObject[] = st.currentMetrics ?? [];
  return (
    <>
      <Section title="HorizontalPodAutoscaler">
        <Rows
          rows={[
            [
              t("details.shared.target"),
              target && (
                <span>
                  <span className="text-muted-foreground">{target.kind} </span>
                  <ObjectLink
                    target={{ resource: kindResource(target.apiVersion, target.kind), kind: target.kind, namespace: obj.metadata?.namespace ?? "", name: target.name }}
                    onOpen={onOpen}
                  />
                </span>
              ),
            ],
            [
              t("details.shared.replicas"),
              t("details.hpa.replicasText", { current: st.currentReplicas ?? 0, desired: st.desiredReplicas ?? 0, min: spec.minReplicas ?? 1, max: spec.maxReplicas }),
            ],
            [t("details.hpa.lastScaled"), st.lastScaleTime && new Date(st.lastScaleTime).toLocaleString(dateLocale())],
          ]}
        />
      </Section>
      {metrics.length > 0 && (
        <Section title={t("details.hpa.metrics")}>
          <MiniTable
            head={[t("details.hpa.metric"), t("details.hpa.current")]}
            rows={metrics.map((m, i) => [metricText(m, false), metricText(currents[i], true) || t("common.unknown")])}
          />
        </Section>
      )}
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function ResourceQuotaDetails({ obj }: DetailProps) {
  const t = useT();
  const hard: Record<string, string> = obj.status?.hard ?? obj.spec?.hard ?? {};
  const used: Record<string, string> = obj.status?.used ?? {};
  return (
    <>
      <Section title={t("details.quota.title")}>
        <MiniTable head={[t("details.shared.resource"), t("details.quota.used"), t("details.quota.hard")]} rows={Object.keys(hard).map((k) => [k, used[k] ?? "0", hard[k]])} />
      </Section>
      {(obj.spec?.scopes?.length > 0 || obj.spec?.scopeSelector) && (
        <Section title={t("details.quota.scopes")}>
          <Rows
            rows={[
              [t("details.quota.scopes"), list(obj.spec.scopes)],
              [
                t("details.quota.scopeSelector"),
                list(((obj.spec.scopeSelector?.matchExpressions ?? []) as K8sObject[]).map((e) => `${e.scopeName} ${e.operator} ${list(e.values)}`)),
              ],
            ]}
          />
        </Section>
      )}
    </>
  );
}

export function LimitRangeDetails({ obj }: DetailProps) {
  const t = useT();
  const rows: ReactNode[][] = [];
  for (const l of (obj.spec?.limits ?? []) as K8sObject[]) {
    const names = new Set([
      ...Object.keys(l.min ?? {}),
      ...Object.keys(l.max ?? {}),
      ...Object.keys(l.default ?? {}),
      ...Object.keys(l.defaultRequest ?? {}),
      ...Object.keys(l.maxLimitRequestRatio ?? {}),
    ]);
    for (const r of names) {
      rows.push([l.type, r, l.min?.[r] ?? "", l.max?.[r] ?? "", l.defaultRequest?.[r] ?? "", l.default?.[r] ?? "", l.maxLimitRequestRatio?.[r] ?? ""]);
    }
  }
  return (
    <Section title={t("details.limitRange.title")}>
      <MiniTable
        head={[
          t("details.shared.type"),
          t("details.shared.resource"),
          t("details.limitRange.min"),
          t("details.limitRange.max"),
          t("details.limitRange.defaultRequest"),
          t("details.limitRange.defaultLimit"),
          t("details.limitRange.maxRatio"),
        ]}
        rows={rows}
      />
    </Section>
  );
}

export function PDBDetails({ obj }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="PodDisruptionBudget">
        <Rows
          rows={[
            [t("details.shared.selector"), <Mono>{spec.selector ? labelSelectorText(spec.selector) || t("details.shared.allPods") : t("common.none")}</Mono>],
            [t("details.pdb.minAvailable"), spec.minAvailable],
            [t("details.pdb.maxUnavailable"), spec.maxUnavailable],
            [t("details.shared.pods"), t("details.pdb.podsText", { healthy: st.currentHealthy ?? 0, expected: st.expectedPods ?? 0, needed: st.desiredHealthy ?? 0 })],
            [t("details.pdb.disruptionsAllowed"), <span className={(st.disruptionsAllowed ?? 0) > 0 ? "text-success" : "text-warning"}>{st.disruptionsAllowed ?? 0}</span>],
            [t("details.pdb.unhealthyEviction"), spec.unhealthyPodEvictionPolicy],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function PriorityClassDetails({ obj }: DetailProps) {
  const t = useT();
  return (
    <Section title="PriorityClass">
      <Rows
        rows={[
          [t("details.shared.value"), obj.value ?? 0],
          [t("details.priorityClass.globalDefault"), obj.globalDefault ? t("common.yes") : t("common.no")],
          [t("details.priorityClass.preemption"), obj.preemptionPolicy ?? "PreemptLowerPriority"],
          [t("details.shared.description"), obj.description],
        ]}
      />
    </Section>
  );
}
