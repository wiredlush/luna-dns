import { chromium } from "playwright-core";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { copyFile, mkdtemp, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
const browser = await chromium.launch({ channel: "chrome", headless: true });
const p = await browser.newPage({ ignoreHTTPSErrors: true });
p.setDefaultTimeout(5500);
const pageErrors = [];
p.on("pageerror", (err) => pageErrors.push(err.message));
const config = {
  addr: "127.0.0.1",
  port: 5553,
  network: "udp",
  cache_ttl: 120,
  cache_capacity: 1000,
  attempt_timeout_ms: 2000,
  query_timeout_ms: 4000,
  query_log: false,
  running: true,
};
let dark = false,
  status = 200,
  records = [],
  users = [],
  offline = true;
const dir = await mkdtemp(join(tmpdir(), "luna-web-test-"));
const binary = join(dir, "luna-dns");
await copyFile(fileURLToPath(new URL("../../build/luna-dns", import.meta.url)), binary);
const server = spawn(binary, ["-web-addr", "127.0.0.1:0"], {
  stdio: ["ignore", "ignore", "pipe"],
});
const ready = new Promise((resolve, reject) => {
  server.once("error", reject);
  server.once("exit", () => reject(new Error("Server exited before startup")));
  createInterface({ input: server.stderr }).on("line", line => {
    const match = line.match(/Web server starting on (https:\/\/127\.0\.0\.1:\d+)/);
    if (match) resolve(match[1]);
  });
});
let release;
const hold = new Promise((resolve) => {
  release = resolve;
});
await p.route("**/api/**", async (route) => {
  const req = route.request(),
    url = new URL(req.url()),
    path = url.pathname.slice(5);
  const ok = (json) => route.fulfill({ json });
  if (offline) return route.abort();
  if (path === "theme") {
    if (req.method() === "POST") dark = req.postDataJSON().dark_mode;
    return ok({ dark_mode: dark });
  }
  if (path === "login") return ok({ dark_mode: dark });
  if (path === "users") {
    if (req.method() === "POST")
      users.push({ username: req.postDataJSON().username, id: 2, created_at: new Date().toISOString() });
    return ok(users);
  }
  if (path === "users/2" && req.method() === "DELETE") {
    users = [];
    return ok({});
  }
  if (path === "blocklist/upload") {
    assert.match(req.headers()["content-type"], /^multipart\/form-data;/);
    assert.ok(req.postDataBuffer().includes("ads.domain.test"));
    return ok({ imported: 1, duplicates: 0, skipped: 0 });
  }
  if (path === "dns/config") {
    if (req.method() === "POST")
      Object.assign(config, req.postDataJSON(), {
        active: { ...config },
        needs_restart: true,
      });
    return ok(config);
  }
  if (path === "dns/records") {
    if (req.method() === "POST") records.push({ ...req.postDataJSON(), id: 1 });
    return ok(records);
  }
  if (path === "dns/records/1") {
    records = [];
    return ok({});
  }
  if (path === "blocklist") {
    const q = url.searchParams.get("search");
    if (q === "old") await hold;
    return ok({
      entries: [{ domain: (q || "start") + ".test", id: 2 }],
      total: 1,
    });
  }
  if (path === "status") {
    if (status !== 200)
      return route.fulfill({ status, json: { error: "unavailable" } });
    return ok({ dns: { running: false }, stats: {}, system: {} });
  }
  if (path === "traffic")
    return ok({
      series: Array.from({ length: 144 }, (_, i) => ({
        at: 1740000000 + i * 600,
        total: 1,
        forwarded: 1,
        local: 0,
        blocked: 0,
        other: 0,
        coalesced: 0,
        cache: 0,
      })),
      started_at: new Date().toISOString(),
      previous: [],
      queries_per_second: 1,
      total: 144,
      peak: 1,
      interval_sec: 600,
      rankings: { clients: [] },
      outcomes: [],
      forwarders: [],
      retention_sec: 900,
    });
  return ok([]);
});
const btn = (name) => p.getByRole("button", { name, exact: true });
try {
  const base = await ready;
  assert.ok((await stat(join(dir, "luna-dns.db"))).size > 0);
  await p.goto(base + "/dns");
  await btn("Retry").waitFor();
  offline = false;
  await btn("Retry").click();
  await btn("New Record").click();
  await p.locator("dialog input").first().fill("foo.test");
  await p.locator("dialog input").last().fill("127.0.0.1");
  await btn("Add").click();
  await p.getByText("foo.test", { exact: true }).waitFor();
  await p.locator("tr", { hasText: "foo.test" }).locator("button").click();
  await p.getByText("foo.test", { exact: true }).waitFor({ state: "detached" });
  await p.getByLabel("Cache capacity").fill("42");
  await btn("Save").click();
  await btn("Restart").waitFor();
  assert.equal(config.cache_capacity, 42);
  await p.goto(base + "/blocklist");
  const search = p.getByPlaceholder("Search domains...");
  await p.getByText("start.test").waitFor();
  const isOld = (req) =>
    new URL(req.url()).searchParams.get("search") === "old";
  const old = p.waitForRequest(isOld);
  const cancelled = p.waitForEvent("requestfailed", isOld);
  await search.fill("old");
  await old;
  await p.getByText("start.test").waitFor();
  await search.fill("new");
  await p.getByText("new.test").waitFor();
  await cancelled;
  release();
  await p.getByText("new.test").waitFor();
  await btn("Upload File").click();
  await p.locator("input[type=file]").setInputFiles({
    name: "test.txt", mimeType: "text/plain", buffer: Buffer.from("ads.domain.test"),
  });
  await btn("Upload").click();
  await p.getByText("Imported 1 entries, 0 duplicates, 0 skipped").waitFor();
  await p.getByRole("link", { name: "Users" }).click();
  await btn("Add User").click();
  await p.getByPlaceholder("Username").fill("demo");
  await p.getByPlaceholder("Password").fill("fixture-123");
  await btn("Create").click();
  await btn("Delete user").click();
  await btn("Delete").click();
  await p.getByText("No users", { exact: true }).waitFor();
  await p.getByRole("link", { name: "Security" }).click();
  await p.getByPlaceholder("Current password").fill("fixture-123");
  await p.getByPlaceholder("New password", {exact: true}).fill("new-fixture-123");
  await p.getByPlaceholder("Confirm new password").fill("typo");
  await p.getByText("Passwords do not match").waitFor();
  assert.ok(await btn("Change Password").isDisabled());
  await p.getByPlaceholder("Confirm new password").fill("new-fixture-123");
  await btn("Change Password").click();
  await p.getByText("Password changed successfully").waitFor();
  await p.getByRole("link", { name: "Dashboard" }).click();
  await p.locator(".traffic-summary").waitFor();
  for (const width of [620, 2560]) {
    await p.setViewportSize({ width, height: 1000 });
    for (const theme of [false, true]) {
      if (theme !== dark) await btn("Dark mode").click();
      await p
        .locator(theme ? "html[data-theme=dark]" : "html[data-theme=light]")
        .waitFor();
      await p.locator('button[aria-label="Dark mode"]:enabled').waitFor();
      const layout = await p.evaluate(() => {
        const el = (s) => document.querySelector(s);
        return [
          el(".traffic-overview").offsetHeight,
          el(".traffic-columns").offsetHeight,
          new Set(
            [...el(".traffic-summary").children]
              .filter((n) => n.offsetHeight)
              .map((n) => n.offsetTop),
          ).size,
          document.documentElement.dataset.theme,
        ];
      });
      console.log(width, theme, layout);
      assert.equal(layout[2], 1);
      assert.equal(layout[0], layout[1]);
      assert.equal(layout[3], theme ? "dark" : "light");
      assert.ok(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      );
    }
  }
  status = 500;
  await p.getByText("Status unavailable").waitFor();
  status = 200;
  await p.getByText("DNS Offline").waitFor();
  status = 401;
  await p.locator("input[type=password]").waitFor();
  status = 200;
  await p.getByPlaceholder("Username").fill("test");
  await p.getByPlaceholder("Password").fill("fixture-123");
  await btn("Sign in").click();
  await p.locator("html[data-theme=dark] .traffic-summary").waitFor();
  await p.reload();
  await p.locator("html[data-theme=dark] .traffic-summary").waitFor();
  await p.getByTitle("Logout").click();
  await btn("Sign in").waitFor();
  assert.deepEqual(pageErrors, []);
  console.log("Browser checks passed");
} finally {
  release();
  await browser.close();
  if (server.pid && server.exitCode === null && server.signalCode === null) {
    server.kill();
    await once(server, "exit");
  }
  await rm(dir, { recursive: true, force: true });
}
