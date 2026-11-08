local _, NS = ...

-- Numeric SkillLine IDs; no localized names are used for identity. The client
-- signatures below remain subject to the live acceptance checklist. Every class
-- reads the same list and keeps the lines its character actually has. Wands
-- (needed by priests, mages and warlocks) are absent because no pinned source
-- gives their client SkillLine ID; wand candidates stay unsupported until the
-- live-client checklist confirms it. worker/export.go keeps the matching ID-to-name
-- map, and a Go contract test requires the two to list the same IDs.
NS.WEAPON_SKILL_IDS = { 43, 44, 45, 46, 54, 55, 136, 160, 172, 173, 176, 226, 229, 473 }
local weaponIDs = NS.WEAPON_SKILL_IDS

local function list(value, maximum)
    if type(value) ~= "table" or #value > maximum then return false end
    local count = 0
    for key in pairs(value) do
        if not NS.Integer(key, 1, #value) then return false end
        count = count + 1
    end
    return count == #value
end

-- Class options are the learned choices of the character that a specialization's
-- native options need; the simulation assumptions (a Paladin's aura, a Hunter's
-- quiver bonus, a Feral Druid's toggles) are dashboard settings, not collected here.
-- A class with no entry emits no options block and is not marked incomplete: the
-- worker decides, per specialization, what it still needs (chunks 23-25 add entries
-- next to the spec that requires them).
NS.ClassOptions = {}

function NS.ClassOptions.WARRIOR(character, read, absent)
    local shout = read("C_SpellBook.IsSpellKnown", 25289)
    if shout and type(shout[1]) == "boolean" then
        character.warrior = { has_battle_shout_rank_7 = shout[1] }
    else absent("character.warrior.has_battle_shout_rank_7") end
end

-- The spells a pet's training is read from; the IDs are the engine's (worker/hunter.go keeps the
-- same lists, and a Go test requires them to match).
NS.PET_COBRA_REFLEXES = 25077
NS.PET_AGGRESSION_SPELLS = { 6311, 6314, 6315, 6316, 6317 }
NS.PET_ATTACK_SPEED_SPELLS = { 1263099, 1263100, 1263102, 1263104, 1263107, 1263109, 1263110, 1263113, 1263114 }

-- A Hunter's ammunition, quiver and pet are character state the engine's options need.
-- The ammo is the item in the ammo slot (0) and the quiver is whichever of the four bag
-- slots holds one (inventory slots 20-23): the addon reports the item IDs and the worker
-- decides which are quivers. The pet family is the name the client reports for the summoned
-- pet ("" when none is out); it is localized, so the worker only understands what it can
-- match and says so otherwise. Slot numbers and these calls are provisional until the
-- live checklist runs.
function NS.ClassOptions.HUNTER(character, read, absent)
    local options, complete = {}, true
    local function itemID(slot, path)
        local id = read("GetInventoryItemID", "player", slot)
        if id and (id[1] == nil or NS.Integer(id[1], 1)) then return id[1] or 0 end
        absent(path)
        complete = false
    end
    options.ammo_item_id = itemID(0, "character.hunter.ammo_item_id")
    options.bag_item_ids = NS.Array()
    for index, slot in ipairs({ 20, 21, 22, 23 }) do
        options.bag_item_ids[index] = itemID(slot, "character.hunter.bag_item_ids")
    end
    local exists = read("UnitExists", "pet")
    if not exists or type(exists[1]) ~= "boolean" then
        absent("character.hunter.pet_family")
        complete = false
    elseif exists[1] then
        local family = read("UnitCreatureFamily", "pet")
        if family and type(family[1]) == "string" and family[1] ~= "" then options.pet_family = family[1]
        else absent("character.hunter.pet_family"); complete = false end
        -- What Beast Training taught the pet, from its spell book. The spell bank argument is the
        -- retail enum when the client has it and the classic pet flag otherwise: unverified live.
        local bank = Enum and Enum.SpellBookSpellBank and Enum.SpellBookSpellBank.Pet or true
        local function petKnows(spellID)
            local known = read("C_SpellBook.IsSpellKnown", spellID, bank)
            if known and type(known[1]) == "boolean" then return known[1] end
            absent("character.hunter.pet_training")
            complete = false
        end
        local cobra = petKnows(NS.PET_COBRA_REFLEXES)
        local aggression = 0
        for rank, spellID in ipairs(NS.PET_AGGRESSION_SPELLS) do
            if petKnows(spellID) then aggression = rank end
        end
        local speed = 0
        for _, spellID in ipairs(NS.PET_ATTACK_SPEED_SPELLS) do
            if speed == 0 and petKnows(spellID) then speed = spellID end
        end
        if complete then
            options.pet_training = { cobra_reflexes = cobra, pet_aggression = aggression, attack_speed_spell_id = speed }
        end
    else options.pet_family = "" end
    if complete then character.hunter = options end
end

-- CollectCharacter reads the class-independent state (talents, professions,
-- weapon skills) for every class, then the class's own options if it has any.
function NS.CollectCharacter(character, read, miss, unsupported)
    local function absent(path, reason)
        miss(path)
        if reason then unsupported(reason) end
    end
    if character.level ~= 60 then unsupported("level_60_only") end

    local configs, active = {}, read("C_ClassTalents.GetActiveConfigID")
    if active and NS.Integer(active[1], 1) then configs[1] = { active[1], "class" }
    else absent("character.talents") end
    -- Generic configs contain Legacy trees. Do not walk inactive Combat
    -- loadouts, which would merge mutually exclusive character builds.
    local genericType = Enum and Enum.TraitConfigType and Enum.TraitConfigType.Generic
    if not NS.Integer(genericType, 1) then
        absent("character.talents.legacy", "trait_config_enum_unavailable")
    else
        local generic = read("C_Traits.GetConfigsByType", genericType)
        if not generic or not list(generic[1], 16) then absent("character.talents.legacy")
        else
            for _, id in ipairs(generic[1]) do
                if NS.Integer(id, 1) and (not active or id ~= active[1]) then
                    configs[#configs + 1] = { id, "legacy" }
                else absent("character.talents.legacy", "invalid_generic_trait_config") end
            end
        end
    end
    local seen = {}
    for _, config in ipairs(configs) do
        local info = read("C_Traits.GetConfigInfo", config[1])
        local staged = read("C_Traits.ConfigHasStagedChanges", config[1])
        if not staged or staged[1] ~= false then absent("character.talents", "trait_changes_uncommitted") end
        if not info or type(info[1]) ~= "table" or not list(info[1].treeIDs, 16) or #info[1].treeIDs == 0 then
            absent("character.talents", "trait_config_unreadable")
        else
            for _, treeID in ipairs(info[1].treeIDs) do
                local nodes = NS.Integer(treeID, 1) and read("C_Traits.GetTreeNodes", treeID)
                -- Forever 1.60.1's Generic config lists a Legacy tree with no
                -- nodes (1118 beside 1187-1189): nothing in it can be selected.
                -- An empty class tree is still a failed read.
                if not nodes or not list(nodes[1], 512) or (#nodes[1] == 0 and config[2] ~= "legacy") then
                    absent("character.talents", "trait_tree_unreadable")
                else
                    for _, nodeID in ipairs(nodes[1]) do
                        local data = NS.Integer(nodeID, 1) and read("C_Traits.GetNodeInfo", config[1], nodeID)
                        local node = data and data[1]
                        if type(node) ~= "table" or not NS.Integer(node.ranksPurchased, 0, 9)
                            or not NS.Integer(node.currentRank, 0, 9) then
                            absent("character.talents", "unrecognized_trait_node")
                        else
                            if node.currentRank ~= node.ranksPurchased then
                                absent("character.talents", "granted_trait_ranks_unsupported")
                            end
                            if node.ranksPurchased > 0 then
                                local entryID = type(node.activeEntry) == "table" and node.activeEntry.entryID
                                local entry = NS.Integer(entryID, 1) and read("C_Traits.GetEntryInfo", config[1], entryID)
                                local definitionID = entry and type(entry[1]) == "table" and entry[1].definitionID
                                local definition = NS.Integer(definitionID, 1) and read("C_Traits.GetDefinitionInfo", definitionID)
                                local spellID = definition and type(definition[1]) == "table" and definition[1].spellID
                                local key = tostring(treeID) .. ":" .. tostring(nodeID)
                                if not NS.Integer(spellID, 1) or seen[key] or #character.talents >= 512 then
                                    absent("character.talents", "invalid_or_duplicate_trait_selection")
                                else
                                    seen[key] = true
                                    character.talents[#character.talents + 1] = { kind = config[2], tree_id = treeID,
                                        node_id = nodeID, definition_id = definitionID, spell_id = spellID, rank = node.ranksPurchased }
                                end
                            end
                        end
                    end
                end
            end
        end
    end

    local professions = read("GetProfessions")
    if not professions then absent("character.professions")
    else
        local seenProfessions = {}
        for index = 1, 2 do
            local skillIndex = professions[index]
            if skillIndex ~= nil then
                local info = NS.Integer(skillIndex, 1) and read("GetProfessionInfo", skillIndex)
                local id, rank = info and info[7], info and info[3]
                if not NS.Integer(id, 1) or not NS.Integer(rank, 1, 300) or seenProfessions[id] then
                    absent("character.professions")
                else
                    seenProfessions[id] = true
                    character.professions[#character.professions + 1] = { id = id, rank = rank }
                end
            end
        end
    end

    for _, id in ipairs(weaponIDs) do
        local info = read("C_SkillInfo.GetSkillLineInfoByID", id)
        local skill = info and info[1]
        if not info then absent("character.weapon_skills")
        elseif type(skill) == "table" then
            -- Forever 1.60.1 (build 70790) returns one table and nothing for an
            -- untrained line. rank is the trained base; modifier and tempPoints
            -- hold bonuses and are not exported.
            if not NS.Text(skill.name, 256) or skill.isHeader ~= false or not NS.Integer(skill.rank, 1, 300)
                or not NS.Integer(skill.maxRank, skill.rank, 300) then
                absent("character.weapon_skills", "unrecognized_skill_info_signature")
            else
                character.weapon_skills[#character.weapon_skills + 1] = { id = id, rank = skill.rank }
            end
        elseif skill ~= nil then
            -- C_SkillInfo's relocated Classic tuple: name, header, expanded,
            -- rank, temporary points, modifier, max rank. Unknown shapes fail.
            if not NS.Text(info[1], 256) or info[2] ~= false or not NS.Integer(info[4], 1, 300)
                or not NS.Integer(info[7], info[4], 300) then
                absent("character.weapon_skills", "unrecognized_skill_info_signature")
            else
                character.weapon_skills[#character.weapon_skills + 1] = { id = id, rank = info[4] }
            end
        end
    end
    -- Base ranks exclude race/gear/temporary modifiers: the engine adds them.
    if #character.weapon_skills == 0 then absent("character.weapon_skills") end
    local options = character.class and NS.ClassOptions[character.class]
    if options then options(character, read, absent) end
end
