"use strict";

const byId = (id) => document.getElementById(id);
const previewLayout = new URLSearchParams(window.location?.search || "").has("preview");
if (previewLayout) {
  const styles = document.createElement("link");
  styles.rel = "stylesheet";
  styles.href = "/mockup/preview.css";
  const script = document.createElement("script");
  script.src = "/mockup/preview.js";
  document.head.append(styles, script);
}
const number = (value) => new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value);
const signed = (value) => `${value > 0 ? "+" : ""}${number(value)}`;
let workerReady = false;
let bulkAvailable = false;
let bulkMaxCombinations = 500000;
let workerChecked = false; // until the first health answer, the page says nothing about the simulator
let pageStarted = false; // set once the first load has run, so a recovery reloads only what a restart lost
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
  byId("import").disabled = !workerReady || busy || importing || submitting;
  updateImportButton();
  updateBulkSubmitButton();
  if (typeof syncSettingsDrawerControls === "function") syncSettingsDrawerControls();
}

// An error says what happened and what to do in words; a code, when there is one, follows as a quieter line for bug
// reports, never as the message itself.
function showError(message, code = "") {
  const box = byId("error");
  box.replaceChildren(message);
  if (message && code) {
    const line = document.createElement("span");
    line.className = "error-code";
    line.textContent = `Code for a bug report: ${code}`;
    box.append(line);
  }
  box.hidden = !message;
}

function showImportDetails(info) {
  document.querySelectorAll("[data-import-only]").forEach((element) => { element.hidden = !info; });
  if (!info) return;
  byId("import-session").textContent = info.session_id;
  byId("import-character").textContent = info.character_id;
  byId("import-captured").textContent = info.captured_at;
  byId("import-preset").textContent = `rotation ${info.rotation} · preset ${info.preset} · ${summarizeOptions(info.options)} · adapter v${info.adapter_version}`;
  byId("import-fingerprint").textContent = info.fingerprint;
  byId("import-engine-sha").textContent = info.engine_sha256;
}

let lastShown = ""; // id:state of the job last rendered, so each change refreshes the queue once

// Time since the comparison was queued or started, ticking each second while it waits or runs, so a slow comparison
// never looks stuck. The service reports no per-run progress, so none is invented.
let elapsedTimer;
function showElapsed(job) {
  clearInterval(elapsedTimer);
  const line = byId("elapsed");
  const since = job.state === "running" ? job.started_at : job.state === "queued" ? job.queued_at : null;
  if (!since) {
    line.hidden = true;
    return;
  }
  const started = new Date(since).getTime();
  const tick = () => {
    const seconds = Math.max(0, Math.round((Date.now() - started) / 1000));
    const text = seconds < 60 ? `${seconds} s` : `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
    line.textContent = `${job.state === "running" ? "Running for" : "Waiting for"} ${text}.`;
  };
  tick();
  line.hidden = false;
  elapsedTimer = setInterval(tick, 1000);
}

function renderJob(job) {
  if (currentJob?.id === job.id && currentJob.sequence > job.sequence) return;
  currentJob = job;
  byId("comparison-empty").hidden = true;
  busy = job.state === "queued" || job.state === "running";
  updateButton();
  // Canceled is a failed job stopped by shutdown or the time limit; show it as its own state.
  const canceled = job.state === "failed" && (job.error?.code === "simulation_canceled" || job.error?.code === "interrupted");
  const everyOutcome = (outcome) => job.state === "complete" && (job.result?.difference?.outcome === outcome ||
    Boolean(job.placements?.variants.length && job.placements.variants.every((variant) => variant.difference.outcome === outcome)));
  byId("state").textContent = canceled ? "Canceled" : everyOutcome("inconclusive") ? "Inconclusive" : everyOutcome("same") ? "Same"
    : job.state[0].toUpperCase() + job.state.slice(1);
  byId("state").dataset.state = job.state;
  const stages = ["queued", "running", "complete"];
  const active = stages.indexOf(job.state);
  const imported = Boolean(job.import);
  const isBulk = job.kind === "bulk" || Boolean(job.bulk);
  document.querySelectorAll("[data-step]").forEach((step, index) => {
    step.classList.toggle("active", index === active);
    step.classList.toggle("done", active > index);
    if (index === active) step.setAttribute("aria-current", "step");
    else step.removeAttribute("aria-current");
  });
  byId("bulk-progress-box").hidden = !(isBulk && job.state === "running");
  if (isBulk && job.state === "running" && job.progress) renderBulkProgress(job.progress);
  byId("progress").textContent = isBulk ? {
    queued: `Gear Optimizer run accepted (${number(job.bulk_meta?.combinations || 0)} combinations). Starts when runs ahead finish…`,
    running: `Simulating ${number(job.bulk_meta?.combinations || 0)} gear combinations to find the highest DPS…`,
    complete: `Finished: evaluated ${number(job.bulk?.combinations || 0)} gear combinations and ranked the highest-DPS loadouts.`,
    failed: canceled
      ? "The Gear Optimizer run was canceled. Press Find highest DPS to run it again."
      : "The Gear Optimizer run failed. Check the error below and try again.",
  }[job.state] : {
    queued: imported ? "Export accepted. It starts when the comparisons ahead of it finish…" : "Fixture accepted. It starts when the comparisons ahead of it finish…",
    running: "Simulating your current gear, then the item in each slot it fits, with the same settings…",
    complete: "Finished: your current gear and every slot the item fits were simulated.",
    failed: canceled
      ? (job.error?.message === "Canceled." || job.error?.message === "Canceled before it started." ? "The comparison was canceled. Import the same export again to run it." :
        imported ? "The comparison was canceled (the service stopped or the time limit passed). Import the same export again to retry it." : "The comparison was canceled. You can import the fixture again to retry.")
      : (imported ? "The comparison failed. Pasting the same export again shows this same result; to try again, click Sim on the roll in WoW for a fresh export." : "The comparison failed. You can import the fixture again to retry."),
  }[job.state];
  byId("job-cancel").hidden = !(job.state === "queued" || job.state === "running");
  showElapsed(job);
  const shown = `${job.id}:${job.state}`;
  if (shown !== lastShown) {
    lastShown = shown;
    loadHistory(); // the queue, and the history once it finishes
  }
  updateQueueViews();
  markShownJob();
  showImportDetails(job.import);
  showError(job.error?.message || "", job.error?.code || "");
  const result = job.bulk || job.placements || job.result;
  byId("results").hidden = job.state !== "complete" || !result;
  if (job.state !== "complete" || !result) return;
  byId("single-result").hidden = Boolean(job.placements || job.bulk);
  byId("placement-result").hidden = !job.placements;
  byId("bulk-result").hidden = !job.bulk;
  byId("placement-notes").replaceChildren();
  byId("bulk-notes").replaceChildren();
  if (job.bulk) {
    renderBulkResult(job);
    return;
  }
  if (job.placements) {
    renderPlacements(job);
    return;
  }
  byId("baseline-dps").textContent = number(result.baseline.dps);
  byId("candidate-dps").textContent = number(result.candidate.dps);
  byId("baseline-item").replaceChildren(itemName(result.baseline_item.name, result.baseline_item.quality, result.baseline_item.item_id, { enchantId: result.baseline_item.enchant }));
  byId("candidate-item").replaceChildren(itemName(result.candidate_item.name, result.candidate_item.quality, result.candidate_item.item_id, { enchantId: result.candidate_item.enchant }));
  // The DPS change leads; its percentage is the secondary part of the same figure, a size down, so the two never
  // wrap into one broken number.
  const percent = document.createElement("span");
  percent.className = "metric-secondary";
  percent.textContent = result.difference.percentage === null ? "N/A" : `${signed(result.difference.percentage)}%`;
  byId("difference").replaceChildren(signed(result.difference.absolute), " ", percent);
  byId("difference").className = changeClass(result.difference.absolute);
  byId("outcome").replaceChildren(verdictPill(result.difference.outcome, outcomeName(result.difference)));
  const singleIntervalEl = byId("single-interval-track");
  const singleTrack = createIntervalTrack(result.difference, { showHeader: true });
  if (singleTrack) {
    singleIntervalEl.replaceChildren(singleTrack);
    singleIntervalEl.hidden = false;
  } else {
    singleIntervalEl.hidden = true;
  }
  const maxDPS = Math.max(result.baseline.dps, result.candidate.dps, 1) * 1.1;
  for (const variant of ["baseline", "candidate"]) {
    byId(`${variant}-bar`).max = maxDPS;
    byId(`${variant}-bar`).value = result[variant].dps;
    byId(`${variant}-bar`).textContent = `${number(result[variant].dps)} DPS`;
    byId(`${variant}-chart-value`).textContent = number(result[variant].dps);
  }
  const interval = result.difference.uncertainty.confidence_interval;
  byId("uncertainty").textContent = `${intervalName(result.difference)} for the difference: ${signed(interval.lower)} to ${signed(interval.upper)} DPS.`;
  byId("result-context").textContent = `Setup: replacing the ${result.slot}, with the item as it drops (no enchant), and the same talents, rotation, encounter, buffs and random seed in every run.`;
  byId("result-certainty").textContent = `How sure: the interval covers simulation noise only, not differences in how you play. ${sameBand(result.difference)}`.trim();
  byId("completed").textContent = `Completed ${new Date(job.completed_at).toLocaleString()} · ${number(result.baseline.iterations)} simulated fights per run · ${number(result.elapsed_ms / 1000)} seconds`;
  byId("revision").textContent = result.engine_revision;
  byId("request-id").textContent = result.request_id;
  byId("comparison-id").textContent = result.comparison_id;
  byId("request-path").textContent = result.artifacts.request;
  byId("summary-path").textContent = result.artifacts.summary;
}

const placementNames = {
  head: "Head", neck: "Neck", shoulder: "Shoulder", back: "Back", chest: "Chest",
  wrist: "Wrist", hands: "Hands", waist: "Waist", legs: "Legs", feet: "Feet",
  finger1: "Finger 1", finger2: "Finger 2", trinket1: "Trinket 1", trinket2: "Trinket 2",
  main_hand: "Main hand", off_hand: "Off hand", ranged: "Ranged slot",
};
// The service pairs a comparison's runs iteration by iteration when the engine kept every
// iteration's values; older results (and the fallback) use a conservative bound.
function intervalName(difference) {
  return difference.uncertainty?.method === "paired_normal"
    ? "95% interval, with the runs compared fight by fight,"
    : "Conservative 95% interval";
}

// The band comes with each difference from the service; results saved before it existed have none.
function sameBand(difference) {
  const percent = difference?.uncertainty?.equivalence_percent;
  return percent ? `Differences within ±${number(percent)}% of the current gear count as practically the same.` : "";
}

function outcomeName(difference) {
  const percent = difference.uncertainty?.equivalence_percent;
  if (difference.outcome === "same" && percent) return `Practically the same — within ±${number(percent)}%`;
  return outcomeNames[difference.outcome] || difference.outcome;
}

const outcomeNames = {
  upgrade: "Upgrade", downgrade: "Downgrade", same: "Practically the same",
  inconclusive: "Inconclusive — interval includes zero; more iterations would narrow it",
  unverified: "Not verified — an item's effect is not simulated",
};

const shortOutcomeNames = {
  upgrade: "Upgrade", downgrade: "Downgrade", same: "Practically the same",
  inconclusive: "Inconclusive", unverified: "Unverified",
  better: "Better", worse: "Worse", "trade-off": "Trade-off",
};

function verdictPill(outcome, title = "") {
  const pill = document.createElement("span");
  pill.className = "verdict-pill";
  pill.dataset.verdict = outcome || "";
  pill.textContent = shortOutcomeNames[outcome] || outcome || "Unknown";
  if (title && title !== pill.textContent) pill.title = title;
  return pill;
}

function createIntervalTrack(difference, { compact = false, showHeader = true } = {}) {
  const ci = difference?.uncertainty?.confidence_interval;
  if (!ci || typeof ci.lower !== "number" || typeof ci.upper !== "number") return null;
  const low = ci.lower;
  const high = ci.upper;
  const mid = typeof difference.absolute === "number" ? difference.absolute : (low + high) / 2;
  const minVal = Math.min(0, low);
  const maxVal = Math.max(0, high);
  const rawSpan = maxVal - minVal || 1;
  const pad = rawSpan * 0.16;
  const scaleMin = minVal - pad;
  const scaleMax = maxVal + pad;
  const toPct = (v) => Math.max(2, Math.min(98, ((v - scaleMin) / (scaleMax - scaleMin)) * 100));

  const tone = difference.outcome === "unverified" ? "warn"
    : low > 0 ? "gain" : high < 0 ? "loss" : "neutral";

  if (compact) {
    const wrap = document.createElement("span");
    wrap.className = "interval-mini";
    const rail = document.createElement("span");
    rail.className = "interval-rail";
    const zero = document.createElement("span");
    zero.className = "interval-zero";
    zero.style.setProperty("--zero", `${toPct(0).toFixed(2)}%`);
    const range = document.createElement("span");
    range.className = "interval-range";
    range.dataset.tone = tone;
    range.style.setProperty("--low", `${toPct(low).toFixed(2)}%`);
    range.style.setProperty("--high", `${toPct(high).toFixed(2)}%`);
    rail.append(zero, range);
    wrap.append(rail);
    return wrap;
  }

  const frag = document.createDocumentFragment();
  if (showHeader) {
    const head = document.createElement("div");
    head.className = "interval-card-head";
    const left = document.createElement("span");
    left.textContent = "95% confidence interval relative to current gear (0)";
    const right = document.createElement("span");
    right.textContent = `${signed(low)} to ${signed(high)} DPS`;
    head.append(left, right);
    frag.append(head);
  }
  const track = document.createElement("div");
  track.className = "interval-track";
  const rail = document.createElement("div");
  rail.className = "interval-rail";
  const zero = document.createElement("span");
  zero.className = "interval-zero";
  zero.style.setProperty("--zero", `${toPct(0).toFixed(2)}%`);
  const zeroLbl = document.createElement("span");
  zeroLbl.className = "interval-zero-label";
  zeroLbl.style.setProperty("--zero", `${toPct(0).toFixed(2)}%`);
  zeroLbl.textContent = "0";
  const range = document.createElement("span");
  range.className = "interval-range";
  range.dataset.tone = tone;
  range.style.setProperty("--low", `${toPct(low).toFixed(2)}%`);
  range.style.setProperty("--high", `${toPct(high).toFixed(2)}%`);
  const dot = document.createElement("span");
  dot.className = "interval-dot";
  dot.style.setProperty("--mid", `${toPct(mid).toFixed(2)}%`);
  rail.append(zero, zeroLbl, range, dot);
  track.append(rail);
  const bounds = document.createElement("div");
  bounds.className = "interval-bounds";
  const bLow = document.createElement("span");
  bLow.textContent = `Lower: ${signed(low)} DPS`;
  const bMid = document.createElement("span");
  bMid.textContent = `Mean: ${signed(mid)} DPS`;
  const bHigh = document.createElement("span");
  bHigh.textContent = `Upper: ${signed(high)} DPS`;
  bounds.append(bLow, bMid, bHigh);
  frag.append(track, bounds);
  return frag;
}

function effectNoteParts(note) {
  const role = note.role === "candidate" ? "the candidate" : "the replaced item";
  const what = note.enchant_id ? "enchant" : "effect";
  if (note.status === "ammo_unverified") {
    return [note.name, ` (${role}): this takes different ammunition than the weapon worn (a gun fires shot, a bow arrows), but the engine gives every ranged weapon the same ammunition damage, so the run keeps the damage of the ammunition you have; make sure it matches what this weapon would really fire.`];
  }
  if (note.status === "suffix_unverified") {
    return [note.name, ` (${role}): its random suffix was read from the item link as the engine's own suffix ID; no real Forever link has confirmed that yet.`];
  }
  const suffix = note.enchant_id ? `'s enchant (${role})` : ` (${role})`;
  const tail = {
    not_simulated: `: the engine has no model for this ${what}, so the result leaves it out.`,
    unknown: `: this engine build could not report whether the ${what} is simulated.`,
    set_unverified: `: set bonus support has not been verified.`,
  }[note.status] || `: ${note.status}`;
  return [note.name, `${suffix}${tail}`];
}

function effectNoteText(note) {
  const [name, rest] = effectNoteParts(note);
  return `${name}${rest}`;
}

function effectNoteNode(note) {
  const [name, rest] = effectNoteParts(note);
  const frag = document.createDocumentFragment();
  if (note.item_id) {
    frag.append(itemName(name, "", note.item_id, { enchantId: note.enchant_id || 0, suffixId: note.random_suffix_id || 0 }), rest);
  } else {
    frag.append(`${name}${rest}`);
  }
  return frag;
}

// Copies each column's heading onto its body cells as data-label, which a narrow panel shows beside the value once
// the rows stack into cards. A column whose heading is only for screen readers (History's Open) gets no label.
function labelCells(table) {
  const headings = [...table.querySelectorAll("thead th")].map((th) => {
    const hidden = th.querySelector(".visually-hidden");
    return hidden && hidden.textContent === th.textContent ? "" : th.textContent.trim();
  });
  for (const row of table.querySelectorAll("tbody tr")) {
    [...row.children].forEach((td, index) => { td.dataset.label = headings[index] ?? ""; });
  }
}

// One table cell. Content of several parts is kept in one wrapper, so a narrow panel's stacked rows (a grid of label
// and value) still see a single value.
function cell(row, content) {
  const td = document.createElement("td");
  const parts = [content].flat();
  if (typeof content === "string") td.textContent = content;
  else if (parts.length === 1) td.append(parts[0]);
  else {
    const wrapper = document.createElement("span");
    wrapper.append(...parts);
    td.append(wrapper);
  }
  row.append(td);
  return td;
}

// The words that keep the example's result from being read as the friend's own.
const EXAMPLE_LABEL = "example character, not yours";

function exampleNote() {
  const note = document.createElement("span");
  note.className = "muted";
  note.textContent = ` · ${EXAMPLE_LABEL}`;
  return note;
}

const qualityNames = { poor: "Poor", common: "Common", uncommon: "Uncommon", rare: "Rare", epic: "Epic", legendary: "Legendary", artifact: "Artifact", heirloom: "Heirloom" };
const linkColorToQuality = {
  "9d9d9d": "poor", ffffff: "common", "1eff00": "uncommon", "0070dd": "rare",
  a335ee: "epic", ff8000: "legendary", e6cc80: "artifact", "00ccff": "heirloom",
};

function linkQuality(link) {
  if (typeof link !== "string") return "";
  const match = link.match(/\|cff([0-9a-fA-F]{6})/);
  return match ? (linkColorToQuality[match[1].toLowerCase()] || "") : "";
}

function itemIconUrl(itemId) {
  return `/api/v1/items/${encodeURIComponent(itemId)}/icon`;
}

// Builds the framed item icon element whose hover/focus triggers the WoW-style item tooltip.
function createItemIconFrame(itemId, quality, options = null) {
  const frame = document.createElement("span");
  frame.className = "item-icon-frame";
  frame.dataset.itemId = String(itemId);
  if (quality && qualityNames[quality]) frame.dataset.quality = quality;
  if (options?.enchantId) frame.dataset.enchantId = String(options.enchantId);
  if (options?.suffixId) frame.dataset.suffixId = String(options.suffixId);
  frame.tabIndex = 0;
  const img = document.createElement("img");
  img.className = "item-icon";
  img.src = itemIconUrl(itemId);
  img.alt = "";
  img.width = 20;
  img.height = 20;
  img.loading = "lazy";
  img.decoding = "async";
  frame.append(img);
  return frame;
}

// An item's icon (when an item ID is known) followed by its name in the game's colour for its quality;
// hovering the icon shows the WoW-style tooltip for that item.
function itemName(name, quality, itemId = 0, options = null) {
  const span = document.createElement("span");
  span.className = "item";
  span.textContent = name;
  const label = qualityNames[quality];
  if (label) {
    span.dataset.quality = quality;
    const words = document.createElement("span");
    words.className = "visually-hidden";
    words.textContent = ` (${label.toLowerCase()})`;
    span.append(words);
  }
  const id = Number(itemId) || 0;
  if (id <= 0) {
    if (label) span.title = `${label} item`;
    return span;
  }
  const wrap = document.createElement("span");
  wrap.className = "item-display";
  wrap.append(createItemIconFrame(id, quality, options), span);
  return wrap;
}

// A list of items as icon + name nodes separated by commas.
function itemNames(items) {
  return items.flatMap((item, index) => {
    const node = itemName(item.name, item.quality, item.item_id, { enchantId: item.enchant || item.enchant_id || 0, suffixId: item.random_suffix_id || 0 });
    return index ? [", ", node] : [node];
  });
}

// A history entry's candidate: its icon + name in its quality colour, or what identifies it when no name was recorded.
function entryItem(entry, fallback) {
  if (entry.kind === "bulk") {
    return `Gear Optimizer (${number(entry.bulk_combinations || 0)} combos)`;
  }
  if (entry.candidate) return itemName(entry.candidate, entry.candidate_quality, entry.candidate_item_id);
  if (entry.candidate_item_id) return itemName(`Item ${entry.candidate_item_id}`, entry.candidate_quality, entry.candidate_item_id);
  return fallback;
}

// ---- WoW-style item hover tooltip (triggered on hovering/focusing any .item-icon-frame) ----------
const itemTooltipCache = new Map(); // cacheKey -> Promise<ItemTooltip> | ItemTooltip
let tooltipPortal = null;
let tooltipAnchor = null;
let tooltipSeq = 0;

function ensureTooltipPortal() {
  if (tooltipPortal) return tooltipPortal;
  const portal = document.createElement("div");
  portal.className = "item-tooltip-portal";
  portal.setAttribute("role", "tooltip");
  portal.hidden = true;
  const iconWrap = document.createElement("div");
  iconWrap.className = "item-tooltip-icon-wrap";
  const iconImg = document.createElement("img");
  iconImg.className = "item-tooltip-icon";
  iconImg.alt = "";
  iconImg.width = 40;
  iconImg.height = 40;
  iconWrap.append(iconImg);
  const box = document.createElement("div");
  box.className = "item-tooltip-box";
  portal.append(iconWrap, box);
  document.body.append(portal);
  tooltipPortal = { portal, iconWrap, iconImg, box };
  return tooltipPortal;
}

function tooltipQueryParams(frame) {
  const itemId = Number(frame.dataset.itemId) || 0;
  const enchantId = Number(frame.dataset.enchantId) || 0;
  const suffixId = Number(frame.dataset.suffixId) || 0;
  return { itemId, enchantId, suffixId, key: `${itemId}:${enchantId}:${suffixId}` };
}

function fetchItemTooltip(itemId, enchantId, suffixId) {
  const key = `${itemId}:${enchantId}:${suffixId}`;
  const cached = itemTooltipCache.get(key);
  if (cached) return Promise.resolve(cached);
  const params = new URLSearchParams();
  if (enchantId > 0) params.set("enchant", String(enchantId));
  if (suffixId !== 0) params.set("suffix", String(suffixId));
  const qs = params.toString();
  const url = `/api/v1/items/${encodeURIComponent(itemId)}/tooltip${qs ? `?${qs}` : ""}`;
  const promise = fetch(url, { cache: "default" })
    .then((response) => {
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return response.json();
    })
    .then((data) => {
      itemTooltipCache.set(key, data);
      return data;
    })
    .catch((err) => {
      itemTooltipCache.delete(key);
      throw err;
    });
  itemTooltipCache.set(key, promise);
  return promise;
}

function renderTooltipSpan(span) {
  const el = document.createElement("span");
  if (span.class) {
    el.className = span.class.split(/\s+/).filter(Boolean).map((c) => `tt-${c}`).join(" ");
  }
  el.textContent = span.text || "";
  return el;
}

function renderItemTooltipContent(tip, frame) {
  const ui = ensureTooltipPortal();
  ui.iconImg.src = tip.icon_url || itemIconUrl(tip.item_id);
  ui.box.replaceChildren();
  const rows = Array.isArray(tip.rows) ? tip.rows : [];
  for (const row of rows) {
    const line = document.createElement("div");
    const hasRight = Array.isArray(row.right) && row.right.length > 0;
    line.className = "tt-row" + (row.space ? " tt-space" : "") + (hasRight ? " tt-row-split" : "");
    if (hasRight) {
      const left = document.createElement("span");
      for (const span of row.left || []) left.append(renderTooltipSpan(span));
      const right = document.createElement("span");
      right.className = "tt-right";
      for (const span of row.right || []) right.append(renderTooltipSpan(span));
      line.append(left, right);
    } else {
      for (const span of row.left || []) line.append(renderTooltipSpan(span));
    }
    ui.box.append(line);
  }
  const swapSlot = frame.dataset.swapSlot;
  if (swapSlot && !rows.some(row => row.left?.some(span => span.text?.trim() === swapSlot))) {
    const slot = document.createElement("div");
    slot.className = "tt-row tt-space tt-q";
    slot.textContent = swapSlot;
    ui.box.append(slot);
  }
}

function positionItemTooltip(anchor) {
  if (!tooltipPortal || tooltipPortal.portal.hidden || !anchor?.isConnected) return;
  const portal = tooltipPortal.portal;
  const rect = anchor.getBoundingClientRect();
  const tipRect = portal.getBoundingClientRect();
  const gap = 10;
  const margin = 8;
  const vw = window.innerWidth || 0;
  const vh = window.innerHeight || 0;

  // Keep neighboring choices visible while inspecting a drawer or a loadout.
  const alongside = anchor.closest(".drawer-panel, .bulk-swap-icons")?.getBoundingClientRect();
  let left = rect.right + gap;
  if (alongside && alongside.left >= tipRect.width + gap + margin) {
    left = alongside.left - tipRect.width - gap;
  } else if (alongside && alongside.right + gap + tipRect.width <= vw - margin) {
    left = alongside.right + gap;
  }
  if (left + tipRect.width > vw - margin) {
    const flipped = rect.left - tipRect.width - gap;
    left = flipped >= margin ? flipped : Math.max(margin, vw - tipRect.width - margin);
  }
  let top = rect.top - 4;
  if (left < rect.right && left + tipRect.width > rect.left) {
    top = rect.top >= tipRect.height + gap + margin ? rect.top - tipRect.height - gap : rect.bottom + gap;
  }
  if (top + tipRect.height > vh - margin) {
    top = Math.max(margin, vh - tipRect.height - margin);
  }
  if (top < margin) top = margin;

  portal.style.left = `${Math.round(left)}px`;
  portal.style.top = `${Math.round(top)}px`;
}

function hideItemTooltip() {
  tooltipAnchor = null;
  tooltipSeq++;
  if (tooltipPortal) tooltipPortal.portal.hidden = true;
}

async function showItemTooltip(frame) {
  const { itemId, enchantId, suffixId, key } = tooltipQueryParams(frame);
  if (itemId <= 0) return;
  tooltipAnchor = frame;
  const seq = ++tooltipSeq;
  const ui = ensureTooltipPortal();
  const cached = itemTooltipCache.get(key);

  if (cached && typeof cached.then !== "function") {
    renderItemTooltipContent(cached, frame);
    ui.portal.hidden = false;
    positionItemTooltip(frame);
    return;
  }

  // Show a lightweight placeholder immediately while fetching from the local service.
  ui.iconImg.src = itemIconUrl(itemId);
  ui.box.replaceChildren();
  const loading = document.createElement("div");
  loading.className = "tt-loading";
  loading.textContent = "Loading item tooltip…";
  ui.box.append(loading);
  ui.portal.hidden = false;
  positionItemTooltip(frame);

  try {
    const tip = await fetchItemTooltip(itemId, enchantId, suffixId);
    if (seq !== tooltipSeq || tooltipAnchor !== frame) return;
    if (!frame.isConnected) {
      hideItemTooltip();
      return;
    }
    renderItemTooltipContent(tip, frame);
    positionItemTooltip(frame);
  } catch {
    if (seq !== tooltipSeq || tooltipAnchor !== frame) return;
    hideItemTooltip();
  }
}

const spellTooltipCache = new Map(); // "spellId:rank:defId" -> Promise<SpellTooltip> | SpellTooltip

function spellIconUrl(spellId) {
  return `/api/v1/spells/${encodeURIComponent(spellId)}/icon`;
}

function actionIcon(action, name) {
  if (action?.item_id) return createItemIconFrame(action.item_id, "");
  if (!action?.spell_id) return null;
  const frame = document.createElement("span");
  frame.className = "item-icon-frame spell-icon-frame";
  frame.dataset.spellId = String(action.spell_id);
  frame.dataset.name = name;
  frame.tabIndex = 0;
  const img = document.createElement("img");
  img.className = "item-icon";
  img.alt = name;
  img.loading = "lazy";
  img.src = spellIconUrl(action.spell_id);
  frame.append(img);
  return frame;
}

function fetchSpellTooltip(spellId, rank, defId) {
  const key = `${spellId}:${rank}:${defId}`;
  const cached = spellTooltipCache.get(key);
  if (cached) return Promise.resolve(cached);
  const params = new URLSearchParams();
  if (rank > 0) params.set("rank", String(rank));
  if (defId > 0) params.set("def", String(defId));
  const qs = params.toString();
  const url = `/api/v1/spells/${encodeURIComponent(spellId)}/tooltip${qs ? `?${qs}` : ""}`;
  const promise = fetch(url, { cache: "default" })
    .then((response) => {
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return response.json();
    })
    .then((data) => {
      spellTooltipCache.set(key, data);
      return data;
    })
    .catch((err) => {
      spellTooltipCache.delete(key);
      throw err;
    });
  spellTooltipCache.set(key, promise);
  return promise;
}

function renderSpellTooltipContent(tip, frame) {
  const ui = ensureTooltipPortal();
  ui.iconImg.src = tip.icon_url || spellIconUrl(tip.spell_id);
  ui.box.replaceChildren();
  const rows = Array.isArray(tip.rows) ? tip.rows : [];
  if (tip.source === "fallback" && frame.dataset.name && tip.name?.startsWith("Spell #")) {
    ui.box.append(renderTooltipSpan({ text: frame.dataset.name, class: "q1 bold" }));
    const unavailable = document.createElement("div");
    unavailable.textContent = "Spell details unavailable.";
    ui.box.append(unavailable);
    return;
  }
  for (const row of rows) {
    const line = document.createElement("div");
    const hasRight = Array.isArray(row.right) && row.right.length > 0;
    line.className = "tt-row" + (row.space ? " tt-space" : "") + (hasRight ? " tt-row-split" : "");
    if (hasRight) {
      const left = document.createElement("span");
      for (const span of row.left || []) left.append(renderTooltipSpan(span));
      const right = document.createElement("span");
      right.className = "tt-right";
      for (const span of row.right || []) right.append(renderTooltipSpan(span));
      line.append(left, right);
    } else {
      for (const span of row.left || []) line.append(renderTooltipSpan(span));
    }
    ui.box.append(line);
  }
  const extra = talentTooltipFooter(frame);
  for (const note of extra) {
    const line = document.createElement("div");
    line.className = "tt-row" + (note.space ? " tt-space" : "");
    line.append(renderTooltipSpan({ text: note.text, class: note.class }));
    ui.box.append(line);
  }
}

async function showSpellTooltip(frame) {
  const spellId = Number(frame.dataset.spellId) || 0;
  if (spellId <= 0) return;
  const points = Number(frame.dataset.points) || 0;
  const rank = Math.max(points, 1);
  const defId = Number(frame.dataset.defId) || 0;
  const key = `${spellId}:${rank}:${defId}`;
  tooltipAnchor = frame;
  const seq = ++tooltipSeq;
  const ui = ensureTooltipPortal();
  const cached = spellTooltipCache.get(key);

  if (cached && typeof cached.then !== "function") {
    renderSpellTooltipContent(cached, frame);
    ui.portal.hidden = false;
    positionItemTooltip(frame);
    return;
  }

  ui.iconImg.src = spellIconUrl(spellId);
  ui.box.replaceChildren();
  const loading = document.createElement("div");
  loading.className = "tt-row";
  loading.append(renderTooltipSpan({ text: frame.dataset.name || `Spell #${spellId}`, class: "q1 bold" }));
  const sub = document.createElement("div");
  sub.className = "tt-loading";
  sub.textContent = "Loading spell tooltip…";
  ui.box.append(loading, sub);
  ui.portal.hidden = false;
  positionItemTooltip(frame);

  try {
    const tip = await fetchSpellTooltip(spellId, rank, defId);
    if (seq !== tooltipSeq || tooltipAnchor !== frame) return;
    if (!frame.isConnected) {
      hideItemTooltip();
      return;
    }
    renderSpellTooltipContent(tip, frame);
    positionItemTooltip(frame);
  } catch {
    if (seq !== tooltipSeq || tooltipAnchor !== frame) return;
    hideItemTooltip();
  }
}

function tooltipTarget(node) {
  return node?.closest?.(".item-icon-frame[data-item-id], .spell-icon-frame, .talent-node[data-spell-id]") || null;
}

function showTooltipFor(frame) {
  if (frame.dataset.spellId) showSpellTooltip(frame);
  else showItemTooltip(frame);
}

function initializeItemTooltips() {
  document.addEventListener("pointerover", (event) => {
    const frame = tooltipTarget(event.target);
    if (!frame || frame === tooltipAnchor) return;
    showTooltipFor(frame);
  });
  document.addEventListener("pointerout", (event) => {
    if (!tooltipAnchor) return;
    const leaving = tooltipTarget(event.target);
    if (!leaving || leaving !== tooltipAnchor) return;
    if (event.relatedTarget && leaving.contains(event.relatedTarget)) return;
    hideItemTooltip();
  });
  document.addEventListener("focusin", (event) => {
    const frame = tooltipTarget(event.target) || (event.target.matches(":focus-visible")
      && event.target.closest("label.buff")?.querySelector(".item-icon-frame"));
    if (frame) showTooltipFor(frame);
  });
  document.addEventListener("focusout", (event) => {
    if (tooltipAnchor && (event.target === tooltipAnchor || event.target.closest("label.buff")?.contains(tooltipAnchor))) hideItemTooltip();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      if (tooltipAnchor) hideItemTooltip();
      if (talentModalOpen) closeTalentModal();
    }
  });
  window.addEventListener("scroll", () => {
    if (!tooltipAnchor) return;
    if (tooltipAnchor.isConnected && (tooltipAnchor.matches(":hover") || document.activeElement === tooltipAnchor ||
        tooltipAnchor.closest("label.buff")?.contains(document.activeElement))) {
      positionItemTooltip(tooltipAnchor);
    } else {
      hideItemTooltip();
    }
  }, { capture: true, passive: true });
}

// Where a run's DPS comes from: the engine's per-ability damage for the current gear and
// for one placement of the item, side by side. Rows are matched by source, kind, ID and name.
function abilityKey(ability) {
  return [ability.source || "", ability.kind, ability.id || 0, ability.tag || 0, ability.name].join("|");
}

function abilityLabel(ability) {
  return ability.source ? `${ability.source}: ${ability.name}` : ability.name;
}

function renderBreakdown(result) {
  const section = byId("ability-breakdown");
  const withAbilities = result.variants.filter((variant) => variant.result.abilities?.length);
  section.hidden = !(result.baseline.abilities?.length && withAbilities.length);
  if (section.hidden) return;
  const select = byId("breakdown-variant");
  const previous = select.value;
  select.replaceChildren();
  for (const variant of withAbilities) {
    const option = document.createElement("option");
    option.value = variant.placement;
    option.textContent = `${placementNames[variant.placement] || variant.placement}: ${number(variant.result.dps)} DPS`;
    select.append(option);
  }
  if ([...select.options].some((option) => option.value === previous)) select.value = previous;
  const draw = () => {
    const variant = withAbilities.find((candidate) => candidate.placement === select.value) || withAbilities[0];
    const rows = new Map();
    const take = (list, side) => {
      for (const ability of list) {
        const key = abilityKey(ability);
        const row = rows.get(key) || { ability, before: 0, after: 0, castsBefore: 0, castsAfter: 0 };
        row[side] += ability.dps;
        row[side === "before" ? "castsBefore" : "castsAfter"] += ability.casts;
        rows.set(key, row);
      }
    };
    take(result.baseline.abilities, "before");
    take(variant.result.abilities, "after");
    const body = byId("breakdown-rows");
    body.replaceChildren();
    const sorted = [...rows.values()].sort((a, b) => Math.abs(b.after - b.before) - Math.abs(a.after - a.before) || b.before - a.before);
    const maxAbsDelta = Math.max(...sorted.map((entry) => Math.abs(entry.after - entry.before)), 0.01);
    for (const entry of sorted) {
      const row = document.createElement("tr");
      const delta = entry.after - entry.before;
      const { kind, id } = entry.ability;
      const label = abilityLabel(entry.ability);
      const icon = actionIcon({ spell_id: kind === "spell" && id, item_id: kind === "item" && id }, label);
      const source = cell(row, icon ? [icon, label] : label);
      if (icon) source.firstElementChild.className = "item-display";
      cell(row, number(entry.before));
      cell(row, number(entry.after));
      const deltaWrap = document.createElement("span");
      deltaWrap.className = "delta-cell";
      const val = document.createElement("span");
      val.className = `delta-val ${changeClass(delta)}`.trim();
      val.textContent = signed(delta);
      const track = document.createElement("span");
      track.className = "delta-bar-track";
      track.setAttribute("aria-hidden", "true");
      const fill = document.createElement("span");
      fill.className = `delta-bar-fill ${changeClass(delta)}`.trim();
      fill.style.setProperty("--bar-pct", `${Math.min(100, (Math.abs(delta) / maxAbsDelta) * 100).toFixed(1)}%`);
      track.append(fill);
      deltaWrap.append(val, track);
      cell(row, deltaWrap);
      cell(row, entry.castsBefore === 0 && entry.castsAfter === 0 ? "n/a" : `${number(entry.castsBefore)} → ${number(entry.castsAfter)}`);
      body.append(row);
    }
    const total = document.createElement("tr");
    total.className = "total";
    const before = sorted.reduce((sum, entry) => sum + entry.before, 0);
    const after = sorted.reduce((sum, entry) => sum + entry.after, 0);
    cell(total, "Total shown");
    cell(total, number(before));
    cell(total, number(after));
    cell(total, signed(after - before));
    cell(total, "");
    body.append(total);
    labelCells(byId("breakdown-table"));
  };
  select.onchange = draw;
  draw();
}

// A tank's table shows threat and damage taken beside DPS, each judged on its own: the engine's TPS and
// DTPS, with "upgrade" meaning more threat but less damage taken. The plain overall word is the worker's.
const TANK_HEAD = ["Placement", "Replaces", "DPS", "Threat (TPS)", "Damage taken (DTPS)", "Overall"];
const PLAIN_HEAD = ["Placement", "Replaces", "DPS", "Difference", "Outcome"];
const overallNames = { better: "Better", worse: "Worse", "trade-off": "Trade-off", same: "Practically the same", inconclusive: "Inconclusive", unverified: "Not verified — an item's effect is not simulated" };

function setHead(names) {
  const row = document.createElement("tr");
  for (const name of names) {
    const th = document.createElement("th");
    th.scope = "col";
    th.textContent = name;
    row.append(th);
  }
  byId("placement-head").replaceChildren(row);
}

function tankMetric(value, difference) {
  const percent = difference.percentage === null ? "N/A" : `${signed(difference.percentage)}%`;
  return `${number(value)} (${signed(difference.absolute)}, ${percent}) · ${outcomeName(difference)}`;
}

// "gain" for a DPS change above zero, "loss" below it: the figure's colour. The sign says the same in text.
const changeClass = (value) => value > 0 ? "gain" : value < 0 ? "loss" : "";

function metric(label, value, detail) {
  const article = document.createElement("article");
  const name = document.createElement("p");
  name.className = "label";
  name.textContent = label;
  const figure = document.createElement("strong");
  figure.append(...[value].flat());
  const below = document.createElement("p");
  below.append(...[detail].flat());
  article.append(name, figure, below);
  return article;
}

// Damage results: hero card for the candidate item, the three figures + visual 95% interval track for each slot,
// and an equal-scale DPS comparison chart.
function renderPlacementHero(result, tank) {
  const hero = byId("placement-hero");
  const cand = result.candidate;
  if (!cand) {
    hero.hidden = true;
    return;
  }
  hero.hidden = false;
  const itemWrap = document.createElement("div");
  itemWrap.className = "result-hero-item";
  if (cand.item_id) {
    const icon = createItemIconFrame(cand.item_id, cand.quality, { enchantId: cand.enchant });
    icon.classList.add("lg");
    itemWrap.append(icon);
  }
  const titleWrap = document.createElement("div");
  titleWrap.className = "result-hero-title";
  const nameEl = document.createElement("span");
  nameEl.className = "result-hero-name item";
  if (cand.quality) nameEl.dataset.quality = cand.quality;
  nameEl.textContent = cand.name;
  const sub = document.createElement("span");
  sub.className = "result-hero-sub";
  const slotList = result.variants.map((v) => placementNames[v.placement] || v.placement).join(" · ");
  const qualityWord = cand.quality ? `${cand.quality[0].toUpperCase()}${cand.quality.slice(1)} · ` : "";
  sub.textContent = `${qualityWord}${slotList}`;
  titleWrap.append(nameEl, sub);
  itemWrap.append(titleWrap);

  const meta = document.createElement("div");
  meta.className = "muted";
  const bestVariant = !tank && result.variants.length
    ? result.variants.reduce((best, v) => (v.difference.absolute > best.difference.absolute ? v : best), result.variants[0])
    : null;
  if (bestVariant) {
    meta.append(verdictPill(bestVariant.difference.outcome, outcomeName(bestVariant.difference)));
  } else if (tank && result.variants.length === 1 && result.variants[0].tank) {
    meta.append(verdictPill(result.variants[0].tank.overall, overallNames[result.variants[0].tank.overall] || ""));
  }
  hero.replaceChildren(itemWrap, meta);
}

function renderPlacementMetrics(result) {
  const several = result.variants.length > 1;
  const blocks = result.variants.map((variant) => {
    const block = document.createElement("section");
    block.className = "placement-block";
    const name = placementNames[variant.placement] || variant.placement;
    if (several) {
      const heading = document.createElement("h3");
      heading.textContent = name;
      block.append(heading);
    }
    const difference = variant.difference;
    const percent = document.createElement("span");
    percent.className = "metric-secondary";
    percent.textContent = difference.percentage === null ? "N/A" : `${signed(difference.percentage)}%`;
    const interval = difference.uncertainty.confidence_interval;
    const halfWidth = (interval.upper - interval.lower) / 2;
    const grid = document.createElement("div");
    grid.className = "metrics";
    grid.append(
      metric("Current gear DPS", number(result.baseline.dps), variant.replaces.length ? itemNames(variant.replaces) : "Nothing (empty slot)"),
      metric("With the item DPS", number(variant.result.dps), itemName(result.candidate.name, result.candidate.quality, result.candidate.item_id, { enchantId: result.candidate.enchant })),
      metric("DPS difference", [signed(difference.absolute), " ", percent],
        [verdictPill(difference.outcome, outcomeName(difference)), ` ±${number(halfWidth)} (95% interval)`]),
    );
    grid.querySelector("article:last-child strong").className = changeClass(difference.absolute);
    block.append(grid);
    const trackNode = createIntervalTrack(difference, { showHeader: true });
    if (trackNode) {
      const card = document.createElement("div");
      card.className = "interval-card";
      card.append(trackNode);
      block.append(card);
    }
    return block;
  });
  byId("placement-metrics").replaceChildren(...blocks);
  const runs = [["Current gear", result.baseline.dps], ...result.variants.map((variant) =>
    [several ? `With the item in ${placementNames[variant.placement] || variant.placement}` : "With the item", variant.result.dps])];
  const max = Math.max(...runs.map(([, dps]) => dps), 1) * 1.1;
  byId("placement-bars").replaceChildren(...runs.flatMap(([label, dps], index) => {
    const id = `placement-bar-${index}`;
    const caption = document.createElement("label");
    caption.htmlFor = id;
    const value = document.createElement("span");
    value.textContent = number(dps);
    caption.append(label, " ", value);
    const bar = document.createElement("meter");
    bar.id = id;
    bar.min = 0;
    bar.max = max;
    bar.value = dps;
    bar.textContent = `${number(dps)} DPS`;
    return [caption, bar];
  }));
}

function renderPlacements(job) {
  const result = job.placements;
  const tank = result.variants.some((variant) => variant.tank);
  const multiSlotDps = !tank && result.variants.length > 1;
  renderPlacementHero(result, tank);
  setHead(tank ? TANK_HEAD : PLAIN_HEAD);
  byId("tank-reading").hidden = !tank;
  byId("placement-summary").hidden = !tank;
  byId("placement-table-section").hidden = !(tank || multiSlotDps);
  byId("placement-table").hidden = !(tank || multiSlotDps);
  for (const id of ["placement-metrics", "placement-chart"]) byId(id).hidden = tank;
  if (!tank) renderPlacementMetrics(result);
  byId("placement-summary").replaceChildren(itemName(result.candidate.name, result.candidate.quality, result.candidate.item_id, { enchantId: result.candidate.enchant }), ` · baseline ${number(result.baseline.dps)} DPS`);
  const rows = byId("placement-rows");
  rows.replaceChildren();
  const notes = new Map((result.assumptions || []).map((text) => [text, null]));
  for (const variant of result.variants) {
    const row = document.createElement("tr");
    row.dataset.placement = variant.placement;
    cell(row, placementNames[variant.placement] || variant.placement);
    cell(row, variant.replaces.length ? itemNames(variant.replaces) : "Nothing (empty slot)");
    cell(row, number(variant.result.dps));
    if (variant.tank) {
      cell(row, tankMetric(variant.result.tank.tps, variant.tank.tps));
      cell(row, tankMetric(variant.result.tank.dtps, variant.tank.dtps));
      cell(row, verdictPill(variant.tank.overall, overallNames[variant.tank.overall] || variant.tank.overall));
      rows.append(row);
      variant.effect_notes.forEach((note) => {
        const key = effectNoteText(note);
        if (!notes.has(key)) notes.set(key, note);
      });
      continue;
    }
    const difference = variant.difference;
    const ci = difference.uncertainty.confidence_interval;
    const halfWidth = (ci.upper - ci.lower) / 2;
    const diffWrap = document.createElement("span");
    diffWrap.className = "delta-cell";
    const diffNum = document.createElement("span");
    diffNum.className = `delta-val ${changeClass(difference.absolute)}`.trim();
    diffNum.textContent = `${signed(difference.absolute)} ±${number(halfWidth)}`;
    diffWrap.append(diffNum);
    const mini = createIntervalTrack(difference, { compact: true });
    if (mini) diffWrap.append(mini);
    cell(row, diffWrap);
    cell(row, verdictPill(difference.outcome, outcomeName(difference)));
    row.classList.add("is-interactive");
    row.addEventListener("click", () => {
      const sel = byId("breakdown-variant");
      if ([...sel.options].some((o) => o.value === variant.placement)) {
        sel.value = variant.placement;
        sel.onchange?.();
      }
      for (const r of rows.children) r.classList.toggle("is-selected", r === row);
    });
    rows.append(row);
    variant.effect_notes.forEach((note) => {
      const key = effectNoteText(note);
      if (!notes.has(key)) notes.set(key, note);
    });
  }
  if (multiSlotDps && rows.firstElementChild) {
    rows.firstElementChild.classList.add("is-selected");
  }
  labelCells(byId("placement-table"));
  renderBreakdown(result);
  const list = byId("placement-notes");
  list.replaceChildren();
  for (const [text, note] of notes) {
    const item = document.createElement("li");
    if (note?.item_id) item.append(effectNoteNode(note));
    else item.textContent = text;
    list.append(item);
  }
  const paired = result.variants.some((variant) => variant.difference?.uncertainty?.method === "paired_normal");
  // Two short lines: what the runs assumed, and how far to trust the numbers; the fight count joins the Completed line.
  // The consumables come from the preset unless the person chose their own (then the options say so).
  byId("result-context").textContent = `Setup: ${setupWords(job.import)}; the item as it drops (no enchant); the same talents, rotation, buffs and random seed in every run.`;
  byId("result-certainty").textContent = `How sure: the 95% intervals cover simulation noise only${paired ? ", with the runs compared fight by fight" : ""}, not differences in how you play. ${sameBand(result.variants[0]?.difference)}`.trim();
  byId("completed").textContent = `Completed ${new Date(job.completed_at).toLocaleString()} · ${number(result.baseline.iterations)} simulated fights per run${result.baseline_cached ? " (your current gear reused from an identical earlier run)" : ""} · ${number(result.elapsed_ms / 1000)} seconds`;
  byId("revision").textContent = result.engine_revision;
  byId("request-id").textContent = result.request_id;
  byId("comparison-id").textContent = result.comparison_id;
  byId("request-path").textContent = result.artifacts.request;
  byId("summary-path").textContent = result.artifacts.summary;
}

async function cancelCurrentJob() {
  if (!currentJob) return;
  const button = byId("job-cancel");
  button.disabled = true;
  try {
    const response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(currentJob.id)}/cancel`, { method: "POST", cache: "no-store" });
    if (!response.ok) {
      const data = await response.json().catch(() => null);
      showError(data?.error?.message || "The comparison could not be canceled.");
    }
  } catch {
    showError("The service could not be reached, so the comparison was not canceled.");
  } finally {
    button.disabled = false;
  }
}

const stateNames = { complete: "Complete", failed: "Failed", queued: "Waiting", running: "Running" };
// What a failed comparison's code means, in the History's few words; Open shows the full message and the code.
const failureNames = {
  simulation_canceled: "canceled", interrupted: "the service stopped first", simulation_timeout: "took too long",
  engine_process_failed: "the simulator crashed", engine_result_invalid: "the simulator gave an unreadable result",
  comparison_result_invalid: "the result was incomplete", worker_unavailable: "the simulator was not available",
};

// The queue as the history last showed it: unfinished entries, newest first, and the
// comparisons that finished while the page showed a different one.
let unfinishedJobs = [];
const finishedMeanwhile = new Map(); // id -> history entry
let historyTimer;
let queueClockTimer;
let historySearchQuery = "";
let historyFilterVerdict = "all";
let historyPreviewId = null;
const historyDetailCache = new Map(); // job id -> full job snapshot

function formatElapsedShort(since) {
  if (!since) return "0 s";
  const seconds = Math.max(0, Math.round((Date.now() - new Date(since).getTime()) / 1000));
  return seconds < 60 ? `${seconds} s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

async function cancelJobById(id, button) {
  if (button) button.disabled = true;
  try {
    const response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(id)}/cancel`, { method: "POST", cache: "no-store" });
    if (!response.ok) {
      const data = await response.json().catch(() => null);
      showError(data?.error?.message || "The comparison could not be canceled.");
    }
    loadHistory();
  } catch {
    showError("The service could not be reached, so the comparison was not canceled.");
  } finally {
    if (button) button.disabled = false;
  }
}

function renderActiveQueue() {
  const panel = byId("active-queue");
  const container = byId("active-queue-cards");
  clearInterval(queueClockTimer);
  if (!unfinishedJobs.length) {
    panel.hidden = true;
    container.replaceChildren();
    return;
  }
  panel.hidden = false;
  // Order: running first, then queued oldest-first (execution order).
  const ordered = [...unfinishedJobs].sort((a, b) => {
    if (a.state === "running" && b.state !== "running") return -1;
    if (b.state === "running" && a.state !== "running") return 1;
    return new Date(a.queued_at).getTime() - new Date(b.queued_at).getTime();
  });
  const runningCount = ordered.filter((e) => e.state === "running").length;
  const queuedCount = ordered.length - runningCount;
  const parts = [];
  if (runningCount) parts.push(`${runningCount} running`);
  if (queuedCount) parts.push(`${queuedCount} queued`);
  byId("active-queue-summary").textContent = parts.join(" · ");

  container.replaceChildren();
  const clockSpans = [];
  let queuePos = 0;
  for (const entry of ordered) {
    const card = document.createElement("div");
    card.className = "queue-card";
    card.dataset.state = entry.state;
    card.tabIndex = 0;
    card.setAttribute("role", "button");
    const openThis = () => openHistoryJob(entry.id);
    card.addEventListener("click", openThis);
    card.addEventListener("keydown", (event) => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        openThis();
      }
    });

    const main = document.createElement("div");
    main.className = "queue-card-main";
    const statusLine = document.createElement("div");
    statusLine.className = "queue-card-status";
    if (entry.state === "running") {
      const spin = document.createElement("span");
      spin.className = "spinner-ring";
      spin.setAttribute("aria-hidden", "true");
      const timeSpan = document.createElement("span");
      const since = entry.started_at || entry.queued_at;
      timeSpan.textContent = `Running · ${formatElapsedShort(since)}`;
      clockSpans.push({ el: timeSpan, prefix: "Running · ", since });
      statusLine.append(spin, timeSpan);
    } else {
      queuePos += 1;
      const ord = queuePos === 1 ? "1st" : queuePos === 2 ? "2nd" : queuePos === 3 ? "3rd" : `${queuePos}th`;
      statusLine.textContent = `Queued · ${ord} in line`;
    }
    const itemLine = document.createElement("div");
    itemLine.className = "queue-card-item";
    itemLine.append(entryItem(entry, entry.request_id));
    const metaLine = document.createElement("div");
    metaLine.className = "queue-card-meta";
    metaLine.textContent = entry.rotation ? `${rotationLabel(entry.rotation)} · ${setupWords(entry)}` : "Fixture";
    main.append(statusLine, itemLine, metaLine);

    const cancelBtn = document.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.className = "secondary queue-card-cancel";
    cancelBtn.textContent = "Cancel";
    cancelBtn.setAttribute("aria-label", `Cancel ${entry.candidate || "comparison"}`);
    cancelBtn.addEventListener("click", (event) => {
      event.stopPropagation();
      cancelJobById(entry.id, cancelBtn);
    });

    card.append(main, cancelBtn);
    container.append(card);
  }
  if (clockSpans.length) {
    queueClockTimer = setInterval(() => {
      for (const item of clockSpans) item.el.textContent = `${item.prefix}${formatElapsedShort(item.since)}`;
    }, 1000);
  }
}

function verdictText(entry) {
  if (entry.kind === "bulk" && entry.state === "complete" && typeof entry.bulk_best_delta === "number") {
    const label = (outcomeNames[entry.bulk_best_outcome] || entry.bulk_best_outcome || "").split(" —")[0];
    return `Best: ${signed(entry.bulk_best_delta)} DPS${label ? ` (${label})` : ""}`;
  }
  return entry.verdicts?.length
    ? entry.verdicts.map((verdict) => `${placementNames[verdict.placement] || verdict.placement}: ${signed(verdict.absolute)} (${(outcomeNames[verdict.outcome] || verdict.outcome).split(" —")[0]})`).join("; ")
    : (stateNames[entry.state] || entry.state) + (failureNames[entry.error_code] ? `: ${failureNames[entry.error_code]}` : "");
}

function trackQueue(entries) {
  const before = new Set(unfinishedJobs.map((entry) => entry.id));
  unfinishedJobs = entries.filter((entry) => entry.state === "queued" || entry.state === "running");
  for (const entry of entries) {
    if (before.has(entry.id) && !unfinishedJobs.some((open) => open.id === entry.id) && entry.id !== currentJob?.id) {
      finishedMeanwhile.set(entry.id, entry);
    }
  }
  // While anything waits or runs, keep the queue current; a finished queue stops polling.
  clearTimeout(historyTimer);
  if (unfinishedJobs.length) historyTimer = setTimeout(loadHistory, 3000);
  renderActiveQueue();
  updateQueueViews();
}

function updateQueueViews() {
  const position = byId("queue-position");
  if (currentJob?.state === "queued") {
    const queuedAt = new Date(currentJob.queued_at);
    const ahead = unfinishedJobs.filter((entry) => entry.id !== currentJob.id && new Date(entry.queued_at) <= queuedAt).length;
    position.textContent = ahead ? `${ahead} comparison${ahead === 1 ? " is" : "s are"} ahead of this one.` : "This one is next.";
    position.hidden = false;
  } else {
    position.hidden = true;
  }
  const showing = currentJob && (currentJob.state === "queued" || currentJob.state === "running");
  const others = unfinishedJobs.filter((entry) => entry.id !== currentJob?.id);
  byId("job-follow").hidden = showing || others.length === 0;
  byId("job-follow").textContent = `Show the comparison in progress (${others.length} waiting or running)`;
  if (currentJob) finishedMeanwhile.delete(currentJob.id);
  const list = byId("queue-finished-list");
  list.replaceChildren();
  for (const entry of finishedMeanwhile.values()) {
    const item = document.createElement("li");
    item.append(entryItem(entry, entry.request_id), `: ${verdictText(entry)}`);
    const open = document.createElement("button");
    open.type = "button";
    open.className = "secondary";
    open.textContent = "Open";
    open.addEventListener("click", () => openHistoryJob(entry.id));
    item.append(open);
    list.append(item);
  }
  byId("queue-finished").hidden = finishedMeanwhile.size === 0;
}

// Follows the newest comparison still waiting or running: usually the latest import.
async function followNewestUnfinished() {
  const newest = unfinishedJobs.find((entry) => entry.id !== currentJob?.id) || unfinishedJobs[0];
  if (newest) await openHistoryJob(newest.id);
}

// The history as last loaded, newest first: says whether the panel shows the latest comparison or an earlier one.
let historyEntries = [];

// The panel's heading, the "Back to the latest" button and the highlighted history row all say which comparison the
// panel shows, since Open in the history replaces it there.
function markShownJob() {
  // A job the history does not list yet was just imported, so it is the latest.
  const entry = historyEntries.find((candidate) => candidate.id === currentJob?.id);
  const earlier = Boolean(entry && entry !== historyEntries[0]);
  const item = entry ? (entry.kind === "bulk" ? "Gear Optimizer" : entry.candidate || (entry.candidate_item_id ? `Item ${entry.candidate_item_id}` : "")) : "";
  const example = Boolean(entry?.example || currentJob?.import?.example || currentJob?.bulk_meta?.example);
  const titleEl = byId("comparison-title");
  const exampleSuffix = example ? ` (${EXAMPLE_LABEL})` : "";
  if (earlier && entry?.kind !== "bulk" && entry?.candidate_item_id) {
    titleEl.replaceChildren(
      "Earlier comparison: ",
      itemName(entry.candidate || `Item ${entry.candidate_item_id}`, entry.candidate_quality, entry.candidate_item_id),
      `, ${new Date(currentJob.queued_at).toLocaleString()}${exampleSuffix}`,
    );
  } else {
    titleEl.textContent = (earlier
      ? `Earlier comparison${item ? `: ${item}` : ""}, ${new Date(currentJob.queued_at).toLocaleString()}`
      : "Latest comparison") + exampleSuffix;
  }
  // While the latest is still running, "Show the comparison in progress" already goes back to it.
  byId("job-latest").hidden = !earlier || !byId("job-follow").hidden;
  for (const row of byId("history-rows").children) {
    const shown = row.dataset.job === currentJob?.id;
    row.classList.toggle("shown", shown);
    if (shown) row.setAttribute("aria-current", "true");
    else row.removeAttribute("aria-current");
    const button = row.querySelector("button[data-open]");
    if (button) {
      button.textContent = shown ? "Shown" : "Open";
      button.disabled = shown;
    }
  }
}

// Load: an earlier comparison's export and settings go back into the import panel, to change and run again. The
// service treats the same export with other settings as a new comparison, and with the same settings as the one
// already run.
let replaceableText = null; // box text Load may replace without asking: what was last imported or loaded
let pendingLoad = null;

function loadHistoryJob(id) {
  if (previewLayout && activeMode === "history") setMode("compare", { skipAutoInspect: true });
  replaceBoxThen(() => applyHistoryLoad(id));
}

// Runs an action that fills the export box, first asking in place when the box holds a pasted export that has not
// been imported, which would otherwise be lost.
function replaceBoxThen(action) {
  const box = byId("export-text");
  if (box.value.trim() && box.value !== replaceableText) {
    pendingLoad = action;
    byId("load-confirm").hidden = false;
    scrollToIfHidden(byId("export-title"));
    byId("load-replace").focus({ preventScroll: true });
    return;
  }
  action();
}

// The example: a reference Fury Warrior's real export, for a first result before there is one from the game. The
// service marks its comparisons as the example, which the page shows wherever they appear.
async function applyExample() {
  hideLoadPrompt();
  let data;
  try {
    data = await jsonRequest("/api/v1/example-export");
  } catch {
    showLoadNote("Cannot reach the local NeedSim service, so the example could not be loaded. The box is unchanged.", true);
    return;
  }
  await menuLoaded;
  const text = JSON.stringify(data.export);
  const box = byId("export-text");
  box.value = text;
  replaceableText = text;
  customTalentsByClass.clear();
  showLoadNote("Example loaded: a level-60 Fury Warrior's export, not your character, with a chest piece as the drop. Press Import & simulate to see a full result.");
  scrollToIfHidden(byId("export-title"));
  box.focus({ preventScroll: true });
  await validateExport(); // setting the value fires no input event
}

function hideLoadPrompt() {
  pendingLoad = null;
  byId("load-confirm").hidden = true;
}

function forgetLoad() {
  hideLoadPrompt();
  byId("load-note").hidden = true;
}

function showLoadNote(text, problem = false) {
  const note = byId("load-note");
  note.textContent = text;
  note.className = problem ? "load-note problem" : "load-note";
  note.hidden = false;
}

async function applyHistoryLoad(id) {
  hideLoadPrompt();
  let data;
  try {
    const response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(id)}/export`, { cache: "no-store" });
    data = await response.json().catch(() => null);
    if (!response.ok) {
      showLoadNote(`${data?.error?.message || `The export could not be loaded (HTTP ${response.status}).`} The box is unchanged.`, true);
      return;
    }
  } catch {
    showLoadNote("Cannot reach the local NeedSim service, so the export could not be loaded. The box is unchanged.", true);
    return;
  }
  if (!optionChoices) optionsLoaded = loadOptionChoices();
  await Promise.all([menuLoaded, optionsLoaded]);
  const text = JSON.stringify(data.export);
  const box = byId("export-text");
  box.value = text;
  replaceableText = text;
  const loaded = {
    ...data,
    rotation: data.rotation || data.bulk_request?.settings?.rotation || "",
    preset: data.preset || data.bulk_request?.settings?.preset || "",
    options: data.options ?? data.bulk_request?.settings?.options ?? null,
  };
  const kept = applyLoadedSettings(loaded);
  const item = data.kind === "bulk" ? "Gear Optimizer run" : (data.candidate || "the item");
  const when = new Date(data.queued_at).toLocaleString();
  showLoadNote(`Loaded from the History: ${item}, ${when}, with the settings it ran with. ` +
    (kept ? "" : `Its rotation is no longer offered, so the rotation is chosen from the export. `) +
    (data.kind === "bulk" ? "Adjust any items or settings, then press Find highest DPS." : "Change any setting, then Import & simulate. Unchanged settings show that comparison again."));
  scrollToIfHidden(byId("export-title"));
  box.focus({ preventScroll: true });
  const isBulkHistory = data.kind === "bulk" && Boolean(data.bulk_request);
  if (!isBulkHistory && activeMode === "history") setMode("compare", { skipAutoInspect: true });
  await validateExport({ preserveRotation: kept, skipBulkInspect: isBulkHistory }); // setting the value fires no input event
  if (isBulkHistory) {
    const seq = validateSeq;
    await inspectExportForBulk(text, seq, { skipAutoPoolSync: true, force: true });
    if (seq !== validateSeq) return;
    setMode("bulk", { skipAutoInspect: true });
    await restoreBulkRequest(data.bulk_request);
  }
}

// Puts a stored comparison's rotation, consumables and options back into the controls. Returns false when its
// rotation is no longer in the menu (renamed by an engine update), which then comes from the export as for a paste.
function applyLoadedSettings(loaded) {
  const rotation = rotationMenu.get(loaded.rotation);
  if (rotation) {
    byId("rotation").value = loaded.rotation;
    const preset = rotation.presets.find((candidate) => candidate.name === loaded.preset);
    if (preset) lastPresetKind = Boolean(preset.consumables);
    rotationChanged(false);
    if (preset) {
      byId("preset").value = preset.name;
      try { localStorage.setItem(PRESET_KEY, lastPresetKind ? "reference" : "unbuffed"); } catch { /* ignore */ }
    }
    byId("rotation-note").hidden = true; // the suggestion after the check says whether it fits the export
  }
  writeOptions(loaded.options || null);
  setLoadedCustomTalents(loaded.export?.character?.class || rotation?.class || "", loaded.options?.talents || "");
  saveOptions();
  updateOptionVisibility();
  renderConsumables();
  return Boolean(rotation);
}

function historyPrimaryOutcome(entry) {
  if (entry.kind === "bulk" && entry.state === "complete") return entry.bulk_best_outcome || "complete";
  if (entry.verdicts?.length) {
    const best = entry.verdicts.reduce((a, b) => ((b.absolute ?? -Infinity) > (a.absolute ?? -Infinity) ? b : a), entry.verdicts[0]);
    return best?.outcome || "";
  }
  return entry.state || "";
}

function historyEntryMatchesFilter(entry) {
  if (historyFilterVerdict !== "all") {
    const outcomes = entry.verdicts?.length
      ? entry.verdicts.map((v) => v.outcome)
      : [historyPrimaryOutcome(entry)];
    if (historyFilterVerdict === "upgrade" && !outcomes.some((o) => o === "upgrade" || o === "better")) return false;
    if (historyFilterVerdict === "downgrade" && !outcomes.some((o) => o === "downgrade" || o === "worse")) return false;
    if (historyFilterVerdict === "inconclusive" && !outcomes.some((o) => o === "inconclusive" || o === "same" || o === "trade-off")) return false;
    if (historyFilterVerdict === "unverified" && !outcomes.some((o) => o === "unverified")) return false;
  }
  if (historySearchQuery) {
    const q = historySearchQuery.toLowerCase();
    const hay = [
      entry.candidate || "",
      entry.request_id || "",
      entry.rotation ? rotationLabel(entry.rotation) : "Fixture",
      setupWords(entry),
      verdictText(entry),
    ].join(" ").toLowerCase();
    if (!hay.includes(q)) return false;
  }
  return true;
}

function renderHistoryResultCell(entry) {
  if (entry.kind === "bulk" && entry.state === "complete" && typeof entry.bulk_best_delta === "number") {
    const wrap = document.createElement("span");
    wrap.className = "delta-cell";
    const num = document.createElement("span");
    num.className = `delta-val ${changeClass(entry.bulk_best_delta)}`.trim();
    num.textContent = `${signed(entry.bulk_best_delta)} DPS`;
    wrap.append(num);
    if (entry.bulk_best_outcome) wrap.append(verdictPill(entry.bulk_best_outcome));
    return wrap;
  }
  if (entry.verdicts?.length) {
    const best = entry.verdicts.reduce((a, b) => ((b.absolute ?? -Infinity) > (a.absolute ?? -Infinity) ? b : a), entry.verdicts[0]);
    const wrap = document.createElement("span");
    wrap.className = "delta-cell";
    const num = document.createElement("span");
    num.className = `delta-val ${changeClass(best.absolute)}`.trim();
    num.textContent = entry.verdicts.length > 1
      ? `${placementNames[best.placement] || best.placement}: ${signed(best.absolute)}`
      : `${signed(best.absolute)} DPS`;
    wrap.append(num, verdictPill(best.outcome));
    return wrap;
  }
  return verdictText(entry);
}

async function selectHistoryPreview(id) {
  historyPreviewId = id;
  for (const row of byId("history-rows").children) {
    row.classList.toggle("previewed", row.dataset.job === id);
  }
  const pane = byId("history-preview");
  const entry = historyEntries.find((e) => e.id === id);
  if (!entry) {
    pane.hidden = true;
    return;
  }
  pane.hidden = false;
  renderHistoryPreviewPane(entry, historyDetailCache.get(id) || null);
  if (!historyDetailCache.has(id)) {
    try {
      const response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(id)}`, { cache: "no-store" });
      if (response.ok) {
        const data = await response.json();
        if (data?.job) {
          historyDetailCache.set(id, data.job);
          if (historyPreviewId === id) renderHistoryPreviewPane(entry, data.job);
        }
      }
    } catch { /* keep summary preview */ }
  }
}

function renderHistoryPreviewPane(entry, detailJob) {
  const pane = byId("history-preview");
  pane.replaceChildren();

  const head = document.createElement("div");
  head.className = "history-preview-head";
  if (entry.kind !== "bulk" && entry.candidate_item_id) {
    const icon = createItemIconFrame(entry.candidate_item_id, entry.candidate_quality);
    icon.classList.add("lg");
    head.append(icon);
  }
  const titleBox = document.createElement("div");
  titleBox.className = "history-preview-title";
  const strong = document.createElement("strong");
  if (entry.kind === "bulk") {
    strong.textContent = "Gear Optimizer";
  } else {
    const nameSpan = document.createElement("span");
    nameSpan.className = "item";
    if (entry.candidate_quality) nameSpan.dataset.quality = entry.candidate_quality;
    nameSpan.textContent = entry.candidate || (entry.candidate_item_id ? `Item ${entry.candidate_item_id}` : entry.request_id);
    strong.append(nameSpan);
  }
  const when = document.createElement("span");
  when.className = "muted";
  when.textContent = new Date(entry.queued_at).toLocaleString();
  titleBox.append(strong, when);
  head.append(titleBox);
  pane.append(head);

  const meta = document.createElement("div");
  meta.className = "history-preview-meta";
  if (entry.rotation) {
    const rotTag = document.createElement("span");
    rotTag.className = "history-preview-tag";
    rotTag.textContent = rotationLabel(entry.rotation);
    meta.append(rotTag);
  }
  const setupTag = document.createElement("span");
  setupTag.className = "history-preview-tag";
  setupTag.textContent = entry.rotation ? setupWords(entry) : "Development fixture";
  meta.append(setupTag);
  pane.append(meta);

  const hero = document.createElement("div");
  hero.className = "history-preview-hero";
  const bestVariant = detailJob?.placements?.variants?.length
    ? detailJob.placements.variants.reduce((a, b) => (b.difference.absolute > a.difference.absolute ? b : a), detailJob.placements.variants[0])
    : null;
  const bestBulk = detailJob?.bulk?.top_results?.[0] || null;
  const diff = bestVariant?.difference || bestBulk?.difference || detailJob?.result?.difference || null;

  if (diff) {
    const dpsLine = document.createElement("div");
    dpsLine.className = `history-preview-dps ${changeClass(diff.absolute)}`.trim();
    const pct = document.createElement("span");
    pct.className = "metric-secondary";
    pct.textContent = diff.percentage === null ? "" : ` ${signed(diff.percentage)}%`;
    dpsLine.append(`${signed(diff.absolute)} DPS`, pct);
    const subRow = document.createElement("div");
    subRow.className = "inline-actions";
    const ci = diff.uncertainty?.confidence_interval;
    if (ci) {
      const half = (ci.upper - ci.lower) / 2;
      const hw = document.createElement("span");
      hw.className = "muted";
      hw.textContent = `±${number(half)} (95% interval)`;
      subRow.append(hw);
    }
    subRow.append(verdictPill(diff.outcome, outcomeName(diff)));
    hero.append(dpsLine, subRow);
    const track = createIntervalTrack(diff, { showHeader: false });
    if (track) {
      const trackCard = document.createElement("div");
      trackCard.className = "interval-card";
      trackCard.append(track);
      hero.append(trackCard);
    }
  } else {
    const p = document.createElement("p");
    p.className = "muted";
    p.textContent = verdictText(entry);
    hero.append(p);
  }
  pane.append(hero);

  if (detailJob?.placements?.variants?.length > 1) {
    const others = detailJob.placements.variants.filter((v) => v !== bestVariant);
    if (others.length) {
      const box = document.createElement("div");
      box.className = "history-preview-other";
      box.textContent = others.map((v) => {
        const slot = placementNames[v.placement] || v.placement;
        const ci = v.difference?.uncertainty?.confidence_interval;
        const half = ci ? ` ±${number((ci.upper - ci.lower) / 2)}` : "";
        return `Other placement: ${slot} · ${signed(v.difference.absolute)}${half} · ${shortOutcomeNames[v.difference.outcome] || v.difference.outcome}`;
      }).join("\n");
      pane.append(box);
    }
  }

  const actions = document.createElement("div");
  actions.className = "history-preview-actions";
  const openBtn = document.createElement("button");
  openBtn.type = "button";
  openBtn.textContent = "Open full result";
  openBtn.addEventListener("click", () => openHistoryJob(entry.id));
  actions.append(openBtn);
  if (entry.loadable) {
    const loadBtn = document.createElement("button");
    loadBtn.type = "button";
    loadBtn.className = "secondary";
    loadBtn.textContent = "Load & rerun with new settings";
    loadBtn.addEventListener("click", () => loadHistoryJob(entry.id));
    actions.append(loadBtn);
  }
  pane.append(actions);
}

function renderHistoryList() {
  const rows = byId("history-rows");
  rows.replaceChildren();
  const countBadge = byId("history-count");
  countBadge.textContent = String(historyEntries.length);
  countBadge.hidden = historyEntries.length === 0;

  const filtered = historyEntries.filter(historyEntryMatchesFilter);
  byId("history-empty").hidden = filtered.length > 0;
  if (historyEntries.length > 0 && filtered.length === 0) {
    byId("history-empty").textContent = "No comparisons match your search or filter.";
  } else {
    byId("history-empty").textContent = "Nothing here yet. Every comparison you run is listed here and kept after the service restarts: open it again, or load it to run with other settings.";
  }
  byId("history-table").hidden = filtered.length === 0;
  byId("history-hint").hidden = filtered.length === 0;

  for (const entry of filtered) {
    const row = document.createElement("tr");
    row.dataset.job = entry.id;
    row.classList.toggle("previewed", entry.id === historyPreviewId);
    row.addEventListener("click", (event) => {
      if (event.target.closest("button")) return;
      selectHistoryPreview(entry.id);
    });
    cell(row, new Date(entry.queued_at).toLocaleString());
    cell(row, entry.example ? [entryItem(entry, entry.request_id), exampleNote()].flat() : entryItem(entry, entry.request_id));
    if (entry.rotation) {
      const setup = document.createElement("span");
      setup.className = "setup-detail";
      setup.textContent = setupWords(entry);
      cell(row, [rotationLabel(entry.rotation), setup]);
    } else {
      cell(row, "Fixture");
    }
    cell(row, renderHistoryResultCell(entry));
    const actions = document.createElement("td");
    const group = document.createElement("div");
    group.className = "row-actions";
    const open = document.createElement("button");
    open.type = "button";
    open.className = "secondary";
    open.dataset.open = "";
    open.textContent = "Open";
    open.addEventListener("click", () => openHistoryJob(entry.id));
    group.append(open);
    if (entry.loadable) {
      // Only an import has an export to load; a fixture run does not.
      const load = document.createElement("button");
      load.type = "button";
      load.className = "secondary";
      load.textContent = "Load";
      load.setAttribute("aria-label", `Load the export and settings of ${entry.candidate || "this comparison"} to run it again`);
      load.addEventListener("click", () => loadHistoryJob(entry.id));
      group.append(load);
    }
    actions.append(group);
    row.append(actions);
    rows.append(row);
  }
  labelCells(byId("history-table"));
  markShownJob();

  if (filtered.length > 0) {
    const keep = filtered.some((e) => e.id === historyPreviewId) ? historyPreviewId : filtered[0].id;
    if (activeMode === "history") selectHistoryPreview(keep);
  } else {
    byId("history-preview").hidden = true;
  }
}

async function loadHistory() {
  let data;
  try {
    const response = await fetch("/api/v1/comparison-jobs?limit=20", { cache: "no-store" });
    if (!response.ok) return;
    data = await response.json();
  } catch { return; }
  historyEntries = data.jobs;
  trackQueue(data.jobs);
  renderHistoryList();
}

async function openHistoryJob(id) {
  try {
    const response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(id)}`, { cache: "no-store" });
    const data = await response.json();
    if (!response.ok || !data.job) {
      showError(data?.error?.message || "That comparison is no longer kept.");
      return;
    }
    historyDetailCache.set(id, data.job);
    finishedMeanwhile.delete(id);
    if (activeMode === "history") {
      const targetMode = (data.job.kind === "bulk" || data.job.bulk) ? "bulk" : "compare";
      setMode(targetMode, { skipAutoInspect: true });
    }
    if (data.job.state === "queued" || data.job.state === "running") {
      followJob(data.job);
    } else {
      // Stop following the one in progress; "Show the comparison in progress" returns to it.
      stream?.close();
      stream = undefined;
      renderJob(data.job);
    }
    revealComparison();
  } catch {
    showError("The service could not be reached.");
  }
}

// Brings the comparison panel into view after a person starts or opens a comparison: scrolled to only when its
// heading is out of view (on a wide window it sits beside the import, already visible), and focused so a screen
// reader continues from the result rather than from the button that started it.
function revealComparison() {
  const title = byId("comparison-title");
  scrollToIfHidden(title);
  title.focus?.({ preventScroll: true });
}

// Scrolls an element to the top of the window unless it is already in view; smooth unless motion is reduced.
function scrollToIfHidden(element) {
  const box = element.getBoundingClientRect?.();
  const inView = box && box.top >= 0 && box.bottom <= (window.innerHeight || 0);
  if (!inView) {
    const smooth = !window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    element.scrollIntoView?.({ block: "start", behavior: smooth ? "smooth" : "auto" });
  }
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
  connection.addEventListener("progress", (event) => {
    const progress = JSON.parse(event.data);
    renderBulkProgress(progress);
  });
  connection.onopen = () => showError("");
  connection.onerror = async () => {
    showError("Progress connection interrupted. Reconnecting automatically…");
    // Ask about this comparison, not the latest: one opened from the History stays in view when a newer one exists.
    // After a restart the service has recorded an unfinished comparison as interrupted, and that is what shows.
    let response;
    try {
      response = await fetch(`/api/v1/comparison-jobs/${encodeURIComponent(job.id)}`, { cache: "no-store" });
    } catch { return; /* EventSource retries while the service is unavailable. */ }
    if (stream !== connection) return;
    if (response.status === 404) {
      connection.close();
      busy = false;
      byId("state").textContent = "Interrupted";
      byId("state").dataset.state = "failed";
      byId("progress").textContent = job.import
        ? "The service restarted. Paste your export and import it again to run the comparison."
        : "The service restarted. Import the fixture to run a new comparison.";
      updateButton();
      return;
    }
    const current = response.ok ? (await response.json().catch(() => null))?.job : null;
    if (stream !== connection) return;
    if (current && (current.state === "complete" || current.state === "failed")) followJob(current);
  };
}

async function refreshWorker() {
  const wasReady = workerReady;
  try {
    const health = await jsonRequest("/healthz");
    workerReady = health.simulation_available;
    bulkAvailable = Boolean(health.worker?.bulk_available);
    if (health.worker?.bulk_max_combinations) bulkMaxCombinations = health.worker.bulk_max_combinations;
    workerChecked = true;
    byId("worker").textContent = workerReady
      ? `Simulator ready · WoWSims Forever ${health.worker.engine_revision.slice(0, 12)}`
      : `Simulator unavailable. ${health.worker_error?.message || "Run needsim engine build, then restart the service."}`;
    byId("worker-pill").dataset.status = workerReady ? "ready" : "unavailable";
    byId("worker-pill").title = byId("worker").textContent;
    if (previewLayout && workerReady) byId("worker").textContent = "Simulator ready";
  } catch (error) {
    workerReady = false;
    workerChecked = true;
    byId("worker").textContent = `Cannot connect to the local service. ${error.message} Retrying every few seconds.`;
    byId("worker-pill").dataset.status = "unavailable";
    byId("worker-pill").title = byId("worker").textContent;
  }
  updateButton();
  if (workerReady && !wasReady && pageStarted) {
    // The service came back (or finished starting): catch up on what the page could not load while it was away.
    if (!optionChoices) optionsLoaded = loadOptionChoices();
    loadHistory();
    followActiveJob();
  }
}

// The status panel: this version and, when an update source is saved, whether a newer release exists. Installing
// stays `needsim update` with the service stopped; the page only says so.
function describeUpdate(status) {
  const update = status.update;
  if (!update || !update.configured) return "";
  if (update.checking) return `Version ${status.version} · checking for updates…`;
  if (update.error) return `Version ${status.version} · could not check for updates (${update.error})`;
  if (update.available) return `Version ${status.version} · version ${update.available} is available. Stop NeedSim and run: needsim update`;
  if (update.checked_at) return `Version ${status.version} · up to date (checked ${new Date(update.checked_at).toLocaleString()})`;
  return `Version ${status.version} · not checked yet`;
}

// The development fixture panel runs a saved comparison that is not the player's character, so friends on a release
// never see it: it shows on a build from source (version "dev") or when the page is opened with ?dev.
function showFixturePanel(version) {
  const requested = new URLSearchParams(window.location?.search || "").has("dev");
  byId("fixture-panel").hidden = !(requested || (version === "dev" && !previewLayout));
}

function showStatus(status) {
  showFixturePanel(status.version);
  const text = describeUpdate(status);
  const line = byId("update-status");
  line.hidden = byId("update-check").hidden = byId("update-bar").hidden = !text;
  line.textContent = text;
}

async function refreshStatus() {
  try {
    showStatus(await jsonRequest("/api/v1/status"));
  } catch { /* the worker line already says the service cannot be reached */ }
}

byId("update-check").addEventListener("click", async () => {
  const button = byId("update-check");
  button.disabled = true;
  try {
    const update = await jsonRequest("/api/v1/update/check", { method: "POST" });
    showStatus({ ...(await jsonRequest("/api/v1/status")), update });
  } catch (error) {
    byId("update-status").textContent = `Could not check for updates. ${error.message}`;
  }
  button.disabled = false;
});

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
    revealComparison();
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
    else byId("comparison-empty").hidden = false; // the first run: say what will appear, and offer the example
  } catch (error) {
    showError(error.message);
  }
  await refreshWorker();
  importing = false;
  pageStarted = true; // from here a simulator that becomes ready is a recovery
  updateButton();
}

// ---- Import from WoW: paste, validate, then import & simulate -------------------
// Checking an export (debounced, validation-only API) never starts work; only
// Import & simulate / Ctrl+Enter post to /api/v1/imports. The field is never
// modified by an outcome, so a draft always survives a refusal.
const MAX_EXPORT_BYTES = 256 * 1024;
// The service's limit on the chosen options as JSON; /api/v1/run-options says it too (max_options_bytes).
const MAX_OPTIONS_BYTES = 64 * 1024;
const VALIDATE_DELAY_MS = 300;
const MAX_LISTED = 8;
const OPTIONS_KEY = "needsim.options";
const OPTION_GROUPS = [["raid_buffs", "Raid buffs"], ["party_buffs", "Party buffs"], ["individual_buffs", "Blessings and self buffs"], ["debuffs", "Target debuffs"]];
let optionChoices = null;
let optionsLoaded = Promise.resolve();

// A buff or arrow identifier as the game writes it: "markOfTheWild" is "Mark of the Wild". A few names the
// identifier cannot spell (an apostrophe, a colon) are listed.
const gameNameFixes = { huntersMark: "Hunter's Mark", admiralsHat: "Admiral's Hat", powerWordFortitude: "Power Word: Fortitude",
  headmastersCharge: "Headmaster's Charge", curseOfElements: "Curse of the Elements" };
const minorWords = new Set(["of", "the", "and", "a", "an", "to", "in", "on"]);
function gameName(identifier) {
  if (gameNameFixes[identifier]) return gameNameFixes[identifier];
  return identifier.replace(/([A-Z])/g, " $1").trim().split(" ")
    .map((word, index) => (index > 0 && minorWords.has(word.toLowerCase()) ? word.toLowerCase() : word.charAt(0).toUpperCase() + word.slice(1).toLowerCase()))
    .join(" ");
}

function words(name) {
  const spaced = name.replace(/([A-Z])/g, " $1").toLowerCase();
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}

// The options the person set, or null when everything is left to the preset.
// The chosen options. A request takes only those shown for the selected rotation; saving (everything) keeps the others
// too, so a Feral switch is still there when a Feral rotation is chosen again.
function readOptions(everything = false) {
  const applies = (id) => everything || optionApplies(id);
  const options = {};
  if (!everything) {
    const customTalents = activeCustomTalents();
    if (customTalents) options.talents = customTalents;
  }
  if (customConsumables) options.consumables = customConsumables;
  const duration = Number.parseInt(byId("opt-duration").value, 10);
  const iterations = Number.parseInt(byId("opt-iterations").value, 10);
  if (Number.isInteger(duration) && duration > 0) options.duration_seconds = duration;
  if (Number.isInteger(iterations) && iterations > 0) options.iterations = iterations;
  if (applies("opt-ammo") && byId("opt-ammo").value) options.ammo = byId("opt-ammo").value;
  if (applies("opt-imbue") && byId("opt-imbue").value) options.imbue = byId("opt-imbue").value;
  if (byId("opt-front").checked) options.in_front_of_target = true;
  if (applies("opt-bleed") && byId("opt-bleed").checked) options.assume_bleed_active = true;
  if (applies("opt-clearcasting") && byId("opt-clearcasting").checked) options.prepull_clearcasting = true;
  if (applies("opt-noshred") && byId("opt-noshred").checked) options.cannot_shred_target = true;
  const encounter = readEncounter();
  if (encounter) options.encounter = encounter;
  for (const [group] of OPTION_GROUPS) {
    const names = [...document.querySelectorAll(`#opt-groups input[data-group="${group}"]:checked`)].map((box) => box.value);
    if (names.length) options[group] = names;
  }
  return Object.keys(options).length ? options : null;
}

function writeOptions(options) {
  customConsumables = options?.consumables || null;
  byId("opt-duration").value = options?.duration_seconds || "";
  byId("opt-iterations").value = options?.iterations || "";
  byId("opt-front").checked = Boolean(options?.in_front_of_target);
  byId("opt-bleed").checked = Boolean(options?.assume_bleed_active);
  byId("opt-clearcasting").checked = Boolean(options?.prepull_clearcasting);
  byId("opt-noshred").checked = Boolean(options?.cannot_shred_target);
  byId("opt-imbue").value = [...byId("opt-imbue").options].some((option) => option.value === options?.imbue) ? options.imbue : "";
  byId("opt-ammo").value = [...byId("opt-ammo").options].some((option) => option.value === options?.ammo) ? options.ammo : "";
  document.querySelectorAll("#opt-groups input[data-group]").forEach((box) => {
    box.checked = Boolean(options?.[box.dataset.group]?.includes(box.value));
  });
  if (optionChoices?.encounters) writeEncounter(options?.encounter);
}

function saveOptions() {
  try { localStorage.setItem(OPTIONS_KEY, JSON.stringify(readOptions(true))); } catch { /* storage may be unavailable */ }
  updateBuffSummary();
  syncSettingsDrawerControls();
  refreshBulkForSettingsChange();
}


// The service supplies separate packages for damage and tank rotations.
function fullBuffs() {
  const tank = Boolean(currentRotation()?.tank);
  return optionChoices?.packages?.[tank ? 1 : 0]?.options || null;
}

// Replaces only the buff and debuff choices, keeping the fight length, class options and encounter as they are.
function setBuffs(buffs) {
  const current = readOptions(true) || {};
  const next = { ...current };
  for (const [group] of OPTION_GROUPS) {
    if (buffs?.[group]?.length) next[group] = [...buffs[group]];
    else delete next[group];
  }
  writeOptions(next);
  saveOptions();
}

// Says which buffs are chosen without opening the list: the full set, a count, or none.
function updateBuffSummary() {
  const line = byId("buff-summary");
  if (!line) return;
  const chosen = new Set([...document.querySelectorAll("#opt-groups input[data-group]:checked")].map((box) => `${box.dataset.group}:${box.value}`));
  const full = fullBuffs();
  const fullSet = new Set(OPTION_GROUPS.flatMap(([group]) => (full?.[group] || []).map((name) => `${group}:${name}`)));
  const count = chosen.size;
  const isFull = count > 0 && count === fullSet.size && [...chosen].every((key) => fullSet.has(key));
  line.textContent = isFull ? `Full raid buffs: ${count} buffs and debuffs.`
    : count ? `${count} ${count === 1 ? "buff or debuff" : "buffs and debuffs"} chosen.`
      : "None: no buffs or debuffs.";
}

// A run's setup in the words the result note and the History share: its options, then where its consumables came
// from (the preset, unless the person chose their own, which the options already say).
function setupWords(info) {
  const preset = info?.preset || "";
  const consumables = info?.options?.consumables ? "" : preset.endsWith("-reference-v1") ? "; reference consumables" : preset === "unbuffed-v1" ? "; no consumables" : "";
  return `${summarizeOptions(info?.options)}${consumables}`;
}

// The menu's name for a rotation ("Mage: frost"), with the class when the menu's label leaves it to its group
// ("Fury" is "Warrior: Fury"), or the engine's name when the menu no longer offers it.
function rotationLabel(name) {
  const rotation = rotationMenu.get(name);
  if (!rotation) return name;
  const className = titleWord(rotation.class);
  return className && !rotation.label.includes(className) ? `${className}: ${rotation.label}` : rotation.label;
}

function summarizeOptions(options) {
  if (!options) return "a 60-second fight with no buffs";
  const parts = [];
  if (options.talents) parts.push(`custom talents (${talentStringPoints(options.talents).join("/")})`);
  if (options.duration_seconds) parts.push(`${options.duration_seconds} s fight`);
  if (options.iterations) parts.push(`${number(options.iterations)} iterations`);
  if (options.imbue) parts.push(gameName(options.imbue));
  if (options.ammo) parts.push(`${gameName(options.ammo)} ammunition`);
  if (options.in_front_of_target) parts.push("in front of the boss");
  if (options.assume_bleed_active) parts.push("target assumed bleeding");
  if (options.prepull_clearcasting) parts.push("Clearcasting at the pull");
  if (options.cannot_shred_target) parts.push("cannot Shred");
  if (options.encounter) parts.push(summarizeEncounter(options.encounter));
  const buffs = OPTION_GROUPS.reduce((total, [group]) => total + (options[group]?.length || 0), 0);
  if (buffs) parts.push(`${buffs} ${buffs === 1 ? "buff or debuff" : "buffs and debuffs"}`);
  if (options.consumables) {
    const chosen = choicePairs(options.consumables).length;
    parts.push(chosen ? `${chosen} chosen ${chosen === 1 ? "consumable" : "consumables"}` : "no consumables");
  }
  return parts.join(", ");
}


// ---- Consumables: the rotation's reference set, none, or the person's own choice ----------------
// The two buttons choose a preset. The drawer shows what the next run will use, and editing it makes the
// person's own choice, sent as the consumables run option (it replaces the preset's set; an empty one means none).
const CLASS_IDS = { WARRIOR: 1, PALADIN: 2, HUNTER: 3, ROGUE: 4, PRIEST: 5, SHAMAN: 7, MAGE: 8, WARLOCK: 9, DRUID: 11 };
let customConsumables = null; // the person's own choice, or null when the preset decides

const referencePreset = () => currentRotation()?.presets.find((preset) => preset.consumables);
const noConsumablesPreset = () => currentRotation()?.presets.find((preset) => !preset.consumables);
const consumableOption = (id) => optionChoices?.consumables?.find((option) => option.id === id);

// What the next run uses, as a choice: the person's own, else the selected preset's set (none for unbuffed).
function effectiveConsumables() {
  if (customConsumables) return customConsumables;
  const preset = currentPreset();
  return preset?.consumables ? (preset.set || {}) : {};
}

// A choice as [field, id] pairs, single slots and lists alike.
function choicePairs(choice) {
  return Object.entries(choice || {}).flatMap(([field, value]) => (Array.isArray(value) ? value : [value]).filter(Boolean).map((id) => [field, id]));
}

function sameChoice(a, b) {
  const key = (choice) => choicePairs(choice).map(([field, id]) => `${field}:${id}`).sort().join(",");
  return key(a) === key(b);
}

// Whether the selected rotation's class may use a consumable (no allowlist: every class).
function usableConsumable(option) {
  const classId = CLASS_IDS[currentRotation()?.class];
  return !option.classes?.length || option.classes.includes(classId);
}

// Use a single native control per choice. Hovering the icon shows details
// without changing the selection, and keyboard focus uses the same tooltip.
function actionChoice(input, name, action) {
  const label = document.createElement("label");
  label.className = "buff";
  label.append(input);
  const icon = actionIcon(action, name);
  if (icon) {
    icon.removeAttribute("tabindex");
    icon.setAttribute("aria-hidden", "true");
    label.append(icon);
  }
  const text = document.createElement("span");
  text.textContent = name;
  label.append(text);
  return label;
}

function renderConsumables() {
  const container = byId("cons-slots");
  const slots = optionChoices?.consumable_slots || [];
  const chosen = effectiveConsumables();
  const showAll = byId("cons-all").checked;
  container.replaceChildren();
  for (const slot of slots) {
    const selected = [chosen[slot.field]].flat().filter(Boolean);
    const options = (optionChoices.consumables || []).filter(option =>
      option.slots.includes(slot.field) && usableConsumable(option) &&
      (showAll || option.common?.includes(slot.field) || selected.includes(option.id)))
      .sort((a, b) => (b.level || 0) - (a.level || 0) || a.name.localeCompare(b.name));
    if (!options.length) continue;
    const fieldset = document.createElement("fieldset");
    const legend = document.createElement("legend");
    legend.textContent = slot.label;
    fieldset.append(legend);
    if (!slot.multiple) options.unshift({ id: 0, name: "None" });
    for (const option of options) {
      const box = document.createElement("input");
      box.type = slot.multiple ? "checkbox" : "radio";
      box.name = `cons-${slot.field}`;
      box.value = String(option.id);
      box.dataset.field = slot.field;
      box.checked = option.id ? selected.includes(option.id) : !selected.length;
      const name = option.profession ? `${option.name} (needs ${option.profession} ${option.profession_rank})` : option.name;
      fieldset.append(actionChoice(box, name, { item_id: option.id }));
    }
    container.append(fieldset);
  }
  filterConsumables();
  updateConsumablesSummary();
}

function filterConsumables() {
  const query = byId("cons-search").value.trim().toLowerCase();
  let any = false;
  for (const group of byId("cons-slots").children) {
    const matchSlot = group.querySelector("legend").textContent.toLowerCase().includes(query);
    let visible = false;
    for (const label of group.querySelectorAll("label")) {
      label.hidden = !matchSlot && !label.textContent.toLowerCase().includes(query);
      if (!label.hidden) visible = true;
    }
    group.hidden = !visible;
    if (visible) any = true;
  }
  byId("cons-empty").hidden = any || !query;
}

function readConsumableList() {
  const choice = {};
  for (const box of byId("cons-slots").querySelectorAll("input:checked")) {
    const id = Number(box.value);
    if (!id) continue;
    const field = box.dataset.field;
    if (box.type === "checkbox") (choice[field] ||= []).push(id);
    else choice[field] = id;
  }
  for (const value of Object.values(choice)) {
    if (Array.isArray(value)) value.sort((a, b) => a - b);
  }
  return choice;
}

// An edit makes the person's own choice, unless it lands exactly on the reference set or on nothing, which are the
// presets themselves.
function consumablesEdited() {
  const choice = readConsumableList();
  const reference = referencePreset();
  if (reference && sameChoice(choice, reference.set)) return setConsumablePreset(true, false);
  if (!choicePairs(choice).length && noConsumablesPreset()) return setConsumablePreset(false, false);
  customConsumables = choice;
  saveOptions();
  updateConsumablesSummary();
}

// Chooses the reference set or none. A rotation with no preset without consumables (a Rogue, whose poisons are its
// reference set) gets none as an empty choice of its own.
function setConsumablePreset(reference, rebuild = true) {
  const preset = reference ? referencePreset() : noConsumablesPreset();
  customConsumables = null;
  if (preset) {
    byId("preset").value = preset.name;
    lastPresetKind = Boolean(preset.consumables);
    try { localStorage.setItem(PRESET_KEY, lastPresetKind ? "reference" : "unbuffed"); } catch { /* ignore */ }
  } else if (!reference) {
    customConsumables = {};
  }
  saveOptions();
  if (rebuild) renderConsumables();
  else updateConsumablesSummary();
}

// After a rotation change, the person's own choice keeps the items the new class may use.
function keepUsableConsumables() {
  if (!customConsumables) return;
  const kept = {};
  for (const [field, id] of choicePairs(customConsumables)) {
    const option = consumableOption(id);
    if (option && !usableConsumable(option)) continue;
    if (Array.isArray(customConsumables[field])) (kept[field] ||= []).push(id);
    else kept[field] = id;
  }
  customConsumables = kept;
}

function updateConsumablesSummary() {
  const line = byId("cons-summary");
  const pairs = choicePairs(effectiveConsumables());
  const listNodes = [];
  const shown = pairs.slice(0, 3);
  shown.forEach(([, id], idx) => {
    if (idx > 0) listNodes.push(", ");
    listNodes.push(itemName(consumableOption(id)?.name || `item ${id}`, "", id));
  });
  if (pairs.length > 3) listNodes.push(` and ${pairs.length - 3} more`);
  const preset = currentPreset();
  if (!currentRotation()) line.textContent = "Loading the rotation's consumables…";
  else if (customConsumables) {
    if (pairs.length) line.replaceChildren(`Your own choice, ${pairs.length}: `, ...listNodes, ".");
    else line.textContent = "None: no consumables.";
  } else if (preset?.consumables) {
    const base = preset.label.replace(": needs Engineering 300", "") + (preset.needs_engineering ? " (needs Engineering 300)" : "");
    if (listNodes.length) line.replaceChildren(`${base}: `, ...listNodes, ".");
    else line.textContent = `${base}.`;
  } else line.textContent = "None: no consumables.";
  byId("drawer-cons-summary").textContent = line.textContent;
  const refActive = Boolean(!customConsumables && preset?.consumables);
  const noneActive = Boolean((customConsumables && pairs.length === 0) || (!customConsumables && !preset?.consumables));
  for (const prefix of ["cons-", "drawer-cons-"]) {
    byId(prefix + "none").disabled = !currentRotation();
    byId(prefix + "reference").disabled = !referencePreset();
    setActiveChoice(byId(prefix + "reference"), refActive);
    setActiveChoice(byId(prefix + "none"), noneActive);
  }
}

// ---- Encounter editor: the engine's own targets, edited as given ----------------
// The targets are native Target messages (copied from the engine's saved encounters). They are sent only when they
// differ from the default Raid Target, so an untouched editor changes nothing.
const STAT_ARMOR = 27;
const STAT_COUNT = 39;
const INPUT_TYPES = ["Bool", "Number", "Enum"];
let encTargets = null; // null = the default target
let encPreset = "";

const enumName = (list, value) => (typeof value === "number" ? list?.[value] : value);

// The engine's saved encounters list enum values as numbers; the editor works with the names.
function fromPreset(target) {
  const copy = JSON.parse(JSON.stringify(target));
  if ("mobType" in copy) copy.mobType = enumName(optionChoices.mob_types, copy.mobType);
  if ("spellSchool" in copy) copy.spellSchool = enumName(optionChoices.spell_schools, copy.spellSchool);
  for (const input of copy.targetInputs || []) input.inputType = typeof input.inputType === "number" ? INPUT_TYPES[input.inputType] : (input.inputType || "Bool");
  return copy;
}

const defaultTargets = () => (optionChoices?.encounters?.[0]?.targets || []).map(fromPreset);
const currentTargets = () => encTargets || defaultTargets();

function readEncounter() {
  if (!optionChoices) return undefined;
  const encounter = {};
  if (encTargets && JSON.stringify(encTargets) !== JSON.stringify(defaultTargets())) {
    encounter.targets = encTargets;
    encounter.preset = encPreset || "Custom";
  }
  const number = (id) => { const value = Number.parseFloat(byId(id).value); return Number.isFinite(value) ? value : undefined; };
  const variation = number("enc-variation"), exec20 = number("enc-exec20"), exec35 = number("enc-exec35");
  if (variation) encounter.duration_variation_seconds = variation;
  if (exec20 !== undefined) encounter.execute_20_percent = exec20;
  if (exec35 !== undefined) encounter.execute_35_percent = exec35;
  const areas = [...document.querySelectorAll("#enc-areas input:checked")].map((box) => box.value);
  if (areas.length) encounter.area_types = areas;
  return Object.keys(encounter).length ? encounter : undefined;
}

function writeEncounter(encounter) {
  encTargets = encounter?.targets ? JSON.parse(JSON.stringify(encounter.targets)) : null;
  encPreset = encounter?.preset || "";
  byId("enc-variation").value = encounter?.duration_variation_seconds ?? "";
  byId("enc-exec20").value = encounter?.execute_20_percent ?? "";
  byId("enc-exec35").value = encounter?.execute_35_percent ?? "";
  document.querySelectorAll("#enc-areas input").forEach((box) => { box.checked = Boolean(encounter?.area_types?.includes(box.value)); });
  byId("enc-preset").value = encPreset && [...byId("enc-preset").options].some((option) => option.value === encPreset) ? encPreset : (encTargets ? "Custom" : optionChoices?.encounters?.[0]?.path || "");
  renderTargets();
}

function summarizeEncounter(encounter) {
  const parts = [];
  if (encounter.targets) parts.push(`${encounter.targets.length} target${encounter.targets.length === 1 ? "" : "s"} (${encounter.preset || "custom"})`);
  if (encounter.duration_variation_seconds) parts.push(`length varies by ${encounter.duration_variation_seconds} s`);
  if (encounter.execute_20_percent !== undefined) parts.push(`${encounter.execute_20_percent}% below 20% health`);
  if (encounter.execute_35_percent !== undefined) parts.push(`${encounter.execute_35_percent}% below 35% health`);
  if (encounter.area_types) parts.push(`area ${encounter.area_types.map((name) => words(name.replace("AreaType", ""))).join(", ")}`);
  return parts.join(", ");
}

function edit(mutate) {
  encTargets = currentTargets();
  mutate(encTargets);
  byId("enc-preset").value = "Custom";
  encPreset = "Custom";
  saveOptions();
}

function numberField(label, value, onInput, tooltip) {
  const wrap = document.createElement("label");
  wrap.className = "field-label enc-field";
  if (tooltip) wrap.title = tooltip;
  const input = document.createElement("input");
  input.type = "number"; input.step = "any"; input.min = "0"; input.value = value ?? "";
  input.addEventListener("input", () => { const parsed = Number.parseFloat(input.value); onInput(Number.isFinite(parsed) ? parsed : 0); });
  wrap.append(`${label} `, input);
  return wrap;
}

function checkField(label, value, onChange, tooltip) {
  const wrap = document.createElement("label");
  wrap.className = "field-label enc-field";
  if (tooltip) wrap.title = tooltip;
  const box = document.createElement("input");
  box.type = "checkbox"; box.checked = Boolean(value);
  box.addEventListener("change", () => onChange(box.checked));
  wrap.append(box, ` ${label}`);
  return wrap;
}

function selectField(label, names, value, onChange) {
  const wrap = document.createElement("label");
  wrap.className = "field-label enc-field";
  const select = document.createElement("select");
  for (const name of names) {
    const option = document.createElement("option");
    option.value = name;
    option.textContent = words(name.replace(/^(MobType|SpellSchool)/, ""));
    select.append(option);
  }
  select.value = value ?? names[0];
  select.addEventListener("change", () => onChange(select.value));
  wrap.append(`${label} `, select);
  return wrap;
}

function statArray(target) {
  target.stats = Array.from({ length: STAT_COUNT }, (_, index) => target.stats?.[index] ?? 0);
  return target.stats;
}

function renderTargets() {
  const container = byId("enc-targets");
  container.replaceChildren();
  if (!optionChoices) return;
  const targets = currentTargets();
  targets.forEach((target, index) => {
    const box = document.createElement("fieldset");
    box.className = "enc-target";
    const legend = document.createElement("legend");
    legend.textContent = `Target ${index + 1}${target.name ? `: ${target.name}` : ""}`;
    box.append(legend);
    const set = (key) => (value) => edit((all) => { all[index][key] = value; });
    const text = document.createElement("label");
    text.className = "field-label enc-field";
    const name = document.createElement("input");
    name.type = "text"; name.value = target.name || ""; name.maxLength = 64;
    name.addEventListener("input", () => set("name")(name.value));
    text.append("Name ", name);
    box.append(text,
      numberField("Level (1–73)", target.level, set("level")),
      selectField("Creature type", optionChoices.mob_types, target.mobType || "MobTypeUnknown", set("mobType")),
      numberField("Armor", target.stats?.[STAT_ARMOR], (value) => edit((all) => { statArray(all[index])[STAT_ARMOR] = value; })),
      numberField("Melee hit damage", target.minBaseDamage, set("minBaseDamage")),
      numberField("Damage spread (0–1)", target.damageSpread, set("damageSpread")),
      numberField("Swing time (seconds)", target.swingSpeed, set("swingSpeed")),
      selectField("Spell school of its attacks", optionChoices.spell_schools, target.spellSchool || optionChoices.spell_schools[0], set("spellSchool")),
      numberField("Tanked by raid slot (-1 for nobody)", target.tankIndex ?? 0, (value) => edit((all) => { all[index].tankIndex = Math.trunc(value); }), "Index into the raid's tanks; the simulated raid has none."),
      checkField("Can land crushing blows", target.canCrush, set("canCrush")),
      checkField("Hastes its swing when it parries", target.parryHaste, set("parryHaste")),
      checkField("Dual wields", target.dualWield, set("dualWield")),
      checkField("Dual wield penalty", target.dualWieldPenalty, set("dualWieldPenalty")),
      checkField("Cannot be dodged (Sunwell Radiance)", target.suppressDodge, set("suppressDodge")));
    (target.targetInputs || []).forEach((input, inputIndex) => {
      const change = (field) => (value) => edit((all) => { all[index].targetInputs[inputIndex][field] = value; });
      const tooltip = input.tooltip || "";
      if (input.inputType === "Number") box.append(numberField(input.label, input.numberValue, change("numberValue"), tooltip));
      else if (input.inputType === "Enum") {
        const wrap = document.createElement("label");
        wrap.className = "field-label enc-field";
        wrap.title = tooltip;
        const select = document.createElement("select");
        (input.enumOptions || []).forEach((entry, position) => select.append(new Option(entry, String(position))));
        select.value = String(input.enumValue || 0);
        select.addEventListener("change", () => change("enumValue")(Number.parseInt(select.value, 10)));
        wrap.append(`${input.label} `, select);
        box.append(wrap);
      } else box.append(checkField(input.label, input.boolValue, change("boolValue"), tooltip));
    });
    if (targets.length > 1) {
      const remove = document.createElement("button");
      remove.type = "button"; remove.className = "secondary"; remove.textContent = "Remove this target";
      remove.addEventListener("click", () => { edit((all) => { all.splice(index, 1); }); renderTargets(); });
      box.append(remove);
    }
    container.append(box);
  });
  byId("enc-add").disabled = targets.length >= (optionChoices.max_targets || 10);
}

function initializeEncounter() {
  const select = byId("enc-preset");
  select.replaceChildren();
  for (const preset of optionChoices.encounters || []) select.append(new Option(preset.path.replace("Default/", ""), preset.path));
  select.append(new Option("Custom (edited below)", "Custom"));
  const areas = byId("enc-areas");
  for (const name of optionChoices.area_types || []) {
    if (name === "AreaTypeUnknown") continue;
    const label = document.createElement("label");
    label.className = "buff";
    const box = document.createElement("input");
    box.type = "checkbox"; box.value = name;
    box.addEventListener("change", saveOptions);
    label.append(box, ` ${words(name.replace("AreaType", ""))}`);
    areas.append(label);
  }
  select.addEventListener("change", () => {
    const preset = optionChoices.encounters.find((entry) => entry.path === select.value);
    if (!preset) return;
    encTargets = preset.targets.map(fromPreset);
    encPreset = preset.path;
    renderTargets();
    saveOptions();
  });
  for (const id of ["enc-variation", "enc-exec20", "enc-exec35"]) byId(id).addEventListener("input", saveOptions);
  byId("enc-add").addEventListener("click", () => {
    edit((all) => { all.push(JSON.parse(JSON.stringify(all[all.length - 1] || defaultTargets()[0]))); });
    renderTargets();
  });
  // Standing in front of the boss is part of the encounter on the page, so the default encounter turns it off too.
  byId("enc-reset").addEventListener("click", () => { writeEncounter(undefined); byId("opt-front").checked = false; saveOptions(); });
}

// The engine's weapon imbues for an Enhancement Shaman (the worker validates the same names).
for (const imbue of ["WindfuryWeapon", "FlametongueWeapon", "FrostbrandWeapon", "RockbiterWeapon"]) {
  const option = document.createElement("option");
  option.value = imbue;
  option.textContent = imbue.replace("Weapon", " Weapon");
  document.getElementById("opt-imbue").append(option);
}

async function loadOptionChoices() {
  try {
    const response = await fetch("/api/v1/run-options", { cache: "no-store" });
    if (!response.ok) return;
    optionChoices = await response.json();
  } catch { return; }
  if (optionChoices.default_iterations) byId("opt-iterations").placeholder = String(optionChoices.default_iterations);
  const ammo = byId("opt-ammo");
  for (const arrow of optionChoices.arrows || []) {
    if ([...ammo.options].some((option) => option.value === arrow)) continue;
    const option = document.createElement("option");
    option.value = arrow;
    option.textContent = gameName(arrow);
    ammo.append(option);
  }
  const container = byId("opt-groups");
  container.replaceChildren();
  for (const [group, title] of OPTION_GROUPS) {
    const names = optionChoices.groups?.[group] || [];
    if (!names.length) continue;
    const fieldset = document.createElement("fieldset");
    const legend = document.createElement("legend");
    legend.textContent = title;
    fieldset.append(legend);
    for (const name of names) {
      const box = document.createElement("input");
      box.type = "checkbox"; box.value = name; box.dataset.group = group;
      box.addEventListener("change", saveOptions);
      fieldset.append(actionChoice(box, gameName(name), optionChoices.buff_actions?.[name]));
    }
    container.append(fieldset);
  }
  initializeEncounter();
  const preset = optionChoices.packages?.[0];
  const button = byId("opt-package");
  button.disabled = !preset;
  if (preset) button.title = preset.description;
  try { writeOptions(JSON.parse(localStorage.getItem(OPTIONS_KEY) || "null")); } catch { /* ignore */ }
  updateBuffSummary();
  syncSettingsDrawerControls();
  renderConsumables();
}

function sameBuffSelection(a, b) {
  for (const [group] of OPTION_GROUPS) {
    const sa = new Set(a?.[group] || []);
    const sb = new Set(b?.[group] || []);
    if (sa.size !== sb.size) return false;
    for (const v of sa) if (!sb.has(v)) return false;
  }
  return true;
}

function setActiveChoice(button, active) {
  button.classList.toggle("active", active);
  button.setAttribute("aria-pressed", String(active));
}

function syncSettingsDrawerControls() {
  const durationVal = Number.parseInt(byId("opt-duration").value, 10);
  const effectiveDuration = Number.isInteger(durationVal) && durationVal > 0 ? durationVal : 60;
  const iterVal = byId("opt-iterations").valueAsNumber;
  const effectiveIterations = Number.isNaN(iterVal) ? optionChoices?.default_iterations : iterVal;

  document.querySelectorAll("#duration-chips [data-duration]").forEach((btn) => {
    const active = Number.parseInt(btn.dataset.duration, 10) === effectiveDuration;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-pressed", String(active));
  });
  document.querySelectorAll("#iterations-chips [data-iterations]").forEach((btn) => {
    setActiveChoice(btn, Number(btn.dataset.iterations) === effectiveIterations);
  });

  const currentOpts = readOptions(true) || {};
  const buffCount = OPTION_GROUPS.reduce((sum, [g]) => sum + (currentOpts[g]?.length || 0), 0);
  const full = fullBuffs();
  const hasRaidBuffs = Boolean(full && sameBuffSelection(currentOpts, full));
  const isRaid = hasRaidBuffs && effectiveDuration === 180;
  const isUnbuffed = buffCount === 0 && effectiveDuration === 60;

  setActiveChoice(byId("quick-raid"), isRaid);
  byId("quick-raid").disabled = !full;
  setActiveChoice(byId("quick-unbuffed"), isUnbuffed);

  const durLabel = effectiveDuration % 60 === 0 ? `${effectiveDuration / 60} min` : `${effectiveDuration} s`;
  const buffLabel = hasRaidBuffs
    ? "Full raid buffs"
    : buffCount > 0 ? `${buffCount} ${buffCount === 1 ? "buff/debuff" : "buffs & debuffs"}`
      : "No buffs";
  const iterLabel = Number.isInteger(iterVal) && iterVal > 0
    ? `${number(iterVal)} fights`
    : optionChoices?.default_iterations ? `${number(optionChoices.default_iterations)} fights (default)` : "Default fights";
  const parts = [durLabel, buffLabel, iterLabel];
  if (currentOpts.in_front_of_target) parts.push("in front");
  if (currentOpts.encounter) parts.push("custom encounter");
  byId("setup-fight-summary").textContent = parts.join(" · ");

  syncDrawerRerun();
}

function syncDrawerRerun() {
  const canRerun = activeMode === "bulk" ? !byId("bulk-submit").disabled : !busy && !importBlocker();
  byId("settings-drawer-rerun").hidden = !canRerun;
  byId("consumables-drawer-rerun").hidden = !canRerun;
}

function initializeDrawer(id) {
  const panel = byId(id);
  const opener = byId("open-" + id);
  const close = () => {
    hideItemTooltip();
    panel.hidden = true;
    document.querySelector("main").inert = false;
    document.querySelector(".topbar").inert = false;
    opener.focus({ preventScroll: true });
  };
  opener.addEventListener("click", () => {
    hideItemTooltip();
    syncSettingsDrawerControls();
    if (id === "consumables-drawer") {
      byId("cons-search").value = "";
      filterConsumables();
    }
    document.querySelector("main").inert = true;
    document.querySelector(".topbar").inert = true;
    panel.hidden = false;
    panel.querySelector(".drawer-body").scrollTop = 0;
    byId(id + "-close").focus();
  });
  for (const action of ["close", "backdrop", "done"]) {
    byId(id + "-" + action).addEventListener("click", close);
  }
  byId(id + "-rerun").addEventListener("click", () => {
    close();
    if (activeMode === "bulk") submitBulkJob();
    else submitImport();
  });
  panel.addEventListener("keydown", event => {
    if (event.key === "Escape") {
      event.preventDefault();
      close();
    }
  });
}

function initializeSettingsDrawer() {
  initializeDrawer("settings-drawer");
  initializeDrawer("consumables-drawer");

  byId("quick-raid").addEventListener("click", () => {
    const full = fullBuffs();
    if (!full) return;
    byId("opt-duration").value = "180";
    setBuffs(full);
    updateImportButton();
  });
  byId("quick-unbuffed").addEventListener("click", () => {
    byId("opt-duration").value = "";
    setBuffs(null);
    updateImportButton();
  });

  document.querySelectorAll("#duration-chips [data-duration]").forEach((btn) => {
    btn.addEventListener("click", () => {
      byId("opt-duration").value = btn.dataset.duration;
      saveOptions();
      updateImportButton();
    });
  });
  document.querySelectorAll("#iterations-chips [data-iterations]").forEach((btn) => {
    btn.addEventListener("click", () => {
      // Selecting the default clears only the iteration override.
      byId("opt-iterations").value = Number(btn.dataset.iterations) === optionChoices?.default_iterations
        ? "" : btn.dataset.iterations;
      saveOptions();
      updateImportButton();
      updateBulkSubmitButton();
      if (bulkInspection && !optionRangeProblem()) scheduleBulkEstimate();
    });
  });

  byId("history-search").addEventListener("input", (event) => {
    historySearchQuery = event.target.value.trim();
    renderHistoryList();
  });
  document.querySelectorAll("#history-filters [data-history-filter]").forEach((btn) => {
    btn.addEventListener("click", () => {
      historyFilterVerdict = btn.dataset.historyFilter || "all";
      document.querySelectorAll("#history-filters [data-history-filter]").forEach((chip) => {
        const active = chip === btn;
        chip.classList.toggle("active", active);
        chip.setAttribute("aria-pressed", String(active));
      });
      renderHistoryList();
    });
  });
}

function initializeOptions() {
  byId("opt-duration").addEventListener("input", () => { saveOptions(); updateImportButton(); });
  byId("opt-iterations").addEventListener("input", () => {
    saveOptions();
    updateImportButton();
    updateBulkSubmitButton();
    if (bulkInspection && !optionRangeProblem()) scheduleBulkEstimate();
  });
  byId("opt-ammo").addEventListener("change", saveOptions);
  byId("opt-imbue").addEventListener("change", saveOptions);
  byId("opt-front").addEventListener("change", saveOptions);
  byId("opt-bleed").addEventListener("change", saveOptions);
  byId("opt-clearcasting").addEventListener("change", saveOptions);
  byId("opt-noshred").addEventListener("change", saveOptions);
  // Clears the fight and buff choices; the consumables are chosen in their own section and stay.
  byId("opt-clear").addEventListener("click", () => { writeOptions(customConsumables ? { consumables: customConsumables } : null); saveOptions(); });
  // Both buff buttons change only the buffs: the fight length, class options and encounter stay as chosen.
  byId("opt-package").addEventListener("click", () => { const full = fullBuffs(); if (full) setBuffs(full); });
  byId("opt-buffs-none").addEventListener("click", () => setBuffs(null));
  for (const prefix of ["cons-", "drawer-cons-"]) {
    byId(prefix + "reference").addEventListener("click", () => setConsumablePreset(true));
    byId(prefix + "none").addEventListener("click", () => setConsumablePreset(false));
  }
  byId("cons-slots").addEventListener("change", consumablesEdited);
  byId("cons-search").addEventListener("input", filterConsumables);
  byId("cons-all").addEventListener("change", renderConsumables);
  initializeSettingsDrawer();
  optionsLoaded = loadOptionChoices();
}

const PRESET_KEY = "needsim.preset"; // "reference" or "unbuffed" (older pages saved a preset name)
let lastPresetKind = false; // true when the person last chose a reference (consumables) preset
const ROTATION_KEY = "needsim.rotation";
let validateTimer;
let validateSeq = 0;
let validateController;
let validatedText = null; // the exact text the service last accepted as a valid export
let submitting = false;
let clipboardReadable = false;

const exportBytes = (text) => new TextEncoder().encode(text).length;

// The rotation is chosen for the person from the pasted export: the service reads the
// class and where the talent points went. A choice the person makes by hand is
// remembered per class, and preferred whenever it fits a later export of that class.
const CLASS_ROTATION_KEY = "needsim.rotation.class.";
let exportClass = null; // the class of the export the rotation was last matched to
const titleWord = (word) => word ? word[0].toUpperCase() + word.slice(1).toLowerCase() : "";
const rotationOption = (name) => rotationMenu.has(name) ? { textContent: rotationMenu.get(name).label } : undefined;

function hideRotationNote() {
  exportClass = null;
  byId("rotation-note").hidden = true;
}

async function suggestRotation(text, sequence, { preserveRotation = false } = {}) {
  let suggestion;
  try {
    const response = await fetch("/api/v1/rotations", {
      method: "POST", cache: "no-store", headers: { "Content-Type": "application/json" }, body: text,
    });
    if (!response.ok) return; // a suggestion is a convenience: the import still says what is wrong
    suggestion = await response.json();
  } catch { return; }
  await menuLoaded;
  if (sequence !== validateSeq) return; // the text changed while the service answered
  applySuggestion(suggestion, { preserveRotation });
}

function applySuggestion(suggestion, { preserveRotation = false } = {}) {
  const select = byId("rotation");
  const note = byId("rotation-note");
  const className = titleWord(suggestion.class);
  const points = (suggestion.tree_points || []).join("/");
  const available = (suggestion.rotations || []).filter((name) => rotationOption(name));
  exportClass = suggestion.class;
  if (preserveRotation) {
    // Loading from History explicitly chose a rotation; keep it intact even if it differs from the export's default suggestion.
    note.hidden = true;
    return;
  }
  if (!available.length) {
    note.textContent = suggestion.tree_points
      ? `No simulated rotation fits this ${className} build (talents ${points}); healer builds have only a gear planner upstream.`
      : `${className || "This class"} cannot be simulated.`;
    note.hidden = false;
    return;
  }
  let remembered = null;
  try { remembered = localStorage.getItem(CLASS_ROTATION_KEY + suggestion.class); } catch { /* storage may be unavailable */ }
  let chosen = select.value;
  if (!available.includes(chosen)) chosen = available.includes(remembered) ? remembered : available[0];
  const changed = chosen !== select.value;
  if (changed) {
    select.value = chosen;
    rotationChanged(false);
  }
  const label = rotationOption(chosen).textContent;
  const basis = suggestion.by_talents ? `your ${className} talents (${points})` : `a ${className} export`;
  const others = available.filter((name) => name !== chosen).map((name) => rotationOption(name).textContent);
  note.textContent = `${changed ? "Rotation set to" : "Rotation"} ${label}${changed ? " to match" : " matches"} ${basis}.` +
    (others.length ? ` Also fits: ${others.join("; ")}.` : "");
  note.hidden = false;
}

// byUser marks a choice made in the menu; an automatic one is not remembered as the person's.
function rotationChanged(byUser) {
  syncPresetToRotation(Boolean(lastPresetKind));
  try {
    localStorage.setItem(ROTATION_KEY, byId("rotation").value);
    if (byUser && exportClass) localStorage.setItem(CLASS_ROTATION_KEY + exportClass, byId("rotation").value);
  } catch { /* ignore */ }
  if (byUser) byId("rotation-note").hidden = true; // it described the automatic choice
  refreshBulkForSettingsChange();
}

function resetImportView() {
  byId("import-status").hidden = true;
  byId("import-status").className = "";
  byId("import-link").hidden = true;
  byId("import-error").hidden = true;
  byId("import-issues").replaceChildren();
  byId("import-context").hidden = true;
  byId("setup-character-meta").textContent = "Paste an export to match your class, rotation and talents.";
  byId("bulk-char-badge").textContent = "";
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

function showExportContext(text, requestId) {
  const parsed = parsedExport(text);
  const character = parsed?.character;
  const bagCount = Array.isArray(character?.bag_items) ? character.bag_items.length : 0;
  const candEl = byId("ctx-candidate");
  if (parsed?.trigger?.type === "bags") {
    candEl.textContent = `Bag export (${bagCount} equippable ${bagCount === 1 ? "item" : "items"} scanned)`;
  } else if (parsed?.candidate?.item?.id > 0) {
    candEl.replaceChildren(
      itemName(candidateName(parsed.candidate), linkQuality(parsed.candidate?.item?.link), parsed.candidate.item.id, {
        enchantId: parsed.candidate.item.enchant_id || 0,
        suffixId: parsed.candidate.item.random_suffix_id || 0,
      }),
      ` · ${parsed.candidate?.equip_location ?? "slot unknown"}`,
    );
  } else {
    candEl.textContent = parsed ? `${candidateName(parsed.candidate)} · ${parsed.candidate?.equip_location ?? "slot unknown"}` : "Not shown";
  }
  byId("ctx-character").textContent = character ? `${character.class} · level ${character.level} · ${character.id}` : "Not shown";
  byId("ctx-captured").textContent = parsed?.captured_at ?? "Not shown";
  byId("ctx-request").textContent = requestId;
  byId("ctx-session").textContent = parsed?.session_id ?? "Not shown";
  byId("import-context").hidden = false;
  if (character) {
    const race = character.race ? ` · ${titleWord(character.race)}` : "";
    const label = `${titleWord(character.class)} · Level ${character.level}${race}`;
    byId("setup-character-meta").textContent = label;
    byId("bulk-char-badge").textContent = label;
  }
}

function showValidExport(text, result) {
  const parsed = parsedExport(text);
  showImportStatus(parsed?.trigger?.type === "bags"
    ? "Valid bag export. Loaded into Gear Optimizer below."
    : "Valid export. Press Import & simulate (or Ctrl+Enter) to compare it; engine support is checked then.", true);
  showExportContext(text, result.request_id);
}

function incompleteReasons(parsed) {
  return [...stringList(parsed?.snapshot?.missing_fields).map((name) => `Missing: ${name}`),
    ...stringList(parsed?.snapshot?.unsupported_features).map((name) => `Unsupported: ${name}`)];
}

function incompleteNotes(parsed) {
  return stringList(parsed?.snapshot?.unsupported_features).includes("loot_ui_test_only")
    ? ["This is a /needsim testroll diagnostic, not a real loot roll."] : [];
}

// Names the part of an export an issue is about in words ("Talents", "Equipped gear, chest slot") instead of the
// export's field path; a path it does not know is shown as it is, so nothing is hidden.
const fieldWords = {
  talents: "Talents", equipment: "Equipped gear", professions: "Professions", weapon_skills: "Weapon skills", race_id: "Race",
  level: "Level", class: "Class", faction: "Faction", hunter: "Hunter ammunition, bags and pet", id: "Character",
};
function fieldName(path) {
  const parts = String(path || "").split(".");
  if (parts[0] === "character" && fieldWords[parts[1]]) {
    if (parts[1] === "equipment" && parts[2]) return `Equipped gear, ${parts[2].replaceAll("_", " ")} slot`;
    if (parts[1] === "hunter" && parts[2] === "pet_family") return "Hunter pet family";
    if (parts[1] === "hunter" && parts[2] === "pet_training") return "Hunter pet training";
    return fieldWords[parts[1]];
  }
  if (parts[0] === "candidate") return "The dropped item";
  if (parts[0] === "client") return "Game client";
  if (parts[0] === "snapshot") return "Export completeness";
  return path;
}

function describeServerError(status, error, text) {
  const detail = error?.message ? [`Service message: ${error.message}`] : [];
  const issues = (error?.issues || []).map((issue) => `${fieldName(issue.path)}: ${issue.message}`);
  const parsed = parsedExport(text);
  const withIssues = issues.length ? issues : detail;
  switch (error?.code) {
    case "invalid_json":
      return ["This does not look like a complete NeedSim export. It may be cut off; copy it again using Select all in the WoW window.", detail];
    case "request_too_large":
      return [`The export is larger than the ${MAX_EXPORT_BYTES / 1024} KiB limit.`, detail];
    case "unsupported_protocol_version":
      return [`This export uses protocol version ${parsed?.protocol_version ?? "unknown"}; only version 1 is supported. Update the addon and service together.`, detail];
    case "incomplete_snapshot":
    case "unsupported_features":
      return ["The export is incomplete; copy it again.", [...incompleteNotes(parsed), ...incompleteReasons(parsed), ...(incompleteReasons(parsed).length ? [] : detail)]];
    case "invalid_request": {
      if ((error.issues || []).some((issue) => issue.path === "client.product")) {
        return ["This export came from a Retail client; only WoW Forever exports are supported.", withIssues];
      }
      // The addon omits a field it could not read and marks the snapshot incomplete;
      // that is "copy it again", not a format problem.
      if (parsed?.snapshot?.complete === false) {
        return ["The export is incomplete; copy it again.", [...incompleteNotes(parsed), ...incompleteReasons(parsed), ...issues]];
      }
      return ["The export does not match the NeedSim v1 format.", withIssues];
    }
    // Refusals from the import API: the export is well formed but cannot be simulated.
    case "unsupported_candidate":
      return [`Not supported yet: ${error.message} Nothing was simulated.`, withIssues];
    case "invalid_candidate":
    case "candidate_not_equippable":
    case "no_legal_placement":
      return [`${error.message} Nothing was simulated.`, withIssues];
    case "unsupported_export":
      if (currentPreset()?.needs_engineering && (error.issues || []).some((issue) => issue.path === "character.professions")) {
        return ["The Reference consumables preset needs Engineering 300. Choose Unbuffed, or use a character with it. Nothing was simulated.", withIssues];
      }
      return ["Not supported yet: this character or gear cannot be simulated without losing information. Nothing was simulated.", withIssues];
    case "unsupported_export_settings":
      // The service names the setting it refused (a rotation, a preset, an option out of range) in words.
      return [error.message ? `${error.message} Nothing was simulated.` : "Choose a rotation and simulation preset.", []];
    case "options_too_large":
      return [`${error.message || "The fight and buff options are too large."} Your pasted text is kept.`, []];
    case "unsupported_character":
      // The service builds this message from its spec registry, so it names what is supported today.
      return [`Not supported: ${error.message || "this class or specialization cannot be simulated."} Nothing was simulated.`, issues];
    case "unsupported_client":
      return ["Not supported yet: this game client build is not recognised.", detail];
    case "invalid_armor_candidate":
    case "unsupported_armor_candidate":
      return ["Not supported yet: only ordinary Warrior plate chest armor can be compared.", detail];
    case "import_conflict":
      return ["A different export was imported earlier with this session and request ID, so this one cannot be told apart from it. Click Sim in WoW again for a new request.", detail];
    case "invalid_query":
      return ["The page sent an invalid request. Reload the page and try again.", detail];
    default:
      return [status === 403 || status === 415 ? "The local service refused the request." : `The export was not accepted (HTTP ${status}).`, detail];
  }
}

async function validateExport({ preserveRotation = false, skipBulkInspect = false } = {}) {
  clearTimeout(validateTimer);
  const text = byId("export-text").value;
  const sequence = ++validateSeq;
  validateController?.abort();
  validatedText = null;
  hideRotationNote();
  updateImportButton();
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
    if (response.ok && data?.valid) {
      validatedText = text;
      showValidExport(text, data);
      suggestRotation(text, sequence, { preserveRotation });
      syncTalentsForExport(text, sequence);
      if (!skipBulkInspect) inspectExportForBulk(text, sequence);
    } else {
      clearBulkInspection();
      clearTalentContext(false);
      const [summary, details] = describeServerError(response.status, data?.error, text);
      showImportError(summary, details);
    }
  } catch (error) {
    if (sequence !== validateSeq || error.name === "AbortError") return;
    showImportError("Cannot reach the local NeedSim service. Check that it is still running; your pasted text is kept.");
  } finally {
    if (sequence === validateSeq) updateImportButton();
  }
}

function scheduleValidation() {
  clearTimeout(validateTimer);
  // Invalidate any check already in flight: its answer is about older text.
  validateSeq++;
  validateController?.abort();
  validatedText = null; // an edit disables Import & simulate until it is checked again
  clearTalentContext(false);
  hideRotationNote();
  updateImportButton();
  // A result describes the text that was checked; never leave it showing for edited text.
  if (byId("export-text").value.trim()) showImportStatus("Checking export…", false);
  else resetImportView();
  validateTimer = setTimeout(validateExport, VALIDATE_DELAY_MS);
}

// Why Import & simulate is unavailable right now, or "" when it can be used.
// Why Import & simulate is disabled, most useful first. Nothing is said about the simulator or the rotation menu
// before they have had a chance to answer, so a page that is still loading does not flash a warning.
function importBlocker() {
  if (submitting) return "Importing…";
  if (workerChecked && !workerReady) return "The simulator is unavailable (see the status at the top), so nothing can be simulated.";
  const range = optionRangeProblem();
  if (range) return range;
  const talentIssue = customTalentProblem();
  if (talentIssue) return talentIssue;
  if (validatedText === null || validatedText !== byId("export-text").value) return "Paste a complete export above; Import & simulate is enabled once it checks out.";
  if (!rotationMenu.size || !workerChecked) return "Waiting for the service…";
  return "";
}

// A fight length or iteration count outside what the service accepts, said at the field before anything is sent.
function optionRangeProblem() {
  const checks = [
    ["opt-duration", 1, optionChoices?.max_duration_seconds || 600, "The fight length must be"],
    ["opt-iterations", 3, optionChoices?.max_iterations || 100000, "Iterations must be"],
  ];
  let problem = "";
  for (const [id, min, max, start] of checks) {
    const field = byId(id);
    const text = String(field.value ?? "").trim();
    const value = Number(text);
    const bad = text !== "" && (!Number.isInteger(value) || value < min || value > max);
    if (bad) field.setAttribute("aria-invalid", "true");
    else field.removeAttribute("aria-invalid");
    if (bad && !problem) problem = `${start} a whole number from ${number(min)} to ${number(max)}${id === "opt-duration" ? " seconds" : ""}.`;
  }
  return problem;
}

function updateImportButton() {
  const blocker = importBlocker();
  byId("import-submit").disabled = Boolean(blocker);
  if (previewLayout) {
    byId("import-note").textContent = blocker;
    return;
  }
  byId("import-note").textContent = `${blocker || "Ready: press Import & simulate or Ctrl+Enter."} ${clipboardReadable
    ? "Press Ctrl+V in the field, or use Paste from clipboard."
    : "The clipboard button is unavailable in this browser context: click the field and press Ctrl+V."}`;
}

async function followActiveJob() {
  try {
    const latest = await jsonRequest("/api/v1/comparison-jobs/latest");
    if (latest.job) followJob(latest.job);
    else if (!currentJob) byId("comparison-empty").hidden = false;
  } catch { /* The page keeps whatever it already shows. */ }
}

function showImported(text, data) {
  const job = data.job;
  showImportStatus(data.duplicate
    ? `Already imported: showing the existing ${job.state === "failed" ? "failed " : ""}comparison instead of starting another.`
    : previewLayout ? "Import accepted." : "Import accepted. The comparison runs below and updates automatically.", true);
  showExportContext(text, job.request_id);
  byId("import-link-text").textContent = data.duplicate ? `Request ${job.request_id} was imported before.` : `Imported as request ${job.request_id}.`;
  byId("import-link").hidden = false;
  // The service just accepted this text as a valid export; keep the button honest
  // even when the preview check was skipped (Ctrl+Enter straight after pasting).
  validatedText = text;
  replaceableText = text;
  forgetLoad(); // its "press Import & simulate" is done; the import status says what happened
  followJob(job); // A finished duplicate renders from this response; a running one streams.
  revealComparison();
}

// The rotation and preset menus come from the service (GET /api/v1/rotations), which
// builds them from its spec registry: which rotations exist, which are tanks, which
// presets each offers and which of those need Engineering 300. The page holds no copy.
const rotationMenu = new Map(); // rotation name -> { name, label, class, tank, presets }
let menuLoaded; // settles once the menu is in the page

const currentRotation = () => rotationMenu.get(byId("rotation").value);
const currentPreset = () => currentRotation()?.presets.find((preset) => preset.name === byId("preset").value);

function menuOption(value, label) {
  const option = document.createElement("option");
  option.value = value;
  option.textContent = label;
  return option;
}

function buildRotationMenu(groups) {
  rotationMenu.clear();
  const optgroups = groups.map((group) => {
    const optgroup = document.createElement("optgroup");
    optgroup.label = group.label;
    for (const rotation of group.rotations) {
      rotationMenu.set(rotation.name, rotation);
      optgroup.append(menuOption(rotation.name, rotation.label));
    }
    return optgroup;
  });
  byId("rotation").replaceChildren(...optgroups);
  byId("rotation").disabled = byId("preset").disabled = false;
}

// Loads the menu, retrying while the service cannot be reached.
async function loadRotationMenu() {
  for (;;) {
    try {
      const data = await jsonRequest("/api/v1/rotations");
      buildRotationMenu(data.groups);
      return;
    } catch {
      byId("rotation").replaceChildren(menuOption("", "Rotations unavailable: is the service running?"));
      await new Promise((resolve) => setTimeout(resolve, 5000));
    }
  }
}

// Offers the selected rotation's presets, keeping the kind chosen before: its reference
// (consumables) preset when preferReference, else unbuffed, else whatever it has.
// Shows only the fight options that apply to the selected rotation: Hunter ammunition for a Hunter, the imbue for an
// Enhancement Shaman, the bleed and Feral Cat switches for the Feral druids. Each wrapper names what it applies to as
// "class:HUNTER" or "rotation:feral_cat" (several separated by spaces); with no rotation known, none shows.
function updateOptionVisibility() {
  const rotation = currentRotation();
  document.querySelectorAll("#rotation-options [data-for]").forEach((wrapper) => {
    const targets = wrapper.dataset.for.split(" ");
    wrapper.hidden = !rotation || !targets.some((target) => target === `class:${rotation.class}` || target === `rotation:${rotation.name}`);
  });
}

// Whether an option's control is shown for the selected rotation; a hidden one is left out of the request, so a
// switch saved for another class never reaches this run or its result.
function optionApplies(id) {
  return !byId(id).closest?.("[data-for]")?.hidden;
}

function syncPresetToRotation(preferReference) {
  updateOptionVisibility();
  updateBuffSummary(); // a tank's full set has no Salvation
  const rotation = currentRotation();
  if (!rotation) return;
  const select = byId("preset");
  // Unbuffed first, as it works for any character.
  const presets = [...rotation.presets].sort((a, b) => Number(a.consumables) - Number(b.consumables));
  select.replaceChildren(...presets.map((preset) => menuOption(preset.name, preset.label)));
  const wanted = rotation.presets.find((preset) => preset.consumables === preferReference) || rotation.presets[0];
  select.value = wanted.name;
  keepUsableConsumables();
  renderConsumables();
}

async function submitImport() {
  clearTimeout(validateTimer);
  if (submitting) return;
  const text = byId("export-text").value; // read once; exactly this string is posted
  const preset = byId("preset").value;
  const rotation = byId("rotation").value;
  if (!text.trim()) {
    showImportError("Nothing to import yet: paste your NeedSim export in the field above first.");
    return;
  }
  if (!workerReady) {
    showImportError("The simulator is unavailable, so nothing was sent. Your pasted text is kept.", [byId("worker").textContent]);
    return;
  }
  if (exportBytes(text) > MAX_EXPORT_BYTES) {
    showImportError(`The export is larger than the ${MAX_EXPORT_BYTES / 1024} KiB limit, so it was not sent. Copy it again from the WoW window.`);
    return;
  }
  const options = readOptions();
  const optionsJSON = options ? JSON.stringify(options) : "";
  const maxOptionsBytes = optionChoices?.max_options_bytes || MAX_OPTIONS_BYTES;
  if (exportBytes(optionsJSON) > maxOptionsBytes) {
    showImportError(`The fight and buff options are larger than the ${Math.floor(maxOptionsBytes / 1024)} KiB limit, so nothing was sent. Remove some encounter targets under Fight and buffs, then press Import & simulate again. Your pasted text is kept.`);
    return;
  }
  validateSeq++; // a pending check must not overwrite the import outcome
  validateController?.abort();
  submitting = true;
  updateButton();
  showImportStatus("Importing…", false);
  try {
    const optionsQuery = options ? `&options=${encodeURIComponent(optionsJSON)}` : "";
    const response = await fetch(`/api/v1/imports?rotation=${encodeURIComponent(rotation)}&preset=${encodeURIComponent(preset)}${optionsQuery}`, {
      method: "POST", cache: "no-store", headers: { "Content-Type": "application/json" }, body: text,
    });
    const data = await response.json().catch(() => null);
    if ((response.status === 200 || response.status === 202) && data?.job) {
      showImported(text, data);
    } else if (data?.error?.code === "worker_busy") {
      // The queue behind the running comparison is full; nothing was recorded.
      showImportError(`The queue is full: ${data.error.message || "too many comparisons are already waiting."} Your pasted text is kept; press Import & simulate again when one finishes.`);
      await followActiveJob();
    } else if (data?.error?.code === "worker_unavailable") {
      showImportError("The simulator is unavailable. Your pasted text is kept.", data.error.message ? [data.error.message] : []);
      await refreshWorker();
    } else {
      const [summary, details] = describeServerError(response.status, data?.error, text);
      showImportError(summary, details);
    }
  } catch {
    showImportError("The service did not answer, so the import may or may not have been accepted. Press Import & simulate again: repeating it is safe and returns the same comparison.");
  } finally {
    submitting = false;
    updateButton();
  }
}

async function pasteFromClipboard() {
  try {
    const text = await navigator.clipboard.readText();
    if (!text.trim()) {
      showImportError("The clipboard is empty. Copy the export in WoW first, or click the field and press Ctrl+V.");
      return;
    }
    forgetLoad();
    byId("export-text").value = text;
    await validateExport(); // Setting value fires no input event.
  } catch {
    showImportError("Clipboard access was denied or is unavailable. Click the field above and press Ctrl+V instead.");
  }
}

function initializeImport() {
  const field = byId("export-text");
  field.addEventListener("input", () => { forgetLoad(); scheduleValidation(); });
  byId("load-replace").addEventListener("click", () => { const action = pendingLoad; hideLoadPrompt(); action?.(); });
  byId("try-example").addEventListener("click", () => replaceBoxThen(applyExample));
  byId("load-keep").addEventListener("click", () => { hideLoadPrompt(); field.focus(); });
  field.addEventListener("keydown", (event) => {
    if ((event.ctrlKey || event.metaKey) && event.key === "Enter") {
      event.preventDefault(); // Do not insert a newline into the export.
      submitImport();
    }
  });
  byId("import-submit").addEventListener("click", submitImport);
  byId("export-clear").addEventListener("click", () => {
    forgetLoad();
    field.value = "";
    validateSeq++;
    validateController?.abort();
    validatedText = null;
    clearBulkInspection();
    clearTalentContext(true);
    hideRotationNote();
    resetImportView();
    updateImportButton();
    field.focus();
  });
  // The rotation and preset are per-viewer conveniences; the page works without storage.
  menuLoaded = loadRotationMenu().then(() => {
    if (historyEntries.length) loadHistory(); // rows drawn before the menu arrived name rotations as the menu does now
    try {
      const savedRotation = localStorage.getItem(ROTATION_KEY);
      if (rotationMenu.has(savedRotation)) byId("rotation").value = savedRotation;
      const savedPreset = localStorage.getItem(PRESET_KEY);
      lastPresetKind = savedPreset === "reference" || Boolean(savedPreset?.endsWith("-reference-v1"));
    } catch { /* storage may be unavailable */ }
    syncPresetToRotation(lastPresetKind);
    updateImportButton();
  });
  byId("rotation").addEventListener("change", () => { rotationChanged(true); refreshBulkForSettingsChange(); });
  byId("preset").addEventListener("change", () => {
    // Remembered as a kind, not a name: each rotation has its own reference preset.
    lastPresetKind = Boolean(currentPreset()?.consumables);
    try { localStorage.setItem(PRESET_KEY, lastPresetKind ? "reference" : "unbuffed"); } catch { /* ignore */ }
    refreshBulkForSettingsChange();
  });
  initializeOptions();
  initializeTalentSelector();
  initializeBulkOptimizer();
  byId("job-cancel").addEventListener("click", cancelCurrentJob);
  byId("job-follow").addEventListener("click", followNewestUnfinished);
  byId("job-latest").addEventListener("click", () => { if (historyEntries[0]) openHistoryJob(historyEntries[0].id); });
  loadHistory();
  clipboardReadable = window.isSecureContext && typeof navigator.clipboard?.readText === "function";
  byId("paste-clipboard").disabled = !clipboardReadable;
  byId("paste-clipboard").addEventListener("click", pasteFromClipboard);
  updateImportButton();
}

// ---- Talent selector: view and override exported talents per class --------------
const talentDataCache = new Map(); // CLASS -> Promise<ClassTalents> | ClassTalents
const customTalentsByClass = new Map(); // CLASS -> canonical talent string override
let talentExportClass = "";
let talentExportedString = "";
let talentExportedValid = false;
let talentActiveData = null; // ClassTalents for talentExportClass
let talentSyncSeq = 0;
let talentModalOpen = false;
let talentDraftPoints = null; // number[][] while editing in modal
let talentRenderedClass = "";
let talentNodeButtons = []; // [treeIdx][nodeIdx] -> HTMLButtonElement
let talentTreeCounts = []; // [treeIdx] -> HTMLElement
let talentTreeClearBtns = []; // [treeIdx] -> HTMLButtonElement
let talentTreeArrows = []; // [treeIdx] -> { el, prereqIdx, childIdx }[]

function talentStringPoints(str) {
  const counts = [0, 0, 0];
  if (typeof str !== "string" || !str) return counts;
  const parts = str.split("-");
  for (let t = 0; t < parts.length && t < 3; t++) {
    for (let i = 0; i < parts[t].length; i++) {
      const d = parts[t].charCodeAt(i) - 48;
      if (d >= 0 && d <= 9) counts[t] += d;
    }
  }
  return counts;
}

function parseTalentsString(data, str) {
  const parts = typeof str === "string" ? str.split("-") : [];
  return (data?.trees || []).map((tree, t) => {
    const part = parts[t] || "";
    return tree.talents.map((node, i) => {
      const ch = part.charAt(i);
      const val = ch >= "0" && ch <= "9" ? Number(ch) : 0;
      return Math.min(node.max_rank, Math.max(0, val));
    });
  });
}

function serializeTalentsString(points) {
  if (!Array.isArray(points)) return "";
  return points
    .map((tree) => tree.join("").replace(/0+$/, ""))
    .join("-")
    .replace(/-+$/, "");
}

function treePointTotals(points) {
  return (points || []).map((tree) => tree.reduce((sum, v) => sum + v, 0));
}

function totalTalentPoints(points) {
  return treePointTotals(points).reduce((sum, v) => sum + v, 0);
}

function talentLocKey(row, col) {
  return `${row},${col}`;
}

// Mirrors upstream ui/sim/talents/broken_talents.ts and worker/export.go rules.
function findBrokenTalents(data, points) {
  return (data?.trees || []).map((tree, t) => {
    const talents = tree.talents;
    const treePts = points[t] || [];
    const idxByLoc = new Map(talents.map((node, i) => [talentLocKey(node.row, node.column), i]));
    const broken = talents.map(() => false);
    const decided = talents.map(() => false);
    let activeAbove = 0;

    const decide = (idx) => {
      if (decided[idx]) return broken[idx];
      decided[idx] = true;
      if ((treePts[idx] || 0) === 0) return false;
      const node = talents[idx];
      const prereqIdx = node.prerequisite ? idxByLoc.get(talentLocKey(node.prerequisite.rowIdx, node.prerequisite.colIdx)) : undefined;
      broken[idx] =
        activeAbove < node.row * 5 ||
        (prereqIdx !== undefined && (decide(prereqIdx) || (treePts[prereqIdx] || 0) < talents[prereqIdx].max_rank));
      return broken[idx];
    };

    let row = 0;
    let rowActive = 0;
    talents.forEach((node, idx) => {
      if (node.row !== row) {
        activeAbove += rowActive;
        rowActive = 0;
        row = node.row;
      }
      if (!decide(idx)) rowActive += treePts[idx] || 0;
    });
    return broken;
  });
}

function activePointsAboveRow(data, points, broken, treeIdx, targetRow) {
  let sum = 0;
  const talents = data.trees[treeIdx].talents;
  for (let i = 0; i < talents.length; i++) {
    if (talents[i].row < targetRow && !broken[treeIdx][i]) {
      sum += points[treeIdx][i] || 0;
    }
  }
  return sum;
}

function findPrereqIndex(tree, node) {
  if (!node.prerequisite) return -1;
  return tree.talents.findIndex((other) => other.row === node.prerequisite.rowIdx && other.column === node.prerequisite.colIdx);
}

function canAddTalentPoint(data, points, broken, treeIdx, nodeIdx) {
  const tree = data.trees[treeIdx];
  const node = tree.talents[nodeIdx];
  const maxPoints = data.max_points || 51;
  if ((points[treeIdx][nodeIdx] || 0) >= node.max_rank) return false;
  if (totalTalentPoints(points) >= maxPoints) return false;
  if (broken[treeIdx][nodeIdx]) return false;
  if (activePointsAboveRow(data, points, broken, treeIdx, node.row) < node.row * 5) return false;
  const prereqIdx = findPrereqIndex(tree, node);
  if (prereqIdx >= 0 && (broken[treeIdx][prereqIdx] || (points[treeIdx][prereqIdx] || 0) < tree.talents[prereqIdx].max_rank)) {
    return false;
  }
  return true;
}

function canRemoveTalentPoint(data, points, broken, treeIdx, nodeIdx) {
  if ((points[treeIdx][nodeIdx] || 0) <= 0) return false;
  if (broken[treeIdx][nodeIdx]) return true;
  const next = points.map((row, t) => (t === treeIdx ? row.map((v, i) => (i === nodeIdx ? v - 1 : v)) : row));
  const nextBroken = findBrokenTalents(data, next);
  for (let i = 0; i < nextBroken[treeIdx].length; i++) {
    if (nextBroken[treeIdx][i] && !broken[treeIdx][i]) return false;
  }
  return true;
}

function talentLockReason(data, points, broken, treeIdx, nodeIdx) {
  const tree = data.trees[treeIdx];
  const node = tree.talents[nodeIdx];
  const reasons = [];
  if (activePointsAboveRow(data, points, broken, treeIdx, node.row) < node.row * 5) {
    reasons.push(`Requires ${node.row * 5} points in ${tree.name}`);
  }
  const prereqIdx = findPrereqIndex(tree, node);
  if (prereqIdx >= 0 && (points[treeIdx][prereqIdx] || 0) < tree.talents[prereqIdx].max_rank) {
    const prereq = tree.talents[prereqIdx];
    reasons.push(`Requires ${prereq.max_rank} ${prereq.max_rank === 1 ? "point" : "points"} in ${prereq.name}`);
  }
  return reasons;
}

function talentTooltipFooter(frame) {
  if (!talentActiveData || !talentDraftPoints) return [];
  const t = Number(frame.dataset.treeIdx);
  const i = Number(frame.dataset.nodeIdx);
  if (!Number.isInteger(t) || !Number.isInteger(i) || !talentActiveData.trees[t]?.talents[i]) return [];
  const broken = findBrokenTalents(talentActiveData, talentDraftPoints);
  const pts = talentDraftPoints[t][i] || 0;
  const node = talentActiveData.trees[t].talents[i];
  const addable = canAddTalentPoint(talentActiveData, talentDraftPoints, broken, t, i);
  const removable = canRemoveTalentPoint(talentActiveData, talentDraftPoints, broken, t, i);
  const out = [];
  if (broken[t][i]) {
    out.push({ text: "Broken: tier or prerequisite requirement is not met", class: "q10", space: true });
  } else {
    for (const reason of talentLockReason(talentActiveData, talentDraftPoints, broken, t, i)) {
      out.push({ text: reason, class: "q10", space: out.length === 0 });
    }
  }
  if (pts === 0 && addable) {
    out.push({ text: "Left-click to learn", class: "q2", space: true });
  } else if (addable && removable) {
    out.push({ text: "Left-click to add · Right-click to remove", class: "q2", space: true });
  } else if (addable) {
    out.push({ text: "Left-click to add point", class: "q2", space: true });
  } else if (pts >= node.max_rank && removable) {
    out.push({ text: "Max rank · Right-click to remove", class: "q0", space: true });
  } else if (removable) {
    out.push({ text: "Right-click to remove point", class: "q0", space: true });
  }
  return out;
}

function extractExportedTalents(parsed, data) {
  const ranks = (data?.trees || []).map((tree) => tree.talents.map(() => 0));
  const byDef = new Map();
  (data?.trees || []).forEach((tree, t) => {
    tree.talents.forEach((node, i) => byDef.set(node.definition_id, [t, i, node.max_rank]));
  });
  let total = 0;
  let valid = true;
  for (const sel of parsed?.character?.talents || []) {
    if (sel?.kind === "legacy") continue;
    if (sel?.kind !== "class" || !byDef.has(sel.definition_id)) {
      valid = false;
      continue;
    }
    const [t, i, maxRank] = byDef.get(sel.definition_id);
    const rank = Number(sel.rank) || 0;
    if (rank < 1 || rank > maxRank || ranks[t][i] !== 0) {
      valid = false;
      continue;
    }
    ranks[t][i] = rank;
    total += rank;
  }
  const broken = findBrokenTalents(data, ranks);
  if (total > (data.max_points || 51) || broken.some((row) => row.some(Boolean))) {
    valid = false;
  }
  return {
    talentsString: serializeTalentsString(ranks),
    treePoints: treePointTotals(ranks),
    total,
    valid: valid && total > 0,
  };
}

function activeCustomTalents() {
  if (!talentExportClass) return "";
  const custom = customTalentsByClass.get(talentExportClass) || "";
  if (!custom) return "";
  if (talentExportedValid && custom === talentExportedString) return "";
  return custom;
}

function customTalentProblem() {
  const custom = activeCustomTalents();
  if (!custom || !talentActiveData || talentActiveData.class !== talentExportClass) return "";
  const points = parseTalentsString(talentActiveData, custom);
  const total = totalTalentPoints(points);
  if (total === 0) return "Custom talents must spend at least one point, or reset to your exported talents.";
  if (total > (talentActiveData.max_points || 51)) return "Custom talents exceed 51 points.";
  if (findBrokenTalents(talentActiveData, points).some((row) => row.some(Boolean))) {
    return "Custom talents have unmet tier or prerequisite requirements. Open Edit talents to fix or reset them.";
  }
  return "";
}

function fetchClassTalents(className) {
  const upper = String(className || "").toUpperCase();
  if (!upper) return Promise.reject(new Error("Missing class"));
  const cached = talentDataCache.get(upper);
  if (cached) return Promise.resolve(cached);
  const promise = jsonRequest(`/api/v1/talents/${encodeURIComponent(upper)}`)
    .then((data) => {
      talentDataCache.set(upper, data);
      return data;
    })
    .catch((err) => {
      talentDataCache.delete(upper);
      throw err;
    });
  talentDataCache.set(upper, promise);
  return promise;
}

function setLoadedCustomTalents(className, talentString) {
  const upper = String(className || "").toUpperCase();
  if (!upper) return;
  if (talentString) customTalentsByClass.set(upper, talentString);
  else customTalentsByClass.delete(upper);
  updateTalentSummary();
}

function clearTalentContext(clearOverrides) {
  talentSyncSeq++;
  if (clearOverrides) customTalentsByClass.clear();
  talentExportClass = "";
  talentExportedString = "";
  talentExportedValid = false;
  talentActiveData = null;
  if (talentModalOpen) closeTalentModal();
  updateTalentSummary();
}

async function syncTalentsForExport(text, seq) {
  const parsed = parsedExport(text);
  const cls = String(parsed?.character?.class || "").toUpperCase();
  if (!cls) {
    clearTalentContext(false);
    return;
  }
  const syncId = ++talentSyncSeq;
  talentExportClass = cls;
  talentExportedString = "";
  talentExportedValid = false;
  byId("talents-summary").textContent = `Loading ${titleWord(cls)} talent trees…`;
  byId("talents-summary").classList.remove("is-custom");
  byId("talents-edit").disabled = true;
  byId("talents-reset").hidden = true;
  byId("talents-error").hidden = true;
  try {
    const data = await fetchClassTalents(cls);
    if (syncId !== talentSyncSeq || seq !== validateSeq) return;
    talentActiveData = data;
    const extracted = extractExportedTalents(parsed, data);
    talentExportedString = extracted.talentsString;
    talentExportedValid = extracted.valid;
    // If the player respecced in-game to match their previous custom build, collapse back to "from WoW".
    if (extracted.valid && customTalentsByClass.get(cls) === extracted.talentsString) {
      customTalentsByClass.delete(cls);
    }
    updateTalentSummary();
    updateImportButton();
    updateBulkSubmitButton();
  } catch (err) {
    if (syncId !== talentSyncSeq) return;
    talentActiveData = null;
    byId("talents-summary").textContent = `Talent trees unavailable for ${titleWord(cls)}.`;
    byId("talents-edit").disabled = true;
    byId("talents-reset").hidden = true;
    byId("talents-error").textContent = err.message || "";
    byId("talents-error").hidden = !err.message;
  }
}

function updateTalentSummary() {
  const summary = byId("talents-summary");
  const editBtn = byId("talents-edit");
  const resetBtn = byId("talents-reset");
  const errEl = byId("talents-error");
  if (!talentExportClass || !talentActiveData) {
    summary.textContent = "Paste an export to view or change your character's talents.";
    summary.classList.remove("is-custom");
    editBtn.disabled = true;
    resetBtn.hidden = true;
    errEl.hidden = true;
    return;
  }
  editBtn.disabled = false;
  const custom = activeCustomTalents();
  const names = talentActiveData.trees.map((t) => t.name);
  if (custom) {
    const pts = talentStringPoints(custom);
    const total = pts[0] + pts[1] + pts[2];
    const expPts = talentStringPoints(talentExportedString);
    const breakdown = names.map((name, idx) => `${name} ${pts[idx]}`).join(" · ");
    summary.textContent = `Custom: ${pts.join(" / ")} (${total}/${talentActiveData.max_points} pts · ${breakdown})`
      + (talentExportedValid ? ` — overrides exported ${expPts.join("/")}` : "");
    summary.classList.add("is-custom");
    resetBtn.hidden = !talentExportedValid;
  } else if (talentExportedValid) {
    const pts = talentStringPoints(talentExportedString);
    const total = pts[0] + pts[1] + pts[2];
    const breakdown = names.map((name, idx) => `${name} ${pts[idx]}`).join(" · ");
    summary.textContent = `From WoW: ${pts.join(" / ")} (${total}/${talentActiveData.max_points} pts · ${breakdown})`;
    summary.classList.remove("is-custom");
    resetBtn.hidden = true;
  } else {
    summary.textContent = `Exported ${titleWord(talentExportClass)} talents have 0 valid class points. Click Edit talents to choose a build.`;
    summary.classList.remove("is-custom");
    resetBtn.hidden = true;
  }
  const problem = customTalentProblem();
  errEl.textContent = problem;
  errEl.hidden = !problem;
}

function buildTalentTreesDOM(data) {
  const container = byId("talent-trees");
  container.replaceChildren();
  talentRenderedClass = data.class;
  talentNodeButtons = [];
  talentTreeCounts = [];
  talentTreeClearBtns = [];
  talentTreeArrows = [];

  data.trees.forEach((tree, t) => {
    const card = document.createElement("section");
    card.className = "talent-tree";
    card.setAttribute("aria-label", `${tree.name} talent tree`);

    const head = document.createElement("div");
    head.className = "talent-tree-head";
    const title = document.createElement("div");
    title.className = "talent-tree-title";
    const nameSpan = document.createElement("span");
    nameSpan.textContent = tree.name;
    const countSpan = document.createElement("span");
    countSpan.className = "talent-tree-count";
    countSpan.textContent = "0";
    title.append(nameSpan, countSpan);

    const clearBtn = document.createElement("button");
    clearBtn.type = "button";
    clearBtn.className = "secondary talent-tree-clear";
    clearBtn.textContent = "Clear";
    clearBtn.setAttribute("aria-label", `Clear ${tree.name} tree`);
    clearBtn.addEventListener("click", () => {
      if (!talentDraftPoints) return;
      talentDraftPoints[t] = talentDraftPoints[t].map(() => 0);
      refreshTalentTreesUI();
    });
    head.append(title, clearBtn);

    const grid = document.createElement("div");
    grid.className = "talent-grid";

    const arrows = [];
    tree.talents.forEach((node, i) => {
      if (!node.prerequisite) return;
      const prereqIdx = findPrereqIndex(tree, node);
      if (prereqIdx < 0) return;
      const dRow = node.row - node.prerequisite.rowIdx;
      const dCol = node.column - node.prerequisite.colIdx;
      const arrow = document.createElement("div");
      arrow.className = "talent-arrow";
      arrow.setAttribute("aria-hidden", "true");
      arrow.dataset.row = String(node.prerequisite.rowIdx);
      arrow.dataset.col = String(node.prerequisite.colIdx);
      if (dRow > 0 && dCol === 0) {
        arrow.dataset.dir = "down";
        arrow.dataset.span = String(dRow);
      } else if (dRow === 0 && dCol > 0) {
        arrow.dataset.dir = "right";
        arrow.dataset.span = String(dCol);
      }
      grid.append(arrow);
      arrows.push({ el: arrow, prereqIdx, childIdx: i });
    });

    const buttons = [];
    tree.talents.forEach((node, i) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "talent-node";
      btn.dataset.row = String(node.row);
      btn.dataset.col = String(node.column);
      btn.dataset.treeIdx = String(t);
      btn.dataset.nodeIdx = String(i);
      btn.dataset.spellId = String(node.spell_id);
      btn.dataset.defId = String(node.definition_id);
      btn.dataset.name = node.name;
      btn.dataset.maxRank = String(node.max_rank);

      const img = document.createElement("img");
      img.className = "talent-node-img";
      img.src = node.icon_url || spellIconUrl(node.spell_id);
      img.alt = "";
      img.width = 42;
      img.height = 42;
      img.loading = "lazy";
      img.decoding = "async";

      const badge = document.createElement("span");
      badge.className = "talent-node-rank";
      badge.textContent = `0/${node.max_rank}`;

      btn.append(img, badge);

      const tryAdjust = (delta) => {
        if (!talentActiveData || !talentDraftPoints) return;
        const broken = findBrokenTalents(talentActiveData, talentDraftPoints);
        if (delta > 0 && canAddTalentPoint(talentActiveData, talentDraftPoints, broken, t, i)) {
          talentDraftPoints[t][i] += 1;
          refreshTalentTreesUI();
          if (tooltipAnchor === btn) showSpellTooltip(btn);
        } else if (delta < 0 && canRemoveTalentPoint(talentActiveData, talentDraftPoints, broken, t, i)) {
          talentDraftPoints[t][i] -= 1;
          refreshTalentTreesUI();
          if (tooltipAnchor === btn) showSpellTooltip(btn);
        }
      };

      btn.addEventListener("click", (event) => {
        event.preventDefault();
        tryAdjust(event.shiftKey ? -1 : 1);
      });
      btn.addEventListener("contextmenu", (event) => {
        event.preventDefault();
        tryAdjust(-1);
      });
      btn.addEventListener("keydown", (event) => {
        if (event.key === "-" || event.key === "Backspace" || event.key === "Delete") {
          event.preventDefault();
          tryAdjust(-1);
        } else if (event.key === "+" || event.key === "=") {
          event.preventDefault();
          tryAdjust(1);
        }
      });

      grid.append(btn);
      buttons.push(btn);
    });

    card.append(head, grid);
    container.append(card);
    talentNodeButtons.push(buttons);
    talentTreeCounts.push(countSpan);
    talentTreeClearBtns.push(clearBtn);
    talentTreeArrows.push(arrows);
  });
}

function populateTalentPresetMenu(data) {
  const select = byId("talent-preset-select");
  select.replaceChildren();
  select.append(menuOption("", "— Choose a build —"));
  if (talentExportedValid && talentExportedString) {
    const expPts = talentStringPoints(talentExportedString);
    select.append(menuOption(`export:${talentExportedString}`, `Exported from WoW (${expPts.join("/")})`));
  }
  for (const preset of data.presets || []) {
    const pts = (preset.tree_points || talentStringPoints(preset.talents)).join("/");
    select.append(menuOption(`preset:${preset.talents}`, `${preset.label} (${pts})`));
  }
  select.value = "";
}

function refreshTalentTreesUI() {
  if (!talentActiveData || !talentDraftPoints) return;
  const data = talentActiveData;
  const points = talentDraftPoints;
  const broken = findBrokenTalents(data, points);
  const treeTotals = treePointTotals(points);
  const total = treeTotals.reduce((a, b) => a + b, 0);
  const maxPoints = data.max_points || 51;
  const brokenNames = [];

  data.trees.forEach((tree, t) => {
    talentTreeCounts[t].textContent = String(treeTotals[t]);
    talentTreeClearBtns[t].disabled = treeTotals[t] === 0;

    for (const arrow of talentTreeArrows[t]) {
      const prereq = tree.talents[arrow.prereqIdx];
      const met = !broken[t][arrow.prereqIdx] && (points[t][arrow.prereqIdx] || 0) >= prereq.max_rank;
      arrow.el.dataset.met = String(met);
    }

    tree.talents.forEach((node, i) => {
      const btn = talentNodeButtons[t][i];
      const pts = points[t][i] || 0;
      const isBroken = broken[t][i];
      if (isBroken) brokenNames.push(node.name);
      const addable = canAddTalentPoint(data, points, broken, t, i);
      let state = "locked";
      if (isBroken) state = "broken";
      else if (pts >= node.max_rank) state = "maxed";
      else if (pts > 0) state = "spent";
      else if (addable) state = "available";

      btn.dataset.points = String(pts);
      btn.dataset.state = state;
      btn.querySelector(".talent-node-rank").textContent = `${pts}/${node.max_rank}`;
      btn.setAttribute("aria-label", `${node.name}, ${pts} of ${node.max_rank} points${isBroken ? ", requirements not met" : ""}`);
    });
  });

  const canonical = serializeTalentsString(points);
  const strInput = byId("talent-string-input");
  if (document.activeElement !== strInput) {
    strInput.value = canonical;
  }

  const isCustom = !(talentExportedValid && canonical === talentExportedString);
  const pointsLine = byId("talent-modal-points");
  const split = data.trees.map((tree, idx) => `${tree.name} ${treeTotals[idx]}`).join(" · ");
  pointsLine.textContent = `${total} / ${maxPoints} points spent (${treeTotals.join(" / ")}) · ${split}`
    + (isCustom ? " · modified" : " · matches WoW export");
  pointsLine.classList.toggle("is-custom", isCustom);

  const warning = byId("talent-modal-warning");
  let warnText = "";
  if (brokenNames.length) {
    warnText = `Unmet talent requirements: ${brokenNames.slice(0, 4).join(", ")}${brokenNames.length > 4 ? "…" : ""}. Fix or clear them before applying.`;
  } else if (total === 0) {
    warnText = "Spend at least 1 talent point, or click Reset to exported.";
  } else if (total > maxPoints) {
    warnText = `Too many points spent (${total} / ${maxPoints}).`;
  }
  warning.textContent = warnText;
  warning.hidden = !warnText;

  byId("talent-modal-done").disabled = Boolean(warnText);
  byId("talent-modal-reset").disabled = !talentExportedValid || canonical === talentExportedString;
  byId("talent-modal-clear").disabled = total === 0;
  byId("talent-string-copy").disabled = !canonical;
}

function commitDraftTalents() {
  if (!talentActiveData || !talentDraftPoints) return false;
  const total = totalTalentPoints(talentDraftPoints);
  const broken = findBrokenTalents(talentActiveData, talentDraftPoints);
  if (total === 0 || total > (talentActiveData.max_points || 51) || broken.some((row) => row.some(Boolean))) {
    return false;
  }
  const canonical = serializeTalentsString(talentDraftPoints);
  if (talentExportedValid && canonical === talentExportedString) {
    customTalentsByClass.delete(talentExportClass);
  } else {
    customTalentsByClass.set(talentExportClass, canonical);
    byId("rotation-note").hidden = true;
  }
  updateTalentSummary();
  updateImportButton();
  updateBulkSubmitButton();
  refreshBulkForSettingsChange();
  return true;
}

function openTalentModal() {
  if (!talentActiveData || !talentExportClass) return;
  const current = activeCustomTalents() || talentExportedString;
  talentDraftPoints = parseTalentsString(talentActiveData, current);
  byId("talent-modal-title").textContent = `${titleWord(talentExportClass)} Talents`;
  if (talentRenderedClass !== talentActiveData.class) {
    buildTalentTreesDOM(talentActiveData);
  }
  populateTalentPresetMenu(talentActiveData);
  byId("talent-string-input").value = serializeTalentsString(talentDraftPoints);
  refreshTalentTreesUI();
  talentModalOpen = true;
  byId("talent-modal").hidden = false;
  byId("talent-modal-done").focus();
}

function closeTalentModal(commitIfValid = true) {
  if (!talentModalOpen) return;
  if (commitIfValid) commitDraftTalents();
  talentModalOpen = false;
  hideItemTooltip();
  byId("talent-modal").hidden = true;
  byId("talents-edit").focus();
}

function applyTalentStringInput() {
  if (!talentActiveData) return;
  const raw = byId("talent-string-input").value.trim();
  const warning = byId("talent-modal-warning");
  if (!raw) {
    warning.textContent = "Paste a talent string (digits separated by dashes, e.g. 30303213002-050530045122100231).";
    warning.hidden = false;
    return;
  }
  const parts = raw.split("-");
  if (parts.length > talentActiveData.trees.length) {
    warning.textContent = "That talent string has too many trees.";
    warning.hidden = false;
    return;
  }
  for (let t = 0; t < parts.length; t++) {
    const part = parts[t];
    if (!/^\d*$/.test(part)) {
      warning.textContent = "A talent string may contain only digits (0–9) and dashes (-).";
      warning.hidden = false;
      return;
    }
    if (part.length > talentActiveData.trees[t].talents.length) {
      warning.textContent = `Tree ${t + 1} (${talentActiveData.trees[t].name}) has too many digits for ${titleWord(talentActiveData.class)}.`;
      warning.hidden = false;
      return;
    }
    for (let i = 0; i < part.length; i++) {
      const node = talentActiveData.trees[t].talents[i];
      if (Number(part[i]) > node.max_rank) {
        warning.textContent = `${node.name} has a maximum rank of ${node.max_rank}.`;
        warning.hidden = false;
        return;
      }
    }
  }
  talentDraftPoints = parseTalentsString(talentActiveData, raw);
  byId("talent-preset-select").value = "";
  refreshTalentTreesUI();
}

function resetTalentsToExported() {
  if (!talentExportClass) return;
  customTalentsByClass.delete(talentExportClass);
  if (talentModalOpen && talentActiveData) {
    talentDraftPoints = parseTalentsString(talentActiveData, talentExportedString);
    byId("talent-preset-select").value = "";
    refreshTalentTreesUI();
  }
  updateTalentSummary();
  updateImportButton();
  updateBulkSubmitButton();
  refreshBulkForSettingsChange();
}

function initializeTalentSelector() {
  byId("talents-edit").addEventListener("click", openTalentModal);
  byId("talents-reset").addEventListener("click", resetTalentsToExported);
  byId("talent-modal-backdrop").addEventListener("click", () => closeTalentModal(true));
  byId("talent-modal-close").addEventListener("click", () => closeTalentModal(true));
  byId("talent-modal-done").addEventListener("click", () => {
    if (commitDraftTalents()) closeTalentModal(false);
  });
  byId("talent-modal-reset").addEventListener("click", resetTalentsToExported);
  byId("talent-modal-clear").addEventListener("click", () => {
    if (!talentActiveData) return;
    talentDraftPoints = talentActiveData.trees.map((tree) => tree.talents.map(() => 0));
    byId("talent-preset-select").value = "";
    refreshTalentTreesUI();
  });
  byId("talent-preset-select").addEventListener("change", (event) => {
    const val = event.target.value;
    if (!val || !talentActiveData) return;
    const str = val.replace(/^(export|preset):/, "");
    talentDraftPoints = parseTalentsString(talentActiveData, str);
    refreshTalentTreesUI();
  });
  byId("talent-string-apply").addEventListener("click", applyTalentStringInput);
  byId("talent-string-input").addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      event.preventDefault();
      applyTalentStringInput();
    }
  });
  byId("talent-string-copy").addEventListener("click", async () => {
    const str = byId("talent-string-input").value.trim();
    if (!str) return;
    const btn = byId("talent-string-copy");
    try {
      await navigator.clipboard.writeText(str);
      btn.textContent = "Copied!";
      setTimeout(() => { btn.textContent = "Copy"; }, 1400);
    } catch {
      byId("talent-string-input").select();
    }
  });
  updateTalentSummary();
}

// ---- Gear Optimizer (multi-slot bulk simulator) --------------------------------

const BULK_SLOT_GROUPS = [
  { key: "head", label: "Head", searchSlot: "head", equippedSlots: ["head"] },
  { key: "neck", label: "Neck", searchSlot: "neck", equippedSlots: ["neck"] },
  { key: "shoulder", label: "Shoulder", searchSlot: "shoulder", equippedSlots: ["shoulder"] },
  { key: "back", label: "Back", searchSlot: "back", equippedSlots: ["back"] },
  { key: "chest", label: "Chest", searchSlot: "chest", equippedSlots: ["chest"] },
  { key: "wrist", label: "Wrist", searchSlot: "wrist", equippedSlots: ["wrist"] },
  { key: "hands", label: "Hands", searchSlot: "hands", equippedSlots: ["hands"] },
  { key: "waist", label: "Waist", searchSlot: "waist", equippedSlots: ["waist"] },
  { key: "legs", label: "Legs", searchSlot: "legs", equippedSlots: ["legs"] },
  { key: "feet", label: "Feet", searchSlot: "feet", equippedSlots: ["feet"] },
  { key: "finger", label: "Rings (Finger 1 & 2)", searchSlot: "finger", equippedSlots: ["finger1", "finger2"], freezeKey: "finger_slot", freezeOptions: [["", "Both ring slots free"], ["finger1", "Freeze Finger 1"], ["finger2", "Freeze Finger 2"]] },
  { key: "trinket", label: "Trinkets (Trinket 1 & 2)", searchSlot: "trinket", equippedSlots: ["trinket1", "trinket2"], freezeKey: "trinket_slot", freezeOptions: [["", "Both trinket slots free"], ["trinket1", "Freeze Trinket 1"], ["trinket2", "Freeze Trinket 2"]] },
  { key: "weapon", label: "Weapons (Main & Off Hand)", searchSlot: "weapon", equippedSlots: ["main_hand", "off_hand"], freezeKey: "weapon_slot", freezeOptions: [["", "Both hands free"], ["main_hand", "Freeze Main Hand"], ["off_hand", "Freeze Off Hand"]] },
  { key: "ranged", label: "Ranged / Relic", searchSlot: "ranged", equippedSlots: ["ranged"] },
];

const BULK_STAGE_SHORT_NAMES = {
  low: "Low precision",
  medium: "Medium precision",
  high: "High precision",
  finalist: "Finalists",
  complete: "Complete",
};

const BULK_STAGE_LABELS = {
  low: "Low precision screening",
  medium: "Medium precision refinement",
  high: "High precision evaluation",
  finalist: "Separating top finalists",
  complete: "Finalizing results",
};

function formatBulkStagePlan(stages) {
  if (!Array.isArray(stages) || stages.length === 0) return "";
  if (stages.length === 1) {
    const st = stages[0];
    return `Direct high precision: ${number(st.max_input_sets)} ${st.max_input_sets === 1 ? "set" : "sets"} · ${number(st.iterations)} fights each.`;
  }
  const parts = stages.map((st, idx) => {
    const label = BULK_STAGE_SHORT_NAMES[st.stage] || st.stage;
    const sets = idx === 0 ? `${number(st.max_input_sets)} sets` : `≤${number(st.max_input_sets)} sets`;
    return `${label} (${sets} · ${number(st.iterations)} fights)`;
  });
  return `${stages.length}-stage precision funnel: ${parts.join(" → ")}.`;
}

let activeMode = "compare";
let bulkInspection = null;
let bulkLoadedBagsRequestId = null;
let bulkAddedItems = []; // { uid, groupKey, item, enchantId, randomSuffixId, enabled }
let bulkExcludedEquipped = new Set(); // equipped slot keys unchecked from sim candidates
let bulkEquippedEnchants = {}; // equipped slot key -> overridden enchantId (only when changed from export)
let bulkFreeze = { finger_slot: "", trinket_slot: "", weapon_slot: "" };
let bulkPickerGroup = null;
let bulkSearchTimer = null;
let bulkSearchSeq = 0;
let bulkEstimateTimer = null;
let bulkEstimateSeq = 0;
let bulkLastEstimate = null;
let bulkSubmitting = false;
let bulkUidCounter = 1;
const enchantCache = new Map(); // "CLASS:itemId" -> CatalogEnchantView[]
const enchantRequests = new Map(); // "CLASS:itemId" -> Promise<CatalogEnchantView[]>

function bulkSlotGroupForItem(item) {
  const s = item?.slot || "";
  if (s === "finger" || s === "finger1" || s === "finger2") return "finger";
  if (s === "trinket" || s === "trinket1" || s === "trinket2") return "trinket";
  if (s === "weapon" || s === "main_hand" || s === "off_hand") return "weapon";
  return BULK_SLOT_GROUPS.some((g) => g.key === s) ? s : "";
}

let bulkSlotFilter = "all"; // "all" | "choices"
const bulkCollapsedGroups = new Set(); // group.key -> collapsed
let bulkSelectedRank = 1;

function setMode(mode, { skipAutoInspect = false } = {}) {
  activeMode = mode === "bulk" ? "bulk" : mode === "history" ? "history" : "compare";
  const isCompare = activeMode === "compare";
  const isBulk = activeMode === "bulk";
  const isHistory = activeMode === "history";
  byId("mode-compare").classList.toggle("active", isCompare);
  byId("mode-compare").setAttribute("aria-pressed", String(isCompare));
  byId("mode-bulk").classList.toggle("active", isBulk);
  byId("mode-bulk").setAttribute("aria-pressed", String(isBulk));
  byId("mode-history").classList.toggle("active", isHistory);
  byId("mode-history").setAttribute("aria-pressed", String(isHistory));

  byId("main-workspace").hidden = isHistory;
  byId("history-panel").hidden = !isHistory;
  byId("import-submit").hidden = isBulk;
  byId("import-note").hidden = isBulk;
  byId("bulk-builder").hidden = !isBulk;

  if (!isHistory) {
    try { sessionStorage.setItem("needsim.mode", activeMode); } catch { /* ignore */ }
  }
  if (isBulk) {
    refreshBulkTankNote();
    updateBulkSubmitButton();
    if (!skipAutoInspect && validatedText && !bulkInspection) inspectExportForBulk(validatedText, validateSeq);
  }
  if (isHistory) {
    renderHistoryList();
    window.scrollTo?.({ top: 0, behavior: "instant" });
  }
}

function bulkStorageKey(characterId) {
  return characterId ? `needsim.bulk.v1.${characterId}` : null;
}

function activeExcludedEquippedSlots() {
  if (!bulkInspection || bulkExcludedEquipped.size === 0) return [];
  const equippedSet = new Set(
    (bulkInspection.equipment || [])
      .filter((e) => e?.status === "equipped" && e.item_id)
      .map((e) => e.slot),
  );
  return [...bulkExcludedEquipped].filter((slot) => equippedSet.has(slot));
}

function activeEquippedEnchantOverrides() {
  if (!bulkInspection) return {};
  const overrides = {};
  for (const eq of bulkInspection.equipment || []) {
    if (eq?.status !== "equipped" || !eq.item_id) continue;
    if (bulkExcludedEquipped.has(eq.slot)) continue;
    if (!Object.prototype.hasOwnProperty.call(bulkEquippedEnchants, eq.slot)) continue;
    const chosen = Number(bulkEquippedEnchants[eq.slot]) || 0;
    const exported = Number(eq.enchant_id) || 0;
    if (chosen !== exported) overrides[eq.slot] = chosen;
  }
  return overrides;
}

function saveBulkPool() {
  const key = bulkStorageKey(bulkInspection?.character_id);
  if (!key) return;
  try {
    localStorage.setItem(key, JSON.stringify({
      items: bulkAddedItems.map((entry) => ({
        groupKey: entry.groupKey,
        item: entry.item,
        enchantId: entry.enchantId || 0,
        randomSuffixId: entry.randomSuffixId || 0,
        enabled: entry.enabled !== false,
      })),
      excludedEquipped: [...bulkExcludedEquipped],
      equippedEnchants: { ...bulkEquippedEnchants },
      freeze: bulkFreeze,
      requireMeleeHitCap: Boolean(byId("bulk-require-melee-hit-cap")?.checked),
      requireSpellHitCap: Boolean(byId("bulk-require-spell-hit-cap")?.checked),
    }));
  } catch { /* storage may be unavailable */ }
}

function loadBulkPool(characterId) {
  const key = bulkStorageKey(characterId);
  if (!key) return;
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return;
    const saved = JSON.parse(raw);
    if (Array.isArray(saved?.items)) {
      bulkAddedItems = saved.items
        .filter((e) => e?.item?.item_id > 0 && e.groupKey)
        .map((e) => ({
          uid: bulkUidCounter++,
          groupKey: e.groupKey,
          item: e.item,
          enchantId: Number(e.enchantId) || 0,
          randomSuffixId: Number(e.randomSuffixId) || 0,
          enabled: e.enabled !== false,
        }));
    }
    if (Array.isArray(saved?.excludedEquipped)) {
      bulkExcludedEquipped = new Set(saved.excludedEquipped.filter((s) => typeof s === "string" && s));
    }
    if (saved?.equippedEnchants && typeof saved.equippedEnchants === "object") {
      bulkEquippedEnchants = {};
      for (const [slot, enchId] of Object.entries(saved.equippedEnchants)) {
        const num = Number(enchId);
        if (typeof slot === "string" && slot && Number.isInteger(num) && num >= 0) {
          bulkEquippedEnchants[slot] = num;
        }
      }
    }
    if (saved?.freeze && typeof saved.freeze === "object") {
      bulkFreeze = {
        finger_slot: saved.freeze.finger_slot || "",
        trinket_slot: saved.freeze.trinket_slot || "",
        weapon_slot: saved.freeze.weapon_slot || "",
      };
      for (const slot of Object.values(bulkFreeze)) {
        if (slot) bulkExcludedEquipped.delete(slot);
      }
    }
    if (typeof saved?.requireMeleeHitCap === "boolean") {
      byId("bulk-require-melee-hit-cap").checked = saved.requireMeleeHitCap;
    }
    if (typeof saved?.requireSpellHitCap === "boolean") {
      byId("bulk-require-spell-hit-cap").checked = saved.requireSpellHitCap;
    }
  } catch { /* ignore corrupt saved state */ }
}

function clearBulkInspection() {
  bulkInspection = null;
  bulkLoadedBagsRequestId = null;
  bulkExcludedEquipped = new Set();
  bulkEquippedEnchants = {};
  bulkLastEstimate = null;
  bulkPickerGroup = null;
  byId("bulk-require-melee-hit-cap").checked = false;
  byId("bulk-require-spell-hit-cap").checked = false;
  byId("bulk-picker").hidden = true;
  byId("bulk-empty-export").hidden = false;
  byId("bulk-slots").hidden = true;
  byId("bulk-controls").hidden = true;
  byId("bulk-candidate-bar").hidden = true;
  byId("bulk-bag-status").hidden = true;
  byId("bulk-bag-skipped").hidden = true;
  updateBulkSubmitButton();
}

function applyBagItemsFromInspection(inspected, requestId) {
  const bagItems = Array.isArray(inspected.bag_items) ? inspected.bag_items : [];
  const statusEl = byId("bulk-bag-status");
  const skippedBox = byId("bulk-bag-skipped");
  const skippedList = byId("bulk-bag-skipped-list");
  if (!bagItems.length) {
    if (inspected.trigger_type === "bags") {
      statusEl.textContent = "Bag export loaded: no additional equippable gear was found in your bags. You can still add items from the catalog below.";
      statusEl.hidden = false;
    } else {
      statusEl.hidden = true;
    }
    skippedBox.hidden = true;
    return;
  }

  const equippable = [];
  const skipped = [];
  for (const entry of bagItems) {
    const groupKey = entry.equippable ? bulkSlotGroupForItem(entry.item) : "";
    if (entry.equippable && groupKey) {
      equippable.push({ entry, groupKey });
    } else {
      skipped.push(entry);
    }
  }

  // Only replace the pool once per distinct bag export request_id so user toggles stay intact.
  if (bulkLoadedBagsRequestId !== requestId) {
    bulkLoadedBagsRequestId = requestId;
    bulkExcludedEquipped.clear();
    bulkEquippedEnchants = {};
    bulkAddedItems = equippable.map(({ entry, groupKey }) => ({
      uid: bulkUidCounter++,
      groupKey,
      item: entry.item,
      enchantId: entry.enchant_id || 0,
      randomSuffixId: entry.random_suffix_id || (entry.item.suffixes?.length ? entry.item.suffixes[0].id : 0),
      enabled: true,
    }));
    saveBulkPool();
  }

  statusEl.textContent = equippable.length
    ? `Loaded ${equippable.length} equippable ${equippable.length === 1 ? "item" : "items"} from your bags (keeping enchants and suffixes). Uncheck any you don't want to test.`
    : "Bag export loaded: none of the items found in your bags can be equipped by this character.";
  statusEl.hidden = false;

  if (skipped.length) {
    byId("bulk-bag-skipped-summary").textContent = `${skipped.length} bag ${skipped.length === 1 ? "item" : "items"} skipped`;
    skippedList.replaceChildren();
    for (const s of skipped) {
      const li = document.createElement("li");
      li.append(itemName(s.item?.name || `Item #${s.item?.item_id || "?"}`, s.item?.quality, s.item?.item_id, { enchantId: s.enchant_id || 0, suffixId: s.random_suffix_id || 0 }), ` — ${s.reason || "cannot be equipped"}`);
      skippedList.append(li);
    }
    skippedBox.hidden = false;
  } else {
    skippedBox.hidden = true;
  }
}

async function inspectExportForBulk(text, seq, { skipAutoPoolSync = false, force = false } = {}) {
  if (!workerReady && !force) return;
  try {
    const response = await fetch("/api/v1/export/inspect", {
      method: "POST", cache: "no-store",
      headers: { "Content-Type": "application/json" },
      body: text,
    });
    if (!response.ok || seq !== validateSeq) return;
    const inspected = await response.json();
    if (seq !== validateSeq) return;
    const parsed = parsedExport(text);
    const sameChar = bulkInspection?.character_id === inspected.character_id;
    bulkInspection = inspected;
    byId("bulk-builder").open = true;
    if (inspected.candidate && parsed?.trigger?.type !== "bags" && !byId("import-context").hidden) {
      const candEl = byId("ctx-candidate");
      const existingFrame = candEl.querySelector(`.item-icon-frame[data-item-id="${inspected.candidate.item_id}"]`);
      const existingName = candEl.querySelector(".item");
      if (existingFrame && existingName) {
        if (inspected.candidate.quality && qualityNames[inspected.candidate.quality]) {
          existingFrame.dataset.quality = inspected.candidate.quality;
          existingName.dataset.quality = inspected.candidate.quality;
          const words = document.createElement("span");
          words.className = "visually-hidden";
          words.textContent = ` (${qualityNames[inspected.candidate.quality].toLowerCase()})`;
          existingName.replaceChildren(inspected.candidate.name, words);
        } else {
          existingName.textContent = inspected.candidate.name;
        }
      } else {
        candEl.replaceChildren(
          itemName(inspected.candidate.name, inspected.candidate.quality, inspected.candidate.item_id, {
            enchantId: parsed?.candidate?.item?.enchant_id || 0,
            suffixId: parsed?.candidate?.item?.random_suffix_id || 0,
          }),
          ` · ${parsed?.candidate?.equip_location ?? "slot unknown"}`,
        );
      }
    }
    if (skipAutoPoolSync) return;
    if (inspected.trigger_type === "bags" || (Array.isArray(inspected.bag_items) && inspected.bag_items.length > 0)) {
      applyBagItemsFromInspection(inspected, parsed?.request_id || "");
      if (inspected.trigger_type === "bags") setMode("bulk");
    } else {
      byId("bulk-bag-status").hidden = true;
      byId("bulk-bag-skipped").hidden = true;
      if (!sameChar) {
        bulkAddedItems = [];
        bulkExcludedEquipped = new Set();
        bulkEquippedEnchants = {};
        bulkFreeze = { finger_slot: "", trinket_slot: "", weapon_slot: "" };
        byId("bulk-require-melee-hit-cap").checked = false;
        byId("bulk-require-spell-hit-cap").checked = false;
        loadBulkPool(inspected.character_id);
      }
    }
    renderBulkBuilder();
    scheduleBulkEstimate();
  } catch { /* inspect is best-effort until user opens optimizer */ }
}

function refreshBulkTankNote() {
  const tank = Boolean(currentRotation()?.tank);
  byId("bulk-tank-note").hidden = !tank;
}

function refreshBulkForSettingsChange() {
  refreshBulkTankNote();
  if (bulkInspection) scheduleBulkEstimate();
}

function showBulkError(message, details = []) {
  const box = byId("bulk-error-box");
  if (message) byId("bulk-builder").open = true;
  byId("bulk-error").textContent = message || "";
  const list = byId("bulk-issues");
  list.replaceChildren();
  for (const text of details.slice(0, MAX_LISTED)) {
    const li = document.createElement("li");
    li.textContent = text;
    list.append(li);
  }
  if (details.length > MAX_LISTED) {
    const more = document.createElement("li");
    more.textContent = `And ${details.length - MAX_LISTED} more issues.`;
    list.append(more);
  }
  box.hidden = !message;
}

function renderBulkBuilder() {
  refreshBulkTankNote();
  const hasExport = Boolean(bulkInspection);
  byId("bulk-empty-export").hidden = hasExport;
  byId("bulk-slot-toolbar").hidden = !hasExport;
  byId("bulk-slots").hidden = !hasExport;
  byId("bulk-controls").hidden = !hasExport;
  if (!hasExport) {
    byId("bulk-candidate-bar").hidden = true;
    updateBulkSubmitButton();
    return;
  }

  // Offer quick-add for the export's dropped candidate item if it fits a slot.
  const cand = bulkInspection.candidate;
  const candGroup = cand ? bulkSlotGroupForItem(cand) : "";
  const candBar = byId("bulk-candidate-bar");
  if (cand && candGroup) {
    byId("bulk-candidate-label").replaceChildren("Exported drop: ", itemName(cand.name, cand.quality, cand.item_id));
    candBar.hidden = false;
  } else {
    candBar.hidden = true;
  }

  const equippedBySlot = new Map((bulkInspection.equipment || []).map((e) => [e.slot, e]));
  const equippedOverrides = activeEquippedEnchantOverrides();
  const container = byId("bulk-slots");
  container.replaceChildren();

  let groupsWithChoices = 0;
  for (const group of BULK_SLOT_GROUPS) {
    const added = bulkAddedItems.filter((entry) => entry.groupKey === group.key);
    const hasExcluded = group.equippedSlots.some((s) => bulkExcludedEquipped.has(s) && equippedBySlot.get(s)?.status === "equipped" && equippedBySlot.get(s)?.item_id);
    const hasOverride = group.equippedSlots.some((s) => Object.prototype.hasOwnProperty.call(equippedOverrides, s));
    if (added.length > 0 || hasExcluded || hasOverride) groupsWithChoices++;
  }
  const choicesBtn = byId("bulk-filter-choices");
  const allBtn = byId("bulk-filter-all");
  choicesBtn.textContent = groupsWithChoices ? `Slots with choices (${groupsWithChoices})` : "Slots with choices";
  choicesBtn.disabled = groupsWithChoices === 0;
  if (groupsWithChoices === 0 && bulkSlotFilter === "choices") bulkSlotFilter = "all";
  choicesBtn.classList.toggle("active", bulkSlotFilter === "choices");
  choicesBtn.setAttribute("aria-pressed", String(bulkSlotFilter === "choices"));
  allBtn.classList.toggle("active", bulkSlotFilter === "all");
  allBtn.setAttribute("aria-pressed", String(bulkSlotFilter === "all"));

  const visibleGroups = BULK_SLOT_GROUPS.filter((group) => {
    if (bulkSlotFilter !== "choices") return true;
    const added = bulkAddedItems.filter((entry) => entry.groupKey === group.key);
    const hasExcluded = group.equippedSlots.some((s) => bulkExcludedEquipped.has(s) && equippedBySlot.get(s)?.status === "equipped" && equippedBySlot.get(s)?.item_id);
    const hasOverride = group.equippedSlots.some((s) => Object.prototype.hasOwnProperty.call(equippedOverrides, s));
    return added.length > 0 || hasExcluded || hasOverride;
  });
  const allCollapsed = visibleGroups.length > 0 && visibleGroups.every((g) => bulkCollapsedGroups.has(g.key));
  byId("bulk-collapse-toggle").textContent = allCollapsed ? "Expand all slots" : "Collapse all slots";

  // Keep each slot in its own column when cards grow or collapse beside it.
  const columns = [];
  if (previewLayout) {
    for (let i = 0; i < 2; i++) {
      const column = document.createElement("div");
      column.className = "bulk-slot-column";
      columns.push(column);
      container.append(column);
    }
  }
  for (const [index, group] of visibleGroups.entries()) {
    const added = bulkAddedItems.filter((entry) => entry.groupKey === group.key);
    const hasExcludedInGroup = group.equippedSlots.some((s) => bulkExcludedEquipped.has(s) && equippedBySlot.get(s)?.status === "equipped" && equippedBySlot.get(s)?.item_id);
    const hasEnchantOverrideInGroup = group.equippedSlots.some((s) => Object.prototype.hasOwnProperty.call(equippedOverrides, s));
    const equippedCount = group.equippedSlots.filter((s) => equippedBySlot.get(s)?.status === "equipped" && equippedBySlot.get(s)?.item_id && !bulkExcludedEquipped.has(s)).length;
    const enabledAdds = added.filter((e) => e.enabled).length;
    const totalChecked = equippedCount + enabledAdds;
    const collapsed = bulkCollapsedGroups.has(group.key);

    const card = document.createElement("div");
    card.className = "bulk-slot-card"
      + (enabledAdds > 0 || hasExcludedInGroup || hasEnchantOverrideInGroup ? " has-adds" : "")
      + (collapsed ? " is-collapsed" : "");

    const head = document.createElement("div");
    head.className = "bulk-slot-head";
    const toggleBtn = document.createElement("button");
    toggleBtn.type = "button";
    toggleBtn.className = "bulk-slot-toggle";
    toggleBtn.setAttribute("aria-expanded", String(!collapsed));
    const title = document.createElement("span");
    title.className = "bulk-slot-title";
    title.textContent = `${collapsed ? "▸" : "▾"} ${group.label} (${equippedCount + added.length})`;
    toggleBtn.append(title);
    toggleBtn.addEventListener("click", () => {
      if (bulkCollapsedGroups.has(group.key)) bulkCollapsedGroups.delete(group.key);
      else bulkCollapsedGroups.add(group.key);
      renderBulkBuilder();
    });
    head.append(toggleBtn);

    const actions = document.createElement("div");
    actions.className = "bulk-slot-actions";
    if (group.freezeKey) {
      const freezeSelect = document.createElement("select");
      freezeSelect.className = "bulk-freeze-select";
      freezeSelect.setAttribute("aria-label", `Lock option for ${group.label}`);
      for (const [val, lbl] of group.freezeOptions) {
        const opt = document.createElement("option");
        opt.value = val;
        opt.textContent = lbl;
        freezeSelect.append(opt);
      }
      freezeSelect.value = bulkFreeze[group.freezeKey] || "";
      freezeSelect.addEventListener("change", () => {
        bulkFreeze[group.freezeKey] = freezeSelect.value;
        if (freezeSelect.value && bulkExcludedEquipped.has(freezeSelect.value)) {
          bulkExcludedEquipped.delete(freezeSelect.value);
          renderBulkBuilder();
        }
        saveBulkPool();
        scheduleBulkEstimate();
      });
      actions.append(freezeSelect);
    }
    const addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "secondary";
    addBtn.textContent = "+ Add item";
    addBtn.addEventListener("click", () => openBulkPicker(group));
    actions.append(addBtn);
    head.append(actions);
    card.append(head);

    if (collapsed) {
      const summary = document.createElement("div");
      summary.className = "bulk-slot-collapsed-meta";
      summary.textContent = `${totalChecked} ${totalChecked === 1 ? "item" : "items"} checked${enabledAdds ? ` (${enabledAdds} added)` : ""}`;
      card.append(summary);
    }

    const body = document.createElement("div");
    body.className = "bulk-slot-body";

    // Show currently equipped item(s) for this slot group, selectable via checkbox with enchant chooser.
    for (const slotKey of group.equippedSlots) {
      const eq = equippedBySlot.get(slotKey);
      const prefix = group.equippedSlots.length > 1 ? `${placementNames[slotKey] || slotKey}: ` : "Equipped: ";
      if (eq?.status === "equipped" && eq.item_id) {
        const included = !bulkExcludedEquipped.has(slotKey);
        const exportedEnchantId = Number(eq.enchant_id) || 0;
        const hasOverride = Object.prototype.hasOwnProperty.call(bulkEquippedEnchants, slotKey);
        const effectiveEnchantId = hasOverride ? (Number(bulkEquippedEnchants[slotKey]) || 0) : exportedEnchantId;
        const enchantChanged = included && effectiveEnchantId !== exportedEnchantId;

        const row = document.createElement("div");
        row.className = "bulk-slot-equipped" + (included ? "" : " is-excluded");
        const label = document.createElement("label");
        label.className = "bulk-equipped-label";
        const box = document.createElement("input");
        box.type = "checkbox";
        box.checked = included;
        box.dataset.equippedSlot = slotKey;
        box.setAttribute("aria-label", `Include equipped ${eq.name || `Item ${eq.item_id}`} (${placementNames[slotKey] || slotKey}) in simulation`);
        box.addEventListener("change", () => {
          if (box.checked) {
            bulkExcludedEquipped.delete(slotKey);
          } else {
            bulkExcludedEquipped.add(slotKey);
            if (group.freezeKey && bulkFreeze[group.freezeKey] === slotKey) {
              bulkFreeze[group.freezeKey] = "";
            }
          }
          saveBulkPool();
          renderBulkBuilder();
          scheduleBulkEstimate();
        });
        const prefixSpan = document.createElement("span");
        prefixSpan.className = "bulk-equipped-prefix";
        prefixSpan.textContent = prefix;
        const itemNode = itemName(eq.name || `Item ${eq.item_id}`, eq.quality, eq.item_id, { enchantId: effectiveEnchantId, suffixId: eq.random_suffix_id || 0 });
        const iconFrame = itemNode.querySelector?.(".item-icon-frame");
        label.append(box, prefixSpan, itemNode);
        if (eq.random_suffix_name) label.append(` ${eq.random_suffix_name}`);
        if (enchantChanged) {
          const changedTag = document.createElement("span");
          changedTag.className = "bulk-enchant-changed-tag";
          changedTag.textContent = "Enchant changed";
          label.append(changedTag);
        }
        if (!included) {
          const tag = document.createElement("span");
          tag.className = "bulk-excluded-tag";
          tag.textContent = "Excluded";
          label.append(tag);
        }
        row.append(label);

        if (group.key !== "trinket" && group.key !== "neck") {
          const controls = document.createElement("div");
          controls.className = "bulk-equipped-controls";
          const enchantSelect = document.createElement("select");
          enchantSelect.dataset.equippedEnchantSlot = slotKey;
          enchantSelect.setAttribute("aria-label", `Enchant for equipped ${eq.name || `Item ${eq.item_id}`} (${placementNames[slotKey] || slotKey})`);
          enchantSelect.disabled = !included;
          const noneOpt = document.createElement("option");
          noneOpt.value = "0";
          noneOpt.textContent = "No enchant";
          enchantSelect.append(noneOpt);
          if (effectiveEnchantId) {
            const curOpt = document.createElement("option");
            curOpt.value = String(effectiveEnchantId);
            curOpt.textContent = (effectiveEnchantId === exportedEnchantId && eq.enchant_name)
              ? eq.enchant_name
              : `Enchant #${effectiveEnchantId}`;
            enchantSelect.append(curOpt);
            enchantSelect.value = String(effectiveEnchantId);
          }
          loadEnchantsForSelect(bulkInspection.class, eq.item_id, enchantSelect, effectiveEnchantId, {
            fallbackEnchantId: exportedEnchantId,
            fallbackEnchantName: eq.enchant_name || "",
            hideContainerWhenEmpty: controls,
          });
          enchantSelect.addEventListener("change", () => {
            const chosen = Number.parseInt(enchantSelect.value, 10) || 0;
            if (chosen === exportedEnchantId) {
              delete bulkEquippedEnchants[slotKey];
            } else {
              bulkEquippedEnchants[slotKey] = chosen;
            }
            if (iconFrame) {
              if (chosen) iconFrame.dataset.enchantId = String(chosen);
              else delete iconFrame.dataset.enchantId;
            }
            const hadFocus = document.activeElement === enchantSelect;
            saveBulkPool();
            renderBulkBuilder();
            if (hadFocus) {
              byId("bulk-slots").querySelector(`select[data-equipped-enchant-slot="${slotKey}"]`)?.focus();
            }
            scheduleBulkEstimate();
          });
          controls.append(enchantSelect);
          if (enchantChanged) {
            const resetBtn = document.createElement("button");
            resetBtn.type = "button";
            resetBtn.className = "secondary bulk-reset-enchant-btn";
            resetBtn.textContent = "Reset";
            resetBtn.setAttribute("aria-label", `Reset enchant for equipped ${eq.name || `Item ${eq.item_id}`} (${placementNames[slotKey] || slotKey})`);
            resetBtn.addEventListener("click", () => {
              delete bulkEquippedEnchants[slotKey];
              saveBulkPool();
              renderBulkBuilder();
              scheduleBulkEstimate();
            });
            controls.append(resetBtn);
          }
          row.append(controls);
        }
        body.append(row);
      } else {
        const line = document.createElement("p");
        line.className = "bulk-slot-equipped muted";
        line.textContent = `${prefix}(empty)`;
        body.append(line);
      }
    }

    // Show user-added candidate items for this slot group.
    if (added.length > 0) {
      const ul = document.createElement("ul");
      ul.className = "bulk-added-list";
      for (const entry of added) {
        ul.append(renderBulkAddedRow(entry));
      }
      body.append(ul);
    }
    card.append(body);
    if (previewLayout) {
      card.style.order = index; // Restore normal slot order in the single-column layout.
      columns[index % 2].append(card);
    } else {
      container.append(card);
    }
  }
  const clearBtn = byId("bulk-clear-items");
  const hasExcluded = activeExcludedEquippedSlots().length > 0;
  const hasEquippedEnchantChanges = Object.keys(equippedOverrides).length > 0;
  clearBtn.disabled = bulkAddedItems.length === 0 && !hasExcluded && !hasEquippedEnchantChanges;
  if (hasExcluded && !hasEquippedEnchantChanges && bulkAddedItems.length === 0) {
    clearBtn.textContent = "Re-select equipped items";
  } else if (!hasExcluded && hasEquippedEnchantChanges && bulkAddedItems.length === 0) {
    clearBtn.textContent = "Reset equipped enchants";
  } else if (hasExcluded || hasEquippedEnchantChanges) {
    clearBtn.textContent = "Reset selection";
  } else {
    clearBtn.textContent = "Clear added items";
  }
  updateBulkSubmitButton();
}

function renderBulkAddedRow(entry) {
  const li = document.createElement("li");
  li.className = "bulk-added-row";

  const top = document.createElement("div");
  top.className = "bulk-added-top";
  const label = document.createElement("label");
  label.className = "bulk-added-label";
  const box = document.createElement("input");
  box.type = "checkbox";
  box.checked = entry.enabled;
  box.addEventListener("change", () => {
    entry.enabled = box.checked;
    saveBulkPool();
    renderBulkBuilder();
    scheduleBulkEstimate();
  });
  const itemNode = itemName(entry.item.name, entry.item.quality, entry.item.item_id, { enchantId: entry.enchantId || 0, suffixId: entry.randomSuffixId || 0 });
  const iconFrame = itemNode.querySelector?.(".item-icon-frame");
  label.append(box, itemNode);
  if (entry.item.item_level) {
    const ilvl = document.createElement("span");
    ilvl.className = "muted";
    ilvl.textContent = `ilvl ${entry.item.item_level}`;
    label.append(ilvl);
  }
  if (entry.item.effect_status) {
    const badge = document.createElement("span");
    badge.className = "bulk-effect-badge";
    badge.textContent = entry.item.effect_status === "set_unverified" ? "Set unverified" : "Effect not simulated";
    label.append(badge);
  }
  const removeBtn = document.createElement("button");
  removeBtn.type = "button";
  removeBtn.className = "secondary bulk-remove-btn";
  removeBtn.textContent = "Remove";
  removeBtn.addEventListener("click", () => {
    bulkAddedItems = bulkAddedItems.filter((e) => e.uid !== entry.uid);
    saveBulkPool();
    renderBulkBuilder();
    scheduleBulkEstimate();
  });
  top.append(label, removeBtn);
  li.append(top);

  const controls = document.createElement("div");
  controls.className = "bulk-added-controls";

  // Enchant selector (trinkets take no enchants).
  if (entry.groupKey !== "trinket" && entry.groupKey !== "neck") {
    const enchantSelect = document.createElement("select");
    enchantSelect.setAttribute("aria-label", `Enchant for ${entry.item.name}`);
    const noneOpt = document.createElement("option");
    noneOpt.value = "0";
    noneOpt.textContent = "No enchant";
    enchantSelect.append(noneOpt);
    if (entry.enchantId) {
      const curOpt = document.createElement("option");
      curOpt.value = String(entry.enchantId);
      curOpt.textContent = `Enchant #${entry.enchantId}`;
      enchantSelect.append(curOpt);
      enchantSelect.value = String(entry.enchantId);
    }
    loadEnchantsForSelect(bulkInspection.class, entry.item.item_id, enchantSelect, entry.enchantId);
    enchantSelect.addEventListener("change", () => {
      entry.enchantId = Number.parseInt(enchantSelect.value, 10) || 0;
      if (iconFrame) {
        if (entry.enchantId) iconFrame.dataset.enchantId = String(entry.enchantId);
        else delete iconFrame.dataset.enchantId;
      }
      saveBulkPool();
      scheduleBulkEstimate();
    });
    controls.append(enchantSelect);
  }

  // Random suffix selector if item rolls suffixes.
  if (entry.item.suffixes?.length) {
    const suffixSelect = document.createElement("select");
    suffixSelect.setAttribute("aria-label", `Random suffix for ${entry.item.name}`);
    const noneOpt = document.createElement("option");
    noneOpt.value = "0";
    noneOpt.textContent = "Select random suffix…";
    suffixSelect.append(noneOpt);
    for (const suf of entry.item.suffixes) {
      const opt = document.createElement("option");
      opt.value = String(suf.id);
      opt.textContent = suf.name;
      suffixSelect.append(opt);
    }
    suffixSelect.value = String(entry.randomSuffixId || 0);
    suffixSelect.addEventListener("change", () => {
      entry.randomSuffixId = Number.parseInt(suffixSelect.value, 10) || 0;
      if (iconFrame) {
        if (entry.randomSuffixId) iconFrame.dataset.suffixId = String(entry.randomSuffixId);
        else delete iconFrame.dataset.suffixId;
      }
      saveBulkPool();
      scheduleBulkEstimate();
    });
    controls.append(suffixSelect);
  }

  if (controls.children.length > 0) li.append(controls);
  return li;
}

function fetchCatalogEnchants(className, itemId) {
  const key = `${className}:${itemId}`;
  if (enchantCache.has(key)) return Promise.resolve(enchantCache.get(key));
  if (enchantRequests.has(key)) return enchantRequests.get(key);
  const req = jsonRequest(`/api/v1/catalog/enchants?class=${encodeURIComponent(className)}&item_id=${encodeURIComponent(itemId)}`)
    .then((data) => {
      const list = data.enchants || [];
      enchantCache.set(key, list);
      enchantRequests.delete(key);
      return list;
    })
    .catch((err) => {
      enchantRequests.delete(key);
      throw err;
    });
  enchantRequests.set(key, req);
  return req;
}

function populateEnchantSelect(selectEl, enchants, selectedId, options = {}) {
  const current = String(selectedId || 0);
  const fallbackId = Number(options.fallbackEnchantId) || 0;
  const fallbackName = options.fallbackEnchantName || "";
  const hasFallbackOption = fallbackId > 0 && !enchants.some((e) => String(e.effect_id) === String(fallbackId));
  if (options.hideContainerWhenEmpty && enchants.length === 0 && !hasFallbackOption) {
    options.hideContainerWhenEmpty.hidden = true;
    return;
  }
  if (options.hideContainerWhenEmpty) {
    options.hideContainerWhenEmpty.hidden = false;
  }
  selectEl.replaceChildren();
  const noneOpt = document.createElement("option");
  noneOpt.value = "0";
  noneOpt.textContent = (enchants.length || hasFallbackOption) ? "No enchant" : "No supported enchants";
  selectEl.append(noneOpt);
  if (hasFallbackOption) {
    const fbOpt = document.createElement("option");
    fbOpt.value = String(fallbackId);
    fbOpt.textContent = `${fallbackName || `Enchant #${fallbackId}`} (equipped)`;
    selectEl.append(fbOpt);
  }
  for (const e of enchants) {
    const opt = document.createElement("option");
    opt.value = String(e.effect_id);
    opt.textContent = e.name + (e.effect_status ? " (effect unverified)" : "");
    selectEl.append(opt);
  }
  selectEl.value = [...selectEl.options].some((o) => o.value === current) ? current : "0";
}

async function loadEnchantsForSelect(className, itemId, selectEl, selectedId, options = {}) {
  const key = `${className}:${itemId}`;
  if (enchantCache.has(key)) {
    populateEnchantSelect(selectEl, enchantCache.get(key), selectedId, options);
    return;
  }
  try {
    const enchants = await fetchCatalogEnchants(className, itemId);
    populateEnchantSelect(selectEl, enchants, selectedId, options);
  } catch {
    if (options.hideContainerWhenEmpty && !(Number(options.fallbackEnchantId) > 0)) {
      options.hideContainerWhenEmpty.hidden = true;
    }
  }
}

function openBulkPicker(group) {
  bulkPickerGroup = group;
  byId("bulk-picker-title").textContent = `Add item to ${group.label}`;
  byId("bulk-picker").hidden = false;
  const input = byId("bulk-search-input");
  input.value = "";
  input.focus();
  runBulkSearch("");
}

function closeBulkPicker() {
  bulkPickerGroup = null;
  byId("bulk-picker").hidden = true;
}

async function runBulkSearch(query) {
  if (!bulkPickerGroup || !bulkInspection) return;
  const seq = ++bulkSearchSeq;
  byId("bulk-search-status").textContent = "Searching item database…";
  byId("bulk-search-results").replaceChildren();
  try {
    const params = new URLSearchParams({
      class: bulkInspection.class,
      rotation: byId("rotation").value || "",
      slot: bulkPickerGroup.searchSlot,
      q: query,
      faction: bulkInspection.faction || "",
      limit: "40",
    });
    const data = await jsonRequest(`/api/v1/catalog/items?${params.toString()}`);
    if (seq !== bulkSearchSeq) return;
    const items = data.items || [];
    byId("bulk-search-status").textContent = items.length
      ? `Showing ${items.length} matching ${items.length === 1 ? "item" : "items"} (highest item level first).`
      : "No class-usable items matched your search in this slot.";
    const list = byId("bulk-search-results");
    for (const item of items) {
      const li = document.createElement("li");
      const info = document.createElement("div");
      info.append(itemName(item.name, item.quality, item.item_id));
      const metaParts = [];
      if (item.item_level) metaParts.push(`ilvl ${item.item_level}`);
      if (item.armor_type) metaParts.push(item.armor_type);
      if (item.hand_type) metaParts.push(item.hand_type);
      if (item.weapon_type) metaParts.push(item.weapon_type);
      if (item.ranged_type) metaParts.push(item.ranged_type);
      if (item.set_name) metaParts.push(`Set: ${item.set_name}`);
      if (item.required_profession) metaParts.push(`Needs ${item.required_profession} 300`);
      if (item.effect_status) metaParts.push(item.effect_status === "set_unverified" ? "Set bonus unverified" : "Effect not simulated");
      const meta = document.createElement("span");
      meta.className = "bulk-search-meta";
      meta.textContent = metaParts.join(" · ");
      info.append(meta);

      const addBtn = document.createElement("button");
      addBtn.type = "button";
      addBtn.className = "secondary";
      addBtn.textContent = "Add";
      addBtn.addEventListener("click", () => {
        addBulkItem(bulkPickerGroup.key, item);
      });
      li.append(info, addBtn);
      list.append(li);
    }
  } catch (error) {
    if (seq === bulkSearchSeq) byId("bulk-search-status").textContent = error.message;
  }
}

function addBulkItem(groupKey, item, enchantId = 0, randomSuffixId = 0) {
  const defaultSuffix = randomSuffixId || (item.suffixes?.length ? item.suffixes[0].id : 0);
  bulkAddedItems.push({
    uid: bulkUidCounter++,
    groupKey,
    item,
    enchantId,
    randomSuffixId: defaultSuffix,
    enabled: true,
  });
  saveBulkPool();
  renderBulkBuilder();
  scheduleBulkEstimate();
}

function buildBulkRequestPayload() {
  const parsed = parsedExport(byId("export-text").value);
  if (!parsed) return null;
  const enabledItems = bulkAddedItems
    .filter((entry) => entry.enabled)
    .map((entry) => {
      const obj = { item_id: entry.item.item_id };
      if (entry.enchantId) obj.enchant_id = entry.enchantId;
      if (entry.randomSuffixId) obj.random_suffix_id = entry.randomSuffixId;
      return obj;
    });
  const excludedEquipped = activeExcludedEquippedSlots();
  const equippedEnchants = activeEquippedEnchantOverrides();
  const hasEquippedEnchantOverrides = Object.keys(equippedEnchants).length > 0;
  if (enabledItems.length === 0 && excludedEquipped.length === 0 && !hasEquippedEnchantOverrides) return null;
  const freeze = {};
  if (bulkFreeze.finger_slot) freeze.finger_slot = bulkFreeze.finger_slot;
  if (bulkFreeze.trinket_slot) freeze.trinket_slot = bulkFreeze.trinket_slot;
  if (bulkFreeze.weapon_slot) freeze.weapon_slot = bulkFreeze.weapon_slot;
  const payload = {
    export: parsed,
    settings: {
      rotation: byId("rotation").value,
      preset: byId("preset").value,
      options: readOptions() || undefined,
    },
    items: enabledItems,
    freeze,
    top_results: Number.parseInt(byId("bulk-top-results").value, 10) || 10,
  };
  if (excludedEquipped.length > 0) {
    payload.excluded_equipped_slots = excludedEquipped;
  }
  if (hasEquippedEnchantOverrides) {
    payload.equipped_enchant_overrides = equippedEnchants;
  }
  if (byId("bulk-require-melee-hit-cap").checked) {
    payload.require_melee_hit_cap = true;
  }
  if (byId("bulk-require-spell-hit-cap").checked) {
    payload.require_spell_hit_cap = true;
  }
  return payload;
}

function formatHitCapRange(minPct, maxPct) {
  if (Math.abs(maxPct - minPct) < 0.05) return `${number(minPct)}%`;
  return `${number(minPct)}%–${number(maxPct)}%`;
}

function formatHitCapRequirementLabel(hitCap) {
  if (!hitCap) return "";
  const parts = [];
  if (hitCap.require_melee) {
    parts.push(`melee hit cap (${formatHitCapRange(hitCap.melee_cap_min_pct, hitCap.melee_cap_max_pct)})`);
  }
  if (hitCap.require_spell) {
    parts.push(`spell hit cap (${number(hitCap.spell_cap_pct)}%)`);
  }
  return parts.join(" and ");
}

function formatLoadoutHitMeta(hitStats, hitCap) {
  if (!hitStats || !hitCap) return "";
  const parts = [];
  if (hitCap.require_melee) {
    parts.push(`Melee hit ${number(hitStats.melee_hit_pct)}% / ${number(hitStats.melee_cap_pct)}% cap`);
  }
  if (hitCap.require_spell) {
    parts.push(`Spell hit ${number(hitStats.spell_hit_pct)}% / ${number(hitStats.spell_cap_pct)}% cap`);
  }
  return parts.join(" · ");
}

function scheduleBulkEstimate() {
  clearTimeout(bulkEstimateTimer);
  bulkLastEstimate = null;
  showBulkError("");
  const payload = buildBulkRequestPayload();
  const statusEl = byId("bulk-estimate-status");
  const planEl = byId("bulk-estimate-plan");
  const warnEl = byId("bulk-estimate-warning");
  planEl.hidden = true;
  planEl.textContent = "";
  warnEl.hidden = true;
  if (!payload) {
    statusEl.textContent = "Add and check an item, change an equipped enchant, or uncheck an equipped item in any slot to count combinations.";
    updateBulkSubmitButton();
    return;
  }
  statusEl.textContent = "Counting combinations…";
  updateBulkSubmitButton();
  const seq = ++bulkEstimateSeq;
  bulkEstimateTimer = setTimeout(async () => {
    try {
      const response = await fetch("/api/v1/bulk/estimate", {
        method: "POST", cache: "no-store",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const data = await response.json().catch(() => null);
      if (seq !== bulkEstimateSeq) return;
      if (!response.ok) {
        bulkLastEstimate = null;
        statusEl.textContent = "Could not count combinations.";
        planEl.hidden = true;
        const [summary, details] = describeServerError(response.status, data?.error, byId("export-text").value);
        showBulkError(summary, details);
        updateBulkSubmitButton();
        return;
      }
      bulkLastEstimate = data;
      const capLabel = formatHitCapRequirementLabel(data.hit_cap);
      const prunedNote = data.dominated_pruned > 0 ? ` · skipped ${number(data.dominated_pruned)} strictly dominated` : "";
      if (capLabel && data.unfiltered_combinations > 0) {
        statusEl.textContent = `${number(data.combinations)} of ${number(data.unfiltered_combinations)} combinations meet ${capLabel}${prunedNote} (limit ${number(data.max_combinations)}).`;
      } else {
        statusEl.textContent = `${number(data.combinations)} valid ${data.combinations === 1 ? "combination" : "combinations"}${prunedNote} (limit ${number(data.max_combinations)}).`;
      }
      const planText = !data.over_limit ? formatBulkStagePlan(data.stages) : "";
      planEl.textContent = planText;
      planEl.hidden = !planText;
      if (data.warnings?.length) {
        warnEl.textContent = data.warnings.join(" ");
        warnEl.className = (data.over_limit || data.combinations === 0) ? "bulk-warning over-limit" : "bulk-warning";
        warnEl.hidden = false;
      }
      updateBulkSubmitButton();
    } catch {
      if (seq === bulkEstimateSeq) {
        statusEl.textContent = "Could not reach the local service to count combinations.";
        planEl.hidden = true;
        updateBulkSubmitButton();
      }
    }
  }, 200);
}

function updateBulkSubmitButton() {
  const btn = byId("bulk-submit");
  if (!btn) return;
  const hasSelection = bulkAddedItems.some((e) => e.enabled)
    || activeExcludedEquippedSlots().length > 0
    || Object.keys(activeEquippedEnchantOverrides()).length > 0;
  const canRun = workerReady && bulkAvailable && !bulkSubmitting && Boolean(validatedText) && Boolean(bulkInspection)
    && hasSelection && Boolean(bulkLastEstimate) && !bulkLastEstimate.over_limit && bulkLastEstimate.combinations > 0
    && !optionRangeProblem() && !customTalentProblem();
  btn.disabled = !canRun;
  if (activeMode === "bulk") syncDrawerRerun();
  if (workerChecked && workerReady && !bulkAvailable) {
    showBulkError("The bulk simulator binary is not built yet. Run `needsim engine build` and restart the service.");
  }
}

async function submitBulkJob() {
  if (bulkSubmitting) return;
  const payload = buildBulkRequestPayload();
  if (!payload) {
    showBulkError("Paste an export and select at least one item first.");
    return;
  }
  showBulkError("");
  bulkSubmitting = true;
  updateButton();
  try {
    const response = await fetch("/api/v1/bulk-jobs", {
      method: "POST", cache: "no-store",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const data = await response.json().catch(() => null);
    if (response.status === 202 && data?.id) {
      byId("bulk-stage-steps").replaceChildren();
      byId("bulk-stage-steps").hidden = true;
      byId("bulk-progress-stage").textContent = "Starting multi-stage precision simulation…";
      byId("bulk-progress-counts").textContent = "";
      byId("bulk-progress-bar").value = 0;
      byId("bulk-progress-bar").max = 100;
      followJob(data);
      revealComparison();
    } else {
      const [summary, details] = describeServerError(response.status, data?.error, byId("export-text").value);
      showBulkError(summary, details);
    }
  } catch {
    showBulkError("The local service did not respond. Check that NeedSim is running and try again.");
  } finally {
    bulkSubmitting = false;
    updateButton();
  }
}

function renderBulkProgress(progress) {
  if (!progress) return;
  const box = byId("bulk-progress-box");
  box.hidden = false;

  const stepsEl = byId("bulk-stage-steps");
  const planned = Array.isArray(progress.planned_stages) && progress.planned_stages.length > 0
    ? progress.planned_stages
    : [];
  if (planned.length > 1) {
    const doneByStage = new Map((progress.completed_stages || []).map((st) => [st.stage, st]));
    const activeIdx = progress.stage_index ? progress.stage_index - 1 : planned.indexOf(progress.stage);
    stepsEl.replaceChildren();
    planned.forEach((stageKey, idx) => {
      const li = document.createElement("li");
      const doneInfo = doneByStage.get(stageKey);
      const isDone = Boolean(doneInfo) || (activeIdx >= 0 && idx < activeIdx);
      const isActive = !isDone && idx === activeIdx;
      li.className = "bulk-stage-step" + (isDone ? " done" : isActive ? " active" : "");
      if (isActive) li.setAttribute("aria-current", "step");
      const title = document.createElement("span");
      title.className = "bulk-stage-step-title";
      title.textContent = `${idx + 1}. ${BULK_STAGE_SHORT_NAMES[stageKey] || stageKey}`;
      const detail = document.createElement("span");
      detail.className = "bulk-stage-step-detail";
      if (doneInfo) {
        const narrowed = idx < planned.length - 1
          ? `${number(doneInfo.input_gear_sets)} → ${number(doneInfo.survivors)} kept`
          : `${number(doneInfo.input_gear_sets)} sets`;
        detail.textContent = `${narrowed} · ${number(doneInfo.iterations)} fights (${number(doneInfo.duration_seconds)}s)`;
      } else if (isActive) {
        detail.textContent = progress.stage_iterations
          ? `Running @ ${number(progress.stage_iterations)} fights…`
          : "Running…";
      } else {
        detail.textContent = "Waiting";
      }
      li.append(title, detail);
      stepsEl.append(li);
    });
    stepsEl.hidden = false;
  } else {
    stepsEl.replaceChildren();
    stepsEl.hidden = true;
  }

  const stageLabel = BULK_STAGE_LABELS[progress.stage] || `Stage: ${progress.stage}`;
  const stagePrefix = progress.stage_index && progress.total_stages > 1
    ? `Stage ${progress.stage_index}/${progress.total_stages} · `
    : "";
  const iterSuffix = progress.stage_iterations ? ` (${number(progress.stage_iterations)} fights/set)` : "";
  byId("bulk-progress-stage").textContent = `${stagePrefix}${stageLabel}${iterSuffix}`;
  const parts = [];
  if (progress.total_sims > 0) parts.push(`${number(progress.completed_sims)} / ${number(progress.total_sims)} gear sets`);
  if (progress.total_iterations > 0) parts.push(`${number(progress.completed_iterations)} / ${number(progress.total_iterations)} fights`);
  byId("bulk-progress-counts").textContent = parts.join(" · ");
  const bar = byId("bulk-progress-bar");
  if (progress.total_iterations > 0) {
    bar.max = progress.total_iterations;
    bar.value = Math.min(progress.completed_iterations, progress.total_iterations);
  } else if (progress.total_sims > 0) {
    bar.max = progress.total_sims;
    bar.value = Math.min(progress.completed_sims, progress.total_sims);
  }
}

function renderSlotItemText(slotItem) {
  if (!slotItem || !slotItem.item_id) return "(empty)";
  const nodes = [itemName(slotItem.name || `Item ${slotItem.item_id}`, slotItem.quality, slotItem.item_id, { enchantId: slotItem.enchant_id || 0, suffixId: slotItem.random_suffix_id || 0 })];
  if (slotItem.random_suffix_name) nodes.push(` ${slotItem.random_suffix_name}`);
  if (slotItem.enchant_name || slotItem.enchant_id) {
    const ench = document.createElement("span");
    ench.className = "muted";
    ench.textContent = ` [${slotItem.enchant_name || `Enchant #${slotItem.enchant_id}`}]`;
    nodes.push(ench);
  }
  return nodes;
}

function renderBulkSwapsSection(loadout) {
  const titleEl = byId("bulk-swaps-title");
  const countPill = byId("bulk-swaps-count");
  const swapsList = byId("bulk-winner-swaps");
  const swapsTable = byId("bulk-swaps-table");
  const swapsRows = byId("bulk-swaps-rows");

  titleEl.textContent = loadout
    ? `Recommended gear swaps (#${loadout.rank} loadout)`
    : "Recommended gear swaps (#1 loadout)";
  swapsList.replaceChildren();
  swapsRows.replaceChildren();

  if (!loadout || loadout.is_baseline || !loadout.changes?.length) {
    countPill.hidden = true;
    swapsTable.hidden = true;
    swapsList.hidden = false;
    const li = document.createElement("li");
    li.textContent = loadout?.rank > 1
      ? `Loadout #${loadout.rank} matches your currently equipped gear (no changes).`
      : "Your currently equipped gear is already the highest-DPS combination tested.";
    swapsList.append(li);
    return;
  }

  const count = loadout.changes.length;
  countPill.textContent = `${count} ${count === 1 ? "item" : "items"} changed`;
  countPill.hidden = false;
  swapsList.hidden = true;
  swapsTable.hidden = false;

  for (const ch of loadout.changes) {
    const row = document.createElement("tr");
    cell(row, placementNames[ch.slot] || ch.slot);
    cell(row, ch.old?.item_id
      ? itemName(ch.old.name || `Item ${ch.old.item_id}`, ch.old.quality, ch.old.item_id, { enchantId: ch.old.enchant_id || 0, suffixId: ch.old.random_suffix_id || 0 })
      : "(empty)");
    cell(row, ch.new?.item_id
      ? itemName(ch.new.name || `Item ${ch.new.item_id}`, ch.new.quality, ch.new.item_id, { enchantId: ch.new.enchant_id || 0, suffixId: ch.new.random_suffix_id || 0 })
      : "(empty)");
    const enchName = ch.new?.enchant_name || (ch.new?.enchant_id ? `Enchant #${ch.new.enchant_id}` : "—");
    cell(row, enchName);
    swapsRows.append(row);
  }
  labelCells(swapsTable);
}

function renderLoadoutIcons(changes) {
  const icons = document.createElement("div");
  icons.className = "bulk-swap-icons";
  for (const change of changes) {
    // Equipping a two-hander can leave the off hand empty.
    const removed = !change.new?.item_id;
    const item = removed ? change.old : change.new;
    if (!item?.item_id) continue;
    const slot = placementNames[change.slot] || change.slot;
    const frame = createItemIconFrame(item.item_id, item.quality, {
      enchantId: item.enchant_id, suffixId: item.random_suffix_id,
    });
    frame.dataset.swapSlot = removed ? `Remove from ${slot}` : slot;
    if (removed) frame.classList.add("is-removed");
    // The card is a single button. Its accessible name includes every swap.
    frame.removeAttribute("tabindex");
    frame.querySelector("img").alt = `${frame.dataset.swapSlot}: ${item.name || `Item ${item.item_id}`}`;
    icons.append(frame);
  }
  return icons;
}

function renderBulkRankedCards(result) {
  const section = byId("bulk-ranked-section");
  const container = byId("bulk-ranked-cards");
  const axisEl = byId("bulk-ranked-axis");
  const loadouts = result.top_results || [];
  if (!loadouts.length) {
    section.hidden = true;
    return;
  }
  section.hidden = false;
  container.replaceChildren();
  axisEl.replaceChildren();

  const best = loadouts[0];
  if (!loadouts.some((l) => l.rank === bulkSelectedRank)) bulkSelectedRank = best.rank;

  // Compute shared horizontal scale across displayed loadouts' 95% intervals.
  const bounds = loadouts.flatMap((l) => {
    const ci = l.difference?.uncertainty?.confidence_interval;
    if (ci && typeof ci.lower === "number" && typeof ci.upper === "number") return [ci.lower, ci.upper];
    return [l.difference?.absolute || 0];
  });
  const rawMin = Math.min(...bounds);
  const rawMax = Math.max(...bounds);
  const span = rawMax - rawMin || 1;
  const pad = span * 0.12;
  const scaleMin = rawMin - pad;
  const scaleMax = rawMax + pad;
  const toPct = (v) => Math.max(2, Math.min(98, ((v - scaleMin) / (scaleMax - scaleMin)) * 100));

  for (const loadout of loadouts) {
    const card = document.createElement("button");
    card.type = "button";
    card.className = "bulk-loadout-card" + (loadout.rank === bulkSelectedRank ? " is-selected" : "");
    card.dataset.rank = String(loadout.rank);
    card.setAttribute("aria-pressed", String(loadout.rank === bulkSelectedRank));
    card.addEventListener("click", () => {
      bulkSelectedRank = loadout.rank;
      for (const el of container.children) {
        const sel = Number(el.dataset.rank) === bulkSelectedRank;
        el.classList.toggle("is-selected", sel);
        el.setAttribute("aria-pressed", String(sel));
      }
      renderBulkSwapsSection(loadout);
    });

    const info = document.createElement("div");
    info.className = "bulk-loadout-info";

    const top = document.createElement("div");
    top.className = "bulk-loadout-top";
    const rankBadge = document.createElement("span");
    rankBadge.className = "bulk-rank-badge";
    rankBadge.textContent = `#${loadout.rank}`;
    const diff = loadout.difference;
    const deltaEl = document.createElement("span");
    deltaEl.className = `bulk-loadout-delta ${changeClass(diff.absolute)}`.trim();
    deltaEl.textContent = `${signed(diff.absolute)} DPS`;
    const ci = diff.uncertainty?.confidence_interval;
    const half = ci ? `±${number((ci.upper - ci.lower) / 2)} · ` : "";
    const subEl = document.createElement("span");
    subEl.className = "bulk-loadout-sub";
    subEl.textContent = `${half}${number(loadout.dps)} total`;
    top.append(rankBadge, deltaEl, subEl);

    const swapCount = loadout.is_baseline ? 0 : (loadout.changes?.length || 0);
    const swapPill = document.createElement("span");
    swapPill.className = "bulk-swap-count-pill";
    swapPill.textContent = swapCount === 0 ? "Current gear" : `${swapCount} ${swapCount === 1 ? "swap" : "swaps"}`;
    top.append(swapPill);

    if (loadout.tied_with_best) {
      const tiePill = document.createElement("span");
      tiePill.className = "bulk-tied-pill";
      tiePill.textContent = "Tied with #1";
      top.append(tiePill);
    }
    info.append(top);

    if (swapCount) info.append(renderLoadoutIcons(loadout.changes));

    // Right whisker column on shared horizontal axis
    const whiskerCol = document.createElement("div");
    whiskerCol.className = "bulk-whisker-col";
    const track = document.createElement("div");
    track.className = "bulk-whisker-track";
    const rail = document.createElement("div");
    rail.className = "bulk-whisker-rail";
    const low = ci ? ci.lower : diff.absolute;
    const high = ci ? ci.upper : diff.absolute;
    const tone = high < 0 ? "loss" : low <= 0 && high >= 0 ? "neutral" : "gain";
    const bar = document.createElement("span");
    bar.className = "bulk-whisker-bar";
    bar.dataset.tone = tone;
    bar.style.setProperty("--low", `${toPct(low).toFixed(2)}%`);
    bar.style.setProperty("--high", `${toPct(high).toFixed(2)}%`);
    const capL = document.createElement("span");
    capL.className = "bulk-whisker-cap-l";
    capL.style.setProperty("--low", `${toPct(low).toFixed(2)}%`);
    const capR = document.createElement("span");
    capR.className = "bulk-whisker-cap-r";
    capR.style.setProperty("--high", `${toPct(high).toFixed(2)}%`);
    const dot = document.createElement("span");
    dot.className = "bulk-whisker-dot";
    dot.style.setProperty("--mid", `${toPct(diff.absolute).toFixed(2)}%`);
    rail.append(bar, capL, capR, dot);
    track.append(rail);
    whiskerCol.append(track);

    card.append(info, whiskerCol);
    container.append(card);
  }

  // Shared horizontal axis tick row aligned under the whisker column
  const spacer = document.createElement("div");
  const ticks = document.createElement("div");
  ticks.className = "bulk-axis-ticks";
  const precision = (scaleMax - scaleMin) < 12 ? 10 : 1;
  for (let i = 0; i < 4; i++) {
    const raw = scaleMin + ((scaleMax - scaleMin) * i) / 3;
    const rounded = Math.round(raw * precision) / precision;
    const clean = Math.abs(rounded) < 1e-9 ? 0 : rounded;
    const spanEl = document.createElement("span");
    spanEl.textContent = `${signed(clean)}${i === 3 ? " DPS" : ""}`;
    ticks.append(spanEl);
  }
  axisEl.append(spacer, ticks);

  const selected = loadouts.find((l) => l.rank === bulkSelectedRank) || best;
  renderBulkSwapsSection(selected);
}

function renderBulkResult(job) {
  const result = job.bulk;
  const best = result.top_results?.[0];
  bulkSelectedRank = best?.rank || 1;
  byId("bulk-result-tank-note").hidden = !result.tank;
  byId("bulk-baseline-dps").textContent = number(result.baseline_dps);
  byId("bulk-baseline-meta").textContent = result.unfiltered_combinations > 0
    ? `${number(result.combinations)} of ${number(result.unfiltered_combinations)} combinations evaluated`
    : `${number(result.combinations)} combinations evaluated`;

  if (best) {
    byId("bulk-best-dps").textContent = number(best.dps);
    byId("bulk-best-meta").textContent = best.is_baseline
      ? "Matches your currently equipped gear"
      : `${best.changes.length} ${best.changes.length === 1 ? "slot" : "slots"} changed`;

    const pct = document.createElement("span");
    pct.className = "metric-secondary";
    pct.textContent = best.difference.percentage === null ? "N/A" : `${signed(best.difference.percentage)}%`;
    byId("bulk-best-diff").replaceChildren(signed(best.difference.absolute), " ", pct);
    byId("bulk-best-diff").className = changeClass(best.difference.absolute);
    byId("bulk-best-outcome").replaceChildren(verdictPill(best.difference.outcome, outcomeName(best.difference)));
    const interval = best.difference.uncertainty?.confidence_interval;
    byId("bulk-best-uncertainty").textContent = interval
      ? `${intervalName(best.difference)} for #1 vs current gear: ${signed(interval.lower)} to ${signed(interval.upper)} DPS.`
      : "";
  }

  renderBulkRankedCards(result);
  if (!result.top_results?.length) renderBulkSwapsSection(null);

  // Ranked Top Loadouts table
  const rows = byId("bulk-rows");
  rows.replaceChildren();
  const allNotes = new Map((result.assumptions || []).map((text) => [text, null]));
  for (const loadout of result.top_results || []) {
    const row = document.createElement("tr");
    const rankSpan = document.createElement("span");
    rankSpan.className = "bulk-rank-pill";
    rankSpan.textContent = `#${loadout.rank}`;
    cell(row, rankSpan);

    // Changes summary + expandable full gear details
    const changesCell = document.createElement("div");
    if (loadout.is_baseline || !loadout.changes?.length) {
      changesCell.textContent = "Currently equipped gear (no changes)";
    } else {
      loadout.changes.forEach((ch, idx) => {
        if (idx > 0) changesCell.append(document.createElement("br"));
        const label = document.createElement("span");
        label.className = "muted";
        label.textContent = `${placementNames[ch.slot] || ch.slot}: `;
        changesCell.append(label, ...[renderSlotItemText(ch.new)].flat());
      });
    }
    const hitMetaText = formatLoadoutHitMeta(loadout.hit_stats, result.hit_cap);
    if (hitMetaText) {
      const hitMeta = document.createElement("span");
      hitMeta.className = "bulk-hit-meta";
      hitMeta.textContent = hitMetaText;
      changesCell.append(hitMeta);
    }
    const details = document.createElement("details");
    details.className = "bulk-row-details";
    const summary = document.createElement("summary");
    summary.textContent = `Inspect all 17 slots${loadout.effect_notes?.length ? ` · ${loadout.effect_notes.length} note${loadout.effect_notes.length === 1 ? "" : "s"}` : ""}`;
    details.append(summary);
    const gearGrid = document.createElement("ul");
    gearGrid.className = "bulk-gear-grid";
    for (const g of loadout.gear || []) {
      const gli = document.createElement("li");
      const sl = document.createElement("span");
      sl.className = "muted";
      sl.textContent = `${placementNames[g.slot] || g.slot}: `;
      gli.append(sl, ...[renderSlotItemText(g)].flat());
      gearGrid.append(gli);
    }
    details.append(gearGrid);
    if (loadout.effect_notes?.length) {
      const noteUl = document.createElement("ul");
      for (const n of loadout.effect_notes) {
        const text = effectNoteText(n);
        if (!allNotes.has(text)) allNotes.set(text, n);
        const nli = document.createElement("li");
        if (n.item_id) nli.append(effectNoteNode(n));
        else nli.textContent = text;
        noteUl.append(nli);
      }
      details.append(noteUl);
    }
    changesCell.append(details);
    cell(row, changesCell);

    cell(row, number(loadout.dps));
    const diff = loadout.difference;
    const diffStr = `${signed(diff.absolute)} (${diff.percentage === null ? "N/A" : `${signed(diff.percentage)}%`})`
      + (diff.uncertainty?.confidence_interval ? ` · 95% CI ${signed(diff.uncertainty.confidence_interval.lower)} to ${signed(diff.uncertainty.confidence_interval.upper)}` : "");
    cell(row, diffStr);

    const statusNodes = [outcomeName(diff)];
    if (loadout.tied_with_best) {
      const tie = document.createElement("span");
      tie.className = "bulk-tied-note";
      tie.textContent = "Practically tied with #1";
      statusNodes.push(tie);
    }
    cell(row, statusNodes);
    rows.append(row);
  }
  labelCells(byId("bulk-table"));

  // Stage breakdown pills & notes
  const summaryEl = byId("bulk-stage-summary");
  summaryEl.replaceChildren();
  if (result.stages?.length) {
    result.stages.forEach((st, idx) => {
      const li = document.createElement("li");
      li.className = "bulk-stage-chip";
      const label = document.createElement("strong");
      label.textContent = BULK_STAGE_SHORT_NAMES[st.stage] || st.stage;
      const meta = document.createElement("span");
      meta.className = "muted";
      const isCullingStage = idx < result.stages.length - 1 && st.survivors > 0 && st.survivors <= st.input_gear_sets;
      const setsText = isCullingStage
        ? `${number(st.input_gear_sets)} → ${number(st.survivors)} sets`
        : `${number(st.input_gear_sets)} sets`;
      meta.textContent = `${setsText} · ${number(st.iterations)} fights · ${number(st.duration_seconds)}s`;
      li.append(label, meta);
      summaryEl.append(li);
    });
    summaryEl.hidden = false;

    const stageText = result.stages.map((st, idx) => {
      const label = BULK_STAGE_SHORT_NAMES[st.stage] || st.stage;
      const sets = idx < result.stages.length - 1 && st.survivors > 0
        ? `${number(st.input_gear_sets)} → ${number(st.survivors)} sets`
        : `${number(st.input_gear_sets)} sets`;
      return `${label}: ${sets} @ ${number(st.iterations)} fights (${number(st.duration_seconds)}s)`;
    }).join(" → ");
    const stageLine = `Precision stages: ${stageText}.`;
    if (!allNotes.has(stageLine)) allNotes.set(stageLine, null);
  } else {
    summaryEl.hidden = true;
  }
  const notesUl = byId("bulk-notes");
  notesUl.replaceChildren();
  for (const [text, note] of allNotes) {
    const li = document.createElement("li");
    if (note?.item_id) li.append(effectNoteNode(note));
    else li.textContent = text;
    notesUl.append(li);
  }

  const hitCapSuffix = result.hit_cap ? `; requiring ${formatHitCapRequirementLabel(result.hit_cap)}` : "";
  byId("result-context").textContent = `Setup: ${rotationLabel(result.rotation)} · ${setupWords(job.bulk_meta)}; multi-slot Gear Optimizer over ${number(result.combinations)} combinations${hitCapSuffix}.`;
  byId("result-certainty").textContent = `How sure: paired 95% intervals measure simulation noise under the same seed sequence. ${sameBand(best?.difference)}`.trim();
  byId("completed").textContent = `Completed ${new Date(job.completed_at).toLocaleString()} · ${number(result.combinations)} combinations · ${number(result.elapsed_ms / 1000)} seconds`;
  byId("revision").textContent = result.engine_revision;
  byId("request-id").textContent = result.request_id;
  byId("comparison-id").textContent = result.bulk_id;
  byId("request-path").textContent = result.artifacts?.request || "";
  byId("summary-path").textContent = result.artifacts?.summary || "";
}

async function restoreBulkRequest(bulkReq) {
  if (!bulkReq || !bulkInspection) return;
  const parsed = parsedExport(byId("export-text").value);
  bulkLoadedBagsRequestId = parsed?.request_id || "";
  bulkFreeze = {
    finger_slot: bulkReq.freeze?.finger_slot || "",
    trinket_slot: bulkReq.freeze?.trinket_slot || "",
    weapon_slot: bulkReq.freeze?.weapon_slot || "",
  };
  bulkExcludedEquipped = new Set(
    Array.isArray(bulkReq.excluded_equipped_slots)
      ? bulkReq.excluded_equipped_slots.filter((s) => typeof s === "string" && s)
      : [],
  );
  bulkEquippedEnchants = {};
  if (bulkReq.equipped_enchant_overrides && typeof bulkReq.equipped_enchant_overrides === "object") {
    for (const [slot, enchId] of Object.entries(bulkReq.equipped_enchant_overrides)) {
      const num = Number(enchId);
      if (typeof slot === "string" && slot && Number.isInteger(num) && num >= 0) {
        bulkEquippedEnchants[slot] = num;
      }
    }
  }
  if (bulkReq.top_results) byId("bulk-top-results").value = String(bulkReq.top_results);
  byId("bulk-require-melee-hit-cap").checked = Boolean(bulkReq.require_melee_hit_cap);
  byId("bulk-require-spell-hit-cap").checked = Boolean(bulkReq.require_spell_hit_cap);

  // Index equippable bag items from the export so bag items restore instantaneously
  // and any unchecked bag items can stay visible as unchecked in the item list.
  const bagEntries = Array.isArray(bulkInspection.bag_items) ? bulkInspection.bag_items : [];
  const bagByItemId = new Map();
  const equippableBag = [];
  const skippedBag = [];
  for (const entry of bagEntries) {
    const groupKey = entry.equippable ? bulkSlotGroupForItem(entry.item) : "";
    if (entry.equippable && groupKey && entry.item?.item_id) {
      equippableBag.push({ entry, groupKey });
      if (!bagByItemId.has(entry.item.item_id)) {
        bagByItemId.set(entry.item.item_id, { groupKey, item: entry.item });
      }
    } else if (!entry.equippable) {
      skippedBag.push(entry);
    }
  }

  // Resolve all distinct non-bag item IDs in parallel via exact-ID catalog lookup.
  const choices = Array.isArray(bulkReq.items) ? bulkReq.items : [];
  const uniqueMissingIds = [...new Set(choices.map((c) => c.item_id).filter((id) => id > 0 && !bagByItemId.has(id)))];
  const resolvedById = new Map(bagByItemId);
  await Promise.all(uniqueMissingIds.map(async (itemId) => {
    try {
      const params = new URLSearchParams({ class: bulkInspection.class, q: String(itemId), limit: "5" });
      if (bulkInspection.faction) params.set("faction", bulkInspection.faction);
      const data = await jsonRequest(`/api/v1/catalog/items?${params.toString()}`);
      const hit = (data.items || []).find((it) => it.item_id === itemId);
      if (hit) {
        const groupKey = bulkSlotGroupForItem(hit);
        if (groupKey) {
          resolvedById.set(itemId, { groupKey, item: hit });
          return;
        }
      }
    } catch { /* fall through to per-slot fallback */ }
    for (const group of BULK_SLOT_GROUPS) {
      try {
        const params = new URLSearchParams({ class: bulkInspection.class, slot: group.searchSlot, q: String(itemId), limit: "5" });
        const data = await jsonRequest(`/api/v1/catalog/items?${params.toString()}`);
        const hit = (data.items || []).find((it) => it.item_id === itemId);
        if (hit) {
          resolvedById.set(itemId, { groupKey: group.key, item: hit });
          return;
        }
      } catch { /* keep trying */ }
    }
  }));

  bulkAddedItems = [];
  const restoredBagKeys = new Set();
  for (const choice of choices) {
    const resolved = resolvedById.get(choice.item_id);
    if (!resolved) continue;
    const suffixId = choice.random_suffix_id || 0;
    restoredBagKeys.add(`${choice.item_id}:${suffixId}`);
    bulkAddedItems.push({
      uid: bulkUidCounter++,
      groupKey: resolved.groupKey,
      item: resolved.item,
      enchantId: choice.enchant_id || 0,
      randomSuffixId: suffixId,
      enabled: true,
    });
  }
  // Keep any bag items from the export that were unchecked before the run visible as unchecked.
  for (const { entry, groupKey } of equippableBag) {
    const suffixId = entry.random_suffix_id || (entry.item.suffixes?.length ? entry.item.suffixes[0].id : 0);
    const key = `${entry.item.item_id}:${suffixId}`;
    if (restoredBagKeys.has(key)) continue;
    restoredBagKeys.add(key);
    bulkAddedItems.push({
      uid: bulkUidCounter++,
      groupKey,
      item: entry.item,
      enchantId: entry.enchant_id || 0,
      randomSuffixId: suffixId,
      enabled: false,
    });
  }

  byId("bulk-bag-status").hidden = true;
  const skippedBox = byId("bulk-bag-skipped");
  const skippedList = byId("bulk-bag-skipped-list");
  if (skippedBag.length) {
    byId("bulk-bag-skipped-summary").textContent = `${skippedBag.length} bag ${skippedBag.length === 1 ? "item" : "items"} skipped`;
    skippedList.replaceChildren();
    for (const s of skippedBag) {
      const li = document.createElement("li");
      li.append(itemName(s.item?.name || `Item #${s.item?.item_id || "?"}`, s.item?.quality, s.item?.item_id, { enchantId: s.enchant_id || 0, suffixId: s.random_suffix_id || 0 }), ` — ${s.reason || "cannot be equipped"}`);
      skippedList.append(li);
    }
    skippedBox.hidden = false;
  } else {
    skippedBox.hidden = true;
  }

  saveBulkPool();
  renderBulkBuilder();
  scheduleBulkEstimate();
}

function initializeBulkOptimizer() {
  byId("mode-compare").addEventListener("click", () => setMode("compare"));
  byId("mode-bulk").addEventListener("click", () => setMode("bulk"));
  byId("mode-history").addEventListener("click", () => setMode("history"));
  byId("bulk-filter-choices").addEventListener("click", () => { bulkSlotFilter = "choices"; renderBulkBuilder(); });
  byId("bulk-filter-all").addEventListener("click", () => { bulkSlotFilter = "all"; renderBulkBuilder(); });
  byId("bulk-collapse-toggle").addEventListener("click", () => {
    const allCollapsed = BULK_SLOT_GROUPS.every((g) => bulkCollapsedGroups.has(g.key));
    if (allCollapsed) bulkCollapsedGroups.clear();
    else for (const g of BULK_SLOT_GROUPS) bulkCollapsedGroups.add(g.key);
    renderBulkBuilder();
  });
  byId("bulk-try-example").addEventListener("click", () => replaceBoxThen(applyExample));
  byId("bulk-picker-close").addEventListener("click", closeBulkPicker);
  byId("bulk-search-input").addEventListener("input", (event) => {
    clearTimeout(bulkSearchTimer);
    const q = event.target.value;
    bulkSearchTimer = setTimeout(() => runBulkSearch(q), 180);
  });
  byId("bulk-add-candidate").addEventListener("click", () => {
    const cand = bulkInspection?.candidate;
    const groupKey = cand ? bulkSlotGroupForItem(cand) : "";
    if (cand && groupKey) addBulkItem(groupKey, cand);
  });
  byId("bulk-clear-items").addEventListener("click", () => {
    bulkAddedItems = [];
    bulkExcludedEquipped.clear();
    bulkEquippedEnchants = {};
    byId("bulk-bag-status").hidden = true;
    byId("bulk-bag-skipped").hidden = true;
    saveBulkPool();
    renderBulkBuilder();
    scheduleBulkEstimate();
  });
  byId("bulk-submit").addEventListener("click", submitBulkJob);
  byId("bulk-top-results").addEventListener("change", () => scheduleBulkEstimate());
  byId("bulk-require-melee-hit-cap").addEventListener("change", () => {
    saveBulkPool();
    scheduleBulkEstimate();
  });
  byId("bulk-require-spell-hit-cap").addEventListener("change", () => {
    saveBulkPool();
    scheduleBulkEstimate();
  });

  const urlMode = new URLSearchParams(window.location?.search || "").get("mode");
  let savedMode = "compare";
  try { savedMode = sessionStorage.getItem("needsim.mode") || "compare"; } catch { /* ignore */ }
  setMode(urlMode === "bulk" || urlMode === "history" ? urlMode : (savedMode === "bulk" ? "bulk" : "compare"));
}

window.addEventListener("pagehide", () => stream?.close());
initializeItemTooltips();
showFixturePanel(); // ?dev shows it at once; the service's status then says whether this is a build from source
initializeImport();
initialize();
refreshStatus();
setInterval(refreshStatus, 60000);
// While the simulator is not ready (the service is starting, restarting or stopped), check again every few seconds so
// the page recovers by itself.
setInterval(() => { if (!workerReady) refreshWorker(); }, 5000);
