local setup, test, equal, contains = ...

local function countButtons(state)
    local count = 0
    for _, frame in ipairs(state.frames) do
        -- The export window's own Select all button is not a loot-card button.
        if frame.template == "UIPanelButtonTemplate" and frame.parent.name ~= "NeedSimExportFrame" then
            count = count + 1
        end
    end
    return count
end

test("each default roll gets an extra Sim button without changing loot actions", function()
    local rollFunction, confirmFunction
    local ns, state = setup(nil, function()
        rollFunction, confirmFunction = RollOnLoot, ConfirmLootRoll
    end)
    local frame = state.lootFrames[1]
    local choices = frame.LootButtonContainer
    local need, greed, pass = choices.NeedButton, choices.GreedButton, choices.PassButton
    state:begin(42, state.candidate)
    local button = state:button(42)
    assert(button:IsShown()); equal(button.text, "Sim"); equal(button.enabled, true)
    equal(button.parent, frame); equal(button.point[2], frame); equal(button.point[3], "RIGHT")
    equal(button.clicks, "LeftButtonUp")
    equal(choices.NeedButton, need); equal(choices.GreedButton, greed); equal(choices.PassButton, pass)
    equal(RollOnLoot, rollFunction); equal(ConfirmLootRoll, confirmFunction)
    equal(state.hooks.RollOnLoot, nil); equal(state.hooks.ConfirmLootRoll, nil)
    equal(#ns.GetSimRequests(), 0)
end)

test("Need, Greed, Pass and their confirmation dialogs never create Sim requests", function()
    local ns, state = setup()
    for id, choice in ipairs({ 1, 2, 0, 3, 4 }) do
        state:begin(id, state.candidate, true)
        RollOnLoot(id, choice); ConfirmLootRoll(id, choice)
        state:emit("CONFIRM_LOOT_ROLL", id, choice, "BIND_CONFIRM")
    end
    equal(#ns.GetSimRequests(), 0); equal(#state.actions, 10)
end)

test("Sim uses the cached exact variant and submits no loot vote", function()
    local ns, state = setup(); state:begin(42, state.head, true, 900)
    state.rolls[42].link = nil
    local reads = state.linkReads
    local button = state:clickSim(42)
    local entry = ns.GetSimRequests()[1]
    equal(entry.roll_id, 42); equal(entry.complete, true)
    assert(entry.json:find(ns.Encode(state.head), 1, true))
    assert(entry.json:find('"random_suffix_id":-12', 1, true))
    assert(entry.json:find('"type":"sim"', 1, true))
    equal(#state.actions, 0); equal(#state.accepted, 0); equal(state.linkReads, reads)
    equal(button.text, "Requested"); equal(button.enabled, false)
    assert(state.lootFrames[1]:IsShown()); equal(ns.lastExport, nil)
    RollOnLoot(42, 1); ConfirmLootRoll(42, 1)
    equal(#state.accepted, 1); equal(#ns.GetSimRequests(), 1)
end)

test("Sim is independent of accepting or dismissing a Need confirmation", function()
    local ns, state = setup(); state:begin(1, state.candidate, true)
    RollOnLoot(1, 1) -- Player dismisses the dialog; no confirmation callback.
    equal(#ns.GetSimRequests(), 0)
    state:clickSim(1); equal(#ns.GetSimRequests(), 1)
    state:emit("CONFIRM_LOOT_ROLL", 1, 1, "BIND_CONFIRM")
    ConfirmLootRoll(1, 1); equal(#ns.GetSimRequests(), 1)
end)

test("duplicate clicks, setup and start callbacks create one immutable request", function()
    local ns, state = setup(); state:begin(8, state.candidate, false, 80)
    local button = state:clickSim(8)
    local entry = ns.GetSimRequests()[1]
    state.inventory[5] = { id = 42, link = "item:42:7" }
    state:emit("START_LOOT_ROLL", 8, 60000, 80)
    GroupLootFrame_SetupItemDisplay(button.parent)
    button.scripts.OnClick(button, "LeftButton")
    equal(countButtons(state), 4); equal(#ns.GetSimRequests(), 1)
    equal(ns.GetSimRequests()[1].json, entry.json)
    equal(ns.GetSimRequests()[1].request_id, entry.request_id)
end)

test("rapid Sim clicks freeze independent gear and talents for the correct items", function()
    local ns, state = setup()
    state:begin(11, state.head); state:begin(12, state.candidate)
    state:clickSim(12)
    state.inventory[5] = { id = 42, link = "item:42:7" }
    state.nodes[10].ranksPurchased, state.nodes[10].currentRank = 2, 2
    state.now = state.now + 60
    state:clickSim(11)
    local entries = ns.GetSimRequests(); equal(#entries, 2)
    equal(entries[1].roll_id, 12); equal(entries[2].roll_id, 11)
    assert(entries[1].request_id ~= entries[2].request_id)
    equal(entries[1].json:match('"session_id":"([^"]+)"'), entries[2].json:match('"session_id":"([^"]+)"'))
    assert(not entries[1].json:find('"id":42', 1, true))
    assert(entries[2].json:find('"id":42', 1, true))
    assert(entries[2].json:find(ns.Encode(state.head), 1, true))
    assert(entries[1].json:find('"rank":3', 1, true))
    assert(entries[2].json:find('"rank":2', 1, true))
end)

test("canceled and expired rolls hide Sim and reject late clicks", function()
    local ns, state = setup()
    state:begin(1, state.candidate)
    local button = state:button(1)
    state:emit("CANCEL_LOOT_ROLL", 1)
    assert(not button:IsShown()); button.scripts.OnClick(button)
    state:begin(2, state.candidate)
    local second = state:button(2)
    state:emit("CANCEL_ALL_LOOT_ROLLS")
    assert(not second:IsShown()); second.scripts.OnClick(second)
    state:begin(3, state.candidate); local third = state:button(3)
    state:drain(); assert(not third:IsShown()); third.scripts.OnClick(third)
    equal(#ns.GetSimRequests(), 0)
end)

test("ending a roll keeps its already captured Sim request", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:clickSim(1)
    local json = ns.GetSimJSON("sim")
    state:emit("CANCEL_ALL_LOOT_ROLLS"); state:drain()
    equal(ns.GetSimJSON("sim"), json)
end)

test("recycled loot frames bind their Sim button to the newly displayed roll", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:clickSim(1)
    local button = state:button(1)
    state:emit("CANCEL_LOOT_ROLL", 1)
    state:begin(2, state.head); state:display(2, 1)
    equal(state:button(2), button); equal(button.text, "Sim"); equal(button.enabled, true)
    state:clickSim(2)
    equal(#ns.GetSimRequests(), 2)
    assert(ns.GetSimRequests()[2].json:find(ns.Encode(state.head), 1, true))
    -- Changing the frame ID before its setup hook cannot use an older binding.
    button.parent.rollID = 999; button.scripts.OnClick(button)
    equal(#ns.GetSimRequests(), 2)
end)

test("a reused roll ID with a new handle survives the old expiration timer", function()
    local ns, state = setup()
    state:begin(1, state.candidate, false, 100); state:clickSim(1)
    state.elapsed = 10
    state:begin(1, state.head, false, 101); state:display(1, 1)
    state:tick() -- Old generation expires.
    state:clickSim(1)
    equal(#ns.GetSimRequests(), 2)
    assert(ns.GetSimRequests()[2].json:find(ns.Encode(state.head), 1, true))
end)

test("UI-first and addon-first event delivery both expose the correct Sim button", function()
    for _, uiFirst in ipairs({ false, true }) do
        local ns, state = setup(); state.displayFirst = uiFirst
        state:begin(42, state.candidate); state:clickSim(42)
        equal(ns.GetSimRequests()[1].roll_id, 42)
    end
end)

test("queued loot cards get Sim when displayed later", function()
    local ns, state = setup()
    for id = 1, 5 do state:begin(id, state.candidate) end
    equal(state:button(5), nil)
    state:display(5, 1); state:clickSim(5)
    equal(ns.GetSimRequests()[1].roll_id, 5)
end)

test("uncached roll links recover before Sim with bounded reads", function()
    local ns, state = setup(); state:begin(1, nil)
    state.rolls[1].link = state.candidate
    state:tick(); state:clickSim(1)
    equal(state.linkReads, 2); equal(ns.GetSimRequests()[1].complete, true)
    ns, state = setup(); state:begin(2, nil)
    for _ = 1, 5 do state:tick() end
    equal(state.linkReads, 6); state:clickSim(2)
    equal(ns.GetSimRequests()[1].complete, false)
    assert(ns.GetSimJSON("sim"):find('"sim_roll_item_unavailable"', 1, true))
    assert(ns.GetSimJSON("sim"):find('"candidate.item"', 1, true))
end)

test("failed or restricted roll lookups never substitute equipped gear", function()
    for _, restricted in ipairs({ false, true }) do
        local ns, state = setup(); state.secret = {}
        GetLootRollItemLink = function()
            if restricted then return state.secret end
            error("lookup unavailable")
        end
        state:begin(1, state.candidate); state:clickSim(1)
        equal(ns.GetSimRequests()[1].complete, false)
        assert(ns.GetSimJSON("sim"):find('"candidate":{}', 1, true))
    end
end)

test("pending item data remains incomplete without resampling the clicked character", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    state.pending[1], state.infoPending = 1, 1
    local button = state:clickSim(1)
    local json = ns.GetSimJSON("sim")
    equal(ns.GetSimRequests()[1].complete, false); equal(button.text, "Incomplete")
    assert(json:find('"sim_exact_capture_item_data_pending"', 1, true))
    assert(json:find('"item_data_pending"', 1, true))
    state.inventory[5] = { id = 42, link = "item:42:7" }
    state:drain(); equal(ns.GetSimJSON("sim"), json)
end)

test("combat and missing Warrior APIs stay explicit in Sim snapshots", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    state.combat, state.staged = true, true
    C_SkillInfo.GetSkillLineInfoByID = nil
    state:clickSim(1)
    local json = ns.GetSimJSON("sim")
    equal(ns.GetSimRequests()[1].complete, false)
    for _, reason in ipairs({ "sim_capture_in_combat", "trait_changes_uncommitted", "api_missing:C_SkillInfo.GetSkillLineInfoByID" }) do
        assert(json:find(ns.Encode(reason), 1, true))
    end
end)

test("manual exports and Sim clicks collect independently and preserve copy history", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    state.infoPending = 1; ns.StartExport("14624")
    state:clickSim(1)
    local json = ns.GetSimJSON("sim")
    state.inventory[5] = { id = 42, link = "item:42:7" }
    state:tick(); assert(ns.lastExport)
    equal(ns.GetSimJSON("sim"), json)
    local entry = ns.GetSimRequests()[1]
    entry.json = "changed"; equal(NeedSimDB.sim_requests[1].json, json)
    SlashCmdList.NEEDSIM("show " .. entry.request_id)
    SlashCmdList.NEEDSIM("show sim")
    local copied
    for _, frame in ipairs(state.frames) do if frame.edit then copied = frame.edit.text end end
    equal(copied, json)
end)

test("Sim history and the roll cache stay bounded with visible limits", function()
    local ns, state = setup()
    for id = 1, 129 do
        state:begin(id, state.candidate); state:display(id, 1); state:clickSim(id)
    end
    local entries = ns.GetSimRequests(); equal(#entries, 32)
    equal(entries[1].roll_id, 97); equal(entries[32].roll_id, 128)
    equal(#NeedSimDB.sim_requests, 32)
    local messages = table.concat(state.messages, "\n")
    assert(messages:find("history full", 1, true)); assert(messages:find("Loot cache full", 1, true))
end)

test("unavailable functions or events preserve normal voting and manual export", function()
    for _, configure in ipairs({
        function() hooksecurefunc = nil end,
        function() issecretvalue = nil end,
        function(state) state.eventError = "CANCEL_LOOT_ROLL" end,
    }) do
        local ns, state = setup(nil, configure)
        state:begin(1, state.candidate); RollOnLoot(1, 1)
        equal(#state.accepted, 1); equal(#ns.GetSimRequests(), 0)
        ns.StartExport("14624"); assert(ns.lastExport)
        ns.RollDiagnostics()
        assert(table.concat(state.messages, "\n"):find("Sim buttons unavailable", 1, true))
    end
end)

test("the loot UI can load after the addon without installing vote hooks", function()
    local originalSetup, originalShow
    local ns, state = setup(nil, function()
        originalSetup, originalShow = GroupLootFrame_SetupItemDisplay, GroupLootFrame_OnShow
        GroupLootFrame_SetupItemDisplay, GroupLootFrame_OnShow = nil, nil
    end)
    equal(countButtons(state), 0)
    GroupLootFrame_SetupItemDisplay, GroupLootFrame_OnShow = originalSetup, originalShow
    state:emit("ADDON_LOADED", "Blizzard_UIPanels_Game")
    state:begin(1, state.candidate); state:clickSim(1)
    equal(#ns.GetSimRequests(), 1); equal(state.hooks.RollOnLoot, nil)
end)

test("button creation defers during combat and resumes on leaving combat", function()
    local ns, state = setup(nil, function(state) state.combat = true end)
    equal(countButtons(state), 0)
    state:begin(1, state.candidate); equal(countButtons(state), 0)
    state.combat = false; state:emit("PLAYER_REGEN_ENABLED")
    state:clickSim(1); equal(#ns.GetSimRequests(), 1)
end)

test("collector and timer exceptions cannot break the normal game roll", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    ns.Collect = function() error("collector failure") end
    state:clickSim(1); equal(#ns.GetSimRequests(), 0)
    equal(RollOnLoot(1, 1), "roll-result"); equal(#state.accepted, 1)
    ns, state = setup(); C_Timer.After = function() error("timer failure") end
    state:begin(1, state.candidate); RollOnLoot(1, 1)
    equal(#ns.GetSimRequests(), 0); equal(#state.accepted, 1)
end)

test("restricted IDs and hidden cards cannot produce a Sim request", function()
    local ns, state = setup(); state.secret = {}; state:begin(1, state.candidate)
    local button = state:button(1)
    button.parent.rollID = state.secret; button.scripts.OnClick(button)
    button.parent.rollID = 1; button.parent:Hide(); button.scripts.OnClick(button)
    equal(#ns.GetSimRequests(), 0)
    button.parent:Show(); state:clickSim(1); equal(#ns.GetSimRequests(), 1)
end)

test("saved Sim requests are restored after a reload and malformed entries are dropped", function()
    local ns, state = setup(); state:begin(7, state.candidate); state:clickSim(7)
    local first = ns.GetSimRequests()[1]
    local saved = { sim_requests = { NeedSimDB.sim_requests[1], "legacy bare json", { request_id = "bad id", roll_id = 1,
        complete = true, json = "{}" }, { request_id = "x-1", roll_id = "7", complete = true, json = "{}" } } }
    local ns2, state2 = setup(saved)
    equal(ns2.GetSimJSON(first.request_id), nil) -- nothing is loaded before the addon's own ADDON_LOADED
    state2:emit("ADDON_LOADED", "SomeOtherAddon"); equal(#ns2.GetSimRequests(), 0)
    state2:emit("ADDON_LOADED", "NeedSim")
    local entries = ns2.GetSimRequests(); equal(#entries, 1)
    equal(entries[1].request_id, first.request_id); equal(entries[1].roll_id, 7)
    equal(entries[1].complete, first.complete); equal(ns2.GetSimJSON(first.request_id), first.json)
    equal(ns2.GetSimJSON("sim"), first.json)
    state2:emit("ADDON_LOADED", "NeedSim"); equal(#ns2.GetSimRequests(), 1) -- idempotent
    state2:begin(8, state2.candidate); state2:clickSim(8)
    equal(#ns2.GetSimRequests(), 2); equal(#saved.sim_requests, 2)
    equal(saved.sim_requests[1].request_id, first.request_id)
    ns2.Diagnostics() -- restored entries must be safe to format
end)

test("a capture failure marks only that roll and leaves other Sim buttons working", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:begin(2, state.head)
    local encode = ns.Encode
    ns.Encode = function() error("Export exceeds the 256 KiB contract limit") end
    local failed = state:clickSim(1)
    ns.Encode = encode
    equal(failed.text, "Failed"); equal(failed.enabled, false); equal(#ns.GetSimRequests(), 0)
    assert(table.concat(state.messages, "\n"):find("capture failed for roll 1", 1, true))
    local other = state:button(2)
    assert(other:IsShown()); equal(other.text, "Sim"); equal(other.enabled, true)
    state:clickSim(2); equal(#ns.GetSimRequests(), 1)
    state:clickSim(1); equal(#ns.GetSimRequests(), 1) -- a failed roll is not retried silently
end)

local function exportWindow(state)
    for _, frame in ipairs(state.frames) do if frame.name == "NeedSimExportFrame" then return frame end end
end

test("a Sim click opens the frozen export focused and selected with its header", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:clickSim(1)
    local window = assert(exportWindow(state)); local entry = ns.GetSimRequests()[1]
    assert(window:IsShown()); equal(window.edit.text, entry.json)
    equal(window.edit.focused, true); equal(window.edit.highlighted, true); equal(window.edit.maxLetters, 0)
    assert(window.candidate.text:find("Candidate: ", 1, true))
    assert(window.identity.text:find(entry.request_id, 1, true))
    assert(window.identity.text:find(entry.captured_at, 1, true))
    assert(window.status.text:find("complete", 1, true) or window.status.text:find("Incomplete", 1, true))
    assert(window.hint.text:find("Ctrl+C", 1, true))
    equal(#state.actions, 0) -- opening the window casts no loot vote
end)

test("a newer Sim request never replaces text that is already showing", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:begin(2, state.head)
    state:clickSim(1); local window = exportWindow(state); local first = window.edit.text
    state:clickSim(2)
    local entries = ns.GetSimRequests(); equal(#entries, 2)
    equal(window.edit.text, first)
    assert(window.notice.text:find(entries[2].request_id, 1, true))
    assert(table.concat(state.messages, "\n"):find("Newer request " .. entries[2].request_id, 1, true))
    SlashCmdList.NEEDSIM("show " .. entries[2].request_id)
    equal(window.edit.text, entries[2].json); equal(window.notice.text, "")
    assert(window.identity.text:find(entries[2].request_id, 1, true))
end)

test("closing and reopening by ID or sim returns identical bytes; edits are reverted", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:clickSim(1)
    local window = exportWindow(state); local entry = ns.GetSimRequests()[1]
    window.edit.scripts.OnEscapePressed(window.edit); equal(window:IsShown(), false)
    SlashCmdList.NEEDSIM("show sim"); equal(window:IsShown(), true); equal(window.edit.text, entry.json)
    window.edit.scripts.OnEscapePressed(window.edit)
    SlashCmdList.NEEDSIM("show " .. entry.request_id); equal(window.edit.text, entry.json)
    window.edit.text, window.edit.highlighted = "typed over the export", false
    window.edit.scripts.OnTextChanged(window.edit, true)
    equal(window.edit.text, entry.json); equal(window.edit.highlighted, true)
    window.edit.text = "set by the addon"; window.edit.scripts.OnTextChanged(window.edit, false)
    equal(window.edit.text, "set by the addon") -- programmatic changes are not reverted
    window.edit.focused, window.edit.highlighted = false, false
    for _, frame in ipairs(state.frames) do
        if frame.template == "UIPanelButtonTemplate" and frame.parent == window then frame.scripts.OnClick(frame) end
    end
    equal(window.edit.focused, true); equal(window.edit.highlighted, true)
end)

test("combat defers the window without recapturing, then opens the same frozen request", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    state.combat = true; state:clickSim(1)
    local entry = ns.GetSimRequests()[1]; equal(#ns.GetSimRequests(), 1)
    assert(not exportWindow(state)); assert(table.concat(state.messages, "\n"):find("delayed until combat ends", 1, true))
    state.inventory[5] = { id = 42, link = "item:42:7" } -- gear changes while waiting
    state.combat = false; state:emit("PLAYER_REGEN_ENABLED")
    local window = assert(exportWindow(state)); equal(window.edit.text, entry.json)
    equal(#ns.GetSimRequests(), 1); equal(ns.GetSimRequests()[1].request_id, entry.request_id)
    assert(window.status.text:find("Incomplete", 1, true)); assert(window.status.text:find("sim_capture_in_combat", 1, true))
    state:emit("PLAYER_REGEN_ENABLED"); equal(window.edit.text, entry.json) -- nothing left pending
end)

test("a 256 KiB export is shown without truncation", function()
    local ns, state = setup()
    local text = string.rep("0123456789abcdef", 16 * 1024)
    equal(#text, 256 * 1024)
    assert(ns.ShowExport(text, { request_id = "big-1", complete = true }))
    local window = exportWindow(state); equal(window.edit.text, text); equal(window.edit.maxLetters, 0)
end)

test("window failures keep the frozen request, and oversized exports show Failed", function()
    local ns, state = setup(); state:begin(1, state.candidate); state:begin(2, state.head)
    local createFrame = CreateFrame
    CreateFrame = function(kind, name, ...) if name == "NeedSimExportFrame" then error("UI unavailable") end return createFrame(kind, name, ...) end
    state:clickSim(1)
    CreateFrame = createFrame
    local entry = ns.GetSimRequests()[1]; equal(#ns.GetSimRequests(), 1)
    assert(table.concat(state.messages, "\n"):find("Copy window unavailable", 1, true))
    SlashCmdList.NEEDSIM("show " .. entry.request_id); equal(exportWindow(state).edit.text, entry.json)
    local encode = ns.Encode
    ns.Encode = function() error("Export exceeds the 256 KiB contract limit") end
    local failed = state:clickSim(2); ns.Encode = encode
    equal(failed.text, "Failed"); equal(#ns.GetSimRequests(), 1)
    equal(state:button(1).enabled, false) -- unaffected buttons keep their own state
end)

test("a window showing unknown text is never replaced by a Sim click", function()
    local ns, state = setup({ last_export_json = '{"saved":"before reload"}' })
    SlashCmdList.NEEDSIM("show")
    local window = exportWindow(state); equal(window.edit.text, '{"saved":"before reload"}')
    state:begin(1, state.candidate); state:clickSim(1)
    local entry = ns.GetSimRequests()[1]
    equal(window.edit.text, '{"saved":"before reload"}')
    assert(window.notice.text:find(entry.request_id, 1, true))
end)

test("a half-built window is hidden, reported, and recoverable", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    local createFrame = CreateFrame
    CreateFrame = function(kind, name, ...) if kind == "ScrollFrame" then error("template missing") end return createFrame(kind, name, ...) end
    state:clickSim(1)
    CreateFrame = createFrame
    for _, frame in ipairs(state.frames) do
        if frame.name == "NeedSimExportFrame" then equal(frame:IsShown(), false) end
    end
    assert(not contains(UISpecialFrames, "NeedSimExportFrame"))
    local entry = ns.GetSimRequests()[1]; equal(#ns.GetSimRequests(), 1)
    assert(table.concat(state.messages, "\n"):find("Copy window unavailable", 1, true))
    SlashCmdList.NEEDSIM("show " .. entry.request_id)
    local window
    for _, frame in ipairs(state.frames) do if frame.name == "NeedSimExportFrame" and frame.edit then window = frame end end
    assert(window and window:IsShown()); equal(window.edit.text, entry.json)
end)

test("restored entries render their headers with or without display metadata", function()
    local saved = { sim_requests = {
        { request_id = "old-1", roll_id = 3, complete = true, json = '{"old":true}' },
        { request_id = "new-1", roll_id = 4, complete = false, json = '{"new":true}', captured_at = "2026-11-01T10:00:00Z",
          candidate_link = "item:1:0:0:0:0:0:0:0:60", problems = { "character.talents" }, problem_count = 3 },
    } }
    local ns, state = setup(saved); state:emit("ADDON_LOADED", "NeedSim")
    SlashCmdList.NEEDSIM("show old-1")
    local window = exportWindow(state); equal(window.edit.text, '{"old":true}')
    assert(window.candidate.text:find("unknown item", 1, true)); assert(window.identity.text:find("time unavailable", 1, true))
    SlashCmdList.NEEDSIM("show new-1"); equal(window.edit.text, '{"new":true}')
    assert(window.identity.text:find("2026-11-01T10:00:00Z", 1, true))
    assert(window.status.text:find("Incomplete", 1, true)); assert(window.status.text:find("character.talents", 1, true))
    assert(window.status.text:find("(+2 more)", 1, true))
end)

test("an unreadable combat state never opens the window and says how to open it", function()
    local ns, state = setup(); state:begin(1, state.candidate)
    InCombatLockdown = nil
    state:clickSim(1)
    local entry = ns.GetSimRequests()[1]; assert(entry)
    assert(not exportWindow(state))
    local messages = table.concat(state.messages, "\n")
    assert(messages:find("Cannot tell whether you are in combat", 1, true)); assert(messages:find("/needsim show " .. entry.request_id, 1, true))
end)
