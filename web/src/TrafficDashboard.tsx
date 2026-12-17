import { colors } from "./theme";
import { useEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Activity, BarChart3, ListFilter, Network, Server } from "lucide-react";
import Badge from "./Badge";
import "./traffic-dashboard.css";

const sources = [
  { key: "cache", label: "Cache", color: colors.success },
  { key: "local", label: "Local", color: "var(--blue)" },
  { key: "forwarded", label: "Forwarded", color: "var(--purple)" },
  { key: "blocked", label: "Blocked", color: colors.danger },
  { key: "other", label: "Other", color: "var(--subtle)" },
] as const;

const rankings = [
  { key: "clients", label: "Clients", filter: "client" },
  { key: "subnets", label: "Subnets", filter: "client" },
  { key: "domains", label: "Domains", filter: "domain" },
  { key: "blocked_domains", label: "Blocked domains", filter: "domain", source: "blocked" },
  { key: "blocked_clients", label: "Blocked clients", filter: "client", source: "blocked" },
  { key: "failed_domains", label: "Failed domains", filter: "domain", outcome: "errors" },
] as const;

type Source = (typeof sources)[number]["key"];
type Rank = (typeof rankings)[number];
type Point = Record<Source, number> & { at: number; total: number; errors: number };
type Count = { name: string; count: number };
type Forwarder = {
  address: string;
  network: string;
  attempts: number;
  errors: number;
  nxdomains: number;
  timeouts: number;
  p50_ms: number | null;
  p95_ms: number | null;
};
type Traffic = {
  started_at: string;
  interval_sec: number;
  retention_sec: number;
  series: Point[];
  previous: Point[];
  total: number;
  previous_total: number;
  peak: number;
  queries_per_second: number;
  blocked: number;
  errors: number;
  cache_hits: number;
  cache_misses: number;
  active_clients: number;
  p50_ms: number | null;
  p95_ms: number | null;
  outcomes: Count[];
  rankings: Record<Rank["key"], Count[]>;
  rankings_limited: boolean;
  forwarders: Forwarder[];
};
type Query = {
  id: number;
  time: string;
  client: string;
  subnet: string;
  domain: string;
  type: string;
  source: Source;
  outcome: string;
  reply_code: string;
  duration_ms: number;
};
type Filters = { domain: string; client: string; type: string; source: string; outcome: string; at?: number };
const emptyFilters: Filters = { domain: "", client: "", type: "", source: "", outcome: "" };

function usePoll<T>(url: string, interval: number, debounce = 0) {
  const [result, setResult] = useState<{ data?: T; error?: boolean }>();

  useEffect(() => {
    const controller = new AbortController();
    let timeout: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const response = await fetch(url, { credentials: "same-origin", signal: controller.signal });
        if (!response.ok) throw new Error("Request failed");
        const data = (await response.json()) as T;
        if (!controller.signal.aborted) setResult({ data });
      } catch {
        if (!controller.signal.aborted) {
          setResult((old) => ({ ...old, error: true }));
        }
      } finally {
        if (!controller.signal.aborted) timeout = setTimeout(poll, interval);
      }
    }
    timeout = setTimeout(poll, debounce);
    return () => {
      controller.abort();
      clearTimeout(timeout);
    };
  }, [url, interval, debounce]);

  return result;
}

const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const shortTime = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const fullTime = new Intl.DateTimeFormat(undefined, { dateStyle: "short", timeStyle: "medium" });
const ratio = (value: number, total: number) => total ? number.format(100 * value / total) + "%" : "—";
const latency = (value: number | null) => value === null ? "—" : number.format(value) + " ms";

function Panel({ title, icon, tools, children, className }: { title: string; icon: ReactNode; tools?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={className ? `traffic-panel ${className}` : "traffic-panel"}>
      <header className="traffic-panel-header">
        <h2>{icon}{title}</h2>
        {tools}
      </header>
      {children}
    </section>
  );
}

export default function TrafficDashboard() {
  const traffic = usePoll<Traffic>("/api/traffic", 10_000);
  const [filters, setFilters] = useState<Filters>(emptyFilters);
  const [rank, setRank] = useState<Rank["key"]>("clients");
  const [compare, setCompare] = useState(true);
  const recentRef = useRef<HTMLDivElement>(null);

  if (!traffic?.data) {
    return <p className="traffic-note" role="status">{traffic?.error ? "Unable to load traffic. Retrying…" : "Loading traffic…"}</p>;
  }

  const data = traffic.data;
  const started = Date.parse(data.started_at);
  const previousAvailable = data.previous.some((point) => point.at * 1000 + data.interval_sec * 1000 > started);
  const previousComplete = data.previous[0]?.at * 1000 >= started;
  const selectedRank = rankings.find((option) => option.key === rank) ?? rankings[0];
  const canInspect = data.retention_sec > 0;
  const inspectAfter = Date.now() - data.retention_sec * 1000;

  function inspect(next: Partial<Filters>) {
    setFilters({ ...emptyFilters, ...next });
    recentRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }

  return (
    <div className="traffic-dashboard">
      {traffic.error && <p className="traffic-note" role="status">Traffic refresh failed. Showing the last snapshot.</p>}
      <div className="traffic-primary">
        <Panel className="traffic-overview" title="DNS traffic" icon={<BarChart3 size={15} />} tools={
          <label className="traffic-compare" title={previousAvailable
            ? `${number.format(data.previous_total)} queries${previousComplete ? "" : " (partial coverage)"}`
            : undefined}>
            <input type="checkbox" checked={compare} disabled={!previousAvailable} onChange={(event) => setCompare(event.target.checked)} />
            Previous 24 hours
          </label>
        }>
          <div className="traffic-summary">
            <Metric label="Queries · 24h" value={number.format(data.total)} />
            <Metric label="Avg. queries/s" value={number.format(data.queries_per_second)} />
            <Metric label="Peak · 10 min" value={number.format(data.peak)} />
            <Metric label="Active clients" value={number.format(data.active_clients) + (data.rankings_limited ? "+" : "")} />
            <Metric label="Blocked" value={ratio(data.blocked, data.total)} />
            <Metric label="Errors" value={ratio(data.errors, data.total)} onClick={canInspect ? () => inspect({ outcome: "errors" }) : undefined} />
            <Metric label="Cache hit rate" value={ratio(data.cache_hits, data.cache_hits + data.cache_misses)} />
            <Metric label="Median / p95 latency" value={latency(data.p50_ms) + " / " + latency(data.p95_ms)} />
          </div>
          <TrafficChart data={data} compare={compare && previousAvailable} inspectAfter={canInspect ? inspectAfter : Infinity}
            active={filters.at} onSelect={(at) => inspect({ at })} />
        </Panel>

        <div className="traffic-columns">
          <Panel title="Top traffic" icon={<Activity size={15} />} tools={
            <select aria-label="Rank traffic by" value={rank} onChange={(event) => setRank(event.target.value as Rank["key"])}>
              {rankings.map((item) => <option key={item.key} value={item.key}>{item.label}</option>)}
            </select>
          }>
            <RankList items={data.rankings[rank]} onSelect={canInspect ? (name) => inspect({
              [selectedRank.filter]: name,
              ...("source" in selectedRank ? { source: selectedRank.source } : {}),
              ...("outcome" in selectedRank ? { outcome: selectedRank.outcome } : {}),
            }) : undefined} />
            {data.rankings_limited && <p className="traffic-note">Ranking counts are partial in high-cardinality intervals.</p>}
            {rank === "subnets" && <p className="traffic-note">IPv4 /24 and IPv6 /64.</p>}
          </Panel>

          <Panel title="Resolution outcomes" icon={<Network size={15} />}>
            <RankList items={data.outcomes} onSelect={canInspect ? (outcome) => inspect({ outcome }) : undefined} />
            {data.outcomes.length > 0 && <p className="traffic-note">NXDOMAIN counts as a negative answer. Connection errors and timeouts count as failures.</p>}
          </Panel>
        </div>
      </div>

      <Panel title="Forwarders" icon={<Server size={15} />}>
        {data.forwarders.length ? (
          <TrafficTable headers={["Forwarder", "Attempts", "Errors", "Timeouts", "NXDOMAIN", "Median", "p95"]}>
            {data.forwarders.map((item) => (
              <tr key={item.address + "|" + item.network}>
                <td><span className="traffic-mono">{item.address}</span>{" "}<Badge>{item.network.toUpperCase()}</Badge></td>
                <td>{number.format(item.attempts)}</td>
                <td>{number.format(item.errors)} · {ratio(item.errors, item.attempts)}</td>
                <td>{number.format(item.timeouts)}</td>
                <td>{number.format(item.nxdomains)}</td>
                <td>{latency(item.p50_ms)}</td>
                <td>{latency(item.p95_ms)}</td>
              </tr>
            ))}
          </TrafficTable>
        ) : <p className="traffic-note">No forwarder attempts in this period.</p>}
      </Panel>

      <div ref={recentRef}>
        <Panel title="Recent queries" icon={<ListFilter size={15} />}>
          {canInspect ? <RecentQueries filters={filters} setFilters={setFilters} outcomes={data.outcomes} />
            : <p className="traffic-note">Recent query collection is disabled.</p>}
        </Panel>
      </div>
    </div>
  );
}

function Metric({ label, value, onClick }: { label: string; value: string; onClick?: () => void }) {
  const content = <><span>{label}</span><strong>{value}</strong></>;
  return onClick
    ? <button className="traffic-metric" type="button" onClick={onClick}>{content}</button>
    : <div className="traffic-metric">{content}</div>;
}

function TrafficChart({ data, compare, inspectAfter, active, onSelect }: {
  data: Traffic; compare: boolean; inspectAfter: number; active?: number; onSelect: (at: number) => void;
}) {
  const maxQueries = Math.max(1, data.peak, ...(compare ? data.previous.map((point) => point.total) : []));
  const order = Math.pow(10, Math.floor(Math.log10(maxQueries)));
  const scale = Math.ceil(maxQueries / order) * order;
  const axisLabels = [1, 0.75, 0.5, 0.25, 0];

  return (
    <>
      <div className="traffic-legend">
        {sources.map((source) => <span key={source.key}><i style={{ background: source.color }} />{source.label}</span>)}
        {compare && <span><i className="traffic-previous-key" />Previous period</span>}
      </div>
      <div className="traffic-chart" aria-label="DNS queries per 10-minute interval">
        <div className="traffic-axis">{axisLabels.map((fraction) => <span key={fraction}>{number.format(fraction * scale)}</span>)}</div>
        <div className="traffic-chart-body">
          <div className="traffic-grid" aria-hidden="true">{axisLabels.map((fraction) => <i key={fraction} />)}</div>
          <div className="traffic-bars">
            {data.series.map((point, index) => {
              const previous = data.previous[index]?.total ?? 0;
              const time = new Date(point.at * 1000);
              const detail = `${fullTime.format(time)} · ${point.total} queries · ${point.errors} errors`
                + sources.map((source) => ` · ${source.label}: ${point[source.key]}`).join("")
                + (compare ? ` · Previous: ${previous}` : "");
              const marks = <>
                {sources.map((source) => <span key={source.key} style={{
                  height: `${100 * point[source.key] / scale}%`, background: source.color,
                }} />)}
                {compare && previous > 0 && <i className="traffic-previous-mark" style={{ bottom: `${100 * previous / scale}%` }} />}
              </>;
              return point.total > 0 && (point.at + data.interval_sec) * 1000 > inspectAfter
                ? <button key={point.at} type="button" title={detail} aria-label={detail} aria-pressed={point.at === active}
                    onClick={() => onSelect(point.at)}>{marks}</button>
                : <div key={point.at} title={detail}>{marks}</div>;
            })}
          </div>
          <div className="traffic-times">
            {data.series.filter((_, index) => index % 36 === 0 || index === data.series.length - 1)
              .map((point) => <span key={point.at}>{shortTime.format(new Date(point.at * 1000))}</span>)}
          </div>
        </div>
      </div>
    </>
  );
}

function RankList({ items, onSelect }: { items: Count[]; onSelect?: (name: string) => void }) {
  if (!items.length) return <p className="traffic-note">No data in this period.</p>;
  return (
    <ul className="traffic-ranks">
      {items.map((item) => {
        const content = <>
          <span title={item.name}>{item.name}</span>
          <strong>{number.format(item.count)}</strong>
        </>;
        const style = { "--rank-fill": `${100 * item.count / items[0].count}%` } as CSSProperties;
        return (
          <li key={item.name} style={style}>
            {onSelect ? <button type="button" onClick={() => onSelect(item.name)}>{content}</button> : <div>{content}</div>}
          </li>
        );
      })}
    </ul>
  );
}

function TrafficTable({ headers, children }: { headers: string[]; children: ReactNode }) {
  return (
    <div className="traffic-table-wrap">
      <table className="traffic-table">
        <thead><tr>{headers.map((header) => <th scope="col" key={header}>{header}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

function RecentQueries({ filters, setFilters, outcomes }: {
  filters: Filters; setFilters: (next: Filters) => void; outcomes: Count[];
}) {
  const params = new URLSearchParams();
  if (filters.at) params.set("at", String(filters.at));
  for (const key of ["domain", "client", "type", "source", "outcome"] as const) {
    const value = filters[key].trim();
    if (value) params.set(key, value);
  }
  const queries = usePoll<Query[]>(`/api/traffic/queries?${params}`, 5_000, 250);
  const rows = queries?.data ?? [];
  const outcomeOptions = [...new Set([filters.outcome, ...outcomes.map((item) => item.name)])]
    .filter((name) => name && name !== "errors");
  const domainMatches = (domain: string) => setFilters({ ...emptyFilters, domain });
  const clientMatches = (client: string) => setFilters({ ...emptyFilters, client });
  return (
    <>
      <div className="traffic-filters">
        <input aria-label="Filter by domain" placeholder="Domain" value={filters.domain} onChange={(event) => setFilters({ ...filters, domain: event.target.value })} />
        <input aria-label="Filter by IP or subnet" placeholder="IP or subnet" value={filters.client} onChange={(event) => setFilters({ ...filters, client: event.target.value })} />
        <input aria-label="Filter by record type" placeholder="Type (A, AAAA…)" value={filters.type} onChange={(event) => setFilters({ ...filters, type: event.target.value })} />
        <select aria-label="Filter by source" value={filters.source} onChange={(event) => setFilters({ ...filters, source: event.target.value })}>
          <option value="">All sources</option>
          {sources.map((source) => <option key={source.key} value={source.key}>{source.label}</option>)}
        </select>
        <select aria-label="Filter by outcome" value={filters.outcome} onChange={(event) => setFilters({ ...filters, outcome: event.target.value })}>
          <option value="">All outcomes</option>
          <option value="errors">Errors only</option>
          {outcomeOptions.map((outcome) => <option key={outcome}>{outcome}</option>)}
        </select>
        <button type="button" disabled={!params.size} onClick={() => setFilters(emptyFilters)}>Clear filters</button>
      </div>
      {filters.at && <p className="traffic-note">Selected interval: {fullTime.format(new Date(filters.at * 1000))}</p>}
      {queries?.error && <p className="traffic-note" role="status">Unable to refresh queries. Retrying…</p>}
      {!queries ? <p className="traffic-note" role="status">Loading queries…</p> : rows.length ? (
        <TrafficTable headers={["Time", "Client", "Domain", "Type", "Source", "Outcome", "DNS reply", "Latency"]}>
          {rows.map((entry) => {
            const source = sources.find((item) => item.key === entry.source);
            return (
              <tr key={entry.id}>
                <td>{fullTime.format(new Date(entry.time))}</td>
                <td>{entry.client ? <button type="button" className="traffic-link" title={entry.subnet} onClick={() => clientMatches(entry.client)}>{entry.client}</button> : "—"}</td>
                <td>{entry.domain ? <button type="button" className="traffic-link" title={entry.domain} onClick={() => domainMatches(entry.domain)}>{entry.domain}</button> : "—"}</td>
                <td>{entry.type || "—"}</td>
                <td><Badge color={source?.color}>{source?.label ?? entry.source}</Badge></td>
                <td>{entry.outcome}</td>
                <td>{entry.reply_code || "—"}</td>
                <td>{latency(entry.duration_ms)}</td>
              </tr>
            );
          })}
        </TrafficTable>
      ) : !queries.error && <p className="traffic-note">No matching recent queries.</p>}
    </>
  );
}
