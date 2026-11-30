local addonName, NS = ...
local sessionID, sequence, active, window

local function message(text)
    if DEFAULT_CHAT_FRAME and type(DEFAULT_CHAT_FRAME.AddMessage) == "function" then
        DEFAULT_CHAT_FRAME:AddMessage("NeedSim: " .. text)
    elseif type(print) == "function" then print("NeedSim: " .. text) end
end
NS.Message = message

local function newIdentity()
    if not sessionID then
        local clock = NS.Call("GetServerTime")
        local uptime = NS.Call("GetTimePreciseSec")
        local seconds = clock and NS.Integer(clock[1], 1, 9007199254740991) and clock[1] or 0
        local ticks = uptime and type(uptime[1]) == "number" and uptime[1] >= 0
            and uptime[1] < 9007199254 and math.floor(uptime[1] * 1000000) or 0
        sessionID = string.format("ns-%.0f-%.0f-%08x-%08x", seconds, ticks,
            math.random(0, 2147483646), math.random(0, 2147483646))
        sequence = 0
    end
    sequence = sequence + 1
    return { session_id = sessionID, request_id = sessionID .. "-" .. sequence }
end
NS.NewIdentity = newIdentity

-- Display metadata for an export. problems lists the first few missing or
-- unsupported items so an incomplete snapshot explains itself in the window.
local MAX_PROBLEMS = 6
function NS.ExportMeta(request)
    local problems, count = {}, 0
    for _, list in ipairs({ request.snapshot.missing_fields, request.snapshot.unsupported_features }) do
        for _, name in ipairs(list) do
            count = count + 1
            if #problems < MAX_PROBLEMS then problems[#problems + 1] = name end
        end
    end
    local item = request.candidate and request.candidate.item
    local bagCount = request.character and type(request.character.bag_items) == "table" and #request.character.bag_items or nil
    return { request_id = request.request_id, complete = request.snapshot.complete,
        captured_at = request.captured_at, candidate_link = item and item.link,
        trigger_type = request.trigger and request.trigger.type, bag_count = bagCount,
        problems = problems, problem_count = count, test_only = request.client.product == "wow_retail" }
end

local function itemName(link)
    if type(link) ~= "string" then return "unknown item" end
    return link:match("%[(.-)%]") or link
end

-- Build into a local frame, hidden at once, and publish it only when complete:
-- a missing template must not leave a click-blocking half-built rectangle that
-- every later open would reuse.
local function buildWindow(frame)
    frame:SetSize(680, 480)
    frame:SetPoint("CENTER")
    frame:SetFrameStrata("DIALOG")
    frame:EnableMouse(true)
    local background = frame:CreateTexture(nil, "BACKGROUND")
    background:SetAllPoints()
    background:SetColorTexture(0.04, 0.05, 0.07, 0.98)
    local function line(font, y)
        local text = frame:CreateFontString(nil, "OVERLAY", font)
        text:SetPoint("TOPLEFT", 16, y)
        text:SetWidth(620)
        text:SetJustifyH("LEFT")
        return text
    end
    frame.title = line("GameFontNormalLarge", -16)
    frame.title:SetText("NeedSim request export")
    frame.candidate = line("GameFontHighlight", -42)
    frame.identity = line("GameFontHighlightSmall", -62)
    frame.status = line("GameFontHighlightSmall", -80)
    frame.notice = line("GameFontNormalSmall", -112)
    frame.hint = line("GameFontHighlightSmall", -130)
    frame.hint:SetText("Press Ctrl+C to copy, then paste into the local NeedSim dashboard.")
    local close = CreateFrame("Button", nil, frame, "UIPanelCloseButton")
    close:SetPoint("TOPRIGHT", -2, -2)
    local selectAll = CreateFrame("Button", nil, frame, "UIPanelButtonTemplate")
    selectAll:SetSize(90, 22)
    selectAll:SetPoint("TOPRIGHT", -36, -14)
    selectAll:SetText("Select all")
    local scroll = CreateFrame("ScrollFrame", nil, frame, "UIPanelScrollFrameTemplate")
    scroll:SetPoint("TOPLEFT", 16, -156)
    scroll:SetPoint("BOTTOMRIGHT", -36, 16)
    local edit = CreateFrame("EditBox", nil, scroll)
    edit:SetMultiLine(true)
    edit:SetAutoFocus(false)
    edit:SetFontObject(ChatFontNormal)
    edit:SetWidth(620)
    edit:SetHeight(300)
    edit:SetMaxLetters(0)
    -- Closing must not leave keyboard focus captured by a hidden edit box.
    edit:SetScript("OnEscapePressed", function(self) self:ClearFocus(); frame:Hide() end)
    -- The export is read-only in effect: a stray keypress must not alter the
    -- bytes about to be copied. Programmatic SetText passes userInput false.
    edit:SetScript("OnTextChanged", function(self, userInput)
        if userInput and frame.json then self:SetText(frame.json); self:HighlightText() end
    end)
    edit:SetScript("OnEditFocusGained", function(self) self:HighlightText() end)
    selectAll:SetScript("OnClick", function() edit:SetFocus(); edit:HighlightText() end)
    frame:SetScript("OnHide", function() edit:ClearFocus() end)
    scroll:SetScrollChild(edit)
    frame.edit = edit
end

local function ensureWindow()
    if window then return window end
    local frame = CreateFrame("Frame", "NeedSimExportFrame", UIParent)
    frame:Hide()
    local ok, failure = pcall(buildWindow, frame)
    if not ok then frame:Hide(); error(failure, 0) end
    window = frame
    if type(UISpecialFrames) == "table" then UISpecialFrames[#UISpecialFrames + 1] = "NeedSimExportFrame" end
    return window
end

local function fillHeader(meta)
    if not meta then
        window.candidate:SetText("Candidate: not recorded for this export")
        window.identity:SetText("")
        window.status:SetText("")
        return
    end
    if meta.trigger_type == "bags" then
        local count = tonumber(meta.bag_count) or 0
        window.candidate:SetText(string.format("Gear Optimizer bag export: %d equippable %s",
            count, count == 1 and "item" or "items") .. (meta.test_only and "  (UI test only)" or ""))
    else
        window.candidate:SetText("Candidate: " .. itemName(meta.candidate_link)
            .. (meta.test_only and "  (UI test only)" or ""))
    end
    window.identity:SetText("Request " .. tostring(meta.request_id) .. "  |  captured "
        .. (meta.captured_at or "time unavailable"))
    if meta.test_only then
        window.status:SetText("UI test only: the service will not simulate this export.")
    elseif meta.complete then
        window.status:SetText("Snapshot complete.")
    else
        local names = type(meta.problems) == "table" and table.concat(meta.problems, ", ") or ""
        local extra = (tonumber(meta.problem_count) or 0) - (type(meta.problems) == "table" and #meta.problems or 0)
        window.status:SetText("Incomplete: the dashboard will reject this export. "
            .. (names ~= "" and ("Problems: " .. names .. (extra > 0 and (" (+" .. extra .. " more)") or "") .. ".") or ""))
    end
end

-- Explicit display (manual export, /needsim show): replaces any shown text.
function NS.ShowExport(json, meta)
    local last = NS.lastExport
    json = json or (last and last.json) or (type(NeedSimDB) == "table" and NeedSimDB.last_export_json)
    if type(json) ~= "string" then message("No saved export. Use /needsim export first."); return end
    if meta == nil and last and json == last.json then meta = NS.ExportMeta(last.request) end
    ensureWindow()
    window.json, window.requestID = json, meta and meta.request_id
    fillHeader(meta)
    window.notice:SetText("")
    window:Show()
    window.edit:SetText(json)
    window.edit:SetFocus()
    window.edit:HighlightText()
    return true
end

-- Automatic display after a Sim click. The player may be mid-copy, so a
-- different request never replaces the text that is already showing.
local pending = {}
local function openOffered(entry)
    if window and window:IsShown() and window.requestID ~= entry.request_id then
        local text = "Newer request " .. entry.request_id .. " is ready: /needsim show " .. entry.request_id
        window.notice:SetText(text)
        message(text)
        return false
    end
    return NS.ShowExport(entry.json, entry)
end

function NS.OfferExport(entry)
    local combat = NS.Call("InCombatLockdown")
    if not combat then
        message("Cannot tell whether you are in combat, so the copy window will not open automatically. "
            .. entry.request_id .. " is frozen; use /needsim show " .. entry.request_id .. ".")
        return false
    end
    if combat[1] ~= false then
        if #pending < 32 then pending[#pending + 1] = entry end
        message("Copy window delayed until combat ends. " .. entry.request_id
            .. " stays frozen; /needsim show " .. entry.request_id .. " opens it.")
        return false
    end
    return openOffered(entry)
end

function NS.OpenPendingExports()
    local combat = NS.Call("InCombatLockdown")
    if #pending == 0 or not combat or combat[1] ~= false then return end
    local queue = pending
    pending = {}
    for _, entry in ipairs(queue) do pcall(openOffered, entry) end
end

local function finish(request, attempts)
    local ok, json = pcall(NS.Encode, request)
    if not ok then message("Export encoding failed; no new export was saved."); return end
    NS.lastExport = { request = request, json = json, attempts = attempts }
    if type(NeedSimDB) ~= "table" then NeedSimDB = {} end
    NeedSimDB.last_export_json = json
    NeedSimDB.last_request_id = request.request_id
    message(string.format("%s: %s, %d bytes, %d/%d attempts.", request.request_id,
        request.snapshot.complete and "complete" or "incomplete", #json, attempts, NS.MAX_ATTEMPTS))
    message("Manual test (sim, roll_id 0); no loot roll or simulation was started.")
    if #request.snapshot.missing_fields > 0 then
        message("Missing: " .. table.concat(request.snapshot.missing_fields, ", "))
    end
    if #request.snapshot.unsupported_features > 0 then
        message("Unsupported: " .. table.concat(request.snapshot.unsupported_features, ", "))
    end
    local shown = pcall(NS.ShowExport)
    if not shown then message("Copy window unavailable. JSON remains in NeedSimDB.last_export_json.") end
end

local function startCollection(source, label)
    if active then message("An export is already collecting item data."); return false end
    local combat, reason = NS.Call("InCombatLockdown")
    if not combat or combat[1] then
        message("Export requires an accessible out-of-combat state: " .. (reason or "in_combat"))
        return false
    end
    local job = { identity = newIdentity(), attempts = 0 }
    active = job
    message(label)
    local function attempt()
        if active ~= job then return end
        local state = NS.Call("InCombatLockdown")
        if not state or state[1] then
            active = nil
            message("Export stopped because combat state changed or became unavailable. Retry out of combat.")
            return
        end
        job.attempts = job.attempts + 1
        -- Resample the entire character on every retry. Never mix an earlier
        -- item link with later gear; captured_at describes the final read.
        local ok, request, retry = pcall(NS.Collect, source, job.identity)
        if not ok then active = nil; message("Collection failed; use /needsim diagnostics and retry."); return end
        if retry and job.attempts < NS.MAX_ATTEMPTS then
            local timer = NS.Call("C_Timer.After", NS.RETRY_SECONDS, attempt)
            if timer then return end
            request.snapshot.unsupported_features[#request.snapshot.unsupported_features + 1] = "item_retry_timer_unavailable"
            request.snapshot.complete = false
        end
        active = nil
        finish(request, job.attempts)
    end
    attempt()
    return true
end

function NS.StartExport(text)
    local source, errorMessage = NS.CandidateSource(text)
    if not source then message(errorMessage); return false end
    return startCollection(source, "Collecting current gear; uncached items get at most six reads over 2.5 seconds.")
end

function NS.StartBagExport()
    return startCollection({ include_bags = true }, "Collecting equipped gear and bag items; uncached items get at most six reads over 2.5 seconds.")
end

function NS.Diagnostics()
    local client, supported = NS.Client()
    message(string.format("Addon %s; client %s build %s interface %s; family %s; live verification pending.",
        NS.VERSION, client.version or "unknown", tostring(client.build or "unknown"),
        tostring(client.interface or "unknown"), supported and "recognized" or "unsupported"))
    if client.product == "wow_retail" then message("Retail UI testing enabled; Retail simulations are unsupported.") end
    for _, name in ipairs(NS.API_NAMES) do
        message(name .. ": " .. (NS.Resolve(name) and "present" or "MISSING"))
    end
    message(active and ("Collecting: attempt " .. active.attempts .. "/" .. NS.MAX_ATTEMPTS) or "Collector idle.")
    if NS.lastExport then
        local last = NS.lastExport.request
        message("Last export: " .. last.request_id .. ", captured " .. (last.captured_at or "unknown"))
        message("Missing: " .. table.concat(last.snapshot.missing_fields, ", "))
        for slot, entry in pairs(last.character.equipment) do
            if entry.status == "unavailable" then message(slot .. ": " .. entry.reason) end
        end
    end
    message("Talents, professions and weapon skills use numeric traits and skills; unknown API shapes stay incomplete. Live verification pending.")
    if NS.RollDiagnostics then NS.RollDiagnostics() end
    if NS.bootError then message(NS.bootError) end
end

SlashCmdList = SlashCmdList or {}
SLASH_NEEDSIM1 = "/needsim"
SlashCmdList.NEEDSIM = function(text)
    local command, argument = (text or ""):match("^%s*(%S*)%s*(.-)%s*$")
    command = command:lower()
    if command == "export" then NS.StartExport(argument)
    elseif command == "bags" then NS.StartBagExport()
    elseif command == "diagnostics" then NS.Diagnostics()
    elseif command == "testroll" then
        if not NS.ShowTestRoll or not pcall(NS.ShowTestRoll, argument) then
            message("Test roll unavailable; use /needsim diagnostics.")
        end
    elseif command == "show" then
        local json, meta
        if argument ~= "" then
            meta = NS.GetSimEntry and NS.GetSimEntry(argument)
            if not meta then message("No retained Sim request matches " .. argument); return end
            json = meta.json
        end
        if not pcall(NS.ShowExport, json, meta) then message("Copy window unavailable; inspect NeedSimDB.") end
    else message("/needsim export [item ID or link], /needsim bags, /needsim testroll [item ID or link or hide], /needsim show [sim or request ID], /needsim diagnostics") end
end

local frames, reason = NS.Call("CreateFrame", "Frame")
if frames and frames[1] then
    local frame = frames[1]
    pcall(frame.RegisterEvent, frame, "PLAYER_REGEN_ENABLED")
    local registered = pcall(frame.RegisterEvent, frame, "ADDON_LOADED")
    if not registered then NS.bootError = "ADDON_LOADED registration failed; slash commands remain available." end
    frame:SetScript("OnEvent", function(_, event, name)
        if event == "PLAYER_REGEN_ENABLED" then pcall(NS.OpenPendingExports); return end
        if name == addonName then
            if NS.RestoreSimRequests then pcall(NS.RestoreSimRequests) end
            message("Exporter ready. Use the Sim loot button, /needsim diagnostics, or /needsim show sim")
            if NS.RollDiagnostics then NS.RollDiagnostics() end
        end
    end)
else NS.bootError = reason end
