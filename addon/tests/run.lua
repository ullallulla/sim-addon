local directory = (arg[0]:match("^(.*[/\\])") or "")
local setup = assert(loadfile(directory .. "fixture.lua"))(directory)
local count = 0
local function equal(actual, expected)
    assert(actual == expected, "expected " .. tostring(expected) .. ", got " .. tostring(actual))
end
local function contains(list, value)
    for _, item in ipairs(list) do if item == value then return true end end
    return false
end
local function collect(ns, source)
    return ns.Collect(assert(ns.CandidateSource(source)), { session_id = "test-session", request_id = "test-request" })
end
local function test(name, fn)
    local ok, err = pcall(fn)
    if not ok then error(name .. ": " .. tostring(err)) end
    count = count + 1
end

-- Prints the Sim request for a roll on the reference character, as the addon would
-- copy it: used to feed real addon output through the dashboard (workflow smoke).
if arg[1] == "--reference-roll" then
    local ns, state = setup()
    state:reference()
    state:begin(1, arg[2] or "item:12618:0:0:0:0:0:0:0:60", true, 700)
    state:clickSim(1)
    io.write(assert(ns.GetSimJSON("sim")), "\n")
    return
end

-- Prints the manual export of a character of another class (--export-class MAGE).
-- Only the class differs from the Warrior fixture; it proves the collectors and
-- the Go contract accept every class, not that any other class is simulated.
if arg[1] == "--export-class" then
    local class = assert(arg[2], "a class token is required")
    local ns, state = setup()
    _G.UnitClass = function() return class, class, 1 end
    assert(ns.StartExport("14624"))
    state:drain()
    io.write(ns.lastExport.json, "\n")
    return
end

if arg[1] == "--bags" then
    local ns, state = setup()
    state:reference()
    local enchantedChest = "|cff0070dd|Hitem:12618:1891:0:0:0:0:0:0:60|h[Enchanted Thorium Breastplate]|h|r"
    local potion = "|cffffffff|Hitem:13442:0:0:0:0:0:0:0:60|h[Mighty Rage Potion]|h|r"
    local ring = "|cffa335ee|Hitem:18821:0:0:0:0:0:0:0:60|h[Quick Strike Ring]|h|r"
    state.bags[0] = {
        slots = 4,
        [1] = { id = 12618, link = enchantedChest },
        [2] = { id = 13442, link = potion },
        [4] = { id = 18821, link = ring },
    }
    state.itemLocations[enchantedChest] = "INVTYPE_CHEST"
    state.itemLocations[potion] = ""
    state.itemLocations[ring] = "INVTYPE_FINGER"
    assert(ns.StartBagExport())
    state:drain()
    io.write(ns.lastExport.json, "\n")
    return
end

if arg[1] == "--export" or arg[1] == "--reference" or arg[1] == "--sim"
    or arg[1] == "--retail-sim" or arg[1] == "--testroll" then
    local ns, state = setup(nil, arg[1] == "--retail-sim" and function(state) state:retail() end or nil)
    if arg[1] == "--reference" then state:reference() end
    if arg[1] == "--testroll" then
        assert(ns.ShowTestRoll("14624"))
        state:clickSim(0)
        io.write(assert(ns.GetSimJSON("sim")), "\n")
        return
    end
    if arg[1] == "--sim" or arg[1] == "--retail-sim" then
        state:begin(42, state.candidate, true, 700)
        state:clickSim(42)
        io.write(assert(ns.GetSimJSON("sim")), "\n")
        return
    end
    assert(ns.StartExport("14624"))
    state:drain()
    io.write(ns.lastExport.json, "\n")
    return
end

test("JSON escapes links and controls, preserves UTF-8 and explicit arrays", function()
    local ns = setup()
    equal(ns.Encode({ a = ns.Array(), b = {}, text = '|"\\\n\0É' }),
        '{"a":[],"b":{},"text":"\\u007c\\u0022\\u005c\\u000a\\u0000É"}')
    local cycle = {}; cycle.self = cycle
    assert(not pcall(ns.Encode, cycle))
    assert(not pcall(ns.Encode, 0 / 0))
    assert(not pcall(ns.Encode, 1.5))
    assert(not pcall(ns.Encode, { value = string.rep("x", ns.MAX_BYTES) }))
end)

test("full variant link, explicit zero, negative suffix, and absent metadata", function()
    local ns, state = setup()
    local item = assert(ns.ParseItem(state.head))
    equal(item.id, 12640); equal(item.enchant_id, 1508); equal(item.random_suffix_id, -12)
    equal(item.link, state.head)
    item = assert(ns.ParseItem(state.chest)); equal(item.enchant_id, 0); equal(item.random_suffix_id, 0)
    item = assert(ns.ParseItem("item:123")); equal(item.enchant_id, nil); equal(item.random_suffix_id, nil)
    item = assert(ns.ParseItem("item:123::0:0:0:0:-5")); equal(item.enchant_id, nil); equal(item.random_suffix_id, -5)
    -- Links captured from the live Forever client (1.60.1, build 70790).
    local live = "|cnIQ2:|Hitem:248007::::::::10:1491::11:::::::|h[Militia Shortblade]|h|r"
    item = assert(ns.ParseItem(live)); equal(item.id, 248007); equal(item.link, live)
    equal(item.enchant_id, nil); equal(item.random_suffix_id, nil)
    item = assert(ns.ParseItem("|cnIQ0:|Hitem:2648::::::::10:1491:::::::::|h[Loose Chain Vest]|h|r")); equal(item.id, 2648)
    local crafted = "|cnIQ3:|Hitem:250620::::::::12:1491::::::::Player-0000-0000000A:|h[Gemmed Copper Boots]|h|r"
    item = assert(ns.ParseItem(crafted)); equal(item.id, 250620); equal(item.link, crafted); equal(item.enchant_id, nil)
    for _, link in ipairs({ "item:0", "item:-1", "item:1:-1", "spell:1", "junkitem:1", "item:1|h", "item:1:x",
        "|cn:|Hitem:1|h[x]|h|r", "|cnIQ2|Hitem:1|h[x]|h|r", "|cnIQ2:|Hitem:1|h[x]|h" }) do
        assert(not ns.ParseItem(link), link)
    end
end)

test("localized character, explicit slots, default test chest, and complete Warrior data", function()
    local ns, state = setup()
    local request, retry = collect(ns)
    equal(retry, false); equal(request.character.id, "Player-1-ABC123")
    equal(request.character.class, "WARRIOR"); equal(request.character.race_id, 1)
    equal(request.character.faction, "alliance"); equal(request.character.level, 60)
    equal(request.client.build, 69893); equal(request.client.interface, 16001)
    equal(request.character.equipment.head.item.link, state.head)
    equal(request.character.equipment.shirt.status, "empty")
    equal(request.candidate.item.link, state.chest); equal(request.candidate.equip_location, "INVTYPE_CHEST")
    equal(request.trigger.type, "sim"); equal(request.trigger.roll_id, 0)
    equal(request.snapshot.complete, true); equal(#request.snapshot.missing_fields, 0)
    equal(request.character.talents[1].definition_id, 135489)
    equal(request.character.talents[1].kind, "class"); equal(request.character.talents[1].rank, 3)
    equal(request.character.professions[1].id, 202); equal(request.character.professions[1].rank, 300)
    equal(request.character.weapon_skills[1].id, 43); equal(request.character.weapon_skills[1].rank, 300)
    equal(request.character.warrior.has_battle_shout_rank_7, false)
end)

test("every class collects the same complete snapshot, with options only where they exist", function()
    for _, class in ipairs({ "WARRIOR", "PALADIN", "HUNTER", "ROGUE", "PRIEST", "SHAMAN", "MAGE", "WARLOCK", "DRUID" }) do
        local ns = setup(); _G.UnitClass = function() return class, class, 1 end
        local request = collect(ns)
        equal(request.character.class, class)
        equal(request.snapshot.complete, true); equal(#request.snapshot.missing_fields, 0)
        assert(not contains(request.snapshot.unsupported_features, "warrior_only"), class)
        equal(#request.character.talents > 0, true); equal(#request.character.weapon_skills > 0, true)
        equal(request.character.warrior ~= nil, class == "WARRIOR")
        equal(request.character.hunter ~= nil, class == "HUNTER")
    end
end)

test("a Hunter reports its ammunition, bags and pet, and is incomplete when it cannot", function()
    local ns, state = setup(); _G.UnitClass = function() return "HUNTER", "HUNTER", 1 end
    state.inventory[0] = { id = 18042 }
    state.inventory[21] = { id = 18714 }
    state.pet = "Wind Serpent"
    local hunter = collect(ns).character.hunter
    equal(hunter.ammo_item_id, 18042); equal(hunter.bag_item_ids[2], 18714); equal(#hunter.bag_item_ids, 4)
    equal(hunter.pet_family, "Wind Serpent")
    -- An untrained pet reports zeros; a trained one reports what its spell book holds.
    equal(hunter.pet_training.cobra_reflexes, false); equal(hunter.pet_training.pet_aggression, 0); equal(hunter.pet_training.attack_speed_spell_id, 0)
    state.petSpells = { [25077] = true, [6311] = true, [6314] = true, [6315] = true, [1263100] = true, [1263102] = true }
    local trained = collect(ns).character.hunter.pet_training
    equal(trained.cobra_reflexes, true); equal(trained.pet_aggression, 3)
    equal(trained.attack_speed_spell_id, 1263100) -- the first passive the pet carries
    state.petSpells = nil
    state.pet = nil
    equal(collect(ns).character.hunter.pet_family, "")
    local ns2 = setup(); _G.UnitClass = function() return "HUNTER", "HUNTER", 1 end
    _G.UnitExists = nil
    local request = collect(ns2)
    equal(request.snapshot.complete, false); equal(request.character.hunter, nil)
    assert(contains(request.snapshot.missing_fields, "character.hunter.pet_family"))
end)

test("an unknown class token is a missing field, not a silent Warrior", function()
    local ns = setup(); _G.UnitClass = function() return "X", "DEATHKNIGHT", 1 end
    local request = collect(ns)
    equal(request.snapshot.complete, false); assert(contains(request.snapshot.missing_fields, "character.class"))
end)

test("all nineteen inventory IDs map to the contract slots", function()
    local ns, state = setup()
    for id = 1, 19 do state.inventory[id] = { id = 1000 + id, link = "item:" .. (1000 + id) } end
    local request = collect(ns, "14624")
    local names = { "head", "neck", "shoulder", "shirt", "chest", "waist", "legs", "feet", "wrist", "hands",
        "finger1", "finger2", "trinket1", "trinket2", "back", "main_hand", "off_hand", "ranged", "tabard" }
    local slots = 0
    for _ in pairs(request.character.equipment) do slots = slots + 1 end
    equal(slots, 19)
    for id, name in ipairs(names) do equal(request.character.equipment[name].item.id, 1000 + id) end
end)

test("uncached gear is unavailable and bounded retries recover", function()
    local ns, state = setup(); state.pending[1] = 2
    local request, retry = collect(ns)
    equal(request.character.equipment.head.status, "unavailable"); equal(retry, true)
    equal(request.character.equipment.head.reason, "item_data_pending")
    assert(contains(request.snapshot.missing_fields, "character.equipment.head"))
    assert(ns.StartExport("14624")); equal(#state.timers, 1)
    assert(not ns.StartExport("14624"))
    state:drain()
    equal(ns.lastExport.attempts, 2); equal(ns.lastExport.request.character.equipment.head.status, "equipped")
    assert(not contains(ns.lastExport.request.snapshot.missing_fields, "character.equipment.head"))
end)

test("permanently uncached gear stops at six reads and stays unavailable", function()
    local ns, state = setup(); state.pending[1] = 100
    assert(ns.StartExport("14624")); state:drain()
    equal(ns.lastExport.attempts, 6); equal(#state.loads, 6); equal(#state.timers, 0)
    equal(ns.lastExport.request.character.equipment.head.status, "unavailable")
    equal(ns.lastExport.request.snapshot.complete, false)
end)

test("texture prevents a pending item with no ID or link becoming empty", function()
    local ns, state = setup()
    state.inventory[1] = { link = nil }; state.pending[1] = 100
    local request, retry = collect(ns)
    equal(request.character.equipment.head.status, "unavailable"); equal(retry, true)
end)

test("missing inventory API cannot silently turn gear into empty slots", function()
    local ns = setup(); GetInventoryItemID = nil
    local request = collect(ns, "14624")
    for _, slot in ipairs(ns.SLOTS) do equal(request.character.equipment[slot[1]].status, "unavailable") end
    assert(contains(request.snapshot.unsupported_features, "api_missing:GetInventoryItemID"))
end)

test("throwing inventory API and restricted values become explicit missing data", function()
    local ns, state = setup()
    GetInventoryItemLink = function() error("blocked") end
    state.secret = {}; UnitGUID = function() return state.secret end
    local request = collect(ns, "14624")
    equal(request.character.id, nil); equal(request.character.equipment.head.status, "unavailable")
    assert(contains(request.snapshot.unsupported_features, "api_error:GetInventoryItemLink"))
    assert(contains(request.snapshot.unsupported_features, "restricted_value:UnitGUID"))
    assert(contains(request.snapshot.missing_fields, "character.id"))
end)

test("mismatched inventory item is unavailable, never a different equipped item", function()
    local ns, state = setup(); state.inventory[1].id = 123
    local request, retry = collect(ns)
    equal(request.character.equipment.head.status, "unavailable")
    equal(request.character.equipment.head.reason, "inventory_item_mismatch"); equal(retry, true)
end)

test("retries resample all gear and the capture time without mutating previous exports", function()
    local ns, state = setup(); ns.StartExport("14624")
    local old = ns.lastExport
    state.infoPending = 1; ns.StartExport("14624")
    state.inventory[5] = { id = 42, link = "item:42:7" }; state.now = state.now + 60
    state:drain()
    equal(ns.lastExport.request.character.equipment.chest.item.id, 42)
    equal(old.request.character.equipment.chest.item.id, 11726)
    assert(ns.lastExport.request.captured_at ~= old.request.captured_at)
    equal(old.request.session_id, ns.lastExport.request.session_id)
    assert(old.request.request_id ~= ns.lastExport.request.request_id)
end)

test("uncached numeric candidate recovers its full hyperlink", function()
    local ns, state = setup(); state.infoPending = 2
    ns.StartExport("14624"); state:drain()
    equal(ns.lastExport.attempts, 3); equal(ns.lastExport.request.candidate.item.link, state.candidate)
    equal(ns.lastExport.request.candidate.item.enchant_id, 0)
end)

test("an explicit candidate variant is preserved even when item info gives a base link", function()
    local ns, state = setup()
    C_Item.GetItemInfo = function() return "Item", state.candidate, 4, 60, 60, "Armor", "Plate", 1, "INVTYPE_HEAD" end
    local request = collect(ns, state.head)
    equal(request.candidate.item.link, state.head); equal(request.candidate.item.random_suffix_id, -12)
    equal(request.candidate.equip_location, "INVTYPE_HEAD")
end)

test("permanently uncached candidate has missing fields rather than fabricated metadata", function()
    local ns, state = setup(); state.infoPending = 100
    ns.StartExport("14624"); state:drain()
    equal(ns.lastExport.attempts, 6); equal(ns.lastExport.request.candidate.item, nil)
    assert(contains(ns.lastExport.request.snapshot.missing_fields, "candidate.item"))
    assert(contains(ns.lastExport.request.snapshot.missing_fields, "candidate.equip_location"))
end)

test("no default candidate when the chest is empty", function()
    local ns, state = setup(); state.inventory[5] = nil
    ns.StartExport("")
    equal(ns.lastExport.attempts, 1); equal(ns.lastExport.request.candidate.item, nil)
    assert(contains(ns.lastExport.request.snapshot.missing_fields, "candidate.item"))
end)

test("non-equippable candidate is explicitly unsupported without pointless retries", function()
    local ns, state = setup(); state.location = ""
    ns.StartExport("14624"); state:drain()
    equal(ns.lastExport.attempts, 1)
    assert(contains(ns.lastExport.request.snapshot.unsupported_features, "candidate_not_equippable"))
end)

test("missing timer ends pending collection immediately with an incomplete diagnostic", function()
    local ns, state = setup(); state.pending[1] = 100; C_Timer = nil
    ns.StartExport("14624")
    equal(ns.lastExport.attempts, 1)
    assert(contains(ns.lastExport.request.snapshot.unsupported_features, "item_retry_timer_unavailable"))
end)

test("missing or changed client metadata is recorded instead of guessed", function()
    local ns = setup(); GetBuildInfo = function() return "3.4.5", "12345", "today", 30405 end
    local request = collect(ns, "14624")
    equal(request.client.interface, 30405)
    assert(contains(request.snapshot.unsupported_features, "unrecognized_forever_client"))
    GetBuildInfo = nil; request = collect(ns, "14624")
    equal(request.client.build, nil)
    assert(contains(request.snapshot.missing_fields, "client.build"))
end)

test("missing time, race ID, or secret guard cannot become supported defaults", function()
    local ns = setup(); GetServerTime = nil; UnitRace = function() return "Human", "Human" end; issecretvalue = nil
    local request = collect(ns, "14624")
    equal(request.captured_at, nil); equal(request.character.race_id, nil)
    assert(contains(request.snapshot.missing_fields, "captured_at"))
    assert(contains(request.snapshot.missing_fields, "character.race_id"))
    assert(contains(request.snapshot.unsupported_features, "api_missing:issecretvalue"))
end)

test("combat interrupts retries, releases the collector, and never saves stale gear", function()
    local ns, state = setup(); state.combat = true
    assert(not ns.StartExport("14624")); equal(ns.lastExport, nil)
    state.combat = false; state.infoPending = 1
    assert(ns.StartExport("14624")); state.combat = true; state:tick()
    equal(ns.lastExport, nil); equal(#state.timers, 0)
    state.combat = false; assert(ns.StartExport("14624")); assert(ns.lastExport)
    ns = setup(); InCombatLockdown = function() return nil end
    assert(ns.StartExport("14624")); assert(ns.lastExport)
    ns = setup(); InCombatLockdown = nil
    assert(not ns.StartExport("14624")); equal(ns.lastExport, nil)
end)

test("session identity changes across addon reloads even with restored saved variables", function()
    local ns = setup(); ns.StartExport("14624")
    local previous = ns.lastExport.request
    ns = setup(NeedSimDB); ns.StartExport("14624")
    equal(previous.character.id, ns.lastExport.request.character.id)
    assert(previous.session_id ~= ns.lastExport.request.session_id)
    assert(ns.Identifier(ns.lastExport.request.request_id))
end)

test("slash commands, capability diagnostics, and copy window retain exact JSON", function()
    local ns, state = setup(); C_Item.RequestLoadItemDataByID = nil
    SlashCmdList.NEEDSIM("diagnostics")
    assert(table.concat(state.messages, "\n"):find("C_Item.RequestLoadItemDataByID: MISSING", 1, true))
    SlashCmdList.NEEDSIM("export " .. state.head)
    equal(ns.lastExport.request.candidate.item.link, state.head)
    equal(NeedSimDB.last_export_json, ns.lastExport.json)
    assert(not ns.lastExport.json:find("|", 1, true))
    local copied
    for _, frame in ipairs(state.frames) do if frame.edit then copied = frame.edit.text end end
    equal(copied, ns.lastExport.json)
    SlashCmdList.NEEDSIM("show"); SlashCmdList.NEEDSIM("help")
end)

test("bad candidates do not reserve the exporter or overwrite the last request", function()
    local ns = setup()
    for _, text in ipairs({ "0", "-1", "99999999999999999999999", "not an item" }) do
        assert(not ns.StartExport(text)); equal(ns.lastExport, nil)
    end
    assert(ns.StartExport("14624")); assert(ns.lastExport)
end)

test("copy UI failure does not discard the saved export", function()
    local ns = setup(); CreateFrame = function() error("UI unavailable") end
    assert(ns.StartExport("14624")); assert(ns.lastExport)
    equal(NeedSimDB.last_export_json, ns.lastExport.json)
end)

test("Forever and Retail manifests share modules with separate client metadata", function()
    local function read(name)
        local file = assert(io.open(directory .. "../NeedSim/" .. name)); local text = file:read("*a"); file:close(); return text
    end
    local toc = read("NeedSim.toc")
    equal(toc, read("NeedSim_Camelot.toc"))
    assert(toc:find("## Interface: 16001", 1, true))
    local modules = "API.lua\nJSON.lua\nCharacter.lua\nSnapshot.lua\nCore.lua\nRolls.lua\n"
    assert(toc:find(modules, 1, true))
    local retail = read("NeedSim_Mainline.toc")
    assert(retail:find("## Interface: 120105", 1, true))
    assert(retail:find("Retail UI test", 1, true))
    equal(retail:match("\n\n(.*)"), toc:match("\n\n(.*)"))
end)

test("Legacy selections retain their numeric identity and source", function()
    local ns,state = setup(); state.genericIDs = { 2 }
    local request = collect(ns)
    equal(request.snapshot.complete, true); equal(#request.character.talents, 2)
    equal(request.character.talents[2].kind, "legacy"); equal(request.character.talents[2].spell_id, 999999)
end)

test("an empty Legacy tree selects nothing; an empty class tree still fails with a reason", function()
    -- Forever 1.60.1: Generic config 1789396 lists trees 1118 (no nodes), 1187, 1188, 1189.
    local ns,state = setup(); state.genericIDs = { 2 }
    state.configs[2].treeIDs = { 2002, 2001 }; state.trees[2002] = {}
    local request = collect(ns)
    equal(request.snapshot.complete, true); equal(#request.character.talents, 2)
    ns,state = setup(); state.trees[1001] = {}
    request = collect(ns); equal(request.snapshot.complete, false)
    assert(contains(request.snapshot.unsupported_features, "trait_tree_unreadable"))
end)

test("missing, pending, empty, and staged trait configs cannot look like no talents", function()
    for _,change in ipairs({
        function() C_ClassTalents.GetActiveConfigID = nil end,
        function() C_Traits.GetConfigsByType = nil end,
        function(state) state.configs[1] = nil end,
        function(state) state.configs[1].treeIDs = {} end,
        function(state) state.trees[1001] = {} end,
        function(state) state.staged = true end,
        function() Enum = nil end,
        function(state) state.nodes[10].currentRank = 4 end,
        function(state) state.entries[20] = nil end,
    }) do
        local ns,state = setup(); change(state)
        equal(collect(ns).snapshot.complete, false)
    end
end)

test("nested restricted values and unknown skill signatures are rejected safely", function()
    local ns,state = setup(); state.secret = {}; state.nodes[10].activeEntry.entryID = state.secret
    local request = collect(ns)
    equal(request.snapshot.complete, false)
    assert(contains(request.snapshot.unsupported_features, "restricted_value:C_Traits.GetNodeInfo"))
    ns = setup(); C_SkillInfo.GetSkillLineInfoByID = function() return { skillRank = 300 } end
    request = collect(ns); equal(request.snapshot.complete, false)
    assert(contains(request.snapshot.unsupported_features, "unrecognized_skill_info_signature"))
end)

test("profession slots preserve holes and failed reads; weapon skills preserve base ranks", function()
    local ns = setup(); GetProfessions = function() return nil, 2 end
    C_SkillInfo.GetSkillLineInfoByID = function(id)
        if id == 43 then return "Schwerter", false, false, 237, 5, 5, 300 end
    end
    local request = collect(ns); equal(request.snapshot.complete, true)
    equal(#request.character.professions, 1); equal(request.character.professions[1].id, 164)
    equal(#request.character.weapon_skills, 1); equal(request.character.weapon_skills[1].rank, 237)
    GetProfessionInfo = function() error("unavailable") end
    equal(collect(ns).snapshot.complete, false)
end)

test("live Forever skill tables export the trained base rank; untrained lines are omitted", function()
    local ns = setup()
    C_SkillInfo.GetSkillLineInfoByID = function(id)
        if id == 43 then
            return { skillID = 43, name = "Swords", isHeader = false, isCollapsed = false, rank = 237, maxRank = 300,
                modifier = 5, tempPoints = 3, skillLineCategoryID = 6, parentSkillLineID = 0 }
        end
    end
    local request = collect(ns); equal(request.snapshot.complete, true)
    equal(#request.character.weapon_skills, 1)
    equal(request.character.weapon_skills[1].id, 43); equal(request.character.weapon_skills[1].rank, 237)
    for _, bad in ipairs({ { name = "Swords", isHeader = true, rank = 1, maxRank = 300 },
        { name = "Swords", isHeader = false, rank = 301, maxRank = 300 },
        { name = "Swords", isHeader = false, rank = 50, maxRank = 40 }, { name = "Swords", isHeader = false } }) do
        ns = setup(); C_SkillInfo.GetSkillLineInfoByID = function(id) if id == 43 then return bad end end
        request = collect(ns); equal(request.snapshot.complete, false)
        assert(contains(request.snapshot.unsupported_features, "unrecognized_skill_info_signature"))
    end
end)

test("unknown spell knowledge and non-Warrior levels stay explicit", function()
    local ns = setup(); C_SpellBook.IsSpellKnown = function() return nil end
    equal(collect(ns).snapshot.complete, false)
    ns = setup(); UnitLevel = function() return 59 end
    local request = collect(ns); equal(request.snapshot.complete, false)
    assert(contains(request.snapshot.unsupported_features, "level_60_only"))
end)

test("retries resample talents and learned options with the final gear", function()
    local ns,state = setup(); state.infoPending = 1
    ns.StartExport("14624"); state.nodes[10].ranksPurchased = 2; state.nodes[10].currentRank = 2
    C_SpellBook.IsSpellKnown = function() return true end
    state:drain(); equal(ns.lastExport.request.character.talents[1].rank, 2)
    equal(ns.lastExport.request.character.warrior.has_battle_shout_rank_7, true)
end)

test("bag export scans equippable items, preserves enchants, skips non-gear, and retries pending items", function()
    local ns, state = setup()
    local enchantedChest = "|cff0070dd|Hitem:12618:1891:0:0:0:0:0:0:60|h[Enchanted Thorium Breastplate]|h|r"
    local shirt = "|cffffffff|Hitem:4330:0:0:0:0:0:0:0:60|h[Stylish Red Shirt]|h|r"
    local potion = "|cffffffff|Hitem:13442:0:0:0:0:0:0:0:60|h[Mighty Rage Potion]|h|r"
    local ring = "|cffa335ee|Hitem:18821:0:0:0:0:0:0:0:60|h[Quick Strike Ring]|h|r"
    state.bags[0] = {
        slots = 4,
        [1] = { id = 12618, link = enchantedChest },
        [2] = { id = 4330, link = shirt },
        [3] = { id = 13442, link = potion },
    }
    state.bags[1] = {
        slots = 2,
        [2] = { id = 18821, link = ring },
    }
    state.bagPending["1:2"] = 1
    state.itemLocations[enchantedChest] = "INVTYPE_CHEST"
    state.itemLocations[shirt] = "INVTYPE_BODY"
    state.itemLocations[potion] = ""
    state.itemLocations[ring] = "INVTYPE_FINGER"
    assert(ns.StartBagExport())
    state:drain()
    local req = ns.lastExport.request
    equal(req.snapshot.complete, true)
    equal(req.trigger.type, "bags")
    equal(#req.character.bag_items, 2)
    equal(req.character.bag_items[1].id, 12618)
    equal(req.character.bag_items[1].enchant_id, 1891)
    equal(req.character.bag_items[2].id, 18821)
    equal(ns.lastExport.attempts, 2)
    -- Missing C_Container leaves snapshot incomplete with character.bag_items missing.
    local ns2 = setup()
    _G.C_Container = nil
    assert(ns2.StartBagExport())
    local req2 = ns2.lastExport.request
    equal(req2.snapshot.complete, false)
    assert(contains(req2.snapshot.missing_fields, "character.bag_items"))
end)

assert(loadfile(directory .. "rolls.lua"))(setup, test, equal, contains)
assert(loadfile(directory .. "retail.lua"))(setup, test, equal, contains)

io.write(string.format("Passed %d addon fixture checks (%s).\n", count, _VERSION))
