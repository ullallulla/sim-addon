// Optional browser check against an already running service with a real worker.
// Install Playwright separately; no browser dependency is needed by the service.
import assert from "node:assert/strict";

const playwright = await import(process.env.PLAYWRIGHT_MODULE || "playwright");
const { chromium } = playwright.default || playwright;
const address = process.argv[2] || "http://127.0.0.1:7331";
const browser = await chromium.launch({
  headless: true,
  ...(process.env.BROWSER_EXECUTABLE ? { executablePath: process.env.BROWSER_EXECUTABLE } : {}),
});

try {
  const page = await browser.newPage();
  page.setDefaultTimeout(65_000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (message) => {
    if (message.type() === "error" && /content security policy|refused to/i.test(message.text())) errors.push(message.text());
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
  // ?dev shows the development fixture panel this check drives, whatever version the service reports.
  await page.goto(new URL("/?dev", address).href);
  const run = page.getByRole("button", { name: "Import fixture & run" });
  await run.waitFor();
  await page.waitForFunction(() => !document.getElementById("import").disabled);
  await run.click();
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete");
  assert.equal(await page.locator("#results").isVisible(), true);
  assert.equal(await page.locator("#error").isVisible(), false);
  assert.deepEqual(await page.evaluate(() => window.observedJobStates), ["queued", "running", "complete"]);
  const snapshot = await page.evaluate(async () => (await (await fetch("/api/v1/comparison-jobs/latest")).json()).job);
  assert.equal(snapshot.result.status, "complete");
  assert.equal(snapshot.result.baseline.iterations, 1000);
  assert.equal(snapshot.result.candidate.iterations, 1000);
  for (const variant of ["baseline", "candidate"]) {
    const displayed = await page.locator(`#${variant}-dps`).textContent();
    const expected = await page.evaluate((dps) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(dps), snapshot.result[variant].dps);
    assert.equal(displayed, expected);
    assert.equal(await page.locator(`#${variant}-bar`).getAttribute("value"), String(snapshot.result[variant].dps));
  }
  await page.reload();
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "complete");
  assert.equal(await page.locator("#comparison-id").textContent(), snapshot.result.comparison_id);
  await page.setViewportSize({ width: 390, height: 844 });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);

  // Let the real worker reject an unknown item, then restore its failed job.
  const failed = await page.evaluate(async () => {
    const fixture = await (await fetch("/api/v1/fixtures/warrior-chest")).json();
    fixture.candidate.item_id = 2147483647;
    return (await fetch("/api/v1/comparison-jobs", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(fixture) })).json();
  });
  assert.ok(failed.id);
  await page.reload();
  await page.waitForFunction(() => document.getElementById("state").dataset.state === "failed");
  assert.equal(await page.locator("#results").isVisible(), false);
  assert.equal(await page.locator("#error").isVisible(), true);
  assert.match(await page.locator("#error").textContent(), /armor_candidate/);
  await page.waitForFunction(() => !document.getElementById("import").disabled);
  assert.deepEqual(errors, []);
  console.log(JSON.stringify({
    status: "passed", engine_revision: snapshot.result.engine_revision,
    baseline_dps: snapshot.result.baseline.dps, candidate_dps: snapshot.result.candidate.dps,
    difference: snapshot.result.difference, checks: ["real worker", "queued/running/complete events", "reload", "mobile layout", "failed job"],
  }, null, 2));
} finally {
  await browser.close();
}
