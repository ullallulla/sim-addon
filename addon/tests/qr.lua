local setup, test, equal, contains = ...

local function overlay(state)
    for _, frame in ipairs(state.frames) do if frame.name == "NeedSimQRFrame" then return frame end end
end

local function clean(ns, state, expected)
    equal(ns.QRStatus().state, expected)
    equal(state.cvars.screenshotFormat, "tga")
    equal(state.cvars.screenshotQuality, "3")
    equal(ns.QRStatus().restore_pending, false)
    if overlay(state) then equal(overlay(state):IsShown(), false) end
end

test("QR slash command renders bounded rows and waits for visible frames before one JPG", function()
    local ns, state = setup()
    SlashCmdList.NEEDSIM("qrtest")
    equal(ns.QRStatus().state, "rendering")
    equal(#state.screenshots, 0); equal(#state.cvarWrites, 0)
    for _ = 1, 7 do state:update(); equal(#state.screenshots, 0) end
    equal(overlay(state):IsShown(), false)
    state:update(); equal(ns.QRStatus().state, "settling")
    equal(overlay(state):IsShown(), true)
    state:update(); equal(#state.screenshots, 0)
    state:capture()
    equal(#state.screenshots, 1)
    equal(state.screenshots[1].format, "jpeg"); equal(state.screenshots[1].quality, "10")
    equal(ns.QRStatus().edge_pixels, 296)
    equal(ns.QRStatus().payload, "NEEDSIM:TEST:1:HELLO-WOW")
    assert(not ns.StartQRTest()); state:update(1); equal(#state.screenshots, 1)
    state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
    equal(ns.QRStatus().quarantined, false)
    local writes = #state.cvarWrites
    state:emit("SCREENSHOT_FAILED"); state:update(30)
    equal(#state.cvarWrites, writes); equal(ns.QRStatus().state, "complete")
    assert(ns.StartQRTest()); state:update(1); state:emit("SCREENSHOT_SUCCEEDED")
    equal(ns.QRStatus().state, "rendering") -- An unrelated event before issuance is ignored.
    ns.StartQRTest("cancel"); clean(ns, state, "canceled")
end)

test("QR failed, missing, and throwing screenshot calls restore settings", function()
    local ns, state = setup(); assert(ns.StartQRTest()); state:capture()
    state:emit("SCREENSHOT_FAILED"); clean(ns, state, "failed")
    assert(ns.StartQRTest()); ns.StartQRTest("cancel")
    ns, state = setup(); Screenshot = function() error("capture refused") end
    assert(ns.StartQRTest())
    for _ = 1, 12 do state:update() end
    clean(ns, state, "interrupted"); equal(ns.QRStatus().quarantined, true)
    assert(not ns.StartQRTest())
    ns, state = setup(nil, function() Screenshot = nil end)
    assert(not ns.StartQRTest()); equal(#state.cvarWrites, 0)
end)

test("QR timeout and in-flight cancel ignore late events and require reload", function()
    for _, action in ipairs({ "timeout", "cancel" }) do
        local ns, state = setup(); ns.StartQRTest(); state:capture()
        if action == "timeout" then state:update(11) else SlashCmdList.NEEDSIM("qrtest cancel") end
        clean(ns, state, action == "timeout" and "timeout" or "canceled")
        equal(ns.QRStatus().quarantined, true)
        state:emit("SCREENSHOT_SUCCEEDED"); assert(not ns.StartQRTest())
        equal(#state.screenshots, 1)
    end
end)

test("QR capture defers in combat, loading, and hidden UI without CVar changes", function()
    for _, kind in ipairs({ "combat", "loading", "hidden", "leaving" }) do
        local ns, state = setup()
        if kind == "combat" then state.combat = true
        elseif kind == "loading" then state:emit("LOADING_SCREEN_ENABLED")
        elseif kind == "hidden" then state.uiHidden = true
        else state:emit("PLAYER_LEAVING_WORLD") end
        assert(ns.StartQRTest()); equal(ns.QRStatus().state, "deferred")
        state:update(1); equal(#state.screenshots, 0); equal(#state.cvarWrites, 0)
        equal(overlay(state), nil)
        state.combat, state.uiHidden = false, false
        state:emit("LOADING_SCREEN_DISABLED"); state:emit("PLAYER_ENTERING_WORLD")
        state:capture(); state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
    end
end)

test("QR combat during rendering hides and restarts; during capture interrupts", function()
    for _, issued in ipairs({ false, true }) do
        local ns, state = setup(); ns.StartQRTest()
        if issued then state:capture() else for _ = 1, 8 do state:update() end end
        state.combat = true; state:emit("PLAYER_REGEN_DISABLED")
        equal(overlay(state):IsShown(), false)
        if issued then
            clean(ns, state, "interrupted"); equal(ns.QRStatus().quarantined, true)
        else
            equal(ns.QRStatus().state, "deferred"); equal(#state.cvarWrites, 0)
            state.combat = false; state:emit("PLAYER_REGEN_ENABLED")
            state:capture(); state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
        end
    end
end)

test("QR deferred and rendering requests expire instead of capturing stale tests", function()
    local ns, state = setup(); state.combat = true; ns.StartQRTest()
    state.combat = false; state:update(31)
    clean(ns, state, "timeout"); equal(#state.screenshots, 0)
    equal(ns.QRStatus().quarantined, false); assert(ns.StartQRTest())
    state:update(11); clean(ns, state, "timeout"); equal(#state.screenshots, 0)
end)

test("QR unavailable combat, restricted geometry and hidden overlays never capture", function()
    local ns, state = setup(); InCombatLockdown = nil
    ns.StartQRTest(); state:update(); equal(ns.QRStatus().state, "deferred")
    equal(#state.cvarWrites, 0)
    ns, state = setup(); GetPhysicalScreenSize = function() return state.secret, 1080 end
    state.secret = {}; ns.StartQRTest(); clean(ns, state, "failed"); equal(#state.screenshots, 0)
    ns, state = setup(); ns.StartQRTest(); for _ = 1, 8 do state:update() end
    overlay(state):Hide(); state:update(); clean(ns, state, "canceled"); equal(#state.screenshots, 0)
end)

test("QR settings failures restore partial mutations and block on failed restoration", function()
    for _, phase in ipairs({ "setter", "readback", "restore" }) do
        local ns, state = setup()
        local setter = C_CVar.SetCVar
        C_CVar.SetCVar = function(name, value)
            if phase == "setter" and name == "screenshotQuality" and value == "10" then
                setter(name, value); error("failed after mutation")
            elseif phase == "readback" and name == "screenshotQuality" and value == "10" then return false
            elseif phase == "restore" and value == "tga" then error("temporarily unavailable") end
            return setter(name, value)
        end
        ns.StartQRTest()
        if phase == "restore" then
            state:capture(); state:emit("SCREENSHOT_SUCCEEDED")
            equal(ns.QRStatus().restore_pending, true); assert(not ns.StartQRTest())
            equal(overlay(state):IsShown(), false)
            C_CVar.SetCVar = setter; state:update(1)
            clean(ns, state, "complete")
        else
            for _ = 1, 12 do state:update() end
            clean(ns, state, "failed"); equal(#state.screenshots, 0)
        end
    end
end)

test("QR supports global CVars and validates setters that silently fail", function()
    local ns, state = setup(); C_CVar = nil
    ns.StartQRTest(); state:capture(); state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
    ns, state = setup(); C_CVar.SetCVar = function() end
    ns.StartQRTest(); for _ = 1, 12 do state:update() end
    clean(ns, state, "failed"); equal(#state.screenshots, 0)
end)

test("QR texture geometry has exact modules and quiet zone after UI scale changes", function()
    local ns, state = setup(); ns.StartQRTest(); state:update()
    state.screenWidth, state.screenHeight, state.uiScale = 2560, 1440, 0.64
    state:update(); equal(ns.QRStatus().state, "rendering")
    state:capture()
    local frame, pixels = overlay(state), {}
    local unit = 768 / state.screenHeight / state.uiScale
    assert(math.abs(frame.width / unit - 296) < 0.000001)
    for y = 1, 37 do pixels[y] = {}; for x = 1, 37 do pixels[y][x] = false end end
    local runs = 0
    for _, texture in ipairs(frame.children) do
        if texture.layer == "ARTWORK" and texture:IsShown() then
            runs = runs + 1
            local x = texture.point[4] / unit / 8
            local y = -texture.point[5] / unit / 8
            local width = texture.width / unit / 8
            assert(math.abs(texture.height / unit - 8) < 0.000001)
            x, y, width = math.floor(x + 0.5), math.floor(y + 0.5), math.floor(width + 0.5)
            assert(x >= 4 and y >= 4 and x + width <= 33 and y < 33)
            for column = x + 1, x + width do assert(not pixels[y + 1][column]); pixels[y + 1][column] = true end
        end
    end
    assert(runs > 100 and runs < 300)
    local ok, matrix = ns.QREncode(ns.QRStatus().payload, 4); assert(ok)
    for y = 1, 29 do for x = 1, 29 do equal(pixels[y + 4][x + 4], matrix[x][y] > 0) end end
    state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
end)

test("QR handles synchronous acknowledgements, event failures and logout cleanup", function()
    local ns, state = setup(); Screenshot = function() state:emit("SCREENSHOT_SUCCEEDED") end
    ns.StartQRTest(); for _ = 1, 12 do state:update() end
    clean(ns, state, "complete")
    ns, state = setup(nil, function(s) s.eventError = "SCREENSHOT_FAILED" end)
    assert(not ns.StartQRTest()); equal(#state.screenshots, 0)
    ns, state = setup(); ns.StartQRTest(); state:capture()
    state:emit("PLAYER_LOGOUT"); clean(ns, state, "canceled")
    equal(#state.actions, 0); equal(#ns.GetSimRequests(), 0)
end)

test("QR settling counts game updates instead of event callbacks", function()
    local ns, state = setup(); ns.StartQRTest()
    for _ = 1, 8 do state:update() end
    equal(ns.QRStatus().state, "settling")
    state.elapsed = state.elapsed + 0.2
    for _ = 1, 3 do state:emit("PLAYER_REGEN_ENABLED") end
    equal(#state.screenshots, 0)
    state:update(); equal(#state.screenshots, 0)
    state:update(); equal(#state.screenshots, 1)
    state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
end)

test("QR loading and hidden UI after issuance clean up without another screenshot", function()
    for _, kind in ipairs({ "loading", "hidden", "leaving" }) do
        local ns, state = setup(); ns.StartQRTest(); state:capture()
        if kind == "loading" then state:emit("LOADING_SCREEN_ENABLED")
        elseif kind == "hidden" then state.uiHidden = true; state:update()
        else state:emit("PLAYER_LEAVING_WORLD") end
        clean(ns, state, "interrupted"); equal(ns.QRStatus().quarantined, true)
        state.uiHidden = false
        state:emit("LOADING_SCREEN_DISABLED"); state:emit("PLAYER_ENTERING_WORLD")
        state:emit("SCREENSHOT_SUCCEEDED"); state:update()
        equal(#state.screenshots, 1); assert(not ns.StartQRTest())
    end
end)

test("QR lifetime remains bounded across repeated deferrals", function()
    local ns, state = setup(); ns.StartQRTest()
    for _ = 1, 4 do
        state.combat = true; state:emit("PLAYER_REGEN_DISABLED")
        state:update(15)
        state.combat = false; state:emit("PLAYER_REGEN_ENABLED")
    end
    clean(ns, state, "timeout"); equal(#state.screenshots, 0)
end)

test("QR missing settings and unusable screen geometry fail without mutation", function()
    for _, change in ipairs({
        function(state) state.cvars.screenshotQuality = nil end,
        function(state) state.screenHeight = 300 end,
        function(state) state.uiScale = 0 / 0 end,
        function(state) state.uiScale = 0 end,
    }) do
        local ns, state = setup(); change(state); ns.StartQRTest()
        for _ = 1, 12 do state:update() end
        equal(ns.QRStatus().state, "failed")
        equal(#state.screenshots, 0); equal(#state.cvarWrites, 0)
    end
end)

test("QR rejects custom payloads, reuses textures and cleans up incomplete UI setup", function()
    local ns, state = setup()
    assert(not ns.StartQRTest("NEEDSIM:custom")); equal(#state.screenshots, 0)
    ns.StartQRTest(); state:capture(); state:emit("SCREENSHOT_SUCCEEDED")
    local count = #state.frames
    ns.StartQRTest()
    for _ = 1, 12 do state:update() end
    equal(#state.frames, count); equal(#state.screenshots, 2)
    state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "complete")
    ns, state = setup()
    local create = CreateFrame
    CreateFrame = function(...)
        local frame = create(...)
        if frame.name == "NeedSimQRFrame" then frame.SetFrameLevel = function() error("UI not ready") end end
        return frame
    end
    assert(not ns.StartQRTest()); clean(ns, state, "failed")
    overlay(state).SetFrameLevel = function() end
    assert(ns.StartQRTest()); state:capture(); state:emit("SCREENSHOT_SUCCEEDED")
    clean(ns, state, "complete")
end)

test("QR acknowledgements after a stalled deadline never become success", function()
    local ns, state = setup(); ns.StartQRTest(); state:capture()
    state.elapsed = state.elapsed + 11
    state:emit("SCREENSHOT_SUCCEEDED"); clean(ns, state, "timeout")
    equal(ns.QRStatus().quarantined, false) -- The late event was consumed.
    assert(ns.StartQRTest()); ns.StartQRTest("cancel")
end)
