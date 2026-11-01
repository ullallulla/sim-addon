"use strict";

const byId = (id) => document.getElementById(id);
const number = (value) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value);
const signed = (value) => `${value > 0 ? "+" : ""}${number(value)}`;
let workerReady = false;
let busy = false;
let importing = false;
let stream;
let currentJob;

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

// ---- Import from WoW: paste, validate (never simulate) -------------------------
// This panel only checks the export through the validation-only API. Chunk 11 added
// POST /api/v1/imports; chunk 12 connects the button and flips this flag. Validation
// never depends on the worker.
const importAvailable = false;
const MAX_EXPORT_BYTES = 256 * 1024;
const VALIDATE_DELAY_MS = 300;
const MAX_LISTED = 8;
let validateTimer;
let validateSeq = 0;
let validateController;

const exportBytes = (text) => new TextEncoder().encode(text).length;

function resetImportView() {
  byId("import-status").hidden = true;
  byId("import-status").className = "";
  byId("import-error").hidden = true;
  byId("import-issues").replaceChildren();
  byId("import-context").hidden = true;
}

function showImportStatus(message, ok) {
  resetImportView();
  byId("import-status").textContent = message;
  byId("import-status").className = ok ? "ok" : "";
  byId("import-status").hidden = false;
}

function showImportError(summary, details = []) {
  resetImportView();
  byId("import-error-summary").textContent = summary;
  const list = byId("import-issues");
  for (const detail of details.slice(0, MAX_LISTED)) {
    const item = document.createElement("li");
    item.textContent = detail;
    list.append(item);
  }
  if (details.length > MAX_LISTED) {
    const item = document.createElement("li");
    item.textContent = `…and ${details.length - MAX_LISTED} more.`;
    list.append(item);
  }
  byId("import-error").hidden = false;
}

function candidateName(candidate) {
  const link = candidate?.item?.link;
  const named = typeof link === "string" ? link.match(/\[(.+?)\]/) : null;
  return named ? named[1] : `item ${candidate?.item?.id ?? "unknown"}`;
}

function stringList(value) {
  return Array.isArray(value) ? value.filter((entry) => typeof entry === "string") : [];
}

function parsedExport(text) {
  try { return JSON.parse(text); } catch { return null; }
}

function showValidExport(text, result) {
  const parsed = parsedExport(text);
  showImportStatus("Valid export. Engine support is checked when you import it.", true);
  const character = parsed?.character;
  byId("ctx-candidate").textContent = parsed ? `${candidateName(parsed.candidate)} · ${parsed.candidate?.equip_location ?? "slot unknown"}` : "Not shown";
  byId("ctx-character").textContent = character ? `${character.class} · level ${character.level} · ${character.id}` : "Not shown";
  byId("ctx-captured").textContent = parsed?.captured_at ?? "Not shown";
  byId("ctx-request").textContent = result.request_id;
  byId("ctx-session").textContent = parsed?.session_id ?? "Not shown";
  byId("import-context").hidden = false;
}

function incompleteReasons(parsed) {
  return [...stringList(parsed?.snapshot?.missing_fields).map((name) => `Missing: ${name}`),
    ...stringList(parsed?.snapshot?.unsupported_features).map((name) => `Unsupported: ${name}`)];
}

function incompleteNotes(parsed) {
  return stringList(parsed?.snapshot?.unsupported_features).includes("loot_ui_test_only")
    ? ["This is a /needsim testroll diagnostic, not a real loot roll."] : [];
}

function describeServerError(status, error, text) {
  const detail = error?.message ? [`Service message: ${error.message}`] : [];
  const issues = (error?.issues || []).map((issue) => `${issue.path}: ${issue.message}`);
  const parsed = parsedExport(text);
  switch (error?.code) {
    case "invalid_json":
      return ["This does not look like a complete NeedSim export. It may be cut off; copy it again using Select all in the WoW window.", detail];
    case "request_too_large":
      return [`The export is larger than the ${MAX_EXPORT_BYTES / 1024} KiB limit.`, detail];
    case "unsupported_protocol_version":
      return [`This export uses protocol version ${parsed?.protocol_version ?? "unknown"}; only version 1 is supported. Update the addon and service together.`, detail];
    case "incomplete_snapshot":
    case "unsupported_features":
      return ["The export is incomplete; copy it again.", [...incompleteNotes(parsed), ...(incompleteReasons(parsed).length ? [] : detail)].concat(incompleteReasons(parsed))];
    case "invalid_request": {
      if ((error.issues || []).some((issue) => issue.path === "client.product")) {
        return ["This export came from a Retail client; only WoW Forever exports are supported.", issues.length ? issues : detail];
      }
      // The addon omits a field it could not read and marks the snapshot incomplete;
      // that is "copy it again", not a format problem.
      if (parsed?.snapshot?.complete === false) {
        return ["The export is incomplete; copy it again.", [...incompleteNotes(parsed), ...incompleteReasons(parsed), ...issues]];
      }
      return ["The export does not match the NeedSim v1 format.", issues.length ? issues : detail];
    }
    default:
      return [status === 403 || status === 415 ? "The local service refused the request." : `The export could not be checked (HTTP ${status}).`, detail];
  }
}

async function validateExport() {
  clearTimeout(validateTimer);
  const text = byId("export-text").value;
  const sequence = ++validateSeq;
  validateController?.abort();
  if (!text.trim()) {
    resetImportView();
    return;
  }
  // Compare bytes, not characters: the service limit is 256 KiB of UTF-8.
  if (exportBytes(text) > MAX_EXPORT_BYTES) {
    showImportError(`The export is larger than the ${MAX_EXPORT_BYTES / 1024} KiB limit, so it was not sent. Copy it again from the WoW window.`);
    return;
  }
  showImportStatus("Checking export…", false);
  const controller = new AbortController();
  validateController = controller;
  try {
    // Send the field's text unchanged: the service must see exactly what an
    // import would, and re-serializing would hide duplicate keys.
    const response = await fetch("/api/v1/validate", {
      method: "POST", cache: "no-store", signal: controller.signal,
      headers: { "Content-Type": "application/json" }, body: text,
    });
    const data = await response.json().catch(() => null);
    if (sequence !== validateSeq) return;
    if (response.ok && data?.valid) showValidExport(text, data);
    else {
      const [summary, details] = describeServerError(response.status, data?.error, text);
      showImportError(summary, details);
    }
  } catch (error) {
    if (sequence !== validateSeq || error.name === "AbortError") return;
    showImportError("Cannot reach the local NeedSim service. Check that it is still running; your pasted text is kept.");
  }
}

function scheduleValidation() {
  clearTimeout(validateTimer);
  // Invalidate any check already in flight: its answer is about older text.
  validateSeq++;
  validateController?.abort();
  // A result describes the text that was checked; never leave it showing for edited text.
  if (byId("export-text").value.trim()) showImportStatus("Checking export…", false);
  else resetImportView();
  validateTimer = setTimeout(validateExport, VALIDATE_DELAY_MS);
}

async function submitImport() {
  await validateExport();
  // Submission stays disabled until chunk 12 connects POST /api/v1/imports.
  if (!importAvailable) return;
}

async function pasteFromClipboard() {
  try {
    const text = await navigator.clipboard.readText();
    if (!text.trim()) {
      showImportError("The clipboard is empty. Copy the export in WoW first, or click the field and press Ctrl+V.");
      return;
    }
    byId("export-text").value = text;
    await validateExport(); // Setting value fires no input event.
  } catch {
    showImportError("Clipboard access was denied or is unavailable. Click the field above and press Ctrl+V instead.");
  }
}

function initializeImport() {
  const field = byId("export-text");
  field.addEventListener("input", scheduleValidation);
  field.addEventListener("keydown", (event) => {
    if ((event.ctrlKey || event.metaKey) && event.key === "Enter") {
      event.preventDefault(); // Do not insert a newline into the export.
      submitImport();
    }
  });
  byId("import-submit").addEventListener("click", submitImport);
  byId("export-clear").addEventListener("click", () => {
    field.value = "";
    validateSeq++;
    validateController?.abort();
    resetImportView();
    field.focus();
  });
  const canRead = window.isSecureContext && typeof navigator.clipboard?.readText === "function";
  byId("paste-clipboard").disabled = !canRead;
  byId("paste-clipboard").addEventListener("click", pasteFromClipboard);
  byId("import-submit").disabled = !importAvailable;
  byId("import-note").textContent = (importAvailable ? "" : "Import & simulate is not connected yet: pasting only checks that the export is complete, and nothing is simulated. ")
    + (canRead ? "Press Ctrl+V in the field, or use Paste from clipboard." : "Clipboard button unavailable in this browser context: click the field and press Ctrl+V.");
}

window.addEventListener("pagehide", () => stream?.close());
initializeImport();
initialize();
