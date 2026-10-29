local _, NS = ...

-- One serialized screenshot at a time, shared by the fixed diagnostic and the
-- multipart sender. The sender supplies a cooperatively prepared matrix.
local PAYLOAD = "NEEDSIM:TEST:1:HELLO-WOW"
local QUIET, PIXELS, ROWS_PER_UPDATE = 4, 8, 4
local DEFER_TIMEOUT, CAPTURE_TIMEOUT = 30, 10
local active, last, overlay, overlayReady, driver, matrix, bootError, restorePending
local textures, loading, worldReady, quarantined = {}, false, false, false
local nextRestore = 0

local function clock()
    local value = NS.Call("GetTimePreciseSec")
    if not value or type(value[1]) ~= "number" or value[1] ~= value[1]
        or value[1] < 0 or value[1] == math.huge then error("capture clock unavailable") end
    return value[1]
end

local function safe()
    if loading or not worldReady then return false, "loading" end
    local combat = NS.Call("InCombatLockdown")
    if not combat then return false, "combat state unavailable" end
    if combat[1] ~= false and combat[1] ~= nil then return false, "combat" end
    local loggedIn = NS.Call("IsLoggedIn")
    if not loggedIn or loggedIn[1] ~= true then return false, "not in world" end
    local ok, shown = pcall(UIParent.IsShown, UIParent)
    if not ok or not NS.Public(shown) or shown ~= true then return false, "UI hidden" end
    return true
end

local function getCVar(name)
    local values = NS.Call(NS.Resolve("C_CVar.GetCVar") and "C_CVar.GetCVar" or "GetCVar", name)
    if not values or not NS.Text(values[1], 64) then error("cannot read " .. name) end
    return values[1]
end

local function setCVar(name, value)
    local values = NS.Call(NS.Resolve("C_CVar.SetCVar") and "C_CVar.SetCVar" or "SetCVar", name, value)
    if not values or values[1] == false then error("cannot set " .. name) end
end

local function restore()
    if not restorePending then return true end
    local failed = {}
    for name, value in pairs(restorePending) do
        local ok = pcall(function()
            setCVar(name, value)
            assert(getCVar(name) == value)
        end)
        if not ok then failed[name] = value end
    end
    restorePending = next(failed) and failed or nil
    return not restorePending
end

local function hide()
    if overlay then overlay:Hide() end
end

local function finish(state, reason)
    local job = active
    active = nil -- Hide/restore may invoke callbacks; none can finish twice.
    if job then
        if job.issued and not job.acknowledged then
            -- Screenshot events carry no request ID. A late acknowledgement
            -- after a timeout/cancel must never complete a subsequent capture.
            quarantined = true
        end
        job.state, job.reason = state, reason
        last = job
    end
    pcall(hide)
    if not restore() then
        NS.Message("QR screenshot settings restoration pending; captures blocked until restoration succeeds.")
    end
    NS.Message("QR " .. state .. (reason and (": " .. reason) or "."))
    if job and job.callback then
        local ok = pcall(job.callback, state, reason)
        if not ok then NS.Message("QR completion callback failed; use /needsim diagnostics.") end
    end
end

local function guarded(callback)
    return function(...)
        local ok = pcall(callback, ...)
        if not ok then
            if active then finish("failed", "capture callback failed; use /needsim diagnostics")
            else
                bootError = "QR capture callback failed; use /needsim diagnostics and /reload."
                if driver then driver:SetScript("OnUpdate", nil) end
                NS.Message(bootError)
            end
        end
    end
end

local function geometry(job)
    local screen = NS.Call("GetPhysicalScreenSize")
    if not screen or not NS.Integer(screen[1], 1, 32768) or not NS.Integer(screen[2], 1, 32768) then
        error("physical screen dimensions unavailable")
    end
    local scale = overlay:GetEffectiveScale()
    if not NS.Public(scale) or type(scale) ~= "number" or scale ~= scale or scale <= 0 or scale > 100 then
        error("UI scale unavailable")
    end
    -- Blizzard PixelUtil: one physical pixel = (768 / height) / layoutScale.
    local unit = 768 / screen[2] / scale
    local edge = (#job.matrix + 2 * QUIET) * job.pixels
    if screen[1] < edge + 32 or screen[2] < edge + 32 then error("screen too small for QR") end
    return unit, edge, screen[1], screen[2], scale
end

local function beginRender(job)
    if not job.matrix and not matrix then
        local ok, result = NS.QREncode(PAYLOAD, 4) -- H error correction.
        if not ok or type(result) ~= "table" or #result ~= 29 then error("test QR encoding failed") end
        matrix = result
    end
    job.matrix = job.matrix or matrix
    if not overlayReady then
        overlay = overlay or CreateFrame("Frame", "NeedSimQRFrame", UIParent)
        overlay:Hide()
        overlay:SetFrameStrata("TOOLTIP")
        overlay:SetFrameLevel(10000)
        overlay:SetIgnoreParentAlpha(true)
        overlay:EnableMouse(false)
        local background = overlay:CreateTexture(nil, "BACKGROUND")
        background:SetAllPoints()
        background:SetColorTexture(1, 1, 1, 1)
        overlayReady = true
    end
    hide()
    job.unit, job.edge, job.width, job.height, job.scale = geometry(job)
    job.row, job.runs, job.state, job.reason = 1, 0, "rendering", nil
    job.renderDeadline = clock() + CAPTURE_TIMEOUT
    overlay:ClearAllPoints()
    overlay:SetSize(job.edge * job.unit, job.edge * job.unit)
    overlay:SetPoint("BOTTOMLEFT", UIParent, "BOTTOMLEFT",
        math.floor((job.width - job.edge) / 2) * job.unit,
        math.floor((job.height - job.edge) / 2) * job.unit)
end

local function renderRows(job)
    -- At most four rows of horizontal black runs per rendered game frame.
    -- White modules and the quiet zone come from the opaque background.
    local matrix = job.matrix
    local size, module = #matrix, job.pixels * job.unit
    for y = job.row, math.min(size, job.row + ROWS_PER_UPDATE - 1) do
        local x = 1
        while x <= size do
            if matrix[x][y] > 0 then
                local start = x
                repeat x = x + 1 until x > size or matrix[x][y] < 0
                job.runs = job.runs + 1
                local texture = textures[job.runs]
                if not texture then
                    texture = overlay:CreateTexture(nil, "ARTWORK")
                    texture:SetColorTexture(0, 0, 0, 1)
                    textures[job.runs] = texture
                end
                texture:ClearAllPoints()
                texture:SetPoint("TOPLEFT", overlay, "TOPLEFT", (QUIET + start - 1) * module,
                    -(QUIET + y - 1) * module)
                texture:SetSize((x - start) * module, module)
                texture:Show()
            else x = x + 1 end
        end
    end
    job.row = job.row + ROWS_PER_UPDATE
    if job.row > size then
        job.cleanup = job.runs + 1
        if job.cleanup <= #textures then job.state = "clearing"; return end
        job.state, job.shownAt, job.frames = "settling", clock(), 0
        overlay:Show()
    end
end

local function issue(job, now)
    -- Read both originals before touching either, and record each restoration
    -- before its setter (a throwing setter may still have changed the CVar).
    local format, quality = getCVar("screenshotFormat"), getCVar("screenshotQuality")
    restorePending = { screenshotFormat = format }
    setCVar("screenshotFormat", "jpeg")
    restorePending.screenshotQuality = quality
    setCVar("screenshotQuality", "10")
    if getCVar("screenshotFormat"):lower() ~= "jpeg" or getCVar("screenshotQuality") ~= "10" then
        error("screenshot settings readback failed")
    end
    -- Set state first in case a client or fixture acknowledges synchronously.
    job.state, job.issued, job.deadline = "waiting", true, now + CAPTURE_TIMEOUT
    local result = NS.Call("Screenshot")
    if not result or result[1] == false then
        -- A throwing native call has an unknown outcome; quarantine it too.
        if active == job then finish("interrupted", "Screenshot unavailable or rejected; /reload before retrying") end
    end
end

local function update(renderedFrame)
    if not active then
        if restorePending then
            local now = clock()
            if now >= nextRestore and safe() then nextRestore = now + 1; restore() end
        end
        return
    end
    local job, now = active, clock()
    job.expires = job.expires or (now + 60)
    if now >= job.expires then finish("timeout", "capture lifetime expired"); return end
    if job.state == "waiting" and now >= job.deadline then
        finish("timeout", "no screenshot acknowledgement; /reload before retrying")
        return
    end
    local ready, reason = safe()
    if not ready then
        if job.issued then finish("interrupted", reason .. " during capture; /reload before retrying"); return end
        if job.state ~= "deferred" then
            hide()
            job.state, job.deferDeadline, job.reason = "deferred", now + DEFER_TIMEOUT, reason
            NS.Message("QR capture deferred: " .. reason .. ".")
        end
        if now >= job.deferDeadline then finish("timeout", "deferred capture expired; run /needsim qrtest again") end
        return
    end
    if job.state == "waiting" then
        if not overlay:IsShown() then finish("interrupted", "QR hidden during capture; /reload before retrying") end
        return
    end
    -- The deferral limit applies even if the first subsequent update is safe.
    if job.state == "deferred" and now >= job.deferDeadline then
        finish("timeout", "deferred capture expired; run /needsim qrtest again")
        return
    end
    if job.state == "queued" or job.state == "deferred" then beginRender(job); return end
    if now >= job.renderDeadline then finish("timeout", "QR rendering expired"); return end
    local unit, _, width, height, scale = geometry(job)
    if unit ~= job.unit or width ~= job.width or height ~= job.height or scale ~= job.scale then
        beginRender(job); return -- Restart at a new resolution/scale before capture.
    end
    if job.state == "rendering" and renderedFrame then renderRows(job)
    elseif job.state == "clearing" and renderedFrame then
        for index = job.cleanup, math.min(#textures, job.cleanup + 127) do textures[index]:Hide() end
        job.cleanup = job.cleanup + 128
        if job.cleanup > #textures then
            job.state, job.shownAt, job.frames = "settling", now, 0
            overlay:Show()
        end
    elseif job.state == "settling" and renderedFrame then
        if not overlay:IsShown() then finish("canceled", "QR hidden before capture"); return end
        job.frames = job.frames + 1
        if job.frames >= 2 and now - job.shownAt >= 0.1 then issue(job, now) end
    end
end

local function event(_, name)
    if name == "SCREENSHOT_SUCCEEDED" or name == "SCREENSHOT_FAILED" then
        if active and active.state == "waiting" then
            active.acknowledged = true
            if clock() >= active.deadline then finish("timeout", "screenshot acknowledgement arrived after deadline"); return end
            local ready, reason = safe()
            if not ready or not overlay:IsShown() then
                finish("interrupted", reason or "QR hidden during capture")
            else finish(name == "SCREENSHOT_SUCCEEDED" and "complete" or "failed",
                name == "SCREENSHOT_SUCCEEDED" and "test screenshot acknowledged; decode the JPG to verify" or "client reported screenshot failure") end
        end
        return
    end
    if name == "LOADING_SCREEN_ENABLED" then loading = true
    elseif name == "LOADING_SCREEN_DISABLED" then loading = false
    elseif name == "PLAYER_LEAVING_WORLD" then worldReady = false
    elseif name == "PLAYER_ENTERING_WORLD" then worldReady = true
    elseif name == "PLAYER_LOGOUT" then
        if active then finish("canceled", "logout or reload") else restore() end
        return
    end
    update(false)
end

function NS.QRStatus()
    local job = active or last
    return { state = job and job.state or "idle", reason = job and job.reason,
        payload = job and job.payload or PAYLOAD, module_pixels = job and job.pixels or PIXELS, quiet_modules = QUIET,
        edge_pixels = job and job.edge, restore_pending = restorePending ~= nil,
        quarantined = quarantined, error = bootError }
end

function NS.QRDiagnostics()
    local status = NS.QRStatus()
    NS.Message("QR capture: " .. status.state .. (bootError and ("; " .. bootError) or "")
        .. (status.reason and ("; " .. status.reason) or ""))
    NS.Message(string.format("QR modules %dpx, quiet zone %d modules. Test payload: %s. Live JPG decoding pending.",
        status.module_pixels, QUIET, PAYLOAD))
    if restorePending then NS.Message("QR screenshot settings restoration pending; captures blocked.") end
    if quarantined then NS.Message("QR acknowledgement uncertain; /reload before another capture.") end
end

function NS.StartQRTest(argument)
    if argument == "cancel" then
        if active then finish("canceled", "user canceled") end
        return true
    end
    if argument ~= nil and argument ~= "" then NS.Message("/needsim qrtest [cancel]"); return false end
    if bootError then NS.Message(bootError); return false end
    if NS.TransferBusy and NS.TransferBusy() then NS.Message("A snapshot transfer is already pending."); return false end
    if active then NS.Message("A QR capture is already pending."); return false end
    if quarantined then NS.Message("QR acknowledgement uncertain; /reload before another capture."); return false end
    if restorePending and (not safe() or not restore()) then
        NS.Message("QR capture blocked while screenshot settings restoration is pending."); return false
    end
    active = { state = "queued", pixels = PIXELS, payload = PAYLOAD }
    NS.Message("QR test queued; one normal JPG screenshot will be captured.")
    guarded(update)()
    return active ~= nil
end

function NS.QRAvailable()
    return not active and not bootError and not quarantined and not restorePending
end

function NS.StartQRFrame(payload, prepared, callback)
    if not NS.QRAvailable() then return false end
    if not NS.Text(payload, 1024) or type(prepared) ~= "table" or #prepared < 21 or #prepared > 177
        or (#prepared - 17) % 4 ~= 0 or type(callback) ~= "function" then return false end
    active = { state = "queued", pixels = 4, payload = payload, matrix = prepared, callback = callback }
    guarded(update)()
    return active ~= nil
end

function NS.CancelQRFrame(callback)
    if active and active.callback == callback then finish("canceled", "snapshot transfer canceled") end
end

local function initialize()
    for _, name in ipairs({ "Screenshot", "GetPhysicalScreenSize", "GetTimePreciseSec", "IsLoggedIn", "InCombatLockdown" }) do
        if not NS.Resolve(name) then return "QR test unavailable: api_missing:" .. name end
    end
    if type(NS.QREncode) ~= "function" then return "QR test unavailable: encoder missing" end
    driver = CreateFrame("Frame") -- No parent: notices hidden UIParent and loading transitions.
    for _, name in ipairs({ "SCREENSHOT_SUCCEEDED", "SCREENSHOT_FAILED", "LOADING_SCREEN_ENABLED",
        "LOADING_SCREEN_DISABLED", "PLAYER_ENTERING_WORLD", "PLAYER_LEAVING_WORLD",
        "PLAYER_REGEN_DISABLED", "PLAYER_REGEN_ENABLED", "PLAYER_LOGOUT" }) do
        driver:RegisterEvent(name)
    end
    local loggedIn = NS.Call("IsLoggedIn")
    worldReady = loggedIn and loggedIn[1] == true
    driver:SetScript("OnEvent", guarded(event))
    driver:SetScript("OnUpdate", guarded(function() update(true) end))
end

local ok, reason = pcall(initialize)
if ok then bootError = reason
else bootError = "QR test initialization failed; manual exports remain available." end
