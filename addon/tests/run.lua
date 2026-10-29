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

if arg[1] == "--export" then
    local ns, state = setup()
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
    for _, link in ipairs({ "item:0", "item:-1", "item:1:-1", "spell:1", "junkitem:1", "item:1|h", "item:1:x" }) do
        assert(not ns.ParseItem(link), link)
    end
end)

test("localized character, explicit slots, default test chest, and deferred data", function()
    local ns, state = setup()
    local request, retry = collect(ns)
    equal(retry, false); equal(request.character.id, "Player-1-ABC123")
    equal(request.character.class, "WARRIOR"); equal(request.character.race_id, 1)
    equal(request.character.faction, "alliance"); equal(request.character.level, 60)
    equal(request.client.build, 69893); equal(request.client.interface, 16001)
    equal(request.character.equipment.head.item.link, state.head)
    equal(request.character.equipment.shirt.status, "empty")
    equal(request.candidate.item.link, state.chest); equal(request.candidate.equip_location, "INVTYPE_CHEST")
    equal(request.trigger.type, "need"); equal(request.trigger.roll_id, 0)
    equal(request.snapshot.complete, false); equal(#request.snapshot.missing_fields, 3)
    equal(ns.Encode(request.character.talents), "[]")
    equal(ns.Encode(request.character.professions), "[]"); equal(ns.Encode(request.character.weapon_skills), "[]")
    for _, field in ipairs({ "talents", "professions", "weapon_skills" }) do
        assert(contains(request.snapshot.missing_fields, "character." .. field))
    end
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
    local ns = setup(); GetBuildInfo = function() return "12.0.1", "12345", "today", 120001 end
    local request = collect(ns, "14624")
    equal(request.client.interface, 120001)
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

test("both manifests use the same module order and Forever interface", function()
    local function read(name)
        local file = assert(io.open(directory .. "../NeedSim/" .. name)); local text = file:read("*a"); file:close(); return text
    end
    local toc = read("NeedSim.toc")
    equal(toc, read("NeedSim_Camelot.toc"))
    assert(toc:find("## Interface: 16001", 1, true))
    assert(toc:find("API.lua\nJSON.lua\nSnapshot.lua\nCore.lua", 1, true))
end)

io.write(string.format("Passed %d addon fixture checks (%s).\n", count, _VERSION))
