// Optional browser check of the "Import from WoW" paste panel against an already
// running service. It needs no engine: start the service with `serve -no-engine -data-dir "$(mktemp -d)"`.
// Install Playwright separately (see dashboard/README.md).
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const playwright = await import(process.env.PLAYWRIGHT_MODULE || "playwright");
const { chromium } = playwright.default || playwright;
const address = process.argv[2] || "http://127.0.0.1:7331";
const fixture = readFileSync(new URL("../fixtures/warrior-request.v1.json", import.meta.url), "utf8");
const limit = 256 * 1024;

const browser = await chromium.launch({
  headless: true,
  ...(process.env.BROWSER_EXECUTABLE ? { executablePath: process.env.BROWSER_EXECUTABLE } : {}),
});

async function open(permissions) {
  const context = await browser.newContext(permissions ? { permissions } : {});
  const page = await context.newPage();
  const problems = [];
  const requests = [];
  page.on("pageerror", (error) => problems.push(error.message));
  // Expected 4xx validation responses are logged by the browser as "Failed to
  // load resource"; only script errors and CSP violations count as problems.
  page.on("console", (message) => {
    if (message.type() === "error" && /content security policy|refused to/i.test(message.text())) problems.push(message.text());
  });
  page.on("request", (request) => requests.push({ method: request.method(), path: new URL(request.url()).pathname }));
  await page.goto(address);
  await page.locator("#export-text").waitFor();
  return { context, page, problems, requests };
}

// Waits for the checking state to finish, then reads what the panel shows.
async function outcome(page) {
  await page.waitForFunction(() => {
    const status = document.getElementById("import-status");
    const error = document.getElementById("import-error");
    return !error.hidden || (!status.hidden && status.textContent !== "Checking export…");
  });
  return page.evaluate(() => {
    const text = (id) => document.getElementById(id).textContent;
    const visible = (id) => !document.getElementById(id).hidden;
    return {
      valid: visible("import-context"),
      status: visible("import-status") ? text("import-status") : "",
      error: visible("import-error") ? text("import-error-summary") : "",
      issues: [...document.querySelectorAll("#import-issues li")].map((item) => item.textContent),
      context: visible("import-context")
        ? Object.fromEntries(["candidate", "character", "captured", "request", "session"].map((key) => [key, text(`ctx-${key}`)])) : null,
    };
  });
}

const forbidden = /^\/api\/v1\/(comparison-jobs|compare|simulate|imports)$/;
async function sessionChecks() {
  const { context, page, problems, requests } = await open(["clipboard-read", "clipboard-write"]);
  const field = page.locator("#export-text");
  const validations = () => requests.filter((request) => request.method === "POST" && request.path === "/api/v1/validate").length;
  const exportWith = (change) => JSON.stringify(change(JSON.parse(fixture)));

  // Nothing is validated or started by merely loading the page.
  assert.equal(await page.locator("#import-submit").isDisabled(), true, "Import & simulate is disabled");
  // Without an engine nothing can be simulated: the button says why instead of failing later.
  assert.match(await page.locator("#import-note").textContent(), /simulator is unavailable/);
  assert.equal(await page.getByText("Paste your NeedSim export here").first().isVisible(), true);

  // A valid export, pasted as-is, shows its context.
  await field.fill(fixture);
  let shown = await outcome(page);
  assert.equal(shown.valid, true, JSON.stringify(shown));
  assert.match(shown.status, /Valid export/);
  assert.equal(shown.context.request, "fixture-need-001");
  assert.match(shown.context.candidate, /INVTYPE_/);
  assert.match(shown.context.character, /WARRIOR · level 60/);
  assert.ok(shown.context.captured && shown.context.session);

  // Surrounding whitespace is accepted and the field text is not rewritten.
  const wrapped = `\r\n\t  ${fixture}  \n\n`;
  await field.fill(wrapped);
  shown = await outcome(page);
  assert.equal(shown.valid, true, JSON.stringify(shown));
  // Browsers normalize CRLF to LF inside a textarea; the script must not rewrite anything else.
  assert.equal(await field.inputValue(), wrapped.replaceAll("\r\n", "\n"));

  // Truncated text is an error and the text is kept for correction.
  const truncated = fixture.slice(0, Math.floor(fixture.length / 2));
  await field.fill(truncated);
  shown = await outcome(page);
  assert.equal(shown.valid, false);
  assert.match(shown.error, /cut off|complete NeedSim export/);
  assert.equal(await field.inputValue(), truncated);

  // Two documents are rejected, not silently merged.
  await field.fill(fixture + fixture);
  assert.match((await outcome(page)).error, /complete NeedSim export/);

  // Incomplete snapshots explain why.
  await field.fill(exportWith((r) => { r.snapshot = { complete: false, missing_fields: ["character.talents"], unsupported_features: ["loot_ui_test_only"] }; return r; }));
  shown = await outcome(page);
  assert.match(shown.error, /incomplete; copy it again/);
  assert.ok(shown.issues.some((line) => /testroll diagnostic/.test(line)), JSON.stringify(shown.issues));
  assert.ok(shown.issues.includes("Missing: character.talents"));

  // A field the addon could not read is omitted and flagged incomplete: "copy it again".
  await field.fill(exportWith((r) => {
    delete r.captured_at; delete r.character.id;
    r.snapshot = { complete: false, missing_fields: ["captured_at", "character.id"], unsupported_features: [] };
    return r;
  }));
  shown = await outcome(page);
  assert.match(shown.error, /incomplete; copy it again/);
  assert.ok(shown.issues.includes("Missing: captured_at") && shown.issues.includes("Missing: character.id"), JSON.stringify(shown.issues));

  // A slow answer about older text must never describe newer text.
  await page.route("**/api/v1/validate", async (route) => {
    if (route.request().postData() === fixture) await new Promise((resolve) => setTimeout(resolve, 500));
    await route.continue();
  });
  await field.fill(fixture); // valid, but its answer is delayed
  await page.waitForFunction(() => document.getElementById("import-status").textContent === "Checking export…");
  // Timeline from the first fill: request sent at ~300 ms, answered at ~800 ms. Edit at
  // ~600 ms so the debounced re-check (~900 ms) has not run yet: only the edit itself
  // can invalidate the in-flight answer that arrives in between.
  await new Promise((resolve) => setTimeout(resolve, 600));
  await field.fill(fixture.slice(0, 40));
  shown = await outcome(page);
  assert.equal(shown.valid, false, "a stale valid result must not describe edited text");
  assert.match(shown.error, /complete NeedSim export/);
  await new Promise((resolve) => setTimeout(resolve, 900));
  assert.equal(await page.locator("#import-context").isVisible(), false, "the delayed answer must not appear later");
  await page.unroute("**/api/v1/validate");

  // Unsupported protocol versions say which version was found.
  await field.fill(exportWith((r) => { r.protocol_version = 2; return r; }));
  assert.match((await outcome(page)).error, /protocol version 2/);

  // A Retail export is named as such.
  await field.fill(exportWith((r) => { r.client.product = "wow_retail"; return r; }));
  shown = await outcome(page);
  assert.match(shown.error, /Retail/);
  assert.ok(shown.issues.some((line) => line.startsWith("client.product")));

  // An oversized paste is refused locally: no request is sent, no text is lost.
  const before = validations();
  const oversized = "x".repeat(limit + 1);
  await field.fill(oversized);
  shown = await outcome(page);
  assert.match(shown.error, /256 KiB/);
  assert.equal(validations(), before, "an oversized export must not be uploaded");
  assert.equal((await field.inputValue()).length, limit + 1, "the field must not truncate a long paste");

  // The limit is measured in bytes: 256 KiB of characters that are 2 bytes each.
  const wide = "é".repeat(limit / 2 + 1);
  await field.fill(wide);
  assert.match((await outcome(page)).error, /256 KiB/);
  assert.equal(validations(), before);

  // Clear removes text and results.
  await page.locator("#export-clear").click();
  assert.equal(await field.inputValue(), "");
  assert.equal(await page.locator("#import-error").isVisible(), false);

  // Paste from clipboard, with clipboard permission granted.
  await page.evaluate((text) => navigator.clipboard.writeText(text), fixture);
  assert.equal(await page.locator("#paste-clipboard").isDisabled(), false);
  await page.locator("#paste-clipboard").click();
  shown = await outcome(page);
  assert.equal(shown.valid, true, JSON.stringify(shown));
  assert.equal(await field.inputValue(), fixture);

  // With no worker, the button stays disabled even for a valid export, and Ctrl+Enter
  // refuses locally: no newline is inserted, nothing is posted and the draft stays.
  assert.equal(await page.locator("#import-submit").isDisabled(), true);
  const length = (await field.inputValue()).length;
  await field.press("Control+Enter");
  shown = await outcome(page);
  assert.match(shown.error, /nothing was sent/);
  assert.equal((await field.inputValue()).length, length, "Ctrl+Enter must not edit the export");

  // Pasting and shortcuts never start work.
  const jobs = await page.evaluate(async () => (await (await fetch("/api/v1/comparison-jobs/latest")).json()).job);
  assert.equal(jobs, null, "no comparison job may exist");
  assert.deepEqual(requests.filter((request) => request.method === "POST" && forbidden.test(request.path)), []);

  // Mobile layout: nothing overflows horizontally.
  await page.setViewportSize({ width: 390, height: 844 });
  const overflow = await page.evaluate(() => ({
    page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    field: document.getElementById("export-text").getBoundingClientRect().right - window.innerWidth,
  }));
  assert.ok(overflow.page <= 0 && overflow.field <= 0, JSON.stringify(overflow));

  assert.deepEqual(problems, [], "no page or CSP errors");
  await context.close();
}

async function deniedClipboard() {
  // Without clipboard permission the button must fail visibly and keep the field usable.
  const { context, page, problems } = await open();
  const field = page.locator("#export-text");
  await field.fill("keep me");
  await page.evaluate(() => {
    Object.defineProperty(navigator.clipboard, "readText", { value: () => Promise.reject(new DOMException("denied", "NotAllowedError")) });
  });
  await page.locator("#paste-clipboard").click();
  const shown = await outcome(page);
  assert.match(shown.error, /Ctrl\+V/);
  assert.equal(await field.inputValue(), "keep me");
  assert.deepEqual(problems, []);
  await context.close();
}

async function noClipboardApi() {
  // Insecure/unsupported contexts disable the button and point to Ctrl+V.
  const context = await browser.newContext();
  const page = await context.newPage();
  await page.addInitScript(() => { Object.defineProperty(navigator, "clipboard", { value: undefined }); });
  await page.goto(address);
  await page.locator("#export-text").waitFor();
  assert.equal(await page.locator("#paste-clipboard").isDisabled(), true);
  assert.match(await page.locator("#import-note").textContent(), /Ctrl\+V/);
  await context.close();
}

try {
  await sessionChecks();
  await deniedClipboard();
  await noClipboardApi();
  console.log(JSON.stringify({ status: "passed", checks: [
    "valid export context", "surrounding whitespace", "truncated text kept", "two documents", "incomplete reasons", "omitted-field incomplete", "stale response ignored",
    "unsupported version", "retail export", "oversized not uploaded", "byte-based limit", "clear", "clipboard paste",
    "clipboard denied fallback", "no clipboard API fallback", "no-engine: button disabled, Ctrl+Enter sends nothing", "no job started",
    "mobile layout", "no page or CSP errors" ] }, null, 2));
} finally {
  await browser.close();
}
