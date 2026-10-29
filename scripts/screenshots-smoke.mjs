// Starts an isolated real service and tests filesystem -> decoder -> dashboard.
// Usage: node scripts/screenshots-smoke.mjs /absolute/path/to/needsim
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { copyFile, mkdtemp, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const { chromium } = await import(process.env.PLAYWRIGHT_MODULE || "playwright");
const directory = await mkdtemp(join(tmpdir(), "needsim-screenshot-smoke-"));
const service = spawn(resolve(process.argv[2] || "bin/needsim"), [
  "serve", "-no-engine", "-listen", "127.0.0.1:0", "-screenshots-dir", directory,
], { stdio: ["ignore", "pipe", "pipe"] });
let output = "";
service.stdout.on("data", (chunk) => { output += chunk; });
service.stderr.on("data", (chunk) => { output += chunk; });
let browser;
try {
  const address = await new Promise((resolve, reject) => {
    const deadline = setTimeout(() => reject(new Error(`Service did not start: ${output}`)), 10000);
    service.once("error", (error) => { clearTimeout(deadline); reject(error); });
    service.once("exit", () => { clearTimeout(deadline); reject(new Error(output)); });
    service.stdout.on("data", () => {
      const match = output.match(/listening at (http:\/\/127\.0\.0\.1:\d+)/);
      if (match) { clearTimeout(deadline); resolve(match[1]); }
    });
  });
  browser = await chromium.launch({ headless: true, ...(process.env.BROWSER_EXECUTABLE ? { executablePath: process.env.BROWSER_EXECUTABLE } : {}) });
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(address);
  await page.waitForFunction(() => document.getElementById("screenshot-state").textContent === "Watching");
  assert.equal(await page.locator("#screenshot-latest").isVisible(), false);
  assert.equal(await page.locator("#import").isDisabled(), true);
  // A paused partial write and corrupt image cannot create a receipt or job.
  const data = await readFile(new URL("../screenshots/testdata/needsim-test.jpg", import.meta.url));
  await writeFile(join(directory, "partial.jpg"), data.subarray(0, data.length / 2));
  await writeFile(join(directory, "corrupt.jpg"), "not an image");
  await page.waitForFunction(async () => (await (await fetch("/api/v1/screenshots")).json()).pending === 2);
  await page.waitForTimeout(1100);
  assert.equal(await page.locator("#screenshot-latest").isVisible(), false);
  const fixture = new URL("../screenshots/testdata/needsim-test.jpg", import.meta.url);
  await copyFile(fixture, join(directory, "WoWScrnShot.jpg"));
  await page.waitForFunction(() => document.getElementById("screenshot-payload").textContent === "NEEDSIM:TEST:1:HELLO-WOW");
  await writeFile(join(directory, "partial.jpg"), data);
  await copyFile(fixture, join(directory, "duplicate.jpg"));
  await page.waitForFunction(async () => {
    const status = await (await fetch("/api/v1/screenshots")).json();
    return status.received === 1 && status.duplicates === 2 && status.failed === 1 && status.pending === 0;
  });
  assert.equal(await page.evaluate(async () => (await (await fetch("/api/v1/comparison-jobs/latest")).json()).job), null);
  assert.deepEqual(await readFile(join(directory, "WoWScrnShot.jpg")), data);
  if (process.argv[3]) {
    const fixtures = resolve(process.argv[3]);
    const frames = (await readdir(fixtures)).filter((name) => /^frame-\d+\.jpg$/.test(name)).sort();
    assert.ok(frames.length > 1);
    for (const name of frames.slice(1).reverse()) await copyFile(join(fixtures, name), join(directory, `multipart-${name}`));
    await page.waitForFunction(async (count) => {
      const status = await (await fetch("/api/v1/screenshots")).json();
      return status.pending === 0 && status.transport.frames === count - 1;
    }, frames.length);
    assert.equal(await page.evaluate(async () => (await (await fetch("/api/v1/snapshots/latest")).json()).snapshot), null);
    await page.waitForFunction(() => document.getElementById("snapshot-state").textContent === "Receiving");
    assert.match(await page.locator("#snapshot-missing").textContent(), /Missing frames: 1\./);
    await copyFile(join(fixtures, frames[0]), join(directory, `multipart-${frames[0]}`));
    await page.waitForFunction(() => document.getElementById("snapshot-state").textContent === "Received");
    const snapshot = await page.evaluate(async () => (await (await fetch("/api/v1/snapshots/latest")).json()).snapshot);
    assert.equal(snapshot.state, "complete");
    assert.deepEqual(snapshot.request, JSON.parse(await readFile(join(fixtures, "request.json"), "utf8")));
    for (const name of frames) await copyFile(join(fixtures, name), join(directory, `resend-${name}`));
    await page.waitForFunction(async (count) => {
      const status = await (await fetch("/api/v1/screenshots")).json();
      return status.pending === 0 && status.transport.completed === 1 && status.transport.duplicates >= count;
    }, frames.length);
    assert.equal(await page.evaluate(async () => (await (await fetch("/api/v1/comparison-jobs/latest")).json()).job), null);
    assert.equal(await page.locator("#snapshot-json").isVisible(), true);
  }
  await page.reload();
  await page.waitForFunction(() => document.getElementById("screenshot-payload").textContent === "NEEDSIM:TEST:1:HELLO-WOW");
  if (process.argv[3]) await page.waitForFunction(() => document.getElementById("snapshot-state").textContent === "Received");
  await page.setViewportSize({ width: 390, height: 844 });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);
  assert.deepEqual(errors, []);
  console.log(JSON.stringify({ status: "passed", checks: ["real folder watcher and QR decoder", "partial writes", "corrupt image recovery", "content deduplication", "no simulations", "reload", "mobile layout", "untouched screenshot", ...(process.argv[3] ? ["multipart Lua renderer JPGs", "out-of-order and missing frames", "exact full snapshot", "logical request deduplication"] : [])] }, null, 2));
} finally {
  await browser?.close();
  if (service.exitCode === null && service.signalCode === null) {
    service.kill("SIGTERM");
    await once(service, "exit");
  }
  await rm(directory, { recursive: true, force: true });
}
