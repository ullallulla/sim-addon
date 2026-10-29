-- Synthetic API returns, not a captured Forever character or build validation.
local directory = ...
local modules = { "API.lua", "JSON.lua", "Snapshot.lua", "Core.lua" }

return function(saved)
    local state = { timers = {}, messages = {}, frames = {}, loads = {}, now = 1793275200,
        inventory = {}, pending = {}, infoPending = 0, infoReads = 0, combat = false }
    state.head = '|cffa335ee|Hitem:12640:1508:0:0:0:0:-12:123456:60:0:0:2:7:9|h[Helm "Élite" \\ test]|h|r'
    state.chest = "|cffa335ee|Hitem:11726:0:0:0:0:0:0:0:60|h[Dark Iron Plate]|h|r"
    state.candidate = "|cff0070dd|Hitem:14624:0:0:0:0:0:0:0:60|h[Deathbone Chestplate]|h|r"
    state.inventory[1] = { id = 12640, link = state.head }
    state.inventory[5] = { id = 11726, link = state.chest }
    state.inventory[16] = { id = 16345, link = "item:16345" }

    _G.NeedSimDB = saved
    _G.GetBuildInfo = function() return "1.60.1", "69893", "Sep 17 2026", 16001 end
    _G.UnitGUID = function() return "Player-1-ABC123" end
    _G.UnitClass = function() return "Krieger", "WARRIOR", 1 end
    _G.UnitRace = function() return "Mensch", "Human", 1 end
    _G.UnitFactionGroup = function() return "Alliance", "Allianz" end
    _G.UnitLevel = function() return 60 end
    _G.GetServerTime = function() return state.now end
    _G.GetTimePreciseSec = function() return 1234.567 end
    _G.date = os.date
    _G.issecretvalue = function(value) return type(value) == "table" and value == state.secret end
    _G.InCombatLockdown = function() return state.combat end
    _G.GetInventoryItemID = function(unit, slot)
        assert(unit == "player")
        return state.inventory[slot] and state.inventory[slot].id
    end
    _G.GetInventoryItemLink = function(_, slot)
        if state.pending[slot] and state.pending[slot] > 0 then
            state.pending[slot] = state.pending[slot] - 1
            return nil
        end
        return state.inventory[slot] and state.inventory[slot].link
    end
    _G.GetInventoryItemTexture = function(_, slot) return state.inventory[slot] and 12345 end
    _G.C_Item = {
        GetItemInfo = function(input)
            state.infoReads = state.infoReads + 1
            if state.infoPending > 0 then state.infoPending = state.infoPending - 1; return nil end
            local link = type(input) == "string" and input or state.candidate
            return "Item", link, 4, 60, 60, "Armor", "Plate", 1, state.location or "INVTYPE_CHEST"
        end,
        RequestLoadItemDataByID = function(id) state.loads[#state.loads + 1] = id end,
    }
    _G.C_Timer = { After = function(delay, callback)
        state.timers[#state.timers + 1] = { delay = delay, callback = callback }
    end }
    _G.DEFAULT_CHAT_FRAME = { AddMessage = function(_, text) state.messages[#state.messages + 1] = text end }
    _G.SlashCmdList, _G.UISpecialFrames = {}, {}
    _G.UIParent, _G.ChatFontNormal = {}, {}
    local function widget()
        local frame = { scripts = {} }
        for _, method in ipairs({ "SetSize", "SetPoint", "SetFrameStrata", "EnableMouse", "SetAllPoints",
            "SetColorTexture", "SetMultiLine", "SetAutoFocus", "SetFontObject", "SetWidth", "SetHeight",
            "SetMaxLetters", "SetScrollChild", "SetFocus", "HighlightText" }) do frame[method] = function() end end
        function frame:SetText(text) self.text = text end
        function frame:SetScript(name, callback) self.scripts[name] = callback end
        function frame:RegisterEvent(event)
            if state.eventError then error("Unknown event") end
            self.event = event
        end
        function frame:CreateTexture() return widget() end
        function frame:CreateFontString() return widget() end
        function frame:Show() self.visible = true end
        function frame:Hide() self.visible = false end
        state.frames[#state.frames + 1] = frame
        return frame
    end
    _G.CreateFrame = function() return widget() end

    local ns = {}
    for _, name in ipairs(modules) do assert(loadfile(directory .. "../NeedSim/" .. name))("NeedSim", ns) end
    function state:tick()
        local timer = table.remove(self.timers, 1)
        assert(timer and timer.delay == 0.5)
        timer.callback()
    end
    function state:drain()
        local count = 0
        while #self.timers > 0 do count = count + 1; assert(count < 20, "Unbounded retries"); self:tick() end
    end
    return ns, state
end
