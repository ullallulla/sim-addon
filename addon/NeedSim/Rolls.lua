local _, NS = ...

-- Each Sim click freezes its own serialized snapshot. Loot voting is entirely
-- independent: this module never hooks or calls RollOnLoot/ConfirmLootRoll.
local rolls, recent, views = {}, {}, {}
local enabled, uiHook, bootError, testFrame = false, nil, nil, nil
local testLauncher
local testJob
local rollCount = 0
local MAX_ROLLS, MAX_RECENT, MAX_ROLL_SECONDS = 128, 32, 600

local function guarded(callback)
    return function(...)
        local ok, result = pcall(callback, ...)
        if not ok then
            enabled, bootError = false, "Sim buttons stopped after a callback error; /reload to retry."
            for _, view in pairs(views) do pcall(view.button.Hide, view.button) end
            if testLauncher then pcall(testLauncher.Hide, testLauncher) end
            NS.Message(bootError)
        end
        if ok then return result end
    end
end

local function after(seconds, callback)
    local scheduled, reason = NS.Call("C_Timer.After", seconds, guarded(callback))
    if not scheduled then error(reason) end
end

function NS.GetSimRequests()
    local result = {}
    for index, entry in ipairs(recent) do
        result[index] = { request_id = entry.request_id, roll_id = entry.roll_id,
            complete = entry.complete, json = entry.json, test_only = entry.test_only,
            captured_at = entry.captured_at, candidate_link = entry.candidate_link,
            problems = entry.problems, problem_count = entry.problem_count }
    end
    return result
end

-- SavedVariables are available when this addon's ADDON_LOADED fires. Core.lua
-- calls this before any Sim click can overwrite the saved list. Malformed or
-- legacy bare-string entries are dropped rather than trusted.
function NS.RestoreSimRequests()
    if #recent > 0 or type(NeedSimDB) ~= "table" or type(NeedSimDB.sim_requests) ~= "table" then return end
    for _, saved in ipairs(NeedSimDB.sim_requests) do
        if #recent >= MAX_RECENT then break end
        if type(saved) == "table" and NS.Identifier(saved.request_id) and NS.Integer(saved.roll_id, 0)
            and type(saved.complete) == "boolean" and type(saved.json) == "string"
            and #saved.json > 0 and #saved.json <= NS.MAX_BYTES
            and (saved.test_only == nil or type(saved.test_only) == "boolean") then
            local entry = { request_id = saved.request_id, roll_id = saved.roll_id,
                complete = saved.complete, json = saved.json, test_only = saved.test_only or false }
            -- Display metadata is optional: entries saved before it existed lack it.
            if NS.Text(saved.captured_at, 64) then entry.captured_at = saved.captured_at end
            if NS.Text(saved.candidate_link, 2048) then entry.candidate_link = saved.candidate_link end
            if type(saved.problems) == "table" and #saved.problems <= 6 then
                local problems = {}
                for _, name in ipairs(saved.problems) do
                    if NS.Text(name, 256) then problems[#problems + 1] = name end
                end
                entry.problems = problems
                if NS.Integer(saved.problem_count, #problems, 4096) then entry.problem_count = saved.problem_count end
            end
            recent[#recent + 1] = entry
        end
    end
end

-- Copy of a retained entry (or the latest for "sim"), including display metadata.
function NS.GetSimEntry(id)
    local source
    if id == "sim" then source = recent[#recent]
    else for _, entry in ipairs(recent) do if entry.request_id == id then source = entry end end end
    if not source then return nil end
    local copy = {}
    for key, value in pairs(source) do copy[key] = value end
    return copy
end

function NS.GetSimJSON(id)
    if id == "sim" then return recent[#recent] and recent[#recent].json end
    for _, entry in ipairs(recent) do if entry.request_id == id then return entry.json end end
end

local function refresh(view)
    local id = view.frame.rollID
    if not NS.Public(id) then view.button:Hide(); view.roll = nil; return end
    local roll = view.testRoll or (NS.Integer(id, 0) and rolls[id])
    view.roll = roll
    if not enabled or not roll or roll.terminal then view.button:Hide(); return end
    view.button:SetText(roll.failed and "Failed" or roll.request and (roll.request.test_only and "Test saved"
        or (roll.request.complete and "Requested" or "Incomplete")) or "Sim")
    view.button:SetEnabled(not roll.request and not roll.collecting and not roll.failed)
    view.button:Show()
end

local function refreshAll()
    for _, view in pairs(views) do refresh(view) end
end

local function capture(roll)
    local source = { roll_id = roll.id, id = roll.item and roll.item.id,
        link = roll.item and roll.item.link }
    local request, retry = NS.Collect(source, NS.NewIdentity())
    local function unsupported(reason)
        request.snapshot.complete = false
        request.snapshot.unsupported_features[#request.snapshot.unsupported_features + 1] = reason
    end
    if roll.test then unsupported("loot_ui_test_only") end
    if not roll.item then
        unsupported("sim_roll_item_unavailable")
        if roll.linkReason then unsupported(roll.linkReason) end
    end
    -- Retrying the character later would silently change the clicked snapshot.
    if retry then unsupported("sim_exact_capture_item_data_pending") end
    local combat, reason = NS.Call("InCombatLockdown")
    if not combat then unsupported(reason)
    elseif combat[1] ~= false and combat[1] ~= nil then unsupported("sim_capture_in_combat") end
    local meta = NS.ExportMeta(request)
    return { request_id = request.request_id, roll_id = roll.id,
        complete = request.snapshot.complete, json = NS.Encode(request),
        test_only = roll.test or request.client.product == "wow_retail",
        captured_at = meta.captured_at, candidate_link = meta.candidate_link,
        problems = meta.problems, problem_count = meta.problem_count }
end

local function click(view)
    local roll = view.roll
    local id = view.frame.rollID
    if not enabled or not NS.Public(id) or not roll or id ~= roll.id
        or (view.testRoll or rolls[id]) ~= roll or roll.terminal or roll.request or roll.collecting or roll.failed
        or not view.frame:IsShown() then return end
    roll.collecting = true
    -- A failure here (for example an export over the size limit) affects only
    -- this roll; it must not disable every Sim button through guarded().
    local ok, entry = pcall(capture, roll)
    roll.collecting = nil
    if not ok then
        roll.failed = true
        refreshAll()
        NS.Message("Sim capture failed for roll " .. tostring(roll.id) .. ": " .. tostring(entry):sub(1, 200))
        return
    end
    roll.request = entry
    if #recent == MAX_RECENT then
        table.remove(recent, 1)
        NS.Message("Sim history full; the oldest local diagnostic was discarded.")
    end
    recent[#recent + 1] = entry
    if type(NeedSimDB) ~= "table" then NeedSimDB = {} end
    NeedSimDB.sim_requests = {}
    for index, saved in ipairs(recent) do
        NeedSimDB.sim_requests[index] = { request_id = saved.request_id, roll_id = saved.roll_id,
            complete = saved.complete, test_only = saved.test_only and true or false, json = saved.json,
            captured_at = saved.captured_at, candidate_link = saved.candidate_link,
            problems = saved.problems, problem_count = saved.problem_count }
    end
    refreshAll()
    NS.Message(string.format("Sim roll %d: %s (%s). /needsim show sim reopens the copy window.",
        entry.roll_id, entry.request_id, entry.test_only and "UI test only"
            or (entry.complete and "complete" or "incomplete")))
    -- Last, in its own pcall: a window failure must neither discard the frozen
    -- request nor trip guarded() and disable every Sim button.
    if NS.OfferExport and not pcall(NS.OfferExport, entry) then
        NS.Message("Copy window unavailable; /needsim show " .. entry.request_id .. " to retry.")
    end
end

local function attach(frame)
    -- Frames contain parent cycles; check the frame itself without recursively
    -- walking its internals as if it were a returned character-data table.
    local checked = NS.Call("issecretvalue", frame)
    if not checked or checked[1] ~= false then error("Unreadable loot frame") end
    -- Retail keeps its loot buttons directly on the card; Forever nests them.
    if not frame or not (frame.LootButtonContainer or (frame.NeedButton and frame.PassButton)) then return end
    local view = views[frame]
    if not view then
        local combat = NS.Call("InCombatLockdown")
        if not combat or combat[1] then return end -- Retry after combat.
        local button = CreateFrame("Button", nil, frame, "UIPanelButtonTemplate")
        view = { frame = frame, button = button }
        views[frame] = view
        button:SetSize(76, 24)
        button:SetPoint("LEFT", frame, "RIGHT", 6, 0)
        button:RegisterForClicks("LeftButtonUp")
        button:SetScript("OnClick", guarded(function() click(view) end))
    end
    refresh(view)
end

-- An addon-owned preview never fabricates native loot events or replaces a
-- real roll card. Its disabled vote buttons cannot submit a game action.
local function showTestRoll(item)
    if not testFrame then
        testFrame = CreateFrame("Frame", "NeedSimTestRollFrame", UIParent)
        testFrame:Hide()
        testFrame:SetSize(310, 112)
        testFrame:SetPoint("CENTER", UIParent, "CENTER", -40, 0)
        testFrame:SetFrameStrata("DIALOG")
        local background = testFrame:CreateTexture(nil, "BACKGROUND")
        background:SetAllPoints()
        background:SetColorTexture(0.04, 0.05, 0.07, 0.98)
        local title = testFrame:CreateFontString(nil, "OVERLAY", "GameFontNormalLarge")
        title:SetPoint("TOPLEFT", 16, -14)
        title:SetText("NeedSim test roll")
        testFrame.itemText = testFrame:CreateFontString(nil, "OVERLAY", "GameFontHighlightSmall")
        testFrame.itemText:SetPoint("TOPLEFT", 16, -42)
        testFrame.itemText:SetWidth(278)
        testFrame.LootButtonContainer = CreateFrame("Frame", nil, testFrame)
        testFrame.LootButtonContainer:SetSize(234, 26)
        testFrame.LootButtonContainer:SetPoint("BOTTOMLEFT", 16, 12)
        for index, label in ipairs({ "Need", "Greed", "Pass" }) do
            local button = CreateFrame("Button", nil, testFrame.LootButtonContainer, "UIPanelButtonTemplate")
            button:SetSize(64, 24)
            button:SetPoint("LEFT", testFrame.LootButtonContainer, "LEFT", (index - 1) * 70, 0)
            button:SetText(label)
            button:SetEnabled(false)
        end
        local close = CreateFrame("Button", nil, testFrame, "UIPanelCloseButton")
        close:SetPoint("TOPRIGHT", -2, -2)
        close:SetScript("OnClick", function() testFrame:Hide() end)
        if type(UISpecialFrames) == "table" then UISpecialFrames[#UISpecialFrames + 1] = "NeedSimTestRollFrame" end
    end
    testFrame.rollID = 0
    testFrame.itemText:SetText(item.link)
    attach(testFrame)
    views[testFrame].testRoll = { id = 0, item = item, test = true }
    refresh(views[testFrame])
    testFrame:Show()
    NS.Message("Test roll ready. Click Sim to save a diagnostic and open its copy window (/needsim show sim reopens it); loot choices are disabled.")
end

NS.ShowTestRoll = guarded(function(text)
    text = (text or ""):match("^%s*(.-)%s*$")
    if text == "hide" then
        testJob = nil
        if testFrame then testFrame:Hide() end
        return true
    end
    if not enabled then NS.Message(bootError or "Sim buttons unavailable."); return false end
    local combat = NS.Call("InCombatLockdown")
    if not combat or combat[1] then NS.Message("Open the test roll outside combat."); return false end
    local source, reason = NS.CandidateSource(text)
    if not source then NS.Message(reason); return false end
    if source.slot then
        local links, linkReason = NS.Call("GetInventoryItemLink", "player", 5)
        source.link = links and links[1]
        if not source.link then
            NS.Message("Test chest link unavailable: " .. (linkReason or "no equipped chest link")
                .. ". Use /needsim testroll <item ID or full link> instead.")
            return false
        end
    end
    local job = { attempts = 0 }
    testJob = job
    if testFrame then testFrame:Hide() end
    local function attempt()
        if testJob ~= job or not enabled then return end
        local state = NS.Call("InCombatLockdown")
        if not state or state[1] then
            testJob = nil
            NS.Message("Test item loading stopped because combat state changed or became unavailable. Retry outside combat.")
            return
        end
        job.attempts = job.attempts + 1
        local link, lookupReason = source.link
        if not link then
            local info
            info, lookupReason = NS.Call("C_Item.GetItemInfo", source.id)
            link = info and info[2]
        end
        local item, itemReason = NS.ParseItem(link)
        if item and (not source.id or source.id == item.id) then
            testJob = nil
            showTestRoll(item)
            return
        end
        if source.id and job.attempts < NS.MAX_ATTEMPTS then
            if job.attempts == 1 then
                NS.Call("C_Item.RequestLoadItemDataByID", source.id)
                NS.Message("Loading test item " .. source.id .. "; waiting up to 2.5 seconds for its link.")
            end
            after(NS.RETRY_SECONDS, attempt)
            return
        end
        testJob = nil
        NS.Message("Test item link unavailable after " .. job.attempts .. " read(s): "
            .. (lookupReason or (item and "candidate_item_mismatch") or itemReason or "item_data_pending")
            .. ". Shift-click the item into /needsim testroll to supply its full link, or omit the argument for your equipped chest.")
    end
    attempt()
    return true
end)

local function installUI()
    local client = NS.Client()
    local combat = NS.Call("InCombatLockdown")
    if enabled and not testLauncher and client.product == "wow_retail" and combat and not combat[1] then
        testLauncher = CreateFrame("Button", "NeedSimTestButton", UIParent, "UIPanelButtonTemplate")
        testLauncher:SetSize(140, 28)
        testLauncher:SetPoint("CENTER", UIParent, "CENTER", 0, -180)
        testLauncher:SetText("NeedSim Test")
        testLauncher:RegisterForClicks("LeftButtonUp")
        testLauncher:SetScript("OnClick", function() NS.ShowTestRoll("") end)
        testLauncher:Show()
    end
    local hook = NS.Resolve("GroupLootFrame_SetupItemDisplay") and "GroupLootFrame_SetupItemDisplay"
        or (NS.Resolve("GroupLootFrame_OnShow") and "GroupLootFrame_OnShow")
    if not uiHook and hook then
        local ok = pcall(NS.Resolve("hooksecurefunc"), hook, guarded(attach))
        if not ok then error("Loot UI post-hook failed") end
        uiHook = hook
    end
    if uiHook then
        -- Precreate the standard buttons outside combat, and cover a UI that
        -- loaded before this addon. The post-hook handles reused/dynamic cards.
        for index = 1, 4 do
            local frame = _G["GroupLootFrame" .. index]
            if frame then attach(frame) end
        end
        for frame in pairs(views) do attach(frame) end
    end
end

local function cacheItem(roll)
    if roll.item or roll.terminal or roll.request then return end
    roll.reads = roll.reads + 1
    local links, reason = NS.Call("GetLootRollItemLink", roll.id)
    local item = links and NS.ParseItem(links[1])
    roll.linkReason = reason
    if item then
        roll.item = item
        NS.Call("C_Item.GetItemInfo", item.link)
        NS.Call("C_Item.RequestLoadItemDataByID", item.id)
    elseif roll.reads < NS.MAX_ATTEMPTS then
        after(NS.RETRY_SECONDS, function()
            if enabled and rolls[roll.id] == roll then cacheItem(roll) end
        end)
    end
end

local function start(id, milliseconds, handle)
    if not NS.Integer(id, 0) or not NS.Integer(milliseconds, 1, MAX_ROLL_SECONDS * 1000) then return end
    if handle ~= nil and not NS.Integer(handle, 0, 9007199254740991) then return end
    local previous = rolls[id]
    if previous then
        if not handle or not previous.handle or handle == previous.handle then return end
    elseif rollCount == MAX_ROLLS then
        NS.Message("Loot cache full; no Sim button is available for this roll.")
        return
    else rollCount = rollCount + 1 end
    local roll = { id = id, handle = handle, reads = 0 }
    rolls[id] = roll
    after(milliseconds / 1000, function()
        if rolls[id] ~= roll then return end
        rolls[id], rollCount = nil, rollCount - 1
        refreshAll()
    end)
    cacheItem(roll)
    installUI()
    refreshAll() -- START may arrive before or after the game's UI handler.
end

local function onEvent(_, event, id, milliseconds, handle)
    if not enabled then return end
    if not NS.Public(event, id, milliseconds, handle) then error("Unreadable loot event") end
    if event == "START_LOOT_ROLL" then start(id, milliseconds, handle)
    elseif event == "CANCEL_ALL_LOOT_ROLLS" then
        for _, roll in pairs(rolls) do roll.terminal = true end
        refreshAll()
    elseif event == "CANCEL_LOOT_ROLL" and NS.Integer(id, 0) then
        if rolls[id] then rolls[id].terminal = true end
        refreshAll()
    elseif event == "ADDON_LOADED" or event == "PLAYER_REGEN_ENABLED" then installUI() end
end

local function initialize()
    for _, name in ipairs({ "hooksecurefunc", "GetLootRollItemLink", "C_Timer.After", "issecretvalue" }) do
        if not NS.Resolve(name) then return "Sim buttons unavailable: api_missing:" .. name end
    end
    local frames, reason = NS.Call("CreateFrame", "Frame")
    if not frames or not frames[1] then return "Sim buttons unavailable: " .. (reason or "no frame") end
    local frame = frames[1]
    for _, event in ipairs({ "START_LOOT_ROLL", "CANCEL_LOOT_ROLL", "CANCEL_ALL_LOOT_ROLLS",
        "ADDON_LOADED", "PLAYER_REGEN_ENABLED" }) do
        local ok = pcall(frame.RegisterEvent, frame, event)
        if not ok then return "Sim buttons unavailable: event registration failed: " .. event end
    end
    frame:SetScript("OnEvent", guarded(onEvent))
    enabled = true
    installUI()
end

function NS.RollDiagnostics()
    NS.Message(bootError or (uiHook and ("Sim buttons installed via " .. uiHook .. "; live UI validation pending.")
        or "Sim buttons waiting for the default loot UI; replacement UIs require integration."))
    NS.Message("/needsim testroll opens a safe preview. Retail and preview captures are UI tests only.")
    if testLauncher and enabled then
        NS.Message("Click NeedSim Test below the screen center to open a fresh preview without a loot window.")
    end
    NS.Message(string.format("Loot cache %d/%d; retained Sim requests %d/%d.",
        rollCount, MAX_ROLLS, #recent, MAX_RECENT))
    for _, entry in ipairs(recent) do
        NS.Message(string.format("%s: roll %d, %s", entry.request_id, entry.roll_id,
            entry.complete and "complete" or "incomplete"))
    end
end

local ok, reason = pcall(initialize)
if ok then bootError = reason
else
    enabled, bootError = false, "Sim button initialization failed; manual export remains available."
    for _, view in pairs(views) do pcall(view.button.Hide, view.button) end
    if testLauncher then pcall(testLauncher.Hide, testLauncher) end
end
