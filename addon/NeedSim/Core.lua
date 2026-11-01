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

function NS.ShowExport(json)
    json = json or (NS.lastExport and NS.lastExport.json)
        or (type(NeedSimDB) == "table" and NeedSimDB.last_export_json)
    if type(json) ~= "string" then message("No saved export. Use /needsim export first."); return end
    if not window then
        window = CreateFrame("Frame", "NeedSimExportFrame", UIParent)
        window:SetSize(680, 420)
        window:SetPoint("CENTER")
        window:SetFrameStrata("DIALOG")
        window:EnableMouse(true)
        local background = window:CreateTexture(nil, "BACKGROUND")
        background:SetAllPoints()
        background:SetColorTexture(0.04, 0.05, 0.07, 0.98)
        local title = window:CreateFontString(nil, "OVERLAY", "GameFontNormalLarge")
        title:SetPoint("TOPLEFT", 16, -16)
        title:SetText("NeedSim request export")
        local hint = window:CreateFontString(nil, "OVERLAY", "GameFontHighlightSmall")
        hint:SetPoint("TOPLEFT", 16, -44)
        hint:SetText("Ctrl+C to copy JSON. Incomplete fields are listed in snapshot.missing_fields.")
        local close = CreateFrame("Button", nil, window, "UIPanelCloseButton")
        close:SetPoint("TOPRIGHT", -2, -2)
        local scroll = CreateFrame("ScrollFrame", nil, window, "UIPanelScrollFrameTemplate")
        scroll:SetPoint("TOPLEFT", 16, -70)
        scroll:SetPoint("BOTTOMRIGHT", -36, 16)
        local edit = CreateFrame("EditBox", nil, scroll)
        edit:SetMultiLine(true)
        edit:SetAutoFocus(false)
        edit:SetFontObject(ChatFontNormal)
        edit:SetWidth(620)
        edit:SetHeight(300)
        edit:SetMaxLetters(0)
        edit:SetScript("OnEscapePressed", function() window:Hide() end)
        scroll:SetScrollChild(edit)
        window.edit = edit
        if type(UISpecialFrames) == "table" then UISpecialFrames[#UISpecialFrames + 1] = "NeedSimExportFrame" end
    end
    window:Show()
    window.edit:SetText(json)
    window.edit:SetFocus()
    window.edit:HighlightText()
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

function NS.StartExport(text)
    if active then message("An export is already collecting item data."); return false end
    local combat, reason = NS.Call("InCombatLockdown")
    if not combat or combat[1] then
        message("Export requires an accessible out-of-combat state: " .. (reason or "in_combat"))
        return false
    end
    local source, errorMessage = NS.CandidateSource(text)
    if not source then message(errorMessage); return false end
    local job = { identity = newIdentity(), attempts = 0 }
    active = job
    message("Collecting current gear; uncached items get at most six reads over 2.5 seconds.")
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
    message("Warrior inputs use numeric traits and skills; unknown API shapes stay incomplete. Live verification pending.")
    if NS.RollDiagnostics then NS.RollDiagnostics() end
    if NS.QRDiagnostics then NS.QRDiagnostics() end
    if NS.TransferDiagnostics then NS.TransferDiagnostics() end
    if NS.bootError then message(NS.bootError) end
end

SlashCmdList = SlashCmdList or {}
SLASH_NEEDSIM1 = "/needsim"
SlashCmdList.NEEDSIM = function(text)
    local command, argument = (text or ""):match("^%s*(%S*)%s*(.-)%s*$")
    command = command:lower()
    if command == "export" then NS.StartExport(argument)
    elseif command == "diagnostics" then NS.Diagnostics()
    elseif command == "qrtest" then
        if not NS.StartQRTest or not pcall(NS.StartQRTest, argument) then
            message("QR test unavailable; use /needsim diagnostics.")
        end
    elseif command == "transfer" then
        if not NS.StartTransfer or not pcall(NS.StartTransfer, argument) then
            message("Snapshot transfer unavailable; use /needsim diagnostics.")
        end
    elseif command == "testroll" then
        if not NS.ShowTestRoll or not pcall(NS.ShowTestRoll, argument) then
            message("Test roll unavailable; use /needsim diagnostics.")
        end
    elseif command == "show" then
        local json
        if argument ~= "" then
            json = NS.GetSimJSON and NS.GetSimJSON(argument)
            if not json then message("No retained Sim request matches " .. argument); return end
        end
        if not pcall(NS.ShowExport, json) then message("Copy window unavailable; inspect NeedSimDB.") end
    else message("/needsim export [item ID or link], /needsim transfer [resend or cancel], /needsim testroll [item ID or link or hide], /needsim qrtest [cancel], /needsim show [sim or request ID], /needsim diagnostics") end
end

local frames, reason = NS.Call("CreateFrame", "Frame")
if frames and frames[1] then
    local frame = frames[1]
    local registered = pcall(frame.RegisterEvent, frame, "ADDON_LOADED")
    if not registered then NS.bootError = "ADDON_LOADED registration failed; slash commands remain available." end
    frame:SetScript("OnEvent", function(_, _, name)
        if name == addonName then
            if NS.RestoreSimRequests then pcall(NS.RestoreSimRequests) end
            message("Exporter ready. Use the Sim loot button, /needsim diagnostics, or /needsim show sim")
            if NS.RollDiagnostics then NS.RollDiagnostics() end
        end
    end)
else NS.bootError = reason end
