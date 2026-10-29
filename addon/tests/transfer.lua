local setup, test, equal = ...
local function cheapEncoder(ns)
    local ok, matrix = ns.QREncode("NEEDSIM:TEST:1:HELLO-WOW", 4); assert(ok)
    ns.QREncode = function(_, _, _, work)
        if work then work() end
        return true, matrix
    end
end
local function finish(ns, state, event)
    for _ = 1, 6000 do
        state:update(0.1)
        if ns.QRStatus().state == "waiting" then state:emit(event or "SCREENSHOT_SUCCEEDED") end
        if not ns.TransferBusy() then return end
    end
    error("Unbounded snapshot transfer")
end
local function waiting(ns, state)
    for _ = 1, 3000 do
        state:update(0.1)
        if ns.QRStatus().state == "waiting" then return end
        assert(ns.TransferBusy(), "Transfer ended before capture")
    end
    error("Transfer never captured")
end

test("transport SHA-256 and unpadded base64url known vectors", function()
    local ns = setup()
    equal(ns.SHA256(""), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
    equal(ns.SHA256("abc"), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
    equal(ns.SHA256(string.rep("a", 55)), "9f4390f8d30c2dd92ec9f095b65e2b9ae9b0a925a5258e241c9f1e910f734318")
    equal(ns.SHA256(string.rep("a", 56)), "b35439a4ac6f0948b6d6f9e3c6af0f5f590ce20f1bde7090ef7970686ec6738a")
    equal(ns.SHA256(string.rep("a", 64)), "ffe054fe7ae0cb6dc65c3af9b61d5209f439851db43d0ba5997337df154668eb")
    for input, output in pairs({[""]="", f="Zg", fo="Zm8", foo="Zm9v", foob="Zm9vYg", fooba="Zm9vYmE", foobar="Zm9vYmFy", ["\251\255"]="-_8"}) do
        equal(ns.Base64URL(input), output)
    end
end)

test("transport envelope uses bytes and frozen IDs with exact chunk sizes", function()
    local ns = setup()
    local work = 0
    local json = string.rep("É\0", 300)
    local transfer = ns.MakeTransfer(json, { session_id = "session:one", request_id = "request:one" }, function() work = work + 1 end)
    equal(transfer.count, 3); equal(transfer.json, json)
    assert(work > 10)
    for index = 1, transfer.count do
        local payload = ns.TransferFrame(transfer, index)
        assert(#payload <= 1024)
        assert(payload:find("NEEDSIM:FRAME:1:c2Vzc2lvbjpvbmU:cmVxdWVzdDpvbmU:", 1, true) == 1)
        assert(payload:find(":" .. index .. ":3:900:" .. transfer.digest .. ":", 1, true))
    end
    assert(not pcall(ns.TransferFrame, transfer, 0))
    assert(not pcall(ns.MakeTransfer, string.rep("x", ns.MAX_TRANSFER_BYTES+1), {session_id="s",request_id="r"}))
end)

test("cooperative QR encoder yields and preserves every matrix cell", function()
    local ns = setup()
    local payload = "NEEDSIM:FRAME:1:" .. string.rep("abcdefgh", 60)
    local ok, expected = ns.QREncode(payload, 3); assert(ok)
    local task = coroutine.create(function() return ns.QREncode(payload, 3, nil, coroutine.yield) end)
    local count, result = 0
    while coroutine.status(task) ~= "dead" do
        count = count + 1; assert(count < 10000)
        local resumed, success, value = coroutine.resume(task); assert(resumed)
        if coroutine.status(task) == "dead" then assert(success); result = value end
    end
    assert(count > 100)
    equal(#result, #expected)
    for x = 1, #result do for y = 1, #result do equal(result[x][y], expected[x][y]) end end
end)

test("snapshot command freezes actual export and serializes captures without loot actions", function()
    local ns, state = setup(); cheapEncoder(ns)
    ns.StartExport("14624")
    local original, identity = ns.lastExport.json, ns.lastExport.request
    local transfer = ns.MakeTransfer(original, identity)
    local payloads = {}
    local native = Screenshot
    Screenshot = function() native(); payloads[#payloads+1] = ns.QRStatus().payload end
    SlashCmdList.NEEDSIM("transfer"); assert(ns.TransferBusy())
    assert(not ns.StartQRTest()); assert(not ns.StartTransfer())
    state.inventory[5] = nil; ns.lastExport = nil
    finish(ns, state)
    equal(ns.TransferStatus().state, "captured"); equal(#payloads, transfer.count)
    for index, payload in ipairs(payloads) do equal(payload, ns.TransferFrame(transfer, index)) end
    equal(#state.actions, 0); equal(#ns.GetSimRequests(), 0)
    equal(state.cvars.screenshotFormat, "tga"); equal(state.cvars.screenshotQuality, "3")
end)

test("snapshot task resumes remain bounded per game update", function()
    local ns, state = setup(); cheapEncoder(ns)
    local encoder = ns.QREncode
    ns.QREncode = function(payload, level, mode, work)
        for _ = 1, 90 do work() end
        return encoder(payload, level, mode)
    end
    assert(ns.BeginTransfer("{}", { session_id="s",request_id="bounded" }))
    for _ = 1, 15 do
        state:update(0.1)
        assert(ns.TransferStatus().resumes <= ns.TransferStatus().max_resumes)
    end
    assert(ns.TransferBusy()); equal(#state.screenshots, 0)
    finish(ns, state); equal(ns.TransferStatus().state, "captured")
end)

test("snapshot defers capture during combat without resampling", function()
    local ns, state = setup(); cheapEncoder(ns)
    assert(ns.BeginTransfer("{}", { session_id="s",request_id="deferred" }))
    state.combat = true
    for _ = 1, 10 do state:update(0.1) end
    equal(ns.TransferStatus().state, "deferred"); equal(#state.screenshots, 0); equal(#state.cvarWrites, 0)
    state.combat = false; state:emit("PLAYER_REGEN_ENABLED")
    finish(ns, state); equal(ns.TransferStatus().state, "captured")
end)

test("snapshot retransmits the same identity with bounded passes", function()
    local ns, state = setup(); cheapEncoder(ns)
    local identity = { session_id="s",request_id="resend" }
    assert(ns.BeginTransfer("{}", identity)); finish(ns, state)
    local digest = ns.TransferStatus().digest
    for pass = 2, 3 do
        assert(ns.StartTransfer("resend")); finish(ns, state)
        equal(ns.TransferStatus().pass, pass); equal(ns.TransferStatus().digest, digest)
    end
    assert(not ns.StartTransfer("resend")); assert(not ns.BeginTransfer("{}", identity))
    assert(not ns.BeginTransfer("changed", identity)); equal(#state.screenshots, 3)
end)

test("snapshot only retries acknowledged screenshot failures", function()
    local ns, state = setup(); cheapEncoder(ns)
    assert(ns.BeginTransfer("{}", {session_id="s",request_id="failure"}))
    waiting(ns,state); local payload = ns.QRStatus().payload
    state:emit("SCREENSHOT_FAILED")
    waiting(ns,state); equal(ns.QRStatus().payload, payload)
    state:emit("SCREENSHOT_FAILED"); equal(ns.TransferStatus().state, "failed")
    equal(#state.screenshots, 2); equal(ns.QRStatus().quarantined, false)
    assert(ns.StartTransfer("resend")); waiting(ns,state)
    state:update(11)
    equal(ns.TransferStatus().state, "failed"); equal(ns.QRStatus().quarantined, true)
    assert(not ns.StartTransfer("resend"))
end)

test("snapshot cancellation during hashing can resend and restore captured settings", function()
    local ns, state = setup(); cheapEncoder(ns)
    assert(ns.BeginTransfer("{}", {session_id="s",request_id="cancel"}))
    ns.StartTransfer("cancel"); equal(ns.TransferStatus().state, "canceled")
    assert(ns.StartTransfer("resend")); waiting(ns,state)
    ns.StartTransfer("cancel"); equal(ns.TransferStatus().state, "canceled")
    equal(state.cvars.screenshotFormat, "tga"); equal(state.cvars.screenshotQuality, "3")
    equal(ns.QRStatus().quarantined, true)
end)

test("snapshot transfer rejects oversized input and does not wire Sim automatically", function()
    local ns, state = setup()
    assert(not ns.StartTransfer()); assert(not ns.StartTransfer("resend"))
    assert(not ns.BeginTransfer(string.rep("a", ns.MAX_TRANSFER_BYTES+1), {session_id="s",request_id="big"}))
    assert(not ns.BeginTransfer("{}", {session_id="!",request_id="bad"}))
    state:begin(42, state.candidate, true, 700); state:clickSim(42)
    assert(not ns.TransferBusy()); equal(#state.screenshots, 0)
end)

test("missing coroutine APIs disable multipart capture without breaking the fixed QR test", function()
    local library = coroutine
    local ns, state = setup(nil, function() coroutine = nil end)
    assert(not ns.BeginTransfer("{}", {session_id="s",request_id="missing"}))
    assert(ns.TransferStatus().reason:find("api_missing:coroutine.create", 1, true))
    assert(ns.StartQRTest()); state:capture(); state:emit("SCREENSHOT_SUCCEEDED")
    equal(ns.QRStatus().state, "complete")
    coroutine = library
end)
