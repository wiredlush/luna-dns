import { badge, esc, icon, request } from "./core.js";

const sources = [
  ["cache", "Cache", "var(--success)"],
  ["local", "Local", "var(--blue)"],
  ["forwarded", "Forwarded", "var(--purple)"],
  ["coalesced", "Coalesced", "var(--warning)"],
  ["blocked", "Blocked", "var(--danger)"],
  ["other", "Other", "var(--subtle)"],
];

const cards = [
  ["total_queries", "Total Queries", "Activity", "var(--brand)"],
  ["custom_queries", "Local Answers", "FileText", "#3b82f6"],
  ["blocked_queries", "Blocked", "ShieldBan", "#dc2626"],
  ["unique_clients", "Clients", "Users", "#8b5cf6"],
  ["unique_domains", "Domains", "Globe", "#0891b2"],
];

const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const shortTime = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const fullTime = new Intl.DateTimeFormat(undefined, { dateStyle: "short", timeStyle: "medium" });
const ratio = (value, total) => total ? number.format(100 * value / total) + "%" : "—";
const latency = (value) => value === null ? "—" : number.format(value) + " ms";

function formatUptime(sec) {
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60) % 60;
  const h = Math.floor(sec / 3600) % 24;
  const d = Math.floor(sec / 86400);
  if (d > 0) return `${d}d ${h}h ${m}m`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

function formatNumber(n) {
  if (n >= 1_000_000_000) return (n / 1_000_000_000).toFixed(2) + "B";
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(2) + "M";
  if (n >= 10_000) return (n / 1_000).toFixed(1) + "K";
  return n.toLocaleString();
}

function poll(signal, interval, render) {
  let timer, controller;
  function cancel() {
    clearTimeout(timer);
    controller?.abort();
  }
  signal.addEventListener("abort", cancel, { once: true });
  return (url, delay = 0) => {
    cancel();
    if (!url || signal.aborted) return;
    controller = new AbortController();
    const current = controller.signal;
    async function tick() {
      let data;
      try {
        data = await request(url, { signal: current });
      } catch {
      }
      if (!current.aborted) {
        render(data);
        timer = setTimeout(tick, interval);
      }
    }
    timer = setTimeout(tick, delay);
  };
}

export function mount(root, signal) {
  const $ = (selector) => root.querySelector(selector);
  $(".dashboard-cards").innerHTML = cards.map(([key, label, name, color]) => `
    <div class="dashboard-card">
      <div class="dashboard-icon" style="background:${color}">${icon(name, 18)}</div>
      <div><div class="dashboard-card-label">${label}</div><div class="dashboard-card-value" data-stat="${key}"></div></div>
    </div>`).join("");

  const stat = (name, value) => {
    const node = $(`[data-stat="${name}"]`);
    if (node.textContent !== value) node.textContent = value;
  };
  poll(signal, 2000, (data) => {
    if ($(".dashboard").hidden) {
      if (!data) {
        $(".dashboard-loading").textContent = "Unable to load resolver status. Retrying…";
        return;
      }
      $(".dashboard").hidden = false;
      $(".dashboard-loading").remove();
      mountTraffic($, signal);
    }
    const online = data?.dns?.running;
    const health = $(".dns-health");
    health.className = "dns-health " + (!data ? "" : online ? "online" : "offline");
    health.textContent = !data ? "Status unavailable" : online ? "DNS Online" : "DNS Offline";
    $(".dns-address").hidden = !online || !data.dns.address;
    for (const key of ["uptime", "cache", "hits"]) {
      $(`[data-stat="${key}"]`).parentElement.hidden = !online;
    }
    const error = $(".dashboard-error");
    error.hidden = !data?.dns?.last_error;
    if (!data) return;
    const { dns, stats, system } = data;
    if (dns.last_error) error.textContent = "DNS start failed. " + dns.last_error;
    if (online) {
      $(".dns-address span").textContent = dns.address + " · " + (dns.network || "").toUpperCase();
      stat("uptime", formatUptime(dns.uptime_sec ?? 0));
      stat("cache", formatNumber(dns.cache_size ?? 0));
      stat("hits", (stats?.cache_hit_rate ?? 0) + "%");
    }
    for (const key of ["cpu", "ram", "disk"]) stat(key, (system?.[key] ?? 0) + "%");
    for (const [key] of cards) {
      const value = stats?.[key] ?? 0;
      const limited = key.startsWith("unique_") && value === stats?.distinct_limit;
      stat(key, formatNumber(value) + (limited ? "+" : ""));
    }
  })("/api/status");
}

function mountTraffic($, signal) {
  let data;
  const compare = $(".traffic-compare input");
  const rank = $(".traffic-top select");
  const recent = recentQueries($, signal);
  const inspect = (filters) => {
    recent.select(filters);
    $(".traffic-recent").scrollIntoView({ block: "nearest", behavior: "smooth" });
  };
  const refreshChart = () => chart($, data, compare.checked && !compare.disabled, recent.selected());
  compare.onchange = refreshChart;
  $(".traffic-bars").onclick = (event) => {
    const button = event.target.closest("button");
    if (button) inspect({ at: Number(button.dataset.at) });
  };
  $(".traffic-summary").onclick = (event) => {
    if (event.target.closest("button")) inspect({ outcome: "errors" });
  };
  function refreshRank() {
    const key = rank.value;
    $(".traffic-subnets").hidden = key !== "subnets";
    ranks($(".traffic-top"), data.rankings[key], data.retention_sec > 0, (name) => {
      const filter = { [key.endsWith("domains") ? "domain" : "client"]: name };
      if (key.startsWith("blocked_")) filter.source = "blocked";
      if (key === "failed_domains") filter.outcome = "errors";
      inspect(filter);
    });
  }
  rank.onchange = refreshRank;
  poll(signal, 10000, (next) => {
    if (!next) {
      if (!data) $(".traffic-loading").textContent = "Unable to load traffic. Retrying…";
      else $(".traffic-stale").hidden = false;
      return;
    }
    data = next;
    $(".traffic-loading").hidden = true;
    $(".traffic-stale").hidden = true;
    $(".traffic-dashboard").hidden = false;
    const started = Date.parse(data.started_at);
    compare.disabled = !data.previous.some((p) => (p.at + data.interval_sec) * 1000 > started);
    const complete = data.previous[0]?.at * 1000 >= started;
    compare.parentElement.title = compare.disabled ? "" :
      number.format(data.previous_total) + " queries" + (complete ? "" : " (partial coverage)");
    const enabled = data.retention_sec > 0;
    summary($, data, enabled);
    refreshChart();
    refreshRank();
    $(".traffic-limited").hidden = !data.rankings_limited;
    $(".traffic-negative").hidden = !data.outcomes.length;
    ranks($(".traffic-outcomes"), data.outcomes, enabled, (outcome) => inspect({ outcome }));
    forwarders($, data.forwarders);
    recent.update(enabled, data.outcomes);
  })("/api/traffic");
}

function summary($, d, enabled) {
  const metrics = [
    ["Queries · 24h", number.format(d.total)],
    ["Avg. queries/s", number.format(d.queries_per_second)],
    ["Peak · 10 min", number.format(d.peak)],
    ["Active clients", number.format(d.active_clients) + (d.rankings_limited ? "+" : "")],
    ["Blocked", ratio(d.blocked, d.total)],
    ["Errors", ratio(d.errors, d.total)],
    ["Cache hit rate", ratio(d.cache_hits, d.cache_hits + d.cache_misses)],
    ["Median / p95 latency", latency(d.p50_ms) + " / " + latency(d.p95_ms)],
  ];
  $(".traffic-summary").innerHTML = metrics.map(([label, value]) => {
    const tag = enabled && label === "Errors" ? "button" : "div";
    return `<${tag} class="traffic-metric"><span>${label}</span><strong>${value}</strong></${tag}>`;
  }).join("");
}

function chart($, data, compare, selected) {
  const peak = Math.max(1, data.peak, ...(compare ? data.previous.map((p) => p.total) : []));
  const order = 10 ** Math.floor(Math.log10(peak));
  const scale = Math.ceil(peak / order) * order;
  const inspectAfter = data.retention_sec > 0 ? Date.now() - data.retention_sec * 1000 : Infinity;

  $(".traffic-legend").innerHTML = sources.map(([, label, color]) =>
    `<span><i style="background:${color}"></i>${label}</span>`
  ).join("") + (compare ? '<span><i class="traffic-previous-key"></i>Previous period</span>' : "");
  $(".traffic-axis").innerHTML = [1, .75, .5, .25, 0].map((n) =>
    `<span>${number.format(n * scale)}</span>`
  ).join("");
  $(".traffic-times").innerHTML = data.series.filter((_, i) => i % 36 === 0 || i === data.series.length - 1)
    .map((p) => `<span>${shortTime.format(p.at * 1000)}</span>`).join("");

  const bars = $(".traffic-bars");
  const existing = new Map([...bars.children].map((node) => [node.dataset.at, node]));
  let cursor = bars.firstElementChild;
  for (const [i, point] of data.series.entries()) {
    const key = String(point.at);
    const previous = data.previous[i]?.total ?? 0;
    const clickable = point.total > 0 && (point.at + data.interval_sec) * 1000 > inspectAfter;
    const tag = clickable ? "button" : "div";
    let bar = existing.get(key);
    if (bar?.localName !== tag) {
      bar = document.createElement(tag);
      bar.dataset.at = key;
      for (const [, , color] of sources) {
        const part = document.createElement("span");
        part.style.background = color;
        bar.append(part);
      }
    } else {
      existing.delete(key);
    }
    if (bar !== cursor) bars.insertBefore(bar, cursor);
    cursor = bar.nextElementSibling;
    bar.title = `${fullTime.format(point.at * 1000)} · ${point.total} queries · ${point.errors} errors`
      + sources.map(([source, label]) => ` · ${label}: ${point[source]}`).join("")
      + (compare ? ` · Previous: ${previous}` : "");
    if (clickable) {
      bar.setAttribute("aria-label", bar.title);
      bar.setAttribute("aria-pressed", String(selected === point.at));
    }
    sources.forEach(([source], j) => {
      bar.children[j].style.height = (100 * point[source] / scale) + "%";
    });
    let mark = bar.children[sources.length];
    if (compare && previous > 0) {
      if (!mark) {
        mark = document.createElement("i");
        mark.className = "traffic-previous-mark";
        bar.append(mark);
      }
      mark.style.bottom = (100 * previous / scale) + "%";
    } else mark?.remove();
  }
  for (const old of existing.values()) old.remove();
}

function ranks(panel, items = [], enabled, select) {
  const list = panel.querySelector("ul");
  list.hidden = !items.length;
  list.nextElementSibling.hidden = !!items.length;
  const tag = enabled ? "button" : "div";
  list.innerHTML = items.map(({ name, count }, index) => `
    <li style="--rank-fill:${100 * count / items[0].count}%">
      <${tag} data-index="${index}"><span title="${esc(name)}">${esc(name)}</span><strong>${number.format(count)}</strong></${tag}>
    </li>`).join("");
  list.onclick = (event) => {
    const button = event.target.closest("button");
    if (button) select(items[button.dataset.index].name);
  };
}

function forwarders($, items) {
  const wrap = $(".traffic-forwarders .traffic-table-wrap");
  wrap.hidden = !items.length;
  wrap.nextElementSibling.hidden = !!items.length;
  wrap.querySelector("tbody").innerHTML = items.map((item) => `
    <tr>
      <td><span class="traffic-mono">${esc(item.address)}</span> ${badge(item.network.toUpperCase())}</td>
      <td>${number.format(item.attempts)}</td>
      <td>${number.format(item.errors)} · ${ratio(item.errors, item.attempts)}</td>
      <td>${number.format(item.timeouts)}</td>
      <td>${number.format(item.nxdomains)}</td>
      <td>${latency(item.p50_ms)}</td>
      <td>${latency(item.p95_ms)}</td>
    </tr>`).join("");
}

function queryRow(row) {
  const source = sources.find(([key]) => key === row.source);
  const link = (field, title) => row[field]
    ? `<button type="button" class="traffic-link" data-field="${field}" title="${esc(title || "")}">${esc(row[field])}</button>`
    : "—";
  return `<tr>
    <td>${fullTime.format(new Date(row.time))}</td>
    <td>${link("client", row.subnet)}</td>
    <td>${link("domain", row.domain)}</td>
    <td>${esc(row.type || "—")}</td>
    <td>${badge(source?.[1] ?? row.source, source?.[2])}</td>
    <td>${esc(row.outcome)}</td>
    <td>${esc(row.reply_code || "—")}</td>
    <td>${latency(row.duration_ms)}</td>
  </tr>`;
}

function recentQueries($, signal) {
  const filters = $(".traffic-filters");
  const fields = [...filters.querySelectorAll("[name]")];
  const outcome = filters.querySelector('[name="outcome"]');
  const source = filters.querySelector('[name="source"]');
  for (const [key, label] of sources) source.add(new Option(label, key));
  const clear = filters.querySelector("button");
  const body = $(".traffic-recent tbody");
  let enabled = false, at, outcomes = [], lastHTML;
  const load = poll(signal, 5000, (rows) => {
    $(".traffic-retry").hidden = !!rows;
    if (rows) {
      const html = rows.map(queryRow).join("");
      if (html !== lastHTML) {
        body.innerHTML = html;
        lastHTML = html;
      }
    }
    $(".traffic-recent .traffic-table-wrap").hidden = !body.children.length;
    $(".traffic-empty").hidden = !rows || !!rows.length;
  });

  function refresh() {
    const params = new URLSearchParams();
    if (at) params.set("at", at);
    for (const field of fields) {
      const value = field.value.trim();
      if (value) params.set(field.name, value);
    }
    clear.disabled = !params.size;
    load("/api/traffic/queries?" + params, 250);
  }

  function options(selected) {
    const names = new Set([selected, ...outcomes.map((item) => item.name)]);
    while (outcome.length > 2) outcome.remove(2);
    for (const name of names) {
      if (name && name !== "errors") outcome.add(new Option(name, name));
    }
    outcome.value = selected;
  }

  function select(next) {
    at = next.at;
    options(next.outcome || "");
    for (const field of fields) field.value = next[field.name] || "";
    const interval = $(".traffic-interval");
    interval.hidden = !at;
    if (at) interval.textContent = "Selected interval: " + fullTime.format(at * 1000);
    for (const bar of $(".traffic-bars").querySelectorAll("button")) {
      bar.setAttribute("aria-pressed", String(Number(bar.dataset.at) === at));
    }
    refresh();
  }

  filters.oninput = refresh;
  clear.onclick = () => select({});
  body.onclick = (event) => {
    const link = event.target.closest(".traffic-link");
    if (link) select({ [link.dataset.field]: link.textContent });
  };
  return {
    select,
    selected: () => at,
    update(active, items) {
      outcomes = items;
      options(outcome.value);
      $(".traffic-disabled").hidden = active;
      $(".traffic-inspector").hidden = !active;
      if (enabled !== active) {
        enabled = active;
        if (active) refresh();
        else load(null);
      }
    },
  };
}
