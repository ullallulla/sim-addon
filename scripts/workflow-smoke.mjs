// Optional end-to-end browser check of the copy/paste workflow: paste an export,
// Import & simulate, and watch a real comparison run in the pinned engine.
// Needs a FRESHLY started service WITH a built engine and an empty data directory
// (`needsim serve -data-dir "$(mktemp -d)"`) and
// Playwright installed separately (see dashboard/README.md). A finished job left
// by an earlier run would be restored by the page and change what is asserted.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";

const playwright = await import(process.env.PLAYWRIGHT_MODULE || "playwright");
const { chromium } = playwright.default || playwright;
const address = process.argv[2] || "http://127.0.0.1:7331";
// A genuine addon export (a file produced by the addon can be supplied instead).
const exportPath = process.env.EXPORT_FILE || new URL("../fixtures/warrior-export.v1.json", import.meta.url);
const reference = JSON.parse(readFileSync(exportPath, "utf8"));
const armsReference = JSON.parse(readFileSync(new URL("../fixtures/warrior-arms-export.v1.json", import.meta.url), "utf8"));

const browser = await chromium.launch({
  headless: true,
  ...(process.env.BROWSER_EXECUTABLE ? { executablePath: process.env.BROWSER_EXECUTABLE } : {}),
});
const exportText = (change) => {
  const copy = structuredClone(reference);
  if (change) change(copy);
  return JSON.stringify(copy, null, 2); // the addon's real output is compact; any layout is valid
};

async function open() {
  const context = await browser.newContext();
  const page = await context.newPage();
  const problems = [];
  const imports = [];
  page.on("pageerror", (error) => problems.push(error.message));
  page.on("console", (message) => {
    if (message.type() === "error" && /content security policy|refused to/i.test(message.text())) problems.push(message.text());
  });
  page.on("request", (request) => {
    if (request.method() === "POST" && new URL(request.url()).pathname === "/api/v1/imports") {
      imports.push({ url: new URL(request.url()), body: request.postData() });
    }
  });
  await page.addInitScript(() => {
    window.observedJobStates = [];
    const NativeEventSource = window.EventSource;
    window.EventSource = class extends NativeEventSource {
      constructor(...args) {
        super(...args);
        this.addEventListener("job", (event) => window.observedJobStates.push(JSON.parse(event.data).state));
      }
    };
  });
  await page.goto(address);
  await page.waitForFunction(() => document.getElementById("worker").textContent.startsWith("Worker ready"));
  return { context, page, problems, imports };
}

const latest = (page) => page.evaluate(async () => (await (await fetch("/api/v1/comparison-jobs/latest")).json()).job);
const enabled = (page) => page.waitForFunction(() => !document.getElementById("import-submit").disabled);
const state = (page) => page.locator("#state").getAttribute("data-state");
async function importOutcome(page) {
  await page.waitForFunction(() => {
    const status = document.getElementById("import-status");
    const error = document.getElementById("import-error");
    return !error.hidden || (!status.hidden && !/^(Checking export|Importing)…$/.test(status.textContent));
  });
  return page.evaluate(() => ({
    status: document.getElementById("import-status").hidden ? "" : document.getElementById("import-status").textContent,
    error: document.getElementById("import-error").hidden ? "" : document.getElementById("import-error-summary").textContent,
    issues: [...document.querySelectorAll("#import-issues li")].map((item) => item.textContent),
    linkVisible: !document.getElementById("import-link").hidden,
  }));
}
async function jobDone(page) {
  await page.waitForFunction(() => ["complete", "failed"].includes(document.getElementById("state").dataset.state), null, { timeout: 90_000 });
}

async function realWorkflow() {
  const { context, page, problems, imports } = await open();
  const field = page.locator("#export-text");
  const submit = page.locator("#import-submit");

  // No comparison yet: nothing started, nothing enabled.
  assert.match(await page.locator("#progress").textContent(), /No comparison yet/);
  assert.equal(await submit.isDisabled(), true);
  assert.match(await page.locator("#import-note").textContent(), /complete export above/);

  // Sim -> Ctrl+C -> paste -> Import & simulate.
  const text = exportText();
  await field.fill(text);
  await enabled(page);
  assert.equal(imports.length, 0, "pasting alone must not import");
  assert.equal(await latest(page), null, "pasting alone must not start a job");
  await submit.click();
  await jobDone(page);
  assert.equal(await state(page), "complete");
  assert.deepEqual(await page.evaluate(() => window.observedJobStates), ["queued", "running", "complete"]);

  // The posted bytes are the field's text, with explicit settings.
  assert.equal(imports.length, 1);
  assert.equal(imports[0].body, text.replaceAll("\r\n", "\n"), "the export must be posted unchanged");
  assert.equal(imports[0].url.searchParams.get("rotation"), "fury");
  assert.equal(imports[0].url.searchParams.get("preset"), "unbuffed-v1");

  // Results come from the real worker and match the API.
  const job = await latest(page);
  assert.equal(job.state, "complete");
  assert.equal(job.import.request_id, reference.request_id);
  assert.equal(job.import.session_id, reference.session_id);
  assert.equal(job.import.candidate_item_id, reference.candidate.item.id);
  const formatted = await page.evaluate((dps) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(dps), job.placements.baseline.dps);
  assert.match(await page.locator("#placement-metrics").textContent(), new RegExp(`Current gear DPS${formatted.replace(".", "\\.")}`));
  assert.equal(await page.locator("#placement-metrics .placement-block").count(), 1, "a chest has exactly one placement");
  assert.equal(await page.locator("#results").isVisible(), true);
  await page.locator("#results details summary").click(); // reproduction details are collapsed by default
  assert.equal(await page.locator("#import-fingerprint").isVisible(), true);
  assert.equal(await page.locator("#import-fingerprint").textContent(), job.import.fingerprint);
  assert.match(await page.locator("#import-preset").textContent(), /preset unbuffed-v1/);
  assert.equal(await page.locator("#request-id").textContent(), reference.request_id);
  const finished = await importOutcome(page);
  assert.match(finished.status, /Import accepted/);
  assert.equal(finished.linkVisible, true);
  assert.equal(await field.inputValue(), text.replaceAll("\r\n", "\n"), "the draft survives a successful import");
  let firstID = job.id;

  // Importing the same export again links to the existing job; nothing new runs.
  await enabled(page);
  await submit.click();
  assert.match((await importOutcome(page)).status, /Already imported/);
  assert.equal((await latest(page)).id, firstID, "a duplicate must not start another job");
  assert.equal(await state(page), "complete");

  // A different preset for the same export runs as a new comparison beside the first; the draft stays.
  await page.locator("#cons-reference").click(); // the reference set (the preset menu is hidden behind the buttons)
  await submit.click();
  let shown = await importOutcome(page);
  assert.match(shown.status, /Import accepted/);
  await jobDone(page);
  const rerun = await latest(page);
  assert.notEqual(rerun.id, firstID, "other settings must run a new comparison");
  assert.equal(rerun.import.preset, "fury-reference-v1");
  assert.equal(await field.inputValue(), text.replaceAll("\r\n", "\n"));
  firstID = rerun.id; // the refusals below must leave this one as the latest
  await page.locator("#cons-none").click();

  // An unsupported candidate is refused as "not supported", with nothing queued.
  const ring = exportText((e) => { e.request_id = "ring-candidate-1"; e.candidate.equip_location = "INVTYPE_NECK"; });
  await field.fill(ring);
  await enabled(page);
  await submit.click();
  shown = await importOutcome(page);
  assert.match(shown.error, /Not supported yet: Only chest armor, rings, trinkets and weapons/);
  assert.equal((await latest(page)).id, firstID);
  assert.equal(await field.inputValue(), ring.replaceAll("\r\n", "\n"), "the draft survives a refusal");

  // Another class's real addon output is complete, reaches the worker, and is refused
  // with the chunk that plans it (not as "warrior only" by the addon).
  let mage = null;
  try { mage = execFileSync("lua5.1", ["addon/tests/run.lua", "--export-class", "MAGE"], { cwd: new URL("..", import.meta.url).pathname }).toString(); } catch { /* Lua is optional */ }
  if (mage) {
    await field.fill(mage);
    await enabled(page);
    await submit.click();
    shown = await importOutcome(page);
    assert.match(shown.error, /class or specialization cannot be simulated yet/);
    assert.match(await page.locator("#import-error").textContent(), /Mage is recognized but not verified yet \(planned in chunk 24\)/);
    assert.equal((await latest(page)).id, firstID, "a refused class must not create a job");
  }

  // Incomplete data can never become a successful simulation.
  const incomplete = exportText((e) => { e.request_id = "incomplete-1"; e.snapshot = { complete: false, missing_fields: ["character.talents"], unsupported_features: [] }; });
  await field.fill(incomplete);
  await page.waitForFunction(() => /incomplete/.test(document.getElementById("import-error-summary").textContent));
  assert.equal(await submit.isDisabled(), true);
  await field.press("Control+Enter"); // the service still refuses it
  assert.match((await importOutcome(page)).error, /incomplete; copy it again/);
  assert.equal((await latest(page)).id, firstID);

  // A new request imported with Ctrl+Enter, before any preview check, runs for real.
  const second = exportText((e) => { e.request_id = "second-request-1"; });
  await field.fill(second);
  await field.press("Control+Enter");
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete" && document.getElementById("request-id").textContent === "second-request-1", null, { timeout: 90_000 });
  const secondJob = await latest(page);
  assert.notEqual(secondJob.id, firstID);
  assert.equal(secondJob.import.request_id, "second-request-1");
  // The button and its note must agree with the status after a Ctrl+Enter import.
  await enabled(page);
  assert.doesNotMatch(await page.locator("#import-note").textContent(), /Paste a complete export/);

  // Reference consumables need Engineering 300; the headline says so.
  const noEngineering = exportText((e) => {
    e.request_id = "no-engineering-1";
    for (const profession of e.character.professions) if (profession.id === 202) profession.rank = 299;
  });
  await page.locator("#cons-reference").click(); // the reference set (the preset menu is hidden behind the buttons)
  await field.fill(noEngineering);
  await enabled(page);
  await submit.click();
  shown = await importOutcome(page);
  assert.match(shown.error, /needs Engineering 300/);
  assert.equal((await latest(page)).id, secondJob.id, "a refused import must not create a job");
  await page.locator("#cons-none").click();

  // The earlier export is still answered from memory, even though it is no longer the latest.
  await field.fill(text);
  await enabled(page);
  await submit.click();
  assert.match((await importOutcome(page)).status, /Already imported/);
  assert.equal(await page.locator("#request-id").textContent(), reference.request_id);
  assert.equal((await latest(page)).id, secondJob.id);

  // Reload restores the latest import job with its labels.
  await page.reload();
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete");
  await page.locator("#results details summary").click();
  assert.equal(await page.locator("#import-session").isVisible(), true);
  assert.equal(await page.locator("#request-id").textContent(), "second-request-1");

  // A ring is compared in both finger slots; the page shows one row per placement.
  const ringExport = exportText((e) => {
    e.request_id = "ring-real-1";
    e.candidate = { item: { id: 1116, link: "item:1116:0:0:0:0:0:0:0:60", enchant_id: 0, random_suffix_id: 0 }, equip_location: "INVTYPE_FINGER" };
  });
  await field.fill(ringExport);
  await field.press("Control+Enter");
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete" && document.getElementById("request-id").textContent === "ring-real-1", null, { timeout: 90_000 });
  assert.equal(await page.locator("#placement-metrics .placement-block").count(), 2);
  assert.match(await page.locator("#placement-metrics").textContent(), /Finger 1[\s\S]*Finger 2/);
  assert.equal(await page.locator("#placement-result").isVisible(), true);
  assert.equal(await page.locator("#single-result").isVisible(), false);

  // Pasting an Arms export selects the Arms rotation from its talents. Chosen back to
  // Fury by hand it is refused with the reason, and under Arms a two-handed candidate
  // is compared in the main hand only.
  const armsExport = (id) => { const copy = structuredClone(armsReference); copy.request_id = id; return JSON.stringify(copy, null, 2); };
  await field.fill(armsExport("arms-real-1"));
  await enabled(page);
  await page.waitForFunction(() => document.getElementById("rotation").value === "arms");
  assert.match(await page.locator("#rotation-note").textContent(), /Rotation set to Arms APL to match your Warrior talents \(\d+\/\d+\/\d+\)/);
  await page.locator("#rotation").selectOption("fury");
  assert.equal(await page.locator("#rotation-note").isVisible(), false, "a hand choice replaces the automatic one's note");
  await submit.click();
  shown = await importOutcome(page);
  // The service's own reason is the headline, so a rotation mix-up says what to choose instead.
  assert.match(shown.error, /look like Arms, not Fury; select the Arms rotation/);
  assert.doesNotMatch(shown.error, /not supported/i, "a rotation mix-up must not read as 'not supported'");
  await page.locator("#rotation").selectOption("arms");
  assert.equal(await page.locator("#preset").inputValue(), "unbuffed-v1");
  await page.locator("#cons-reference").click();
  assert.equal(await page.locator("#preset").inputValue(), "arms-reference-v1", "the reference preset follows the rotation");
  await page.locator("#cons-none").click();
  await field.press("Control+Enter"); // the same request ID as the refused attempt: the refusal recorded nothing
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete" && document.getElementById("request-id").textContent === "arms-real-1", null, { timeout: 90_000 });
  assert.equal(await page.locator("#placement-metrics .placement-block").count(), 1);
  assert.match(await page.locator("#placement-metrics").textContent(), /Arcanite Reaper/);
  assert.equal((await latest(page)).import.rotation, "arms");

  // History keeps earlier comparisons; opening one shows its result again.
  await page.locator("#history-title").click();
  await page.waitForFunction(() => document.querySelectorAll("#history-rows tr").length >= 3);
  assert.match(await page.locator("#history-rows").textContent(), /Arcanite Reaper|Ring of Pure Silver|Item /);
  await page.locator("#history-rows tr").nth(2).locator("button").click();
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete");
  assert.equal(await page.locator("#results").isVisible(), true);

  // Mobile layout: nothing overflows.
  await page.setViewportSize({ width: 390, height: 844 });
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  assert.ok(overflow <= 0, `horizontal overflow ${overflow}`);

  assert.deepEqual(problems, [], "no page or CSP errors");
  await context.close();
  return job;
}

// States the real engine cannot produce on demand are driven with synthetic
// responses: this checks the page's handling, not the service.
async function syntheticStates(real) {
  const info = real.import;
  const base = { ...real, result: undefined, placements: undefined, completed_at: new Date().toISOString() };
  const cases = [
    ["canceled", { ...base, state: "failed", error: { code: "simulation_canceled", message: "Service stopped." } }, /Canceled/, /canceled/],
    ["failed", { ...base, state: "failed", error: { code: "engine_process_failed", message: "Engine crashed." } }, /Failed/, /This request keeps this result/],
  ];
  for (const [name, job, badge, progress] of cases) {
    const { context, page, problems } = await open();
    await page.route("**/api/v1/comparison-jobs/latest", (route) => route.fulfill({ json: { job } }));
    await page.reload();
    await page.waitForFunction(() => document.getElementById("state").textContent !== "Ready");
    assert.match(await page.locator("#state").textContent(), badge, name);
    assert.match(await page.locator("#progress").textContent(), progress, name);
    assert.equal(await page.locator("#results").isVisible(), false);
    assert.deepEqual(problems, []);
    await context.close();
  }

  const refusals = [
    ["busy", { status: 503, headers: { "Retry-After": "1" }, json: { error: { code: "worker_busy", message: "8 comparisons are already waiting." } } }, /The queue is full: 8 comparisons are already waiting/],
    ["unavailable", { status: 503, json: { error: { code: "worker_unavailable", message: "No engine." } } }, /simulator is unavailable/],
    ["network", null, /may or may not have been accepted/],
  ];
  for (const [name, response, expected] of refusals) {
    const { context, page, problems } = await open();
    await page.route("**/api/v1/imports*", (route) => (response ? route.fulfill(response) : route.abort("failed")));
    const text = exportText((e) => { e.request_id = `synthetic-${name}`; });
    await page.locator("#export-text").fill(text);
    await enabled(page);
    await page.locator("#import-submit").click();
    const shown = await importOutcome(page);
    assert.match(shown.error, expected, name);
    assert.equal(await page.locator("#export-text").inputValue(), text.replaceAll("\r\n", "\n"), `${name}: the draft must be kept`);
    assert.deepEqual(problems.filter((message) => !/Failed to load resource/.test(message)), [], name);
    await context.close();
  }

  // A finished duplicate is rendered from the response, not from /latest.
  const { context, page, problems } = await open();
  const finished = { ...real, import: info };
  await page.route("**/api/v1/imports*", (route) => route.fulfill({ status: 200, json: { job: finished, duplicate: true } }));
  await page.locator("#export-text").fill(exportText());
  await enabled(page);
  await page.locator("#import-submit").click();
  assert.match((await importOutcome(page)).status, /Already imported/);
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete");
  assert.equal(await page.locator("#request-id").textContent(), real.placements.request_id);
  assert.deepEqual(problems, []);
  await context.close();
}

try {
  const real = await realWorkflow();
  await syntheticStates(real);
  console.log(JSON.stringify({ status: "passed", engine_revision: real.import.engine_revision,
    baseline_dps: real.placements.baseline.dps, variants: real.placements.variants.map((v) => ({ placement: v.placement, dps: v.result.dps, outcome: v.difference.outcome })),
    checks: ["waiting for export", "paste does not import", "import & simulate runs a real comparison", "queued/running/complete events",
      "posted bytes unchanged + explicit settings", "results match the API", "duplicate links to existing job", "other preset runs again",
      "unsupported candidate refused", "incomplete export refused", "another class is named and refused with its chunk", "Ctrl+Enter imports unchecked text", "older import answered from memory",
      "reload restores import labels", "real ring import shows both finger placements", "Arms export selects Arms from its talents", "Arms export refused under Fury with a reason", "real Arms two-hander import compared in the main hand", "reference preset follows the rotation", "history lists earlier comparisons and opens one", "mobile layout", "canceled state", "failed state", "full queue refusal", "worker unavailable refusal",
      "network loss", "finished duplicate rendered from response", "no page or CSP errors"] }, null, 2));
} finally {
  await browser.close();
}
