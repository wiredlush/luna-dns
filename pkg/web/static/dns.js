import { badge, clone, icon, message, request, retry, showModal, toast } from "./core.js";

export function mount(root, signal) {
  function resource(name, render) {
    const url = "/api/dns/" + name;
    const error = root.querySelector('[data-error="' + name + '"]');
    let pending;
    async function reload() {
      pending?.abort();
      pending = new AbortController();
      const read = AbortSignal.any([signal, pending.signal]);
      try {
        const data = await request(url, { signal: read });
        if (read.aborted) return;
        render(data);
        retry(error, "", reload);
      } catch (err) {
        if (!read.aborted) retry(error, message(err), reload);
      }
    }
    reload();
    return reload;
  }

  mountConfig(root.querySelector("[data-config]"), signal, resource);
  for (const card of root.querySelectorAll("[data-list]")) {
    mountList(card, signal, resource);
  }
}

function post(data, signal) {
  return {
    signal,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(data),
  };
}

function fields(form) {
  const values = Object.fromEntries(new FormData(form));
  for (const input of form.querySelectorAll('input[type="number"]')) {
    values[input.name] = Number(input.value);
  }
  return values;
}

function describe(active) {
  if (!active) return "";
  return `Active: ${active.addr}:${active.port} (${active.network.toUpperCase()}), ` +
    `TTL ${active.cache_ttl}s, capacity ${active.cache_capacity}, ` +
    `timeouts ${active.attempt_timeout_ms}/${active.query_timeout_ms} ms, ` +
    `prefetch ${active.disable_prefetch ? "off" : "on"}, ` +
    `stale grace ${active.serve_stale_seconds ?? 0}s, logging ${active.query_log ? "on" : "off"}.`;
}

function mountConfig(card, signal, resource) {
  const form = card.querySelector("form");
  const controls = form.elements;
  const state = card.querySelector(".dns-state");
  const action = state.querySelector("button");
  const notice = card.querySelector(".dns-restart");
  const restart = notice.querySelector("button");
  const save = form.querySelector("button");
  let running = false;
  let busy = false;

  function validate() {
    controls.attempt_timeout_ms.max = controls.query_timeout_ms.value;
    controls.query_timeout_ms.min = controls.attempt_timeout_ms.value;
    save.disabled = busy || !form.checkValidity();
  }

  function buttons() {
    validate();
    restart.disabled = action.disabled = busy;
    state.classList.toggle("running", running);
    const glyph = busy ? "Loader2" : running ? "Square" : "Play";
    const label = running ? (busy ? "Stopping..." : "Stop") : (busy ? "Starting..." : "Start");
    action.innerHTML = icon(glyph, 12) + " " + label;
  }

  const reload = resource("config", (config) => {
    if (card.hidden) {
      for (const input of form.querySelectorAll("input, select")) {
        if (input.type !== "checkbox") input.value = config[input.name] ?? input.defaultValue;
      }
      controls.prefetch.checked = !config.disable_prefetch;
      controls.query_log.checked = !!config.query_log;
      card.hidden = false;
    }
    running = config.running;
    notice.hidden = !config.needs_restart;
    notice.querySelector("[data-active]").textContent = describe(config.active);
    buttons();
  });

  async function update(path, success, data) {
    if (busy) return;
    busy = true;
    buttons();
    try {
      await request("/api/dns/" + path, post(data, signal));
      if (!signal.aborted) toast.success(success);
    } catch (err) {
      if (!signal.aborted) toast.error(message(err));
    } finally {
      if (!signal.aborted) {
        busy = false;
        buttons();
        reload();
      }
    }
  }

  action.onclick = () => running
    ? update("stop", "DNS server stopped")
    : update("start", "DNS server started");
  restart.onclick = () => update("restart", "DNS server restarted");
  form.oninput = validate;
  form.onsubmit = (event) => {
    event.preventDefault();
    const data = fields(form);
    delete data.prefetch;
    data.disable_prefetch = !controls.prefetch.checked;
    data.query_log = controls.query_log.checked;
    update("config", "Configuration saved", data);
  };
}

function mountList(card, signal, resource) {
  const name = card.dataset.list;
  const forwarders = name === "forwarders";
  const label = forwarders ? "Forwarder" : "Record";
  const url = "/api/dns/" + name;
  const body = card.querySelector("tbody");
  const dialog = clone("dns-" + name).querySelector("dialog");
  const form = dialog.querySelector("form");
  const submit = form.querySelector("button");
  const open = card.querySelector(".dns-actions button");
  let busy = false;

  function render(rows) {
    body.replaceChildren();
    if (!rows.length) {
      const row = body.insertRow();
      row.className = "dns-empty";
      const cell = row.insertCell();
      cell.colSpan = forwarders ? 4 : 3;
      cell.textContent = "No " + name + " configured";
    }
    for (const item of rows) {
      const row = body.insertRow();
      for (const value of forwarders ? [item.addr, item.port] : [item.host, item.ip]) {
        row.insertCell().innerHTML = badge(value, "", true);
      }
      if (forwarders) {
        const color = item.network === "tcp" ? "var(--blue)" : "var(--purple)";
        row.insertCell().innerHTML = badge(item.network.toUpperCase(), color);
      }
      const remove = document.createElement("button");
      remove.className = "dns-remove";
      remove.setAttribute("aria-label", "Remove " + label.toLowerCase());
      remove.innerHTML = icon("Trash2", 14);
      remove.onclick = () => change(item.id);
      row.insertCell().append(remove);
    }
  }
  render([]);
  const reload = resource(name, render);

  function validate() {
    submit.disabled = busy || !form.checkValidity();
  }

  async function change(id) {
    if (busy) return;
    busy = true;
    validate();
    const adding = id === undefined;
    try {
      if (adding) {
        await request(url, post(fields(form), signal));
      } else {
        await request(url + "/" + encodeURIComponent(id), { method: "DELETE", signal });
      }
      if (signal.aborted) return;
      if (adding) {
        dialog.close();
        form.reset();
      }
      toast.success(label + (adding ? " added" : " removed"));
      reload();
    } catch (err) {
      if (!signal.aborted) toast.error(message(err));
    } finally {
      busy = false;
      validate();
    }
  }

  form.oninput = validate;
  form.onsubmit = (event) => {
    event.preventDefault();
    change();
  };
  dialog.onclose = () => dialog.remove();
  open.onclick = () => {
    card.append(dialog);
    showModal(dialog, signal);
  };
}
