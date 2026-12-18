import { badge, confirmAction, icon, message, pagination, request, retry, showModal, toast } from "./core.js";

export function mount(root, signal) {
  const find = selector => root.querySelector(selector);
  const search = find(".search input"), table = find("tbody"), pages = find("[data-pages]");
  const clear = find("[data-clear]"), count = find(".card-title .badge");
  const add = find("#entry form"), upload = find("#upload form");
  const submit = add.querySelector("button"), send = upload.querySelector("button");
  const limit = 15;
  let page = 0, entries = [], read, timer, busy = false;

  function load(delay = 0) {
    clearTimeout(timer);
    read?.abort();
    read = new AbortController();
    const active = AbortSignal.any([signal, read.signal]);
    for (const button of pages.querySelectorAll("button")) button.disabled = true;
    const params = new URLSearchParams({ limit, offset: page * limit, search: search.value });
    timer = setTimeout(async () => {
      try {
        const data = await request("/api/blocklist?" + params, { signal: active });
        if (active.aborted) return;
        retry(find("[data-error]"), "");
        entries = data.entries ?? [];
        const total = data.total ?? 0;
        count.hidden = clear.hidden = !total;
        count.textContent = total.toLocaleString() + " entries";
        table.innerHTML = entries.map((entry,i) => `<tr><td>${badge(entry.domain,"",true)}</td>
          <td><button class="close" aria-label="Remove entry" data-index="${i}">${icon("Trash2",14)}</button></td></tr>`).join("") ||
          `<tr><td class="empty-row" colspan="2">${search.value ? "No matching entries" : "No entries"}</td></tr>`;
        pagination(pages, page, (page + 1) * limit < total, next => {
          page = next;
          load();
        }, `${page * limit + 1}–${Math.min((page+1)*limit,total)} of ${total.toLocaleString()}`);
      } catch (error) {
        if (!active.aborted) retry(find("[data-error]"), message(error), () => load());
      }
    }, delay);
  }
  signal.addEventListener("abort", () => clearTimeout(timer), {once:true});
  search.oninput = () => { page = 0; load(search.value ? 300 : 0); };
  for (const button of root.querySelectorAll("[data-open]")) {
    button.onclick = () => showModal(find("#" + button.dataset.open), signal);
  }
  function updateButtons() {
    submit.disabled = busy || !add.elements.domain.value.trim();
    send.disabled = busy;
  }
  async function write(path, options, success) {
    if (busy) return;
    busy = true;
    updateButtons();
    try {
      const result = await request("/api/blocklist" + path, { ...options, signal });
      if (!signal.aborted) {
        toast.success(success(result));
        load();
      }
    } catch (err) {
      if (!signal.aborted) toast.error(message(err));
    } finally {
      busy = false;
      updateButtons();
    }
  }
  add.oninput = updateButtons;
  add.onsubmit = event => {
    event.preventDefault();
    const domain = add.elements.domain.value.trim();
    if (!domain) return;
    write("", {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({domain})}, () => {
      add.reset();
      find("#entry").close();
      return "Entry added";
    });
  };
  table.onclick = event => {
    const button = event.target.closest("[data-index]");
    if (!button) return;
    const item = entries[button.dataset.index];
    write("/" + encodeURIComponent(item.id), {method:"DELETE"}, () => {
      if (entries.length === 1 && page) page--;
      return "Blocklist entry removed";
    });
  };
  clear.onclick = async () => {
    if (!await confirmAction("Clear Blocklist", "Are you sure you want to delete all blocklist entries? This action cannot be undone.", "Clear All", signal)) return;
    write("", {method:"DELETE"}, () => {
      search.value = "";
      page = 0;
      return "Blocklist cleared";
    });
  };
  upload.onsubmit = async event => {
    event.preventDefault();
    if (busy || !upload.elements.file.files.length) return;
    send.innerHTML = icon("Loader2",14) + "Uploading...";
    await write("/upload", {method:"POST", body:new FormData(upload)}, result => {
      upload.reset();
      find("#upload").close();
      page = 0;
      search.value = "";
      return `Imported ${result.imported} entries, ${result.duplicates} duplicates, ${result.skipped} skipped`;
    });
    send.innerHTML = icon("Upload",14) + "Upload";
  };
  load();
}
