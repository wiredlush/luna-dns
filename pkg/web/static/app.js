import { clone, endSession, icon, message, request, retry, toast } from "./core.js";

const root = document.querySelector("#root");
let page, account;
const routes = new Map([
  ["/", "dashboard"], ["/blocklist", "blocklist"], ["/dns", "dns"],
  ["/security", "security"], ["/users", "users"],
]);

async function navigate() {
  if (!account) return;
  page?.abort();
  page = new AbortController();
  const { signal } = page;
  const path = location.pathname.replace(/\/+$/, "").toLowerCase() || "/";
  const name = routes.get(path) || "dashboard";
  for (const link of root.querySelectorAll("nav a")) {
    if (link.pathname === path) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  const content = root.querySelector("#page");
  try {
    const { mount } = await import("./" + name + ".js");
    if (signal.aborted) return;
    content.replaceChildren(clone(name));
    content.parentElement.scrollTop = 0;
    mount(content, signal);
  } catch (err) {
    if (!signal.aborted) retry(content, message(err), () => location.reload());
  }
}

function showLogin() {
  page?.abort();
  account?.abort();
  account = null;
  root.replaceChildren(clone("login"));
  const form = root.querySelector("form");
  const button = form.querySelector("button");
  const error = form.querySelector("[role=alert]");
  form.elements.username.focus();
  form.oninput = () => error.textContent = "";
  form.onsubmit = async event => {
    event.preventDefault();
    if (button.disabled) return;
    button.disabled = true;
    button.textContent = "Signing in...";
    error.textContent = "";
    try {
      showApp(await request("/api/login", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify(Object.fromEntries(new FormData(form))),
      }));
    } catch (e) {
      error.textContent = message(e);
      button.disabled = false;
      button.textContent = "Sign in";
    }
  };
}

function showApp(user) {
  account = new AbortController();
  const { signal } = account;
  root.replaceChildren(clone("layout"));
  const theme = root.querySelector("#theme");
  const logout = root.querySelector("#logout");
  function apply(dark) {
    const name = dark ? "dark" : "light";
    document.documentElement.dataset.theme = name;
    theme.setAttribute("aria-pressed", String(dark));
    theme.title = dark ? "Switch to light mode" : "Switch to dark mode";
    theme.innerHTML = icon(dark ? "Sun" : "Moon");
    try { localStorage.setItem("luna-theme", name); } catch {}
  }
  apply(Boolean(user.dark_mode));
  theme.onclick = async () => {
    const dark = document.documentElement.dataset.theme !== "dark";
    theme.disabled = logout.disabled = true;
    apply(dark);
    try {
      await request("/api/theme", {
        method: "POST", signal, headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ dark_mode: dark }),
      });
    } catch (err) {
      if (!signal.aborted) {
        apply(!dark);
        toast.error(message(err));
      }
    } finally { theme.disabled = logout.disabled = false; }
  };
  logout.onclick = async () => {
    theme.disabled = logout.disabled = true;
    try {
      await request("/api/logout", { method: "POST", signal });
      if (!signal.aborted) endSession();
    } catch (err) {
      if (!signal.aborted) toast.error(message(err));
      theme.disabled = logout.disabled = false;
    }
  };
  root.querySelector("nav").onclick = event => {
    const link = event.target.closest("a");
    if (!link || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey || event.button) return;
    event.preventDefault();
    if (link.pathname === location.pathname) return;
    history.pushState(null, "", link.href);
    navigate();
  };
  navigate();
}

async function start() {
  root.replaceChildren();
  try { showApp(await request("/api/theme")); }
  catch (err) {
    if (err.name !== "AbortError") retry(root, message(err), start);
  }
}
window.addEventListener("popstate", navigate);
window.addEventListener("session-ended", showLogin);
start();
