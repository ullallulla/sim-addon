"use strict";

const byId = (id) => document.getElementById(id);
const number = (value) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value);
const signed = (value) => `${value > 0 ? "+" : ""}${number(value)}`;
let workerReady = false;
let busy = false;
let importing = false;
let stream;
let currentJob;
let screenshotTimer;
let screenshotRequest;
let pageHidden = false;

function renderTransport(transport) {
  const latest = transport?.transfers?.[0] || transport?.latest;
  const state = latest?.state || "waiting";
  byId("snapshot-state").textContent = { waiting: "Waiting", receiving: "Receiving", complete: "Received", unsupported: "Unsupported", failed: "Failed", expired: "Expired" }[state] || state;
  byId("snapshot-state").dataset.state = state === "complete" ? "complete" : state === "receiving" ? "running" : state === "waiting" ? "idle" : "failed";
  byId("snapshot-status").textContent = latest
    ? `${latest.request_id} · ${latest.received_frames}/${latest.total_frames} frames · ${number(latest.payload_bytes)} bytes · attempt ${latest.attempt}`
    : "No snapshot frames received.";
  const missing = latest?.missing_frames || [];
  byId("snapshot-missing").textContent = missing.length
    ? `Missing frames: ${missing.slice(0, 24).join(", ")}${missing.length > 24 ? ` and ${missing.length - 24} more` : ""}. Use /needsim transfer resend.` : "";
  byId("snapshot-missing").hidden = missing.length === 0;
  byId("snapshot-error").textContent = latest?.error || (state === "complete" || state === "unsupported" ? "" : transport?.last_error ? `Recent frame error: ${transport.last_error}` : "");
  byId("snapshot-error").hidden = !byId("snapshot-error").textContent;
  byId("snapshot-json").hidden = !(transport?.completed || transport?.unsupported);
}

async function refreshScreenshots() {
  if (pageHidden || screenshotRequest) return;
  clearTimeout(screenshotTimer);
  const controller = new AbortController();
  screenshotRequest = controller;
  const timeout = setTimeout(() => controller.abort(), 5000);
  try {
    const status = await jsonRequest("/api/v1/screenshots", { signal: controller.signal });
    renderTransport(status.transport);
    byId("screenshot-state").textContent = { disabled: "Disabled", watching: "Watching", unavailable: "Unavailable", stopped: "Stopped" }[status.state] || status.state;
    byId("screenshot-state").dataset.state = status.state === "watching" ? "complete" : "idle";
    byId("screenshot-status").textContent = status.state === "disabled"
      ? "Start the service with -screenshots-dir pointing to your WoW Screenshots folder."
      : status.state === "watching"
        ? `${status.received} test capture${status.received === 1 ? "" : "s"} received. ${status.pending ? `${status.pending} screenshot${status.pending === 1 ? "" : "s"} pending.` : "Waiting for new screenshots."}`
        : status.error || "The screenshot receiver has stopped.";
    byId("screenshot-directory").textContent = status.directory || "";
    byId("screenshot-directory").hidden = !status.directory;
    byId("screenshot-warning").textContent = [status.warning, status.last_failure].filter(Boolean).join(" ");
    byId("screenshot-warning").hidden = !byId("screenshot-warning").textContent;
    byId("screenshot-latest").hidden = !status.latest;
    if (status.latest) {
      byId("screenshot-payload").textContent = status.latest.payload;
      byId("screenshot-receipt").textContent = `${status.latest.filename} · received ${new Date(status.latest.received_at).toLocaleString()} · capture ${status.latest.sequence}`;
    }
  } catch (error) {
    if (!pageHidden) {
      byId("screenshot-state").textContent = "Disconnected";
      byId("screenshot-state").dataset.state = "idle";
      byId("screenshot-status").textContent = `Cannot reach the screenshot receiver. Retrying automatically. ${error.message}`;
    }
  } finally {
    clearTimeout(timeout);
    screenshotRequest = undefined;
    if (!pageHidden) screenshotTimer = setTimeout(refreshScreenshots, 1000);
  }
}

async function jsonRequest(path, options) {
  const response = await fetch(path, { cache: "no-store", ...options });
  const data = await response.json();
  if (!response.ok) throw new Error(data.error?.message || `Request failed (${response.status}).`);
  return data;
}

function updateButton() {
  byId("import").disabled = !workerReady || busy || importing;
}

function showError(message) {
  byId("error").textContent = message;
  byId("error").hidden = !message;
}

function renderJob(job) {
  if (currentJob?.id === job.id && currentJob.sequence > job.sequence) return;
  currentJob = job;
  busy = job.state === "queued" || job.state === "running";
  updateButton();
  byId("state").textContent = job.state[0].toUpperCase() + job.state.slice(1);
  byId("state").dataset.state = job.state;
  const stages = ["queued", "running", "complete"];
  const active = stages.indexOf(job.state);
  document.querySelectorAll("[data-step]").forEach((step, index) => {
    step.classList.toggle("active", index === active);
    step.classList.toggle("done", active > index);
    if (index === active) step.setAttribute("aria-current", "step");
    else step.removeAttribute("aria-current");
  });
  byId("progress").textContent = {
    queued: "Fixture accepted. Waiting to start the local worker…",
    running: "Running the baseline and candidate with identical simulation settings…",
    complete: "Both simulations completed successfully.",
    failed: "The comparison failed. You can import the fixture again to retry.",
  }[job.state];
  showError(job.error ? `${job.error.message} (${job.error.code})` : "");
  byId("results").hidden = job.state !== "complete" || !job.result;
  if (job.state !== "complete" || !job.result) return;
  const result = job.result;
  byId("baseline-dps").textContent = number(result.baseline.dps);
  byId("candidate-dps").textContent = number(result.candidate.dps);
  byId("baseline-item").textContent = result.baseline_item.name;
  byId("candidate-item").textContent = result.candidate_item.name;
  byId("difference").textContent = `${signed(result.difference.absolute)} (${result.difference.percentage === null ? "N/A" : `${signed(result.difference.percentage)}%`})`;
  byId("outcome").textContent = { upgrade: "Upgrade", downgrade: "Downgrade", inconclusive: "Inconclusive — interval includes zero" }[result.difference.outcome];
  const maxDPS = Math.max(result.baseline.dps, result.candidate.dps, 1) * 1.1;
  for (const variant of ["baseline", "candidate"]) {
    byId(`${variant}-bar`).max = maxDPS;
    byId(`${variant}-bar`).value = result[variant].dps;
    byId(`${variant}-bar`).textContent = `${number(result[variant].dps)} DPS`;
    byId(`${variant}-chart-value`).textContent = number(result[variant].dps);
  }
  const interval = result.difference.uncertainty.confidence_interval;
  byId("uncertainty").textContent = `Conservative approximate 95% interval for the difference: ${signed(interval.lower)} to ${signed(interval.upper)} DPS.`;
  byId("result-context").textContent = `${number(result.baseline.iterations)} iterations per variant · replacement slot: ${result.slot} · candidate as dropped, unenchanted. Same talents, rotation, encounter, buffs and seed. Sampling uncertainty only.`;
  byId("completed").textContent = `Completed ${new Date(job.completed_at).toLocaleString()} · ${number(result.elapsed_ms / 1000)} seconds`;
  byId("revision").textContent = result.engine_revision;
  byId("request-id").textContent = result.request_id;
  byId("comparison-id").textContent = result.comparison_id;
  byId("request-path").textContent = result.artifacts.request;
  byId("summary-path").textContent = result.artifacts.summary;
}

function followJob(job) {
  stream?.close();
  renderJob(job);
  if (!busy) return;
  const connection = new EventSource(`/api/v1/comparison-jobs/${encodeURIComponent(job.id)}/events`);
  stream = connection;
  connection.addEventListener("job", (event) => {
    const update = JSON.parse(event.data);
    renderJob(update);
    if (update.state === "complete" || update.state === "failed") connection.close();
  });
  connection.onopen = () => showError("");
  connection.onerror = async () => {
    showError("Progress connection interrupted. Reconnecting automatically…");
    // A retained snapshot also recovers after a server restart or a newer job.
    try {
      const latest = await jsonRequest("/api/v1/comparison-jobs/latest");
      if (stream !== connection) return;
      if (!latest.job) {
        connection.close();
        busy = false;
        byId("state").textContent = "Interrupted";
        byId("state").dataset.state = "failed";
        byId("progress").textContent = "The service restarted. Import the fixture to run a new comparison.";
        updateButton();
      } else if (latest.job.id !== job.id || latest.job.state === "complete" || latest.job.state === "failed") {
        followJob(latest.job);
      }
    } catch { /* EventSource retries while the service is unavailable. */ }
  };
}

async function refreshWorker() {
  try {
    const health = await jsonRequest("/healthz");
    workerReady = health.simulation_available;
    byId("worker").textContent = workerReady
      ? `Worker ready · WoWSims Forever ${health.worker.engine_revision.slice(0, 12)} · ${health.worker.target}`
      : `Worker unavailable. ${health.worker_error?.message || "Run needsim engine build, then restart the service."}`;
  } catch (error) {
    workerReady = false;
    byId("worker").textContent = `Cannot connect to the local service. ${error.message}`;
  }
  updateButton();
}

byId("import").addEventListener("click", async () => {
  importing = true;
  updateButton();
  showError("");
  try {
    const fixture = await jsonRequest("/api/v1/fixtures/warrior-chest");
    const job = await jsonRequest("/api/v1/comparison-jobs", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(fixture),
    });
    followJob(job);
  } catch (error) {
    showError(error.message);
    await refreshWorker();
  } finally {
    importing = false;
    updateButton();
  }
});

async function initialize() {
  // Restore the active/latest job before enabling another import.
  importing = true;
  try {
    const latest = await jsonRequest("/api/v1/comparison-jobs/latest");
    if (latest.job) followJob(latest.job);
  } catch (error) {
    showError(error.message);
  }
  await refreshWorker();
  importing = false;
  updateButton();
}

window.addEventListener("pagehide", () => {
  pageHidden = true;
  clearTimeout(screenshotTimer);
  screenshotRequest?.abort();
  stream?.close();
});
window.addEventListener("pageshow", () => { pageHidden = false; refreshScreenshots(); });
refreshScreenshots();
initialize();
