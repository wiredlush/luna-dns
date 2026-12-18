let session = new AbortController();

export function endSession() {
  session.abort();
  session = new AbortController();
  document.querySelector("#notifications").replaceChildren();
  window.dispatchEvent(new Event("session-ended"));
}

export async function request(url, options = {}) {
  const signal = options.signal ? AbortSignal.any([session.signal, options.signal]) : session.signal;
  const response = await fetch(url, { ...options, credentials: "same-origin", signal });
  signal.throwIfAborted();
  if (response.status === 401 && url !== "/api/login") {
    endSession();
    signal.throwIfAborted();
  }
  if (!response.ok) {
    const data = await response.json().catch(() => null);
    signal.throwIfAborted();
    throw new Error(data?.error || `Request failed (HTTP ${response.status})`);
  }
  const text = await response.text();
  signal.throwIfAborted();
  if (text && response.headers.get("content-type")?.includes("json")) return JSON.parse(text);
  if (!options.method || options.method === "GET" || url === "/api/login")
    throw new Error("Invalid server response");
}

export function message(error) {
  return error instanceof TypeError ? "Cannot reach the server. Check your connection." :
    error instanceof Error ? error.message : "Request failed";
}

const entities = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
export function esc(value) {
  return String(value ?? "").replace(/[&<>"']/g, ch => entities[ch]);
}

export function icon(name, size = 16) {
  return `<svg width="${Number(size)}" height="${Number(size)}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><use href="#icon-${esc(name)}"></use></svg>`;
}

export function clone(id) {
  const fragment = document.getElementById(id).content.cloneNode(true);
  for (const el of fragment.querySelectorAll("[data-icon]")) {
    el.outerHTML = icon(el.dataset.icon, el.dataset.size);
  }
  return fragment;
}

export function avatar(name, size = 28) {
  return `<span class="avatar" style="width:${size}px;height:${size}px">${esc(name.charAt(0).toUpperCase())}</span>`;
}

export function badge(text, color = "", mono = false) {
  const style = color ? ` style="--badge:${esc(color)}"` : "";
  return `<span class="badge${mono ? " mono" : ""}${color ? " colored" : ""}"${style}>${esc(text)}</span>`;
}

function notify(text, kind) {
  const box = document.createElement("div");
  box.className = "notice " + kind;
  box.textContent = text;
  document.querySelector("#notifications").append(box);
  setTimeout(() => box.remove(), kind === "success" ? 2000 : 4000);
}
export const toast = {
  success: text => notify(text, "success"),
  error: text => notify(text, "error"),
};

export function retry(container, error, reload) {
  container.hidden = !error;
  container.replaceChildren();
  if (!error) return;
  container.innerHTML = `<div class="retry" role="alert">${esc(error)}<button type="button" class="btn">Retry</button></div>`;
  container.querySelector("button").onclick = reload;
}

export function showModal(dialog, signal) {
  if (signal?.aborted || dialog.open) return;
  const close = () => dialog.close();
  const onClick = e => {
    if (e.target === dialog || e.target.closest("[data-close]")) close();
  };
  signal?.addEventListener("abort", close, {once:true});
  dialog.addEventListener("click", onClick);
  dialog.addEventListener("close", () => {
    dialog.removeEventListener("click", onClick);
    signal?.removeEventListener("abort", close);
  }, {once:true});
  dialog.showModal();
  dialog.querySelector("input")?.focus();
}

export function confirmAction(title, safeMessageHTML, label = "Delete", signal) {
  if (signal?.aborted) return Promise.resolve(false);
  const dialog = clone("confirm").firstElementChild;
  dialog.setAttribute("aria-label", title);
  dialog.querySelector("h2 span").textContent = title;
  dialog.querySelector("p").innerHTML = safeMessageHTML;
  const button = dialog.querySelector(".btn");
  button.textContent = label;
  button.onclick = () => dialog.close("confirm");
  document.body.append(dialog);
  return new Promise(resolve => {
    dialog.onclose = () => {
      dialog.remove();
      resolve(!signal?.aborted && dialog.returnValue === "confirm");
    };
    showModal(dialog, signal);
  });
}

export function pagination(container, page, hasNext, goToPage, label, busy = false) {
  container.hidden = !page && !hasNext;
  container.replaceChildren();
  if (container.hidden) return;
  container.innerHTML = `<div class="pagination"><span>${esc(label)}</span><div>
    <button aria-label="Previous page">${icon("ChevronLeft",14)}</button>
    <button aria-label="Next page">${icon("ChevronRight",14)}</button>
  </div></div>`;
  const [prev,next] = container.querySelectorAll("button");
  prev.disabled = !page || busy;
  next.disabled = !hasNext || busy;
  prev.onclick = () => goToPage(page-1);
  next.onclick = () => goToPage(page+1);
}
