import { avatar, confirmAction, esc, icon, message, request, retry, showModal, toast } from "./core.js";

function userRow(user, index) {
  return `<tr>
    <td class="account-name">${avatar(user.username)}${esc(user.username)}</td>
    <td><span class="cell-icon">${icon("Calendar", 13)}${esc(new Date(user.created_at).toLocaleDateString())}</span></td>
    <td><button class="account-icon delete-user" type="button" aria-label="Delete user" data-index="${index}">${icon("Trash2", 14)}</button></td>
  </tr>`;
}

export function mount(root, signal) {
  const dialog = root.querySelector("dialog");
  const form = dialog.querySelector("form");
  const submit = form.querySelector("button");
  const error = form.querySelector(".field-error");
  const listError = root.querySelector("[data-users-error]");
  const table = root.querySelector("tbody");
  let users = [];
  let listRequest;

  async function loadUsers() {
    listRequest?.abort();
    listRequest = new AbortController();
    const active = AbortSignal.any([signal, listRequest.signal]);
    try {
      const result = await request("/api/users", { signal: active });
      if (active.aborted) return;
      listError.hidden = true;
      users = result ?? [];
      table.innerHTML = users.map(userRow).join("")
        || '<tr><td class="empty-row" colspan="3">No users</td></tr>';
    } catch (e) {
      if (!active.aborted) retry(listError, message(e), loadUsers);
    }
  }

  root.querySelector("[data-add]").onclick = () => {
    error.hidden = true;
    showModal(dialog, signal);
  };
  form.oninput = () => error.hidden = true;
  form.onsubmit = async event => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true;
    error.hidden = true;
    try {
      await request("/api/users", {
        signal,
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(Object.fromEntries(new FormData(form))),
      });
      if (signal.aborted) return;
      toast.success("User created successfully");
      form.reset();
      dialog.close();
      loadUsers();
    } catch (e) {
      if (signal.aborted) return;
      const text = message(e);
      error.textContent = text.charAt(0).toUpperCase() + text.slice(1);
      error.hidden = false;
    } finally {
      submit.disabled = false;
    }
  };
  table.onclick = async event => {
    const button = event.target.closest("[data-index]");
    if (!button || submit.disabled) return;
    const user = users[button.dataset.index];
    const question = `Are you sure you want to delete <strong>${esc(user.username)}</strong>?`;
    if (!await confirmAction("Delete User", question, "Delete", signal) || signal.aborted) return;
    submit.disabled = true;
    try {
      await request("/api/users/" + encodeURIComponent(user.id), { method: "DELETE", signal });
      if (signal.aborted) return;
      toast.success("User deleted successfully");
      loadUsers();
    } catch (e) {
      if (!signal.aborted) toast.error(message(e));
    } finally {
      submit.disabled = false;
    }
  };
  loadUsers();
}
