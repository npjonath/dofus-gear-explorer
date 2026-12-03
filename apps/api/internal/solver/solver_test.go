package solver

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"dofusdb/api/internal/engine"
	"dofusdb/api/internal/game"
	"dofusdb/api/internal/gametest"
)

func newEngine() *engine.Engine { return engine.New(game.NewCatalog(gametest.Dataset())) }

func TestSolveMeetsConstraints(t *testing.T) {
	eng := newEngine()
	req := Request{
		Character:   engine.Character{Level: 200},
		Constraints: []Constraint{{StatID: game.StatAP, Op: "gte", Value: 9}},
		Maximize:    []Weight{{StatID: game.StatStrength, Weight: 1}},
	}
	resp, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Solutions) == 0 || !resp.Solutions[0].Feasible {
		t.Fatalf("expected a feasible solution, got %+v", resp.Solutions)
	}
	best := resp.Solutions[0]
	res := eng.Evaluate(engine.Build{Character: req.Character, Items: best.Items}, "fr")
	if !res.Valid {
		t.Errorf("best solution is not a valid build: %+v %+v", res.Issues, res.Conditions)
	}
	if res.Stats[game.StatAP] < 9 {
		t.Errorf("AP = %d, want at least 9", res.Stats[game.StatAP])
	}
	// The whole set (+50 Strength, +1 AP) beats the conditioned hat's AP.
	if res.Stats[game.StatStrength] != 180 {
		t.Errorf("Strength = %d, want 180 (items %v)", res.Stats[game.StatStrength], best.Items)
	}

	again, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resp.Solutions, again.Solutions) {
		t.Error("the same request should give the same solutions")
	}
}

func TestSolveRespectsLevelLocksAndExclusions(t *testing.T) {
	eng := newEngine()
	resp, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 70},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
		Locked:    map[string]int{"dofus1": 51},
		Excluded:  []int{30},
	})
	if err != nil {
		t.Fatal(err)
	}
	items := resp.Solutions[0].Items
	if items["dofus1"] != 51 {
		t.Errorf("locked trophy was replaced: %v", items)
	}
	for position, id := range items {
		if id == 30 {
			t.Errorf("excluded amulet used at %s", position)
		}
		// A locked item is the player's choice and stays, whatever its level.
		if it := eng.Catalog.ItemByID[id]; position != "dofus1" && it.Level > 70 {
			t.Errorf("%s is above the character level", it.Name.Get("fr"))
		}
	}
}

func TestSolveReportsUnmetConstraints(t *testing.T) {
	eng := newEngine()
	resp, err := Solve(context.Background(), eng, Request{
		Character:   engine.Character{Level: 200},
		Constraints: []Constraint{{StatID: game.StatAP, Op: "gte", Value: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Solutions) == 0 || resp.Solutions[0].Feasible || !reflect.DeepEqual(resp.Solutions[0].Unmet, []int{0}) {
		t.Errorf("expected an infeasible best effort, got %+v", resp.Solutions)
	}
}

func TestSolveNeedsCriteria(t *testing.T) {
	_, err := Solve(context.Background(), newEngine(), Request{Character: engine.Character{Level: 200}})
	if !errors.Is(err, ErrNothingToSearch) {
		t.Errorf("err = %v, want ErrNothingToSearch", err)
	}
}

func TestSolveHandsOutAllowedExos(t *testing.T) {
	eng := newEngine()
	req := Request{
		Character:   engine.Character{Level: 200},
		Constraints: []Constraint{{StatID: game.StatAP, Op: "gte", Value: 10}},
		Maximize:    []Weight{{StatID: game.StatStrength, Weight: 1}},
	}
	without, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	if without.Solutions[0].Feasible {
		t.Fatal("10 AP should be out of reach without an exo")
	}

	req.Forge = ForgeOptions{Exos: []int{game.StatAP}}
	with, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	best := with.Solutions[0]
	if !best.Feasible {
		t.Fatalf("10 AP should be reachable with one AP exo: %+v", best)
	}
	exos := 0
	for position, mods := range best.Mods {
		for _, exo := range mods.Exos {
			exos++
			item := eng.Catalog.ItemByID[best.Items[position]]
			if exo.StatID != game.StatAP || exo.Value != 1 || !engine.ForgeableSlots[item.Slot] || hasStat(item, game.StatAP) {
				t.Errorf("bad exo %+v on %s", exo, item.Name.Get("fr"))
			}
		}
	}
	if exos != 1 {
		t.Errorf("exos handed out = %d, want 1", exos)
	}
	res := eng.Evaluate(engine.Build{Character: req.Character, Items: best.Items, Mods: best.Mods}, "fr")
	if !res.Valid || res.Stats[game.StatAP] < 10 {
		t.Errorf("valid %v, AP %d, issues %+v", res.Valid, res.Stats[game.StatAP], res.Issues)
	}
}

// An exo goes to an item that lacks the stat. An item that already gives MP
// is no home for the MP exo, even without a rune: counting it as one made the
// search keep a rune that the exo then took away.
func TestSolveKeepsAnItemForEachExo(t *testing.T) {
	const belt, boots, cloakWithMP, cloak, rataFo = 70, 71, 72, 73, 900
	ds := gametest.Dataset()
	ds.Types = append(ds.Types,
		game.ItemType{ID: 10, SuperTypeID: 4, Slot: game.SlotBelt, Name: game.Texts{"fr": "Ceinture"}},
		game.ItemType{ID: 11, SuperTypeID: 5, Slot: game.SlotBoots, Name: game.Texts{"fr": "Bottes"}},
		game.ItemType{ID: 17, SuperTypeID: 11, Slot: game.SlotCloak, Name: game.Texts{"fr": "Cape"}},
	)
	gear := func(id, typeID int, slot game.Slot, name string, effects ...game.ItemEffect) game.Item {
		return game.Item{
			ID: id, TypeID: typeID, Slot: slot, Level: 200, IconID: id,
			Name: game.Texts{"fr": name}, Description: game.Texts{}, Effects: effects,
		}
	}
	line := func(effectID, statID, value int) game.ItemEffect {
		return game.ItemEffect{EffectID: effectID, Kind: game.EffectStat, StatID: statID, Min: value, Max: value}
	}
	ds.Items = append(ds.Items,
		gear(belt, 10, game.SlotBelt, "Ceinture d'Essai", line(gametest.EffectVitality, game.StatVitality, 100)),
		gear(boots, 11, game.SlotBoots, "Bottes d'Essai", line(gametest.EffectVitality, game.StatVitality, 100)),
		// Neither cloak has room for the rune; only the second can take the exo.
		gear(cloakWithMP, 17, game.SlotCloak, "Cape Rapide", line(gametest.EffectStrength, game.StatStrength, 25), line(128, game.StatMP, 1)),
		gear(cloak, 17, game.SlotCloak, "Cape d'Essai", line(gametest.EffectStrength, game.StatStrength, 24)),
	)
	ds.Runes = append(ds.Runes,
		game.Rune{ID: rataFo, EffectID: gametest.EffectStrength, StatID: game.StatStrength, Value: 20, Density: 80, Name: game.Texts{"fr": "Rune Rata Fo"}},
	)
	eng := engine.New(game.NewCatalog(ds))
	out, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
		// Only the items above can be forged.
		Excluded: []int{10, 11, 12, 30, 40},
		Forge:    ForgeOptions{Exos: []int{game.StatMP}, Transcendence: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	best := out.Solutions[0]
	if best.Items["cloak"] != cloak {
		t.Fatalf("cloak = %d, want %d: the other one cannot take the MP exo", best.Items["cloak"], cloak)
	}
	for _, position := range []string{"belt", "boots"} {
		if mods := best.Mods[position]; mods == nil || mods.Transcendence != rataFo || len(mods.Exos) != 0 {
			t.Errorf("%s holds %+v, want the rune and no exo", position, mods)
		}
	}
	if mods := best.Mods["cloak"]; mods == nil || len(mods.Exos) != 1 || mods.Exos[0].StatID != game.StatMP {
		t.Errorf("cloak holds %+v, want the MP exo", mods)
	}
	res := eng.Evaluate(engine.Build{Character: best.Character, Items: best.Items, Mods: best.Mods}, "fr")
	if !res.Valid || !best.Feasible {
		t.Errorf("valid %v, feasible %v, issues %+v", res.Valid, best.Feasible, res.Issues)
	}
}

// Exos take different items: two that only the same item can hold leave one
// without a home.
func TestUnhostedExos(t *testing.T) {
	for _, tc := range []struct {
		name  string
		exos  int
		hosts [1 << maxExos]int
		want  int
	}{
		{"no exo", 0, [8]int{0: 9}, 0},
		{"an item for each", 2, [8]int{0b01: 1, 0b10: 1}, 0},
		{"one item for both", 2, [8]int{0b11: 1}, 1},
		{"two items, both for the first only", 2, [8]int{0b01: 2}, 1},
		{"no item at all", 3, [8]int{0: 5}, 3},
		{"three exos, the third has no home", 3, [8]int{0b011: 4}, 1},
		{"three exos sharing three items", 3, [8]int{0b111: 1, 0b011: 1, 0b100: 1}, 0},
	} {
		if got := unhosted(tc.exos, &tc.hosts); got != tc.want {
			t.Errorf("%s: unhosted = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestSolveWearsAtMostOnePrysmaradite(t *testing.T) {
	ds := gametest.Dataset()
	ds.Types = append(ds.Types, game.ItemType{
		ID: game.TypePrysmaradite, SuperTypeID: 13, Slot: game.SlotDofus, Name: game.Texts{"fr": "Prysmaradite"},
	})
	// Three prysmaradites, each better than any trophy: the search would wear
	// all three if nothing stopped it.
	for _, id := range []int{70, 71, 72} {
		ds.Items = append(ds.Items, game.Item{
			ID: id, TypeID: game.TypePrysmaradite, Slot: game.SlotDofus, Level: 200, IconID: id,
			Name: game.Texts{"fr": "Prysma d'Essai"}, Description: game.Texts{},
			Effects: []game.ItemEffect{{
				EffectID: gametest.EffectStrength, Kind: game.EffectStat, StatID: game.StatStrength, Min: 500, Max: 500,
			}},
		})
	}
	eng := engine.New(game.NewCatalog(ds))
	req := Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
	}
	resp, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, sol := range resp.Solutions {
		for position, id := range sol.Items {
			if eng.Catalog.ItemByID[id].TypeID == game.TypePrysmaradite && position != game.PrysmaraditePosition {
				t.Errorf("prysmaradite %d at %s", id, position)
			}
		}
	}
	best := resp.Solutions[0]
	if eng.Catalog.ItemByID[best.Items["dofus1"]].TypeID != game.TypePrysmaradite {
		t.Errorf("the best stuff should wear one prysmaradite in the first position: %v", best.Items)
	}
	if res := eng.Evaluate(engine.Build{Character: req.Character, Items: best.Items}, "fr"); !res.Valid {
		t.Errorf("best stuff is not valid: %+v", res.Issues)
	}
}

func TestSolvePrefersWhatServesTheRequestOverItemLevel(t *testing.T) {
	// The level-80 ring brings 40 Strength, the level-190 one takes 10 away:
	// a level-200 character wears the weaker-levelled ring.
	eng := newEngine()
	resp, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	items := resp.Solutions[0].Items
	if items["ring1"] != 11 && items["ring2"] != 11 {
		t.Errorf("the level-80 ring with the most Strength should be worn: %v", items)
	}
	for position, id := range items {
		if id == 12 {
			t.Errorf("the level-190 ring that lowers Strength is worn at %s", position)
		}
	}
}

func TestSolveFillsEverySlotItCan(t *testing.T) {
	eng := newEngine()
	// Only Wisdom is asked for. The trophies give none, yet the Dofus slots
	// must still be filled with the best of what is left.
	resp, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatWisdom, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	items := resp.Solutions[0].Items
	worn := map[int]bool{}
	for _, id := range items {
		worn[id] = true
	}
	if !worn[50] || !worn[51] {
		t.Errorf("both trophies should be worn even though they give no Wisdom: %v", items)
	}
	if items["ring1"] == 0 || items["ring2"] == 0 || items["amulet"] == 0 {
		t.Errorf("rings and amulet should be filled: %v", items)
	}
	// The only hat breaks its own condition with this stuff's AP: the slot
	// stays empty rather than making the stuff invalid.
	res := eng.Evaluate(engine.Build{Character: engine.Character{Level: 200}, Items: items}, "fr")
	if !res.Valid {
		t.Errorf("filling slots must not cost validity: %+v %+v", res.Issues, res.Conditions)
	}
}

func TestSolvePicksRunesThatFit(t *testing.T) {
	const taFo, rataFo = 900, 901
	ds := gametest.Dataset()
	ds.Runes = append(ds.Runes,
		game.Rune{ID: taFo, EffectID: gametest.EffectStrength, StatID: game.StatStrength, Value: 10, Density: 40, Name: game.Texts{"fr": "Rune Ta Fo"}},
		game.Rune{ID: rataFo, EffectID: gametest.EffectStrength, StatID: game.StatStrength, Value: 20, Density: 80, Name: game.Texts{"fr": "Rune Rata Fo"}},
	)
	eng := engine.New(game.NewCatalog(ds))
	req := Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
		Forge:     ForgeOptions{Transcendence: true},
	}
	out, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	best := out.Solutions[0]
	res := eng.Evaluate(engine.Build{Character: best.Character, Items: best.Items, Mods: best.Mods}, "fr")
	if !res.Valid {
		t.Fatalf("issues %+v", res.Issues)
	}
	// A line of more than 21 Strength only has room for the light rune; an
	// item without Strength takes the heavy one.
	light, heavy := 0, 0
	for position, mods := range best.Mods {
		item := eng.Catalog.ItemByID[best.Items[position]]
		strength := 0
		for _, e := range item.Effects {
			if e.StatID == game.StatStrength {
				strength += e.Max
			}
		}
		switch {
		case strength > 21 && mods.Transcendence == taFo:
			light++
		case strength <= 21 && mods.Transcendence == rataFo:
			heavy++
		default:
			t.Errorf("%s (%d Strength) holds rune %d", item.Name.Get("fr"), strength, mods.Transcendence)
		}
	}
	if light == 0 || heavy == 0 {
		t.Errorf("light runes %d, heavy runes %d, want both", light, heavy)
	}
}

func TestSolveWearsRequiredItems(t *testing.T) {
	eng := newEngine()
	// Three rings are required for two ring positions: the first two are
	// worn, the third is reported. The ring kept at ring1 gives way.
	req := Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
		Required:  []int{12, 10, 11, 12, 99999},
		Locked:    map[string]int{"ring1": 11, "amulet": 30},
	}
	out, err := Solve(context.Background(), eng, req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Unplaced, []int{11}) {
		t.Errorf("unplaced = %v, want [11]", out.Unplaced)
	}
	for _, sol := range out.Solutions {
		if sol.Items["ring1"] != 12 || sol.Items["ring2"] != 10 || sol.Items["amulet"] != 30 {
			t.Errorf("items = %v", sol.Items)
		}
	}

	out, err = Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Unplaced == nil || len(out.Unplaced) != 0 {
		t.Errorf("unplaced = %#v, want an empty list", out.Unplaced)
	}
}

func TestSolveRanksWhatItMaximizes(t *testing.T) {
	// 100 Strength weigh 100 and 60 Wisdom weigh 180: with equal shares the
	// Wisdom amulet wins, so only the order can put the Strength one first.
	const strong, wise = 70, 71
	ds := gametest.Dataset()
	amulet := func(id int, name string, effectID, statID, value int) game.Item {
		return game.Item{
			ID: id, TypeID: 1, Slot: game.SlotAmulet, Level: 200, IconID: id,
			Name: game.Texts{"fr": name}, Description: game.Texts{},
			Effects: []game.ItemEffect{{EffectID: effectID, Kind: game.EffectStat, StatID: statID, Min: value, Max: value}},
		}
	}
	ds.Items = append(ds.Items,
		amulet(strong, "Amulette Forte", gametest.EffectStrength, game.StatStrength, 100),
		amulet(wise, "Amulette Sage", gametest.EffectWisdom, game.StatWisdom, 60),
	)
	eng := engine.New(game.NewCatalog(ds))
	worn := func(first, second int) int {
		t.Helper()
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200},
			Maximize:  []Weight{{StatID: first, Weight: 1}, {StatID: second, Weight: 1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.Solutions[0].Items["amulet"]
	}
	if got := worn(game.StatStrength, game.StatWisdom); got != strong {
		t.Errorf("Strength first: amulet %d, want %d", got, strong)
	}
	if got := worn(game.StatWisdom, game.StatStrength); got != wise {
		t.Errorf("Wisdom first: amulet %d, want %d", got, wise)
	}
}

func TestSolveReachesDamageGoals(t *testing.T) {
	const bow = 90
	ds := gametest.Dataset()
	ds.Types = append(ds.Types, game.ItemType{ID: 2, SuperTypeID: 2, Slot: game.SlotWeapon, Name: game.Texts{"fr": "Arc"}})
	ds.Items = append(ds.Items, game.Item{
		ID: bow, TypeID: 2, Slot: game.SlotWeapon, Level: 100, IconID: bow,
		Name: game.Texts{"fr": "Arc d'Essai"}, Description: game.Texts{},
		Weapon:  &game.WeaponInfo{APCost: 4, RangeMin: 2, RangeMax: 6, CritChance: 10, CritBonus: 5},
		Effects: []game.ItemEffect{{EffectID: 97, Kind: game.EffectWeapon, StatID: -1, Min: 10, Max: 20}},
	})
	eng := engine.New(game.NewCatalog(ds))
	solve := func(goal DamageGoal) *Response {
		t.Helper()
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200}, AutoPoints: true, Damage: []DamageGoal{goal},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// The bow averages 15: with the points in Strength and the Strength gear
	// it passes 60, and the stuff has to wear it.
	best := solve(DamageGoal{Kind: "weapon", ID: bow, Value: 60}).Solutions[0]
	if !best.Feasible || best.Items["weapon"] != bow || len(best.Damage) != 1 || best.Damage[0] < 60 {
		t.Fatalf("weapon goal: %+v", best)
	}
	if best.Character.Base["strength"] == 0 {
		t.Errorf("the points should go to Strength: %v", best.Character.Base)
	}
	// What the solver reports is what the engine computes on the stuff.
	res := eng.Evaluate(engine.Build{Character: best.Character, Items: best.Items, Mods: best.Mods}, "")
	hit := engine.WeaponSpec(eng.Catalog.ItemByID[bow], engine.WeaponOptions{Mastery: true}).Total(func(id int) int { return res.Stats[id] })
	if got := (hit.Min + hit.Max) / 2; got != best.Damage[0] {
		t.Errorf("reported %d, engine %d", best.Damage[0], got)
	}

	// A critical hit counts the bow's bonus; a value out of reach is reported.
	crit := solve(DamageGoal{Kind: "weapon", ID: bow, Measure: MeasureCrit, Value: 100000}).Solutions[0]
	if crit.Feasible || !reflect.DeepEqual(crit.UnmetDamage, []int{0}) || crit.Damage[0] <= best.Damage[0] {
		t.Errorf("unreachable critical goal: feasible %v, unmet %v, damage %v", crit.Feasible, crit.UnmetDamage, crit.Damage)
	}

	// A spell goal uses the grade of the character's level.
	spell := solve(DamageGoal{Kind: "spell", ID: gametest.SpellEarth, Value: 100}).Solutions[0]
	if !spell.Feasible || spell.Damage[0] < 100 {
		t.Errorf("spell goal: %+v", spell)
	}

	for _, bad := range []DamageGoal{
		{Kind: "weapon", ID: 40, Value: 10},                               // a hat
		{Kind: "spell", ID: 99999, Value: 10},                             // unknown
		{Kind: "spell", ID: gametest.SpellEarth, Value: 0},                // no value
		{Kind: "spell", ID: gametest.SpellEarth, Range: "far", Value: 10}, // bad range
		{Kind: "armes", ID: bow, Value: 10},                               // bad kind
	} {
		_, err := Solve(context.Background(), eng, Request{Character: engine.Character{Level: 200}, Damage: []DamageGoal{bad}})
		if !errors.Is(err, ErrBadDamageGoal) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
}

// forgeDataset adds Critical, three forgeable items and runes to the shared
// dataset: a Critical rune and a Strength rune compete for the same items.
func forgeDataset() *game.Dataset {
	ds := gametest.Dataset()
	ds.Stats = append(ds.Stats, game.Stat{
		ID: game.StatCritical, Key: "criticalHit", CategoryID: 2, Order: 18, Weight: 10, Label: game.Texts{"fr": "Critique"},
	})
	ds.Types = append(ds.Types,
		game.ItemType{ID: 10, SuperTypeID: 4, Slot: game.SlotBelt, Name: game.Texts{"fr": "Ceinture"}},
		game.ItemType{ID: 11, SuperTypeID: 5, Slot: game.SlotBoots, Name: game.Texts{"fr": "Bottes"}},
		game.ItemType{ID: 17, SuperTypeID: 11, Slot: game.SlotCloak, Name: game.Texts{"fr": "Cape"}},
	)
	gear := func(id, typeID int, slot game.Slot, name string, effects ...game.ItemEffect) game.Item {
		return game.Item{
			ID: id, TypeID: typeID, Slot: slot, Level: 200, IconID: id,
			Name: game.Texts{"fr": name}, Description: game.Texts{}, Effects: effects,
		}
	}
	vitality := game.ItemEffect{EffectID: gametest.EffectVitality, Kind: game.EffectStat, StatID: game.StatVitality, Min: 100, Max: 100}
	ds.Items = append(ds.Items,
		gear(60, 10, game.SlotBelt, "Ceinture d'Essai", vitality),
		gear(61, 11, game.SlotBoots, "Bottes d'Essai", vitality,
			game.ItemEffect{EffectID: 171, Kind: game.EffectStat, StatID: game.StatCritical, Min: -7, Max: -5}),
		gear(62, 17, game.SlotCloak, "Cape d'Essai", vitality),
	)
	ds.Runes = append(ds.Runes,
		game.Rune{ID: 900, EffectID: 115, StatID: game.StatCritical, Value: 2, Density: 80, Name: game.Texts{"fr": "Rune Pata Cri"}},
		game.Rune{ID: 901, EffectID: gametest.EffectStrength, StatID: game.StatStrength, Value: 20, Density: 80, Name: game.Texts{"fr": "Rune Rata Fo"}},
	)
	return ds
}

func TestSolveChoosesForgemagicForTheStuff(t *testing.T) {
	eng := engine.New(game.NewCatalog(forgeDataset()))
	solve := func(critical int, forge ForgeOptions) Solution {
		t.Helper()
		out, err := Solve(context.Background(), eng, Request{
			Character:   engine.Character{Level: 200},
			Constraints: []Constraint{{StatID: game.StatCritical, Op: "gte", Value: critical}},
			Maximize:    []Weight{{StatID: game.StatStrength, Weight: 1}},
			Forge:       forge,
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.Solutions[0]
	}
	count := func(sol Solution, runeID int) int {
		n := 0
		for _, mods := range sol.Mods {
			if mods.Transcendence == runeID {
				n++
			}
		}
		return n
	}

	// Six items can be forged; the amulet and one ring already carry too
	// much Strength for a Strength rune. The boots cost 5 Critical.
	free := solve(-100, ForgeOptions{Transcendence: true})
	if !free.Feasible || count(free, 900) != 0 || count(free, 901) != 4 {
		t.Errorf("no need of Critical: %+v", free.Mods)
	}
	// Critical >= 3 takes four Critical runes, two of them on items that
	// would otherwise hold a Strength rune.
	tight := solve(3, ForgeOptions{Transcendence: true})
	if !tight.Feasible || count(tight, 900) != 4 || count(tight, 901) != 2 {
		t.Errorf("Critical >= 3: feasible %v, %d Critical runes, %d Strength runes", tight.Feasible, count(tight, 900), count(tight, 901))
	}
	// Forging the boots' malus away saves two of those runes: the boots
	// give up their own Strength rune and two other items get theirs back.
	raised := solve(3, ForgeOptions{Transcendence: true, RaiseCritical: true})
	boots := raised.Mods["boots"]
	if !raised.Feasible || boots == nil || boots.Lines[game.StatCritical] != 0 || count(raised, 900) != 2 || count(raised, 901) != 3 {
		t.Errorf("raised malus: feasible %v, boots %+v, %d Critical runes, %d Strength runes",
			raised.Feasible, boots, count(raised, 900), count(raised, 901))
	}
	res := eng.Evaluate(engine.Build{Character: raised.Character, Items: raised.Items, Mods: raised.Mods}, "")
	if !res.Valid {
		t.Errorf("issues %+v", res.Issues)
	}
	// The malus forged away weighs 30 of the 101 an item's overs and exos share,
	// so the MP exo (90) goes on another item.
	withExo := solve(3, ForgeOptions{Transcendence: true, RaiseCritical: true, Exos: []int{game.StatMP}})
	exos := 0
	for position, mods := range withExo.Mods {
		exos += len(mods.Exos)
		if len(mods.Exos) > 0 && len(mods.Lines) > 0 {
			t.Errorf("%s carries the exo and the raised malus: %+v", position, mods)
		}
	}
	res = eng.Evaluate(engine.Build{Character: withExo.Character, Items: withExo.Items, Mods: withExo.Mods}, "")
	if !withExo.Feasible || exos != 1 || !res.Valid {
		t.Errorf("raised malus and MP exo: feasible %v, %d exos, issues %+v", withExo.Feasible, exos, res.Issues)
	}
}

func TestSolveMaximizesTheAverageHit(t *testing.T) {
	eng := engine.New(game.NewCatalog(forgeDataset()))
	goal := DamageGoal{Kind: "spell", ID: gametest.SpellEarth, Measure: MeasureMean}
	out, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200}, AutoPoints: true,
		Maximize: []Weight{{Damage: &goal}, {StatID: game.StatVitality, Weight: 1}},
		Forge:    ForgeOptions{Transcendence: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	best := out.Solutions[0]
	if !best.Feasible || len(best.Damage) != 1 || best.Character.Base["strength"] == 0 {
		t.Fatalf("average hit: %+v", best)
	}
	// What is reported is the engine's average on the stuff.
	res := eng.Evaluate(engine.Build{Character: best.Character, Items: best.Items, Mods: best.Mods}, "")
	spec, _ := engine.SpellSpec(eng.Catalog.SpellByID[gametest.SpellEarth], 200, engine.RangeAuto)
	if got := spec.Mean(func(id int) int { return res.Stats[id] }); got != best.Damage[0] {
		t.Errorf("reported %d, engine %d", best.Damage[0], got)
	}
	// Ranked after Vitality, the spell gives way: the points go to Vitality.
	second, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200}, AutoPoints: true,
		Maximize: []Weight{{StatID: game.StatVitality, Weight: 1}, {Damage: &goal}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := second.Solutions[0]; after.Character.Base["vitality"] <= best.Character.Base["vitality"] || after.Damage[0] >= best.Damage[0] {
		t.Errorf("Vitality first: base %v, damage %v (spell first: base %v, damage %v)",
			after.Character.Base, after.Damage, best.Character.Base, best.Damage)
	}
	// A goal that must reach a value needs one, and a maximized attack must exist.
	if _, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200}, Damage: []DamageGoal{{Kind: "spell", ID: gametest.SpellEarth}},
	}); !errors.Is(err, ErrBadDamageGoal) {
		t.Errorf("goal without a value: err = %v", err)
	}
	if _, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200}, Maximize: []Weight{{Damage: &DamageGoal{Kind: "spell", ID: 99999}}},
	}); !errors.Is(err, ErrBadDamageGoal) {
		t.Errorf("unknown spell to maximize: err = %v", err)
	}
}

func TestSolveMaximizesDamageInAnElement(t *testing.T) {
	eng := engine.New(game.NewCatalog(forgeDataset()))
	solve := func(element string, breedID int) *Response {
		t.Helper()
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200}, AutoPoints: true, BreedID: breedID,
			Maximize: []Weight{{Damage: &DamageGoal{Kind: "element", Element: element, Measure: MeasureMean}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// With a class, the goal reads the class's spells of the element: here
	// the one Earth spell, so it reports that spell's average hit.
	earth := solve("earth", gametest.BreedID).Solutions[0]
	res := eng.Evaluate(engine.Build{Character: earth.Character, Items: earth.Items, Mods: earth.Mods}, "")
	spec, _ := engine.SpellSpec(eng.Catalog.SpellByID[gametest.SpellEarth], 200, engine.RangeAuto)
	if want := spec.Mean(func(id int) int { return res.Stats[id] }); earth.Damage[0] != want || earth.Character.Base["strength"] == 0 {
		t.Errorf("earth with a class: damage %v, want %d, base %v", earth.Damage, want, earth.Character.Base)
	}
	// Without a class, or in an element the class has no spell for, a
	// reference hit stands in.
	if noClass := solve("earth", 0).Solutions[0]; noClass.Damage[0] <= 0 || noClass.Damage[0] == earth.Damage[0] {
		t.Errorf("earth without a class: %v", noClass.Damage)
	}
	if fire := solve("fire", gametest.BreedID).Solutions[0]; fire.Damage[0] <= 0 {
		t.Errorf("fire: %v", fire.Damage)
	}
	// Left open, the element is the one that hits hardest: the gear of the
	// dataset only gives Strength.
	open := solve("", gametest.BreedID)
	if best := open.Solutions[0]; best.Element != "earth" || best.Damage[0] != earth.Damage[0] {
		t.Errorf("open element: %q, damage %v, want earth %v", best.Element, best.Damage, earth.Damage)
	}
	if _, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{Damage: &DamageGoal{Kind: "element", Element: "neutral"}}},
	}); !errors.Is(err, ErrBadDamageGoal) {
		t.Errorf("unknown element: err = %v", err)
	}
}

// elementsDataset gives the test class a Fire spell as strong as its Earth
// one, and gear for each element: a stuff can lean either way.
func elementsDataset() *game.Dataset {
	const fireSpell = 502
	ds := gametest.Dataset()
	ds.Stats = append(ds.Stats, game.Stat{
		ID: game.StatIntel, Key: "intelligence", CategoryID: 2, Order: game.StatIntel, Weight: 1, Label: game.Texts{"fr": "Intelligence"},
	})
	ds.Types = append(ds.Types,
		game.ItemType{ID: 10, SuperTypeID: 4, Slot: game.SlotBelt, Name: game.Texts{"fr": "Ceinture"}},
		game.ItemType{ID: 11, SuperTypeID: 5, Slot: game.SlotBoots, Name: game.Texts{"fr": "Bottes"}},
		game.ItemType{ID: 17, SuperTypeID: 11, Slot: game.SlotCloak, Name: game.Texts{"fr": "Cape"}},
	)
	id := 70
	for _, slot := range []struct {
		typeID int
		slot   game.Slot
	}{{10, game.SlotBelt}, {11, game.SlotBoots}, {17, game.SlotCloak}} {
		for _, stats := range [][2]int{{120, 0}, {0, 120}, {70, 70}} {
			item := game.Item{ID: id, TypeID: slot.typeID, Slot: slot.slot, Level: 200, IconID: id, Name: game.Texts{"fr": "Essai"}, Description: game.Texts{}}
			if stats[0] > 0 {
				item.Effects = append(item.Effects, game.ItemEffect{EffectID: gametest.EffectStrength, Kind: game.EffectStat, StatID: game.StatStrength, Min: stats[0], Max: stats[0]})
			}
			if stats[1] > 0 {
				item.Effects = append(item.Effects, game.ItemEffect{EffectID: 126, Kind: game.EffectStat, StatID: game.StatIntel, Min: stats[1], Max: stats[1]})
			}
			ds.Items = append(ds.Items, item)
			id++
		}
	}
	earth := ds.Spells[0].Levels[1]
	fire := earth
	fire.Lines = []game.AttackLine{{Element: game.ElementFire, Min: 20, Max: 30, CritMin: 30, CritMax: 40}}
	ds.Spells = append(ds.Spells, game.Spell{
		ID: fireSpell, IconID: 3, BreedID: gametest.BreedID, Order: 1, Name: game.Texts{"fr": "Flèche de Feu"},
		Levels: []game.SpellLevel{fire},
	})
	return ds
}

func TestSolveMaximizesSeveralElements(t *testing.T) {
	eng := engine.New(game.NewCatalog(elementsDataset()))
	solve := func(goal DamageGoal) Solution {
		t.Helper()
		goal.Measure = MeasureMean
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200}, AutoPoints: true, BreedID: gametest.BreedID,
			Maximize: []Weight{{Damage: &goal}},
		})
		if err != nil {
			t.Fatal(err)
		}
		best := out.Solutions[0]
		// What the solution reports is what the engine computes for each
		// element, and the goal itself reads the main one.
		res := eng.Evaluate(engine.Build{Character: best.Character, Items: best.Items, Mods: best.Mods}, "")
		stat := func(id int) int { return res.Stats[id] }
		for i, part := range goal.Parts {
			one := DamageGoal{Kind: "element", Element: part.Element, Measure: MeasureMean}
			if want := one.Measured(one.Specs(eng.Catalog, 200, gametest.BreedID), stat); best.DamageParts[0][i] != want {
				t.Errorf("%s reported %d, engine %d", part.Element, best.DamageParts[0][i], want)
			}
		}
		if len(goal.Parts) > 0 && best.Damage[0] != best.DamageParts[0][0] {
			t.Errorf("damage %v, parts %v", best.Damage, best.DamageParts)
		}
		if !res.Valid || res.Points.Spent > res.Points.Total {
			t.Errorf("valid %v, spent %d of %d", res.Valid, res.Points.Spent, res.Points.Total)
		}
		return best
	}
	parts := func(fire int) []ElementPart {
		return []ElementPart{{Element: "earth", Share: 100}, {Element: "fire", Share: fire}}
	}
	mono := solve(DamageGoal{Kind: "element", Element: "earth"})
	if mono.DamageParts != nil || mono.Character.Base["intelligence"] != 0 {
		t.Errorf("one element: parts %v, base %v", mono.DamageParts, mono.Character.Base)
	}

	// A floor holds the second element to its share of the first, and the
	// first gives up as little as that takes: the higher the floor, the
	// lower the main element.
	last := mono.Damage[0]
	for _, share := range []int{50, 80, 100} {
		sol := solve(DamageGoal{Kind: "elements", Parts: parts(share)})
		earth, fire := sol.DamageParts[0][0], sol.DamageParts[0][1]
		// One step of points or one item is the grain of the balance.
		if floor := earth * share / 100; fire < floor*97/100 {
			t.Errorf("floor %d%%: earth %d, fire %d", share, earth, fire)
		}
		if earth > last || earth < fire*97/100 {
			t.Errorf("floor %d%%: earth %d, fire %d, earth before %d", share, earth, fire, last)
		}
		if sol.Character.Base["strength"] == 0 || sol.Character.Base["intelligence"] == 0 {
			t.Errorf("floor %d%%: points %v, want both elements", share, sol.Character.Base)
		}
		last = earth
	}

	// A sum follows the weights: nearly all on Earth is the Earth stuff, and
	// the heavier element comes out ahead.
	if sum := solve(DamageGoal{Kind: "elements", Mix: MixSum, Parts: []ElementPart{{Element: "earth", Share: 100}, {Element: "fire", Share: 1}}}); sum.Damage[0] != mono.Damage[0] {
		t.Errorf("sum 100/1: earth %d, want the Earth stuff's %d", sum.Damage[0], mono.Damage[0])
	}
	if sum := solve(DamageGoal{Kind: "elements", Mix: MixSum, Parts: []ElementPart{{Element: "earth", Share: 30}, {Element: "fire", Share: 70}}}); sum.DamageParts[0][1] <= sum.DamageParts[0][0] {
		t.Errorf("sum 30/70: parts %v, want Fire ahead", sum.DamageParts)
	}

	for name, bad := range map[string]Request{
		"no element":     {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements"}}}},
		"same element":   {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Parts: []ElementPart{{Element: "fire", Share: 100}, {Element: "fire", Share: 50}}}}}},
		"no share":       {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Parts: parts(0)}}}},
		"share over 100": {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Parts: parts(101)}}}},
		"unknown mix":    {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Mix: "best", Parts: parts(50)}}}},
		"neutral":        {Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Parts: []ElementPart{{Element: "earth", Share: 100}, {Element: "neutral", Share: 50}}}}}},
		"to reach":       {Damage: []DamageGoal{{Kind: "elements", Parts: parts(50), Value: 100}}},
		"two floors": {Maximize: []Weight{
			{Damage: &DamageGoal{Kind: "elements", Parts: parts(50)}}, {Damage: &DamageGoal{Kind: "elements", Parts: parts(80)}},
		}},
	} {
		bad.Character, bad.BreedID = engine.Character{Level: 200}, gametest.BreedID
		if _, err := Solve(context.Background(), eng, bad); !errors.Is(err, ErrBadDamageGoal) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// Each element of a goal can name what it reads: one spell or the weapon
// instead of every spell of the class.
func TestSolveReadsEachElementOnASpellOrAWeapon(t *testing.T) {
	const fireSpell, bow, sword = 502, 90, 91
	ds := elementsDataset()
	ds.Types = append(ds.Types, game.ItemType{ID: 2, SuperTypeID: 2, Slot: game.SlotWeapon, Name: game.Texts{"fr": "Arc"}})
	weapon := func(id int, name string) game.Item {
		return game.Item{
			ID: id, TypeID: 2, Slot: game.SlotWeapon, Level: 100, IconID: id,
			Name: game.Texts{"fr": name}, Description: game.Texts{},
			Weapon: &game.WeaponInfo{APCost: 4, RangeMin: 2, RangeMax: 6, CritChance: 10, CritBonus: 5},
			// A Neutral line: the forgemagic can turn it to an element.
			Effects: []game.ItemEffect{{EffectID: 100, Kind: game.EffectWeapon, StatID: -1, Min: 10, Max: 20}},
		}
	}
	ds.Items = append(ds.Items, weapon(bow, "Arc d'Essai"), weapon(sword, "Épée d'Essai"))
	// A second, weaker Earth spell: the class's average and its best spell differ.
	weak := ds.Spells[0]
	weak.ID, weak.Order = 503, 2
	weak.Levels = []game.SpellLevel{{Grade: 1, MinLevel: 1, APCost: 2, RangeMin: 1, RangeMax: 6, CritChance: 10,
		Lines: []game.AttackLine{{Element: game.ElementEarth, Min: 4, Max: 6, CritMin: 6, CritMax: 8}}}}
	ds.Spells = append(ds.Spells, weak)
	eng := engine.New(game.NewCatalog(ds))
	if element, _, ok := game.AttackAction(100); !ok || element != game.ElementNeutral {
		t.Fatalf("action 100 should be a Neutral hit, got element %d", element)
	}
	solve := func(parts ...ElementPart) Solution {
		t.Helper()
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200}, AutoPoints: true, BreedID: gametest.BreedID,
			Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Measure: MeasureMean, Parts: parts}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.Solutions[0]
	}
	stats := func(sol Solution) func(int) int {
		res := eng.Evaluate(engine.Build{Character: sol.Character, Items: sol.Items, Mods: sol.Mods}, "")
		if !res.Valid {
			t.Errorf("issues %+v", res.Issues)
		}
		return func(id int) int { return res.Stats[id] }
	}
	spell := func(id int) *engine.AttackSpec {
		spec, _ := engine.SpellSpec(eng.Catalog.SpellByID[id], 200, engine.RangeAuto)
		return spec
	}

	// Two spells: each part reports its spell, and the floor holds between them.
	spells := solve(
		ElementPart{Element: "earth", Share: 100, Kind: "spell", ID: gametest.SpellEarth},
		ElementPart{Element: "fire", Share: 100, Kind: "spell", ID: fireSpell},
	)
	stat := stats(spells)
	earth, fire := spells.DamageParts[0][0], spells.DamageParts[0][1]
	if earth != spell(gametest.SpellEarth).Mean(stat) || fire != spell(fireSpell).Mean(stat) {
		t.Errorf("reported %v, engine %d and %d", spells.DamageParts, spell(gametest.SpellEarth).Mean(stat), spell(fireSpell).Mean(stat))
	}
	if fire < earth*97/100 || earth < fire*97/100 {
		t.Errorf("balance between two spells: %v", spells.DamageParts)
	}
	// Read on every Earth spell, the same floor asks less of Fire: the weak
	// spell pulls the Earth average down.
	class := solve(ElementPart{Element: "earth", Share: 100}, ElementPart{Element: "fire", Share: 100, Kind: "spell", ID: fireSpell})
	if class.Character.Base["intelligence"] >= spells.Character.Base["intelligence"] {
		t.Errorf("points with the class average %v, with the named spell %v", class.Character.Base, spells.Character.Base)
	}

	// One element alone can name its weapon too: the stuff wears it, forged.
	alone := solve(ElementPart{Element: "fire", Share: 100, Kind: "weapon", ID: bow})
	if alone.Items["weapon"] != bow || alone.Mods["weapon"] == nil || alone.Mods["weapon"].Element != "fire" || len(alone.DamageParts[0]) != 1 {
		t.Errorf("one element on a weapon: weapon %d with %+v, parts %v", alone.Items["weapon"], alone.Mods["weapon"], alone.DamageParts)
	}
	if want := engine.WeaponSpec(eng.Catalog.ItemByID[bow], engine.WeaponOptions{Element: "fire", Mastery: true}).Mean(stats(alone)); alone.Damage[0] != want {
		t.Errorf("one element on a weapon reported %d, engine %d", alone.Damage[0], want)
	}

	// A weapon: the stuff wears it, forged to the element of its part, and
	// the part reports what it hits for.
	armed := solve(
		ElementPart{Element: "earth", Share: 100, Kind: "spell", ID: gametest.SpellEarth},
		ElementPart{Element: "fire", Share: 60, Kind: "weapon", ID: bow},
	)
	if armed.Items["weapon"] != bow || armed.Mods["weapon"] == nil || armed.Mods["weapon"].Element != "fire" {
		t.Fatalf("weapon %d with %+v, want the bow forged to Fire", armed.Items["weapon"], armed.Mods["weapon"])
	}
	spec := engine.WeaponSpec(eng.Catalog.ItemByID[bow], engine.WeaponOptions{Element: "fire", Mastery: true})
	if want := spec.Mean(stats(armed)); armed.DamageParts[0][1] != want {
		t.Errorf("weapon part reported %d, engine %d", armed.DamageParts[0][1], want)
	}

	for name, parts := range map[string][]ElementPart{
		"two weapons":                {{Element: "earth", Share: 100, Kind: "weapon", ID: bow}, {Element: "fire", Share: 50, Kind: "weapon", ID: sword}},
		"spell without the element":  {{Element: "earth", Share: 100}, {Element: "fire", Share: 50, Kind: "spell", ID: gametest.SpellEarth}},
		"weapon without the element": {{Element: "fire", Share: 100, Kind: "weapon", ID: bow}, {Element: "earth", Share: 50, Kind: "weapon", ID: bow}},
		"unknown spell":              {{Element: "earth", Share: 100}, {Element: "fire", Share: 50, Kind: "spell", ID: 99999}},
		"not a weapon":               {{Element: "earth", Share: 100}, {Element: "fire", Share: 50, Kind: "weapon", ID: 40}},
		"unknown kind":               {{Element: "earth", Share: 100}, {Element: "fire", Share: 50, Kind: "item", ID: bow}},
		"same spell twice":           {{Element: "earth", Share: 100, Kind: "spell", ID: gametest.SpellEarth}, {Element: "earth", Share: 50, Kind: "spell", ID: gametest.SpellEarth}},
	} {
		_, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: 200}, BreedID: gametest.BreedID,
			Maximize: []Weight{{Damage: &DamageGoal{Kind: "elements", Parts: parts}}},
		})
		if !errors.Is(err, ErrBadDamageGoal) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// A line that follows the character's best element belongs to the main
// element of a goal about several, not to each of them.
func TestBestElementLinesFollowTheMainElement(t *testing.T) {
	ds := elementsDataset()
	ds.Spells[1].BreedID = gametest.BreedID
	cat := game.NewCatalog(ds)
	if with, without := elementSpecs(cat, 200, gametest.BreedID, "fire", engine.RangeAuto, true), elementSpecs(cat, 200, gametest.BreedID, "fire", engine.RangeAuto, false); len(with) != 2 || len(without) != 1 {
		t.Errorf("fire spells: %d with the best-element line, %d without; want 2 and 1", len(with), len(without))
	}
}

func TestPointsLevelElementsHeldToAFloor(t *testing.T) {
	eng := newEngine()
	weights := make([]float64, eng.StatCount())
	weights[eng.Catalog.Idx(game.StatStrength)] = 1
	plan := newPointPlan(eng.Catalog, 200, weights, nil)
	// The dataset has no Intelligence: give the plan a second element by hand.
	const str, intel = 2, 3
	plan.idx[intel], plan.value[intel] = plan.idx[str], 1
	totals := make([]int32, eng.StatCount())
	level := func(l lag, bought [primaries]int32) float64 { return l.level + l.perPoint*float64(bought[l.k]) }

	// The element behind gets the points until it catches up, then both rise
	// together: they end within a step of each other.
	lagging := []lag{{k: str, level: 500, perPoint: 1}, {k: intel, level: 300, perPoint: 1}}
	bought := plan.spend(nil, totals, lagging)
	if a, b := level(lagging[0], bought), level(lagging[1], bought); math.Abs(a-b) > lagStep || bought[intel] <= bought[str] {
		t.Errorf("levels %.0f and %.0f after %v", a, b, bought)
	}
	// An element too far behind to catch up takes every point it can; the
	// few left, too few for one more of it, go to the other.
	far := []lag{{k: str, level: 5000, perPoint: 1}, {k: intel, level: 300, perPoint: 1}}
	if bought := plan.spend(nil, totals, far); bought[intel] != 398 || bought[str] != 3 {
		t.Errorf("far behind: %v", bought)
	}
}

func TestSolveLeavesForbiddenItemsOut(t *testing.T) {
	eng := newEngine()
	// The Strength ring is the best pick, kept from the current stuff, and
	// forbidden: no result wears it. A required item wins over the ban.
	out, err := Solve(context.Background(), eng, Request{
		Character: engine.Character{Level: 200},
		Maximize:  []Weight{{StatID: game.StatStrength, Weight: 1}},
		Locked:    map[string]int{"ring1": 11},
		Excluded:  []int{11, 30},
		Required:  []int{30},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, sol := range out.Solutions {
		for position, id := range sol.Items {
			if id == 11 {
				t.Errorf("forbidden ring worn at %s", position)
			}
		}
		if sol.Items["amulet"] != 30 {
			t.Errorf("required amulet missing: %v", sol.Items)
		}
	}
}

func TestDracoSolverUsesEligibleItemsAndZeroedRolls(t *testing.T) {
	ds := gametest.Dataset()
	ds.Stats = append(ds.Stats, game.Stat{ID: game.StatAgility, Weight: 1}, game.Stat{ID: 91, Weight: 5})
	const strengthRune = 904
	ds.Runes = append(ds.Runes, game.Rune{ID: strengthRune, StatID: game.StatStrength, Value: 20, Density: 40})
	const eligible, blocked = 601, 602
	ds.Items = []game.Item{
		game.Item{ID: eligible, Slot: game.SlotRing, Level: 67, Effects: []game.ItemEffect{
			{Kind: game.EffectStat, StatID: game.StatStrength, Min: 40, Max: 50},
			{Kind: game.EffectStat, StatID: 91, Min: 4, Max: 6},
		}},
		game.Item{ID: blocked, Slot: game.SlotBelt, Level: 183, SetID: 210, Effects: []game.ItemEffect{
			{Kind: game.EffectStat, StatID: game.StatStrength, Min: 40, Max: 50},
		}},
	}
	eng := engine.New(game.NewCatalog(ds))
	for _, level := range []int{67, 183, 200} {
		locked := map[string]int{"ring1": eligible}
		if level >= 183 {
			locked["belt"] = blocked
		}
		out, err := Solve(context.Background(), eng, Request{
			Character: engine.Character{Level: level}, Locked: locked,
			Maximize: []Weight{{StatID: game.StatAgility, Weight: 1}}, Forge: ForgeOptions{Draco: true, Transcendence: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		got := out.Solutions[0]
		m := got.Mods["ring1"]
		if !got.Feasible || m == nil || m.Draco == nil || m.Draco.Rune != engine.DracoEmerald ||
			m.Lines[91] != 0 || m.Transcendence != strengthRune {
			t.Errorf("level %d: strip Air damage, add the Strength rune, then convert to Agility: %+v", level, m)
		}
		if m := got.Mods["belt"]; m != nil && m.Draco != nil && got.Items["belt"] == blocked {
			t.Errorf("level %d, the solver used a Dracorune on Boréale: %+v", level, m)
		}
	}
}

func TestSolverPrimordialOverlapUpdatesInEitherOrder(t *testing.T) {
	ds := gametest.Dataset()
	ds.Stats = append(ds.Stats, game.Stat{ID: game.StatCritical, Weight: 10})
	const setID, dofusID = 1010, 739
	ds.Items = append(ds.Items,
		game.Item{ID: 601, Slot: game.SlotHat, SetID: setID, Level: 200},
		game.Item{ID: 602, Slot: game.SlotCloak, SetID: setID, Level: 200},
		game.Item{ID: dofusID, Slot: game.SlotDofus, Level: 200, Passive: &game.Passive{SpellID: 20120},
			Effects: []game.ItemEffect{{Kind: game.EffectStat, StatID: game.StatCritical, Min: 10, Max: 10}}},
	)
	ds.Sets = append(ds.Sets, game.Set{ID: setID, ItemIDs: []int{601, 602}, Bonuses: [][]game.SetBonus{
		nil, nil, {{EffectID: game.EffectEquipPassive, StatID: -1, Value: 20120}, {StatID: game.StatCritical, Value: 10}},
	}})
	eng := engine.New(game.NewCatalog(ds))
	p, err := newProblem(eng, Request{Character: engine.Character{Level: 200}, Maximize: []Weight{{StatID: game.StatCritical, Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(s *state, position string, id int) {
		idx := game.PositionIndex(position)
		if id == 0 {
			s.set(idx, nil)
			return
		}
		item := p.cat.ItemByID[id]
		ordinal := -1
		if item.SetID != 0 {
			ordinal = p.cat.SetOrdinal[item.SetID]
		}
		s.set(idx, &cand{item: item, setOrd: ordinal, vec: p.cat.ItemVector[id]})
	}
	crit := p.cat.Idx(game.StatCritical)
	for _, order := range [][]string{{"dofus1", "hat", "cloak"}, {"hat", "cloak", "dofus1"}} {
		s := p.newState()
		for _, position := range order {
			put(s, position, map[string]int{"hat": 601, "cloak": 602, "dofus1": dofusID}[position])
		}
		if got := s.raw[crit]; got != 10 {
			t.Fatalf("order %v: got %d Critical", order, got)
		}
		put(s, "dofus1", 0)
		if got := s.raw[crit]; got != 10 {
			t.Fatalf("set alone: %d Critical", got)
		}
		put(s, "cloak", 0)
		if got := s.raw[crit]; got != 0 {
			t.Fatalf("below two pieces: %d Critical", got)
		}
	}
}
