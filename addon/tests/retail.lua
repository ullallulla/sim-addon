local setup, test, equal, contains = ...

local function retailSetup()
    return setup(nil, function(state) state:retail() end)
end

test("Retail direct-button cards use the OnShow fallback and save UI tests only", function()
    local ns, state = retailSetup()
    equal(state.lootFrames[1].LootButtonContainer, nil)
    equal(state.hooks.GroupLootFrame_SetupItemDisplay, nil)
    equal(#state.hooks.GroupLootFrame_OnShow, 1)
    ns.CollectWarrior = function() error("Forever data reader used for Retail") end
    state:begin(42, state.candidate)
    local button = state:clickSim(42)
    local entry = ns.GetSimRequests()[1]
    equal(entry.roll_id, 42); equal(entry.complete, false); equal(entry.test_only, true)
    equal(button.text, "Test saved")
    assert(entry.json:find('"product":"wow_retail"', 1, true))
    assert(entry.json:find('"retail_ui_test_only"', 1, true))
    assert(entry.json:find('"character.talents"', 1, true))
    equal(#state.actions, 0)
    local client, supported, reason = ns.Client()
    equal(client.interface, 120105); equal(supported, false); equal(reason, "retail_ui_test_only")
    SlashCmdList.NEEDSIM("diagnostics")
    assert(table.concat(state.messages, "\n"):find("Retail UI testing enabled", 1, true))
end)

test("Forever MAINLINE metadata still selects the supported Forever collector", function()
    local ns = setup()
    local client, supported = ns.Client()
    equal(WOW_PROJECT_ID, WOW_PROJECT_MAINLINE)
    equal(client.product, "wow_forever"); equal(supported, true)
end)

test("Retail votes create no requests and recycled cards retain the correct Sim binding", function()
    local ns, state = retailSetup()
    for id, choice in ipairs({ 1, 2, 0 }) do
        state:begin(id, state.candidate, true)
        RollOnLoot(id, choice); ConfirmLootRoll(id, choice)
    end
    equal(#ns.GetSimRequests(), 0)
    state:begin(4, state.head); state:clickSim(4)
    state:emit("CANCEL_LOOT_ROLL", 4)
    state:begin(5, state.candidate); state:display(5, 4); state:clickSim(5)
    equal(#ns.GetSimRequests(), 2)
    equal(ns.GetSimRequests()[2].roll_id, 5)
    assert(ns.GetSimRequests()[2].json:find(ns.Encode(state.candidate), 1, true))
end)

test("Retail UI-first and addon-first delivery both work without duplicate buttons", function()
    for _, uiFirst in ipairs({ false, true }) do
        local ns, state = retailSetup(); state.displayFirst = uiFirst
        state:begin(42, state.candidate)
        local button = state:clickSim(42)
        GroupLootFrame_OnShow(button.parent); GroupLootFrame_OnShow(button.parent)
        button.scripts.OnClick(button)
        equal(#ns.GetSimRequests(), 1)
        local buttons = 0
        for _, frame in ipairs(state.frames) do
            if frame.template == "UIPanelButtonTemplate" then buttons = buttons + 1 end
        end
        equal(buttons, 4)
    end
end)

test("the synthetic test roll works on Retail and Forever without native loot actions", function()
    for _, configure in ipairs({ function() end, function(state) state:retail() end }) do
        local ns, state = setup(nil, configure)
        SlashCmdList.NEEDSIM("testroll")
        local button = state:clickSim(0)
        local entry = ns.GetSimRequests()[1]
        equal(entry.complete, false); equal(entry.test_only, true); equal(entry.roll_id, 0)
        equal(button.text, "Test saved")
        assert(entry.json:find('"loot_ui_test_only"', 1, true))
        assert(entry.json:find(ns.Encode(state.chest), 1, true))
        equal(#state.actions, 0); equal(state.linkReads, 0)
        local choices = 0
        for _, frame in ipairs(state.frames) do
            if frame.parent == button.parent.LootButtonContainer then
                choices = choices + 1; equal(frame.enabled, false); equal(frame.scripts.OnClick, nil)
            end
        end
        equal(choices, 3)
        assert(contains(UISpecialFrames, "NeedSimTestRollFrame"))
    end
end)

test("test roll close, reopen and copy create new immutable test requests", function()
    local ns, state = retailSetup()
    assert(ns.ShowTestRoll(state.head)); local button = state:clickSim(0)
    local original = ns.GetSimJSON("sim")
    SlashCmdList.NEEDSIM("testroll hide")
    assert(not button:IsShown()); button.scripts.OnClick(button)
    equal(#ns.GetSimRequests(), 1)
    assert(ns.ShowTestRoll("14624")); state:clickSim(0)
    equal(#ns.GetSimRequests(), 2); equal(ns.GetSimRequests()[1].json, original)
    assert(ns.GetSimRequests()[1].request_id ~= ns.GetSimRequests()[2].request_id)
    SlashCmdList.NEEDSIM("show sim")
    local copied
    for _, frame in ipairs(state.frames) do if frame.edit then copied = frame.edit.text end end
    equal(copied, ns.GetSimJSON("sim")); equal(#state.actions, 0)
end)

test("test roll requires public cached item data and out-of-combat creation", function()
    local ns, state = retailSetup()
    state.combat = true; equal(ns.ShowTestRoll("14624"), false)
    state.combat = false; equal(ns.ShowTestRoll("bad input"), false)
    state.inventory[5] = nil; equal(ns.ShowTestRoll(""), false)
    state.infoPending = 1; equal(ns.ShowTestRoll("14624"), false)
    equal(#ns.GetSimRequests(), 0); equal(state:button(0), nil)
    assert(ns.ShowTestRoll("14624")); state:clickSim(0)
    equal(#ns.GetSimRequests(), 1)
end)

test("test roll can be used before the native loot UI is loaded", function()
    local ns, state = setup(nil, function(state)
        state:retail()
        GroupLootFrame_OnShow = nil
    end)
    assert(ns.ShowTestRoll("14624")); state:clickSim(0)
    equal(#ns.GetSimRequests(), 1); equal(#state.actions, 0)
end)

test("test roll does not collide with a real roll whose ID is zero", function()
    local ns, state = setup(); state:begin(0, state.candidate)
    local realButton = state:button(0)
    assert(ns.ShowTestRoll(state.head))
    local previewButton
    for _, frame in ipairs(state.frames) do
        if frame.template == "UIPanelButtonTemplate" and frame.parent.name == "NeedSimTestRollFrame" then
            previewButton = frame
        end
    end
    previewButton.scripts.OnClick(previewButton)
    realButton.scripts.OnClick(realButton)
    equal(#ns.GetSimRequests(), 2)
    equal(ns.GetSimRequests()[1].test_only, true); equal(ns.GetSimRequests()[2].test_only, false)
    equal(ns.GetSimRequests()[2].complete, true)
    assert(ns.GetSimRequests()[2].json:find(ns.Encode(state.candidate), 1, true))
end)
