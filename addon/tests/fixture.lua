-- Synthetic API returns, not a captured Forever character or build validation.
local directory = ...
local modules = { "API.lua", "JSON.lua", "Character.lua", "Snapshot.lua", "Core.lua", "Rolls.lua" }

return function(saved, configure)
    local state = { timers = {}, messages = {}, frames = {}, loads = {}, now = 1793275200,
        inventory = {}, bags = {}, bagPending = {}, itemLocations = {}, pending = {}, infoPending = 0, infoReads = 0, combat = false,
        elapsed = 0, rolls = {}, actions = {}, accepted = {}, hooks = {}, linkReads = 0, lootFrames = {} }
    state.head = '|cffa335ee|Hitem:12640:1508:0:0:0:0:-12:123456:60:0:0:2:7:9|h[Helm "Élite" \\ test]|h|r'
    state.chest = "|cffa335ee|Hitem:11726:0:0:0:0:0:0:0:60|h[Dark Iron Plate]|h|r"
    state.candidate = "|cff0070dd|Hitem:14624:0:0:0:0:0:0:0:60|h[Deathbone Chestplate]|h|r"
    state.inventory[1] = { id = 12640, link = state.head }
    state.inventory[5] = { id = 11726, link = state.chest }
    state.inventory[16] = { id = 16345, link = "item:16345" }
	state.genericIDs, state.staged = {}, false
	state.configs = { [1] = { treeIDs = { 1001 } }, [2] = { treeIDs = { 2001 } } }
	state.trees = { [1001] = { 10 }, [2001] = { 11 } }
	state.nodes = { [10] = { ranksPurchased = 3, currentRank = 3, activeEntry = { entryID = 20 } },
	    [11] = { ranksPurchased = 1, currentRank = 1, activeEntry = { entryID = 21 } } }
	state.entries = { [20] = { definitionID = 135489 }, [21] = { definitionID = 999999 } }
	state.definitions = { [135489] = { spellID = 12282 }, [999999] = { spellID = 999999 } }
	_G.Enum = { TraitConfigType = { Generic = 2 } }
	_G.C_ClassTalents = { GetActiveConfigID = function() return 1 end }
	_G.C_Traits = {
	    GetConfigsByType = function(kind) assert(kind == 2); return state.genericIDs end,
	    GetConfigInfo = function(id) return state.configs[id] end,
	    ConfigHasStagedChanges = function() return state.staged end,
	    GetTreeNodes = function(id) return state.trees[id] end,
	    GetNodeInfo = function(_, id) return state.nodes[id] end,
	    GetEntryInfo = function(_, id) return state.entries[id] end,
	    GetDefinitionInfo = function(id) return state.definitions[id] end,
	}
	_G.GetProfessions = function() return 1, 2 end
	_G.GetProfessionInfo = function(index) return "Beruf", 1, 300, 300, 0, 0, index == 1 and 202 or 164 end
	_G.C_SkillInfo = { GetSkillLineInfoByID = function(id) return "Waffe", false, false, 300, 0, 5, 300 end }
	_G.C_SpellBook = { IsSpellKnown = function(id, bank)
		if bank == nil then assert(id == 25289); return false end
		return state.petSpells ~= nil and state.petSpells[id] == true
	end }

    _G.NeedSimDB = saved
    _G.WOW_PROJECT_ID, _G.WOW_PROJECT_MAINLINE = 1, 1
    _G.GetBuildInfo = function() return "1.60.1", "69893", "Sep 17 2026", 16001 end
    _G.UnitGUID = function() return "Player-1-ABC123" end
    _G.UnitClass = function() return "Krieger", "WARRIOR", 1 end
    _G.UnitRace = function() return "Mensch", "Human", 1 end
    _G.UnitFactionGroup = function() return "Alliance", "Allianz" end
    _G.UnitLevel = function() return 60 end
    _G.UnitExists = function(unit) return unit == "pet" and state.pet ~= nil end
    _G.UnitCreatureFamily = function(unit) return unit == "pet" and state.pet or nil end
    _G.GetServerTime = function() return state.now end
    _G.GetTimePreciseSec = function() return 1234.567 + state.elapsed end
    _G.date = os.date
    _G.issecretvalue = function(value) return type(value) == "table" and value == state.secret end
    _G.InCombatLockdown = function() return state.combat end
    state.uiScale = 0.711111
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
            local loc = state.itemLocations[input] or state.location or "INVTYPE_CHEST"
            return "Item", link, 4, 60, 60, "Armor", "Plate", 1, loc
        end,
        RequestLoadItemDataByID = function(id) state.loads[#state.loads + 1] = id end,
    }
    _G.NUM_BAG_SLOTS = 4
    _G.C_Container = {
        GetContainerNumSlots = function(bag)
            local contents = state.bags[bag]
            if not contents then return 0 end
            return contents.slots or #contents
        end,
        GetContainerItemID = function(bag, slot)
            local item = state.bags[bag] and state.bags[bag][slot]
            return item and item.id or nil
        end,
        GetContainerItemLink = function(bag, slot)
            local key = bag .. ":" .. slot
            if state.bagPending[key] and state.bagPending[key] > 0 then
                state.bagPending[key] = state.bagPending[key] - 1
                return nil
            end
            local item = state.bags[bag] and state.bags[bag][slot]
            return item and item.link or nil
        end,
    }
    _G.C_Timer = { After = function(delay, callback)
        state.timers[#state.timers + 1] = { delay = delay, callback = callback, at = state.elapsed + delay }
    end }
    _G.GetLootRollItemLink = function(id)
        state.linkReads = state.linkReads + 1
        return state.rolls[id] and state.rolls[id].link
    end
    -- Model native secure post-hooks without replacing the global functions.
    _G.hooksecurefunc = function(name, callback)
        state.hooks[name] = state.hooks[name] or {}
        table.insert(state.hooks[name], callback)
    end
    _G.RollOnLoot = function(id, choice)
        state.actions[#state.actions + 1] = { name = "RollOnLoot", id = id, choice = choice }
        if state.rollError then error("native roll failed") end
        local roll = state.rolls[id]
        if roll and roll.confirm and choice ~= 0 then
            state:emit(choice == 3 and "CONFIRM_DISENCHANT_ROLL" or "CONFIRM_LOOT_ROLL", id, choice, "BIND_CONFIRM")
        elseif roll then
            state.accepted[#state.accepted + 1] = { id = id, choice = choice }
            if state.clearOnRoll then roll.link = nil end
        end
        for _, hook in ipairs(state.hooks.RollOnLoot or {}) do hook(id, choice) end
        return "roll-result", id, choice
    end
    _G.ConfirmLootRoll = function(id, choice)
        state.actions[#state.actions + 1] = { name = "ConfirmLootRoll", id = id, choice = choice }
        state.accepted[#state.accepted + 1] = { id = id, choice = choice }
        for _, hook in ipairs(state.hooks.ConfirmLootRoll or {}) do hook(id, choice) end
        return "confirm-result", id, choice
    end
    _G.DEFAULT_CHAT_FRAME = { AddMessage = function(_, text) state.messages[#state.messages + 1] = text end }
    _G.SlashCmdList, _G.UISpecialFrames = {}, {}
    _G.UIParent, _G.ChatFontNormal = { IsShown = function() return not state.uiHidden end }, {}
    local function widget()
        local frame = { scripts = {}, events = {}, visible = true, enabled = true, children = {} }
        for _, method in ipairs({ "SetSize", "SetPoint", "SetFrameStrata", "EnableMouse", "SetAllPoints",
            "SetColorTexture", "SetMultiLine", "SetAutoFocus", "SetFontObject", "SetWidth", "SetHeight",
            "SetMaxLetters", "SetScrollChild", "SetFocus", "HighlightText", "SetFrameLevel",
            "SetIgnoreParentAlpha", "SetJustifyH", "SetTextColor", "SetWordWrap" }) do frame[method] = function() end end
        -- Record edit-box state so tests can assert focus, selection and limits.
        function frame:SetFocus() self.focused = true end
        function frame:ClearFocus() self.focused = false end
        function frame:HighlightText() self.highlighted = true end
        function frame:SetMaxLetters(value) self.maxLetters = value end
        function frame:GetText() return self.text end
        function frame:GetEffectiveScale() return state.uiScale end
        function frame:ClearAllPoints() self.point = nil end
        function frame:SetColorTexture(...) self.color = { ... } end
        function frame:SetText(text) self.text = text end
        function frame:SetSize(width, height) self.width, self.height = width, height end
        function frame:SetPoint(...) self.point = { ... } end
        function frame:SetEnabled(value) self.enabled = value end
        function frame:RegisterForClicks(value) self.clicks = value end
        function frame:SetScript(name, callback) self.scripts[name] = callback end
        function frame:RegisterEvent(event)
            if state.eventError == true or state.eventError == event then error("Unknown event") end
            self.event = event
            self.events[event] = true
        end
        function frame:CreateTexture(_, layer)
            local texture = widget()
            texture.parent, texture.layer = self, layer
            self.children[#self.children + 1] = texture
            return texture
        end
        function frame:CreateFontString()
            local text = widget(); text.parent = self; return text
        end
        function frame:Show()
            local wasShown = self.visible
            self.visible = true
            if not wasShown and self.scripts.OnShow then self.scripts.OnShow(self) end
        end
        function frame:Hide() self.visible = false end
        function frame:IsShown() return self.visible and (not self.parent or self.parent:IsShown()) end
        state.frames[#state.frames + 1] = frame
        return frame
    end
    _G.CreateFrame = function(kind, name, parent, template)
        local frame = widget()
        frame.kind, frame.name, frame.parent, frame.template = kind, name, parent, template
        return frame
    end
    _G.GroupLootFrame_SetupItemDisplay = function(frame)
        for _, hook in ipairs(state.hooks.GroupLootFrame_SetupItemDisplay or {}) do hook(frame) end
        return true
    end
    _G.GroupLootFrame_OnShow = function(frame)
        for _, hook in ipairs(state.hooks.GroupLootFrame_OnShow or {}) do hook(frame) end
    end
    for index = 1, 4 do
        local frame = CreateFrame("Frame")
        frame.LootButtonContainer = CreateFrame("Frame", nil, frame)
        for _, choice in ipairs({ "Need", "Greed", "Pass" }) do
            frame.LootButtonContainer[choice .. "Button"] = CreateFrame("Button", nil, frame.LootButtonContainer)
        end
        frame:Hide()
        frame:SetScript("OnShow", function(self)
            if state.retailUI then GroupLootFrame_OnShow(self) else GroupLootFrame_SetupItemDisplay(self) end
        end)
        state.lootFrames[index], _G["GroupLootFrame" .. index] = frame, frame
    end

    function state:emit(event, ...)
        for _, frame in ipairs(self.frames) do
            if frame.events[event] and frame.scripts.OnEvent then frame.scripts.OnEvent(frame, event, ...) end
        end
    end
    function state:begin(id, link, confirm, handle, milliseconds)
        self.rolls[id] = { link = link, confirm = confirm }
        if self.displayFirst then self:display(id) end
        self:emit("START_LOOT_ROLL", id, milliseconds or 60000, handle)
        if not self.displayFirst then self:display(id) end
    end
    function state:display(id, index)
        local frame = index and self.lootFrames[index]
        if not frame then
            for _, candidate in ipairs(self.lootFrames) do
                if not candidate:IsShown() then frame = candidate; break end
            end
        end
        if not frame then return end
        frame.rollID = id
        if frame:IsShown() then
            if self.retailUI then GroupLootFrame_OnShow(frame) else GroupLootFrame_SetupItemDisplay(frame) end
        else frame:Show() end
        return frame
    end
    function state:button(id)
        for _, frame in ipairs(self.frames) do
            if frame.template == "UIPanelButtonTemplate" and frame.parent.rollID == id then return frame end
        end
    end
    function state:clickSim(id)
        local button = assert(self:button(id), "No Sim button for roll " .. id)
        if button:IsShown() and button.enabled then button.scripts.OnClick(button, "LeftButton") end
        return button
    end
    function state:retail()
        self.retailUI = true
        GetBuildInfo = function() return "12.1.5", "70575", "Oct 13 2026", 120105 end
        UnitLevel = function() return 90 end
        -- These Forever data readers must not be needed for Retail UI tests.
        C_Traits, C_SkillInfo, GetProfessions = nil, nil, nil
        GroupLootFrame_SetupItemDisplay = nil
        for _, frame in ipairs(self.lootFrames) do
            for _, choice in ipairs({ "Need", "Greed", "Pass" }) do
                local key = choice .. "Button"
                frame[key] = frame.LootButtonContainer[key]
                frame[key].parent = frame
            end
            frame.LootButtonContainer = nil
        end
    end
    if configure then configure(state) end
    local ns = {}
    for _, name in ipairs(modules) do assert(loadfile(directory .. "../NeedSim/" .. name))("NeedSim", ns) end
    function state:tick()
        table.sort(self.timers, function(a, b) return a.at < b.at end)
        local timer = table.remove(self.timers, 1)
        assert(timer, "No timer to run")
        self.elapsed = timer.at
        timer.callback()
    end
    function state:update(seconds)
        self.elapsed = self.elapsed + (seconds or 0.05)
        for _, frame in ipairs(self.frames) do
            if frame.scripts.OnUpdate and frame:IsShown() then frame.scripts.OnUpdate(frame, seconds or 0.05) end
        end
    end
    function state:drain()
        local count = 0
        while #self.timers > 0 do count = count + 1; assert(count < 20, "Unbounded retries"); self:tick() end
    end
	function state:reference()
	    local data = assert(loadfile(directory .. "reference.lua"))()
	    self.inventory = {}
	    for index,entry in ipairs(data.equipment) do
	        if entry.item then self.inventory[index] = { id = entry.item.id, link = entry.item.link } end
	    end
	    self.trees, self.nodes, self.entries, self.definitions = {}, {}, {}, {}
	    self.configs[1].treeIDs = { 1001, 1002 }
	    for _,talent in ipairs(data.talents) do
	        self.trees[talent.tree_id] = self.trees[talent.tree_id] or {}
	        table.insert(self.trees[talent.tree_id], talent.node_id)
	        self.nodes[talent.node_id] = { ranksPurchased = talent.rank, currentRank = talent.rank,
	            activeEntry = { entryID = talent.definition_id } }
	        self.entries[talent.definition_id] = { definitionID = talent.definition_id }
	        self.definitions[talent.definition_id] = { spellID = talent.spell_id }
	    end
	    _G.UnitGUID = function() return "Warrior-Reference" end
	    _G.UnitRace = function() return "Orc", "Orc", 2 end
	    _G.UnitFactionGroup = function() return "Horde", "Horde" end
	end
    return ns, state
end
