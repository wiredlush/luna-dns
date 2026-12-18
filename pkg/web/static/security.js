import { avatar, badge, esc, icon, message, pagination, request, retry, toast } from "./core.js";

const actions = new Map([
  ["login", ["Login", "success"]],
  ["login_failed", ["Login Failed", "danger"]],
  ["logout", ["Logout", "muted"]],
  ["logout_all", ["Logout All", "muted"]],
  ["password_change", ["Password Change", "warning"]],
  ["user_create", ["User Create", "blue"]],
  ["user_delete", ["User Delete", "danger"]],
]);

function userCell(name) {
  return `<td class="account-name">${avatar(name)}${esc(name)}</td>`;
}

function iconCell(name, text) {
  return `<span class="cell-icon">${icon(name, 13)}${esc(text)}</span>`;
}

function sessionRow(session) {
  return `<tr class="${session.current ? "current-session" : ""}">
    ${userCell(session.username)}
    <td>${badge(session.ip, "", true)}</td>
    <td>${iconCell("Calendar", new Date(session.created_at).toLocaleString())}</td>
    <td>${iconCell("Clock", new Date(session.expires).toLocaleString())}</td>
    <td>${session.current ? badge("Current", "var(--success)") : ""}</td>
  </tr>`;
}

function auditRow(log) {
  const [label, color] = actions.get(log.action) || [log.action, "text"];
  return `<tr>
    <td style="white-space:nowrap">${iconCell("Calendar", new Date(log.timestamp).toLocaleString())}</td>
    ${userCell(log.username)}
    <td>${badge(label, `var(--${color})`)}</td>
    <td>${iconCell("FileText", log.detail || "—")}</td>
    <td>${badge(log.ip, "", true)}</td>
  </tr>`;
}

function updateStrength(meter, password) {
  meter.hidden = password.length < 8;
  if (meter.hidden) return;
  let score = 1;
  if (password.length >= 12) score++;
  if (/[a-z]/.test(password) && /[A-Z]/.test(password)) score++;
  if (/\d/.test(password)) score++;
  if (/[^a-zA-Z0-9]/.test(password)) score++;
  const level = Math.min(score, 4);
  const [text, color] = [
    ["weak", "danger"], ["fair", "warning"], ["good", "blue"], ["strong", "success"],
  ][level - 1];
  meter.style.color = `var(--${color})`;
  meter.querySelector("span").textContent = text;
  meter.querySelector(":scope > div > div").style.width = level * 25 + "%";
}

export function mount(root, signal) {
  const select = selector => root.querySelector(selector);
  const form = select("form");
  const { current_password: current, new_password: password, confirmation } = form.elements;
  const submit = select("button[type=submit]");
  const logout = select(".logout-others");
  const pages = select("[data-pages]");
  const cursors = [""];
  let pending = false;
  let sessionRequest, auditRequest;

  async function loadSessions() {
    sessionRequest?.abort();
    sessionRequest = new AbortController();
    const active = AbortSignal.any([signal, sessionRequest.signal]);
    const error = select("[data-sessions-error]");
    try {
      const sessions = await request("/api/sessions", { signal: active });
      if (active.aborted) return;
      error.hidden = true;
      select("[data-sessions]").innerHTML = (sessions ?? []).map(sessionRow).join("");
    } catch (e) {
      if (active.aborted) return;
      error.hidden = false;
      retry(error, message(e), loadSessions);
    }
  }

  async function loadAudit() {
    auditRequest?.abort();
    auditRequest = new AbortController();
    const active = AbortSignal.any([signal, auditRequest.signal]);
    const error = select("[data-audit-error]");
    const page = cursors.length - 1;
    pages.querySelectorAll("button").forEach(button => button.disabled = true);
    try {
      const url = "/api/audit-logs?limit=10&cursor=" + encodeURIComponent(cursors[page]);
      const data = await request(url, { signal: active });
      if (active.aborted) return;
      error.hidden = true;
      select("[data-audit]").innerHTML = (data.entries ?? []).map(auditRow).join("")
        || '<tr><td class="empty-row" colspan="5">No entries yet</td></tr>';
      pagination(pages, page, Boolean(data.next_cursor), next => {
        if (next < page) cursors.pop();
        else cursors.push(data.next_cursor);
        loadAudit();
      }, "Page " + (page + 1));
    } catch (e) {
      if (active.aborted) return;
      error.hidden = false;
      retry(error, message(e), loadAudit);
    }
  }

  function validate() {
    const mismatch = confirmation.value !== "" && confirmation.value !== password.value;
    select("[data-mismatch]").hidden = !mismatch;
    confirmation.setAttribute("aria-invalid", String(mismatch));
    select("[data-short]").hidden = !password.value || password.value.length >= 8;
    updateStrength(select(".password-strength"), password.value);
    submit.disabled = pending || !current.value || password.value.length < 8 || password.value !== confirmation.value;
    submit.querySelector("span").textContent = pending ? "Saving..." : "Change Password";
    logout.disabled = pending;
  }

  async function save(changePassword) {
    if (pending) return;
    pending = true;
    validate();
    try {
      if (changePassword) {
        await request("/api/change-password", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ current_password: current.value, new_password: password.value }),
          signal,
        });
        if (signal.aborted) return;
        toast.success("Password changed successfully");
        form.reset();
      } else {
        await request("/api/sessions/logout-all", { method: "POST", signal });
        if (signal.aborted) return;
        loadSessions();
      }
      cursors.length = 1;
      loadAudit();
    } catch (e) {
      if (!signal.aborted) toast.error(message(e));
    } finally {
      pending = false;
      if (!signal.aborted) validate();
    }
  }

  form.oninput = validate;
  form.onsubmit = event => {
    event.preventDefault();
    validate();
    if (!submit.disabled) save(true);
  };
  logout.onclick = () => save(false);
  loadSessions();
  loadAudit();
}
