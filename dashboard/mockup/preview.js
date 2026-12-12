"use strict";

// Only rearrange the live dashboard. Its inputs, handlers and results stay intact.
(() => {
  const find = selector => document.querySelector(selector);
  const rename = (selector, title) => { find(selector).textContent = title; };
  const group = (element, title) => {
    const details = document.createElement("details");
    const summary = document.createElement("summary");
    details.className = "disclosure";
    summary.textContent = title;
    element.before(details);
    details.append(summary, element);
    return details;
  };

  find(".brand").href = "/?preview";
  rename("#mode-compare", "Compare loot");
  rename("#mode-bulk", "Gear optimizer");
  rename(".import-lede", "Click Sim on a loot roll, copy the export, then paste it here.");
  rename("#ability-breakdown h3", "Damage by ability");
  rename("#breakdown-table caption", "DPS by source, sorted by change. Cast counts are per fight. Individual changes can reflect sampling noise.");
  rename("#comparison-empty h3", "Compare a drop with your gear");
  rename("#comparison-empty p", "Import a loot roll to see the change in DPS and its 95% interval for each slot the item fits.");
  rename("#comparison-empty p.muted", "No export handy? Load the level 60 Fury Warrior example, then select Import & simulate.");
  rename("#try-example", "Load example");
  rename("#history-title", "Comparison history");
  find(".panel-help-link").remove();
  const example = byId("try-example");
  example.className = "link-btn";
  find(".import .panel-head-row").append(example);

  // The paste box remains editable. Only the diagnostic copy of its fields folds away.
  group(byId("import-context"), "Export details");
  group(byId("placement-chart"), "Compare average DPS");
  group(find("#single-result figure"), "Compare average DPS");
  const jump = document.createElement("a");
  jump.href = "#comparison-title";
  jump.className = "results-link";
  jump.textContent = "View result ↓";
  find(".import .panel-head-row").append(jump);

  // On wide screens the optimizer gets the full results column, beside settings.
  const workspace = byId("main-workspace");
  const output = document.createElement("div");
  output.className = "output";
  workspace.append(output);
  output.append(byId("bulk-builder"), byId("comparison-panel"));
})();
