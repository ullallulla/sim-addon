local _, NS = ...
local active, last, driver, bootError
local MAX_RESUMES, WORK_SECONDS, MAX_PASSES = 8, 0.002, 3
local function now()
    local result = NS.Call("GetTimePreciseSec")
    assert(result and type(result[1]) == "number" and result[1] == result[1]
        and result[1] >= 0 and result[1] < math.huge, "transfer clock unavailable")
    return result[1]
end

local function finish(state, reason)
    local job = active
    active = nil
    if not job then return end
    job.state, job.reason, job.task, job.matrix = state, reason, nil, nil
    last = job
    NS.CancelQRFrame(job.callback)
    NS.Message("Snapshot " .. state .. ": " .. (reason or job.request_id))
end

function NS.TransferBusy() return active ~= nil end
function NS.TransferStatus()
    local job = active or last
    local capture = NS.QRStatus()
    return { state = active and capture.state == "deferred" and "deferred" or (job and job.state or "idle"),
        reason = job and job.reason or bootError, request_id = job and job.request_id,
        index = job and job.index or 0, count = job and job.count or 0,
        pass = job and job.pass or 0, digest = job and job.digest,
        resumes = job and job.resumes or 0, max_resumes = MAX_RESUMES }
end

local function prepareFrame(job)
    job.state = "encoding"
    job.task = coroutine.create(function()
        local payload = NS.TransferFrame(job, job.index)
        local ok, matrix = NS.QREncode(payload, 3, nil, coroutine.yield) -- Q correction.
        assert(ok and #matrix <= 177, "snapshot QR encoding failed")
        return { payload = payload, matrix = matrix }
    end)
end

local function update()
    if not active then return end
    local job, clock = active, now()
    if clock >= job.expires then finish("failed", "transfer expired; resend the frozen request or collect a new export"); return end
    if job.task then
        local deadline = clock + WORK_SECONDS
        job.resumes = 0
        for _ = 1, MAX_RESUMES do
            job.resumes = job.resumes + 1
            local ok, result = coroutine.resume(job.task)
            if not ok then finish("failed", "snapshot encoding failed; use /needsim diagnostics"); return end
            if coroutine.status(job.task) == "dead" then
                job.task = nil
                if job.state == "hashing" then
                    job.digest, job.count = result.digest, result.count
                    job.nextAt, job.state = clock, "cooldown"
                else
                    job.payload, job.matrix, job.state = result.payload, result.matrix, "ready"
                end
                break
            end
            if now() >= deadline then break end
        end
        return
    end
    if job.state == "cooldown" and clock >= job.nextAt then prepareFrame(job); return end
    if job.state == "ready" then
        if not NS.StartQRFrame(job.payload, job.matrix, job.callback) then
            finish("failed", "QR capture unavailable; inspect diagnostics before resending")
            return
        end
        job.state = "capturing"
    end
end

local function beginPass(job)
    if active then NS.Message("A snapshot transfer is already pending."); return false end
    if bootError or not NS.QRAvailable() then NS.Message(bootError or "QR capture unavailable; inspect diagnostics."); return false end
    if job.pass >= MAX_PASSES then NS.Message("Snapshot resend limit reached. Collect a new export."); return false end
    job.pass, job.index, job.attempt, job.reason = job.pass + 1, 1, 1, nil
    job.expires, job.nextAt, job.state = now() + 900, now(), "cooldown"
    job.task, job.matrix, job.payload = nil, nil, nil
    if not job.digest then
        job.state = "hashing"
        local identity = { session_id = job.session_id, request_id = job.request_id }
        job.task = coroutine.create(function() return NS.MakeTransfer(job.json, identity, coroutine.yield) end)
    end
    job.callback = function(state, reason)
        if active ~= job then return end
        job.matrix = nil
        if state == "complete" then
            if job.index == job.count then
                finish("captured", string.format("%s, %d frames captured. Check the dashboard; /needsim transfer resend if missing.", job.request_id, job.count))
                return
            end
            job.index, job.attempt = job.index + 1, 1
        elseif state == "failed" and not NS.QRStatus().quarantined and job.attempt < 2 then
            job.attempt = job.attempt + 1 -- Only an acknowledged native failure can be retried safely.
        else finish(state == "canceled" and "canceled" or "failed", reason); return end
        job.nextAt, job.state = now() + 2, "cooldown"
    end
    active, last = job, job
    NS.Message(string.format("Snapshot %s, pass %d/%d. Gear is frozen; capture may defer during combat/loading.", job.request_id, job.pass, MAX_PASSES))
    return true
end

-- Explicit frozen input for the manual command and future Sim wiring. This does
-- not collect gear, alter IDs, cast loot votes, or submit simulations.
function NS.BeginTransfer(json, identity)
    if active then NS.Message("A snapshot transfer is already pending."); return false end
    if type(json) ~= "string" or #json == 0 or #json > NS.MAX_TRANSFER_BYTES
        or type(identity) ~= "table" or not NS.Identifier(identity.session_id) or not NS.Identifier(identity.request_id) then
        NS.Message("Snapshot requires valid IDs and at most 96 KiB of frozen JSON."); return false
    end
    if last and last.session_id == identity.session_id and last.request_id == identity.request_id then
        if last.json ~= json then NS.Message("Snapshot identity already belongs to different JSON. Collect a new export."); return false end
        return beginPass(last)
    end
    local job = { json = json, session_id = identity.session_id, request_id = identity.request_id, pass = 0 }
    if not beginPass(job) then return false end
    return true
end

function NS.StartTransfer(argument)
    if argument == "cancel" then finish("canceled", "user canceled"); return true end
    if argument == "resend" then
        if not last then NS.Message("No retained snapshot transfer."); return false end
        return beginPass(last)
    end
    if argument ~= nil and argument ~= "" then NS.Message("/needsim transfer [resend or cancel]"); return false end
    local export = NS.lastExport
    if not export then NS.Message("Use /needsim export [item] first; transfer sends that exact saved snapshot."); return false end
    return NS.BeginTransfer(export.json, export.request)
end

function NS.TransferDiagnostics()
    local status = NS.TransferStatus()
    NS.Message(string.format("Snapshot transfer %s; frame %d/%d; pass %d/%d%s", status.state,
        status.index, status.count, status.pass, MAX_PASSES, status.reason and ("; " .. status.reason) or ""))
end

local ok = pcall(function()
    for _, name in ipairs({ "coroutine.create", "coroutine.resume", "coroutine.status", "coroutine.running", "coroutine.yield" }) do
        if not NS.Resolve(name) then bootError = "Snapshot transfer unavailable: api_missing:" .. name; return end
    end
    driver = CreateFrame("Frame")
    driver:RegisterEvent("PLAYER_LOGOUT")
    driver:SetScript("OnEvent", function() finish("canceled", "logout or reload") end)
    driver:SetScript("OnUpdate", function()
        local updated = pcall(update)
        if not updated then finish("failed", "transfer callback failed; use /needsim diagnostics") end
    end)
end)
if not ok then bootError = "Snapshot transfer initialization failed; use /reload." end
