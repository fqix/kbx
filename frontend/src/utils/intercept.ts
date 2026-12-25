// Sending requests to Services to this computer: how to try it, and what the ports look like.
import type { InterceptPort, InterceptView } from "@/api";

/** Kinds of an intercept (service.InterceptHeader and so on). */
export type InterceptKind = "header" | "all" | "preview";

// Ports whose protocols are not HTTP, or encrypted, by their usual numbers and names.
const NOT_HTTP_PORTS = [22, 25, 53, 443, 1433, 1521, 1883, 2181, 2379, 3306, 5432, 5672, 6379, 8443, 9042, 9092, 11211, 27017];
const NOT_HTTP_NAMES = /^(https|tls|ssl|tcp|mysql|mariadb|postgres|pgsql|redis|mongo|kafka|amqp|mqtt|ldap|ssh|smtp|dns|zk|etcd|memcache)/i;

/** Whether a port is known not to carry plain HTTP; a guess, as Services do not say. */
export function notHTTP(p: { port: number; target?: number; name?: string }): boolean {
  if (p.name) {
    if (/^(http|grpc|web|h2c)(?!s)/i.test(p.name)) return false;
    if (NOT_HTTP_NAMES.test(p.name)) return true;
  }
  return NOT_HTTP_PORTS.includes(p.port) || (!!p.target && NOT_HTTP_PORTS.includes(p.target));
}

const quote = (s: string) => (/^[\w@%+=:,./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`);

/** A command that shows that an intercept works, for a pod of the cluster or a computer in its network. */
export function tryCommand(v: { namespace: string; service: string; kind: string; header?: string; value?: string; ports?: InterceptPort[] | null }): string {
  const p = v.ports?.[0];
  if (!p) return "";
  const host = `${v.service}.${v.namespace}.svc`;
  if (p.udp) return `echo test | nc -u -w 2 ${host} ${p.port}`;
  if (v.kind === "header") return `curl -H ${quote(`${v.header}: ${v.value}`)} http://${host}:${p.port}/`;
  return notHTTP(p) ? `nc -vz -w 5 ${host} ${p.port}` : `curl http://${host}:${p.port}/`;
}

/** The ports as in 8080, 53/UDP. */
export function portList(ports: { port: number; udp?: boolean }[]): string {
  return ports.map((p) => `${p.port}${p.udp ? "/UDP" : ""}`).join(", ");
}

/** Which of this Theseus's intercepts has a Service. */
export function interceptOf(list: InterceptView[], connID: string, namespace: string, service: string): InterceptView | undefined {
  return list.find((v) => v.conn_id === connID && v.namespace === namespace && v.service === service && v.state !== "ended");
}
