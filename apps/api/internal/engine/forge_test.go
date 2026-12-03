package engine

import (
	"reflect"
	"slices"
	"testing"

	"dofusdb/api/internal/game"
	"dofusdb/api/internal/gametest"
)

const (
	statAgility     = game.StatAgility
	statEarthDamage = 88
	statAirDamage   = 91
	statEarthRes    = 33
	statFireRes     = 34
	statWaterRes    = 35

	cloakID     = 60
	runeVitID   = 900
	runeTaVitID = 901
	runeAirID   = 902
	runeTaAirID = 903
)

// forgeEngine extends the shared dataset with what forgemagic needs: a cloak
// with elemental lines, the stats dracorunes move, and one transcendence rune.
func forgeEngine() *Engine {
	ds := gametest.Dataset()
	stat := func(id int, key, label string, weight float64) game.Stat {
		return game.Stat{ID: id, Key: key, CategoryID: 2, Order: id, Weight: weight, Label: game.Texts{"fr": label}}
	}
	effect := func(id, statID int, template string) game.EffectDef {
		return game.EffectDef{ID: id, Kind: game.EffectStat, StatID: statID, Sign: 1, Element: -1, Template: game.Texts{"fr": template}}
	}
	line := func(effectID, statID, min, max int) game.ItemEffect {
		return game.ItemEffect{EffectID: effectID, Kind: game.EffectStat, StatID: statID, Min: min, Max: max}
	}
	ds.Stats = append(ds.Stats,
		stat(statAgility, "agility", "Agilité", 1),
		stat(game.StatIntel, "intelligence", "Intelligence", 1),
		stat(game.StatPower, "damagePercent", "Puissance", 2),
		stat(statAllDamage, "allDamageBonus", "Dommages", 20),
		stat(statEarthDamage, "earthDamageBonus", "Dommages Terre", 5),
		stat(statAirDamage, "airDamageBonus", "Dommages Air", 5),
		stat(statEarthRes, "earthElementResistPercent", "Résistance Terre", 6),
		stat(statFireRes, "fireElementResistPercent", "Résistance Feu", 6),
		stat(statWaterRes, "waterElementResistPercent", "Résistance Eau", 6),
		stat(game.StatChance, "chance", "Chance", 1),
		stat(90, "waterDamageBonus", "Dommages Eau", 5),
		stat(36, "airElementResistPercent", "Résistance Air", 6),
		stat(37, "neutralElementResistPercent", "Résistance Neutre", 6),
	)
	ds.Effects = append(ds.Effects,
		effect(119, statAgility, "#1{{~1~2 à }}#2 Agilité"),
		effect(126, game.StatIntel, "#1{{~1~2 à }}#2 Intelligence"),
		effect(138, game.StatPower, "#1{{~1~2 à }}#2 Puissance"),
		effect(112, statAllDamage, "#1{{~1~2 à }}#2 Dommages"),
		effect(422, statEarthDamage, "#1{{~1~2 à }}#2 Dommages Terre"),
		effect(428, statAirDamage, "#1{{~1~2 à }}#2 Dommages Air"),
		effect(210, statEarthRes, "#1{{~1~2 à }}#2% Résistance Terre"),
		effect(213, statFireRes, "#1{{~1~2 à }}#2% Résistance Feu"),
		effect(211, statWaterRes, "#1{{~1~2 à }}#2% Résistance Eau"),
	)
	ds.Types = append(ds.Types, game.ItemType{ID: 17, SuperTypeID: 11, Slot: game.SlotCloak, Name: game.Texts{"fr": "Cape"}})
	ds.Items = append(ds.Items, game.Item{
		ID: cloakID, TypeID: 17, Slot: game.SlotCloak, Level: 200, IconID: cloakID,
		Name: game.Texts{"fr": "Cape d'Essai"}, Description: game.Texts{},
		Effects: []game.ItemEffect{
			line(gametest.EffectVitality, game.StatVitality, 251, 300),
			line(gametest.EffectStrength, game.StatStrength, 51, 70),
			line(126, game.StatIntel, 31, 50),
			line(422, statEarthDamage, 6, 10),
			line(210, statEarthRes, 6, 10),
			line(213, statFireRes, 6, 10),
		},
	})
	rune := func(id, effectID, statID, value, density int, name string) game.Rune {
		return game.Rune{ID: id, Level: 168, EffectID: effectID, StatID: statID, Value: value, Density: density, Name: game.Texts{"fr": name}}
	}
	ds.Runes = append(ds.Runes,
		rune(runeVitID, gametest.EffectVitality, game.StatVitality, 100, 80, "Rune Rata Vi"),
		rune(runeTaVitID, gametest.EffectVitality, game.StatVitality, 50, 40, "Rune Ta Vi"),
		rune(runeAirID, 428, statAirDamage, 6, 80, "Rune Rata Do Air"),
		rune(runeTaAirID, 428, statAirDamage, 2, 40, "Rune Ta Do Air"),
	)
	return New(game.NewCatalog(ds))
}

func forgedValues(f Forged) map[int]int {
	out := map[int]int{}
	for _, line := range f.Lines {
		out[line.StatID] = line.Value
	}
	return out
}

func TestForgeMaxFollowsTheWeightRule(t *testing.T) {
	cat := forgeEngine().Catalog
	cases := map[int]int{
		game.StatAP: 1, game.StatMP: 1, game.StatStrength: 101, game.StatVitality: 505,
		game.StatWisdom: 33, game.StatPower: 50, statAllDamage: 5, statEarthRes: 16,
		game.StatHP: 0,
	}
	for statID, want := range cases {
		if got := cat.StatByID[statID].ForgeMax(); got != want {
			t.Errorf("ForgeMax(%s) = %d, want %d", cat.StatByID[statID].Key, got, want)
		}
	}
}

func TestForgeOverAndExo(t *testing.T) {
	eng := forgeEngine()
	cloak := eng.Catalog.ItemByID[cloakID]

	base := eng.Forge(cloak, nil)
	if len(base.Issues) != 0 || forgedValues(base)[game.StatVitality] != 300 {
		t.Fatalf("an unforged item keeps its best rolls: %+v", base)
	}

	forged := eng.Forge(cloak, &ItemMods{
		Lines: map[int]int{game.StatVitality: 305, game.StatStrength: 60},
		Exos:  []Exo{{StatID: game.StatAP, Value: 1}},
	})
	// 5 Vitality over the best roll weigh 1 and the AP exo 100: 101 in all.
	if len(forged.Issues) != 0 || forged.Weight != 101 {
		t.Fatalf("issues = %v, weight = %v", forged.Issues, forged.Weight)
	}
	values := forgedValues(forged)
	if values[game.StatVitality] != 305 || values[game.StatStrength] != 60 || values[game.StatAP] != 1 {
		t.Errorf("values = %v", values)
	}
	origins := map[int]string{}
	for _, line := range forged.Lines {
		origins[line.StatID] = line.Origin
	}
	if origins[game.StatVitality] != OriginOver || origins[game.StatStrength] != OriginBase || origins[game.StatAP] != OriginExo {
		t.Errorf("origins = %v", origins)
	}
}

func TestForgeRejectsWhatTheGameForbids(t *testing.T) {
	eng := forgeEngine()
	cloak := eng.Catalog.ItemByID[cloakID]
	cases := []struct {
		name string
		mods ItemMods
		want string
	}{
		{"over above 101 of weight", ItemMods{Lines: map[int]int{game.StatVitality: 506}}, ForgeIssueLine},
		{"positive line below zero", ItemMods{Lines: map[int]int{game.StatStrength: -1}}, ForgeIssueLine},
		{"line the item does not have", ItemMods{Lines: map[int]int{game.StatWisdom: 20}}, ForgeIssueLine},
		{"exo of a natural stat", ItemMods{Exos: []Exo{{StatID: game.StatStrength, Value: 5}}}, ForgeIssueExo},
		{"exo above its cap", ItemMods{Exos: []Exo{{StatID: game.StatAP, Value: 2}}}, ForgeIssueExo},
		{"two limited exos", ItemMods{Exos: []Exo{{StatID: game.StatAP, Value: 1}, {StatID: game.StatMP, Value: 1}}}, ForgeIssueExo},
		// 50 Vitality over the best roll weigh 10, the AP exo 100.
		{"over and exo above 101 together", ItemMods{Lines: map[int]int{game.StatVitality: 350}, Exos: []Exo{{StatID: game.StatAP, Value: 1}}}, ForgeIssueWeight},
		{"two exos above 101 together", ItemMods{Exos: []Exo{{StatID: game.StatMP, Value: 1}, {StatID: game.StatWisdom, Value: 4}}}, ForgeIssueWeight},
		// The overs weigh 50, but whichever goes last, its whole line (90)
		// plus the other over passes 101.
		{"two overs on heavy lines", ItemMods{Lines: map[int]int{game.StatStrength: 90, game.StatVitality: 450}}, ForgeIssueWeight},
		{"exo of an unforgeable stat", ItemMods{Exos: []Exo{{StatID: game.StatHP, Value: 1}}}, ForgeIssueExo},
		{"transcendence with an exo", ItemMods{Exos: []Exo{{StatID: game.StatAP, Value: 1}}, Transcendence: runeTaAirID}, ForgeIssueTranscendence},
		{"transcendence with an over", ItemMods{Lines: map[int]int{game.StatStrength: 71}, Transcendence: runeTaAirID}, ForgeIssueTranscendence},
		{"transcendence too heavy for its line", ItemMods{Transcendence: runeVitID}, ForgeIssueTranscendence},
		{"transcendence adds a blocking element", ItemMods{Draco: &Draco{Rune: DracoEmerald, From: "earth"}, Transcendence: runeAirID}, ForgeIssueDraco},
		{"unknown rune", ItemMods{Transcendence: 1}, ForgeIssueTranscendence},
		{"dracorune to an element already there", ItemMods{Draco: &Draco{Rune: DracoCrimson, From: "earth"}}, ForgeIssueDraco},
		{"dracorune from an absent element", ItemMods{Draco: &Draco{Rune: DracoEmerald, From: "water"}}, ForgeIssueDraco},
		{"ivory to an element already there", ItemMods{Draco: &Draco{Rune: DracoIvory, From: "earth", To: "fire"}}, ForgeIssueDraco},
	}
	for _, c := range cases {
		mods := c.mods
		if got := eng.Forge(cloak, &mods).Issues; !reflect.DeepEqual(got, []string{c.want}) {
			t.Errorf("%s: issues = %v, want [%s]", c.name, got, c.want)
		}
	}

	// Dofus and trophies cannot be forged at all.
	trophy := eng.Catalog.ItemByID[50]
	forged := eng.Forge(trophy, &ItemMods{Exos: []Exo{{StatID: game.StatAP, Value: 1}}})
	if !reflect.DeepEqual(forged.Issues, []string{ForgeIssueSlot}) || forgedValues(forged)[game.StatAP] != 0 {
		t.Errorf("trophy: %+v", forged)
	}
}

func TestForgeTranscendence(t *testing.T) {
	eng := forgeEngine()
	cloak := eng.Catalog.ItemByID[cloakID]
	lineOf := func(f Forged, statID int) ForgedLine {
		for _, l := range f.Lines {
			if l.StatID == statID {
				return l
			}
		}
		return ForgedLine{}
	}

	// 300 Vitality weigh 60: the rune of density 40 fits, the one of 80 does not.
	forged := eng.Forge(cloak, &ItemMods{Transcendence: runeTaVitID})
	if l := lineOf(forged, game.StatVitality); len(forged.Issues) != 0 || l.Value != 350 || l.Rune != 50 || l.Origin != OriginBase {
		t.Errorf("Ta Vi: %+v, issues %v", l, forged.Issues)
	}
	if !reflect.DeepEqual(eng.Forge(cloak, nil).Runes, []int{runeTaVitID, runeAirID, runeTaAirID}) {
		t.Errorf("runes that fit = %v", eng.Forge(cloak, nil).Runes)
	}

	// On a stat the item lacks, any density fits and the line is the rune's.
	forged = eng.Forge(cloak, &ItemMods{Transcendence: runeAirID})
	if l := lineOf(forged, statAirDamage); len(forged.Issues) != 0 || l.Value != 6 || l.Rune != 6 || l.Origin != OriginTranscendence {
		t.Errorf("Rata Do Air: %+v, issues %v", l, forged.Issues)
	}

	// Draconizing terminates ordinary FM. An earlier Vitality rune remains
	// on the item, independently of the elemental conversion.
	emerald := &Draco{Rune: DracoEmerald, From: "earth"}
	forged = eng.Forge(cloak, &ItemMods{Draco: emerald})
	if len(forged.Runes) != 0 {
		t.Errorf("runes after the dracorune = %v", forged.Runes)
	}
	forged = eng.Forge(cloak, &ItemMods{Draco: emerald, Transcendence: runeTaVitID})
	if l := lineOf(forged, game.StatVitality); len(forged.Issues) != 0 || l.Value != 350 || l.Rune != 50 {
		t.Errorf("dracorune and Ta Vi: %+v, issues %v", l, forged.Issues)
	}
	const earthRune = 904
	eng.Catalog.RuneByID[earthRune] = &game.Rune{ID: earthRune, StatID: statEarthDamage, Value: 2, Density: 40}
	forged = eng.Forge(cloak, &ItemMods{Draco: emerald, Transcendence: earthRune})
	if l := lineOf(forged, statAirDamage); len(forged.Issues) != 0 || l.Value != 12 || l.Rune != 2 || l.Origin != OriginDraco {
		t.Errorf("the Dracorune must convert the earlier Earth rune too: %+v, issues %v", l, forged.Issues)
	}

	// An item with an exo takes no rune at all.
	if got := eng.Forge(cloak, &ItemMods{Exos: []Exo{{StatID: game.StatAP, Value: 1}}}).Runes; len(got) != 0 {
		t.Errorf("runes with an exo = %v", got)
	}
}

func TestDracorunes(t *testing.T) {
	eng := forgeEngine()
	cloak := eng.Catalog.ItemByID[cloakID]

	// Emerald: Strength and Earth damage both become Agility and Air damage.
	emerald := eng.Forge(cloak, &ItemMods{Draco: &Draco{Rune: DracoEmerald, From: "earth"}})
	values := forgedValues(emerald)
	if len(emerald.Issues) != 0 || values[statAgility] != 70 || values[statAirDamage] != 10 {
		t.Errorf("emerald: issues %v, values %v", emerald.Issues, values)
	}
	if _, kept := values[game.StatStrength]; kept {
		t.Error("emerald: Strength should be gone")
	}
	if values[game.StatIntel] != 50 {
		t.Error("emerald: the other element stays")
	}
	// The converted line keeps the place of the one it replaces.
	if emerald.Lines[1].StatID != statAgility || emerald.Lines[1].Origin != OriginDraco {
		t.Errorf("emerald: second line = %+v", emerald.Lines[1])
	}

	// A dracorune works on an item that is already over and exo.
	both := eng.Forge(cloak, &ItemMods{
		Lines: map[int]int{game.StatStrength: 80},
		Exos:  []Exo{{StatID: game.StatMP, Value: 1}},
		Draco: &Draco{Rune: DracoEmerald, From: "earth"},
	})
	if len(both.Issues) != 0 || forgedValues(both)[statAgility] != 80 || forgedValues(both)[game.StatMP] != 1 {
		t.Errorf("over + exo + dracorune: %+v", both)
	}

	// Ivory: one resistance element moves to another the item lacks.
	ivory := eng.Forge(cloak, &ItemMods{Draco: &Draco{Rune: DracoIvory, From: "earth", To: "water"}})
	values = forgedValues(ivory)
	if len(ivory.Issues) != 0 || values[statWaterRes] != 10 || values[statFireRes] != 10 {
		t.Errorf("ivory: issues %v, values %v", ivory.Issues, values)
	}
	if _, kept := values[statEarthRes]; kept {
		t.Error("ivory: Earth resistance should be gone")
	}

	// Ebony: 70% of the highest stat becomes Power, 70% of the highest
	// elemental damage becomes Damage; the lines are not added together.
	ebony := eng.Forge(cloak, &ItemMods{Draco: &Draco{Rune: DracoEbony}})
	values = forgedValues(ebony)
	if len(ebony.Issues) != 0 || values[game.StatPower] != 49 || values[statAllDamage] != 7 {
		t.Errorf("ebony: issues %v, values %v", ebony.Issues, values)
	}
	for _, gone := range []int{game.StatStrength, game.StatIntel, statEarthDamage} {
		if _, kept := values[gone]; kept {
			t.Errorf("ebony: stat %d should be gone", gone)
		}
	}
}

func TestDracoOptions(t *testing.T) {
	eng := forgeEngine()
	options := eng.ForgeWithDracoOptions(eng.Catalog.ItemByID[cloakID], nil).DracoOptions
	count := map[string]int{}
	for _, option := range options {
		count[option.Rune]++
		if forged := eng.Forge(eng.Catalog.ItemByID[cloakID], &ItemMods{Draco: &option}); len(forged.Issues) != 0 {
			t.Errorf("option %+v is listed but rejected: %v", option, forged.Issues)
		}
	}
	// Earth and Fire are on the cloak, so only Water and Air can be obtained,
	// each from Earth or Fire. Resistances can go to Neutral, Water or Air.
	want := map[string]int{DracoTurquoise: 2, DracoEmerald: 2, DracoIvory: 6, DracoEbony: 1}
	if !reflect.DeepEqual(count, want) {
		t.Errorf("options per rune = %v, want %v", count, want)
	}
	if got := eng.ForgeWithDracoOptions(eng.Catalog.ItemByID[50], nil).DracoOptions; got != nil {
		t.Errorf("a trophy has no dracorune option, got %v", got)
	}
}

func TestEvaluateAppliesForgemagic(t *testing.T) {
	eng := forgeEngine()
	res := eng.Evaluate(Build{
		Character: Character{Level: 200},
		Items:     map[string]int{"cloak": cloakID, "ring1": 12},
		Mods: map[string]*ItemMods{
			"cloak": {Lines: map[int]int{game.StatVitality: 305}, Exos: []Exo{{StatID: game.StatAP, Value: 1}}},
		},
	}, "fr")
	if !res.Valid || res.Stats[game.StatAP] != 8 || res.Stats[game.StatVitality] != 305 || res.ForgeWeight["cloak"] != 101 {
		t.Errorf("valid %v, AP %d, Vitality %d, issues %+v", res.Valid, res.Stats[game.StatAP], res.Stats[game.StatVitality], res.Issues)
	}
	lines := res.Forge["cloak"]
	if len(lines) != 7 || lines[0].Text != "305 Vitalité" || lines[6].Text != "1 PA" || lines[6].Origin != OriginExo {
		t.Errorf("forged lines = %+v", lines)
	}
	if _, ok := res.Forge["ring1"]; !ok {
		t.Error("every forgeable item reports its lines, forged or not")
	}

	// One AP exo counts per character: the stuff stays valid, as the game lets
	// both items be worn, and the second exo adds nothing.
	res = eng.Evaluate(Build{
		Character: Character{Level: 200},
		Items:     map[string]int{"cloak": cloakID, "ring1": 12},
		Mods: map[string]*ItemMods{
			"cloak": {Exos: []Exo{{StatID: game.StatAP, Value: 1}}},
			"ring1": {Exos: []Exo{{StatID: game.StatAP, Value: 1}}},
		},
	}, "fr")
	ignored := []IgnoredExo{{Position: "cloak", ItemID: cloakID, StatID: game.StatAP, Value: 1}}
	if !res.Valid || res.Stats[game.StatAP] != 8 || !reflect.DeepEqual(res.IgnoredExos, ignored) {
		t.Errorf("valid %v, AP %d, ignored %+v, issues %+v", res.Valid, res.Stats[game.StatAP], res.IgnoredExos, res.Issues)
	}
}

func TestForgeNegativeLines(t *testing.T) {
	const bootsID, slowBootsID, runeDoCri = 61, 62, 910
	const statCritDamage = 86
	ds := gametest.Dataset()
	ds.Stats = append(ds.Stats,
		game.Stat{ID: game.StatCritical, Key: "criticalHit", CategoryID: 2, Order: 18, Weight: 10, Label: game.Texts{"fr": "Critique"}},
		game.Stat{ID: statCritDamage, Key: "criticalDamageBonus", CategoryID: 2, Order: 86, Weight: 5, Label: game.Texts{"fr": "Dommages Critiques"}},
	)
	ds.Types = append(ds.Types, game.ItemType{ID: 11, SuperTypeID: 5, Slot: game.SlotBoots, Name: game.Texts{"fr": "Bottes"}})
	ds.Items = append(ds.Items, game.Item{
		ID: bootsID, TypeID: 11, Slot: game.SlotBoots, Level: 200, IconID: bootsID,
		Name: game.Texts{"fr": "Bottes d'Essai"}, Description: game.Texts{},
		Effects: []game.ItemEffect{
			{EffectID: 171, Kind: game.EffectStat, StatID: game.StatCritical, Min: -7, Max: -5},
			{EffectID: 419, Kind: game.EffectStat, StatID: statCritDamage, Min: -15, Max: -11},
		},
	})
	ds.Items = append(ds.Items, game.Item{
		ID: slowBootsID, TypeID: 11, Slot: game.SlotBoots, Level: 200, IconID: slowBootsID,
		Name: game.Texts{"fr": "Bottes Lentes"}, Description: game.Texts{},
		Effects: []game.ItemEffect{
			{EffectID: gametest.EffectStrength, Kind: game.EffectStat, StatID: game.StatStrength, Min: 30, Max: 50},
			{EffectID: 127, Kind: game.EffectStat, StatID: game.StatMP, Min: -1, Max: -1},
		},
	})
	ds.Runes = append(ds.Runes, game.Rune{
		ID: runeDoCri, EffectID: 418, StatID: statCritDamage, Value: 8, Density: 80, Name: game.Texts{"fr": "Rune Pata Do Cri"},
	})
	eng := New(game.NewCatalog(ds))
	boots := eng.Catalog.ItemByID[bootsID]
	value := func(f Forged, statID int) int { return forgedValues(f)[statID] }

	// A malus is forged up to zero, where the line is gone, never above. A
	// rune weighs half on a negative line (4 Critical weigh 20) and its full
	// weight for the last point, from -1 to zero (10 more).
	raised := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: -1}})
	if len(raised.Issues) != 0 || value(raised, game.StatCritical) != -1 || raised.Weight != 20 {
		t.Errorf("-5 raised to -1: %+v", raised)
	}
	gone := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: 0}})
	if len(gone.Issues) != 0 || value(gone, game.StatCritical) != 0 || gone.Weight != 30 {
		t.Errorf("-5 raised to 0: %+v", gone)
	}
	for _, sv := range gone.Vector {
		if sv.Index == eng.Catalog.Idx(game.StatCritical) {
			t.Errorf("a malus forged away adds nothing: %+v", gone.Vector)
		}
	}
	above := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: 1}})
	if !reflect.DeepEqual(above.Issues, []string{ForgeIssueLine}) || value(above, game.StatCritical) != 0 {
		t.Errorf("-5 raised to 1: %+v", above)
	}

	// Taking off a -1 MP malus weighs a whole MP rune, 90, and counts as the
	// character's MP exo: next to a real one, it brings the malus back.
	slow := eng.Catalog.ItemByID[slowBootsID]
	freed := eng.Forge(slow, &ItemMods{Lines: map[int]int{game.StatMP: 0}})
	if len(freed.Issues) != 0 || freed.Weight != 90 {
		t.Errorf("-1 MP forged away: %+v", freed)
	}
	build := Build{
		Character: Character{Level: 200},
		Items:     map[string]int{"boots": slowBootsID},
		Mods:      map[string]*ItemMods{"boots": {Lines: map[int]int{game.StatMP: 0}}},
	}
	alone := eng.Evaluate(build, "fr")
	build.Items["ring1"] = 12
	build.Mods["ring1"] = &ItemMods{Exos: []Exo{{StatID: game.StatMP, Value: 1}}}
	both2 := eng.Evaluate(build, "fr")
	lost := []IgnoredExo{{Position: "boots", ItemID: slowBootsID, StatID: game.StatMP, Value: 1}}
	if !alone.Valid || len(alone.IgnoredExos) != 0 || !both2.Valid || !reflect.DeepEqual(both2.IgnoredExos, lost) ||
		both2.Stats[game.StatMP] != alone.Stats[game.StatMP] {
		t.Errorf("malus off and MP exo: alone MP %d %+v, both MP %d %+v, issues %+v",
			alone.Stats[game.StatMP], alone.IgnoredExos, both2.Stats[game.StatMP], both2.IgnoredExos, both2.Issues)
	}
	// Raising a malus is an over that weighs half: 4 Critical weigh 20, so
	// the MP exo (90) no longer fits; 2 Critical weigh 10 and leave it room.
	exo := []Exo{{StatID: game.StatMP, Value: 1}}
	tooHeavy := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: -1}, Exos: exo})
	if !reflect.DeepEqual(tooHeavy.Issues, []string{ForgeIssueWeight}) || tooHeavy.Weight != 110 {
		t.Errorf("-5 raised to -1 with an MP exo: issues %v, weight %v", tooHeavy.Issues, tooHeavy.Weight)
	}
	light := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: -3}, Exos: exo})
	if len(light.Issues) != 0 || light.Weight != 100 {
		t.Errorf("-5 raised to -3 with an MP exo: issues %v, weight %v", light.Issues, light.Weight)
	}
	// A negative line weighs nothing, so the heaviest rune lands on it.
	runed := eng.Forge(boots, &ItemMods{Transcendence: runeDoCri})
	if len(runed.Issues) != 0 || value(runed, statCritDamage) != -3 {
		t.Errorf("rune on a malus: %+v", runed)
	}
	// But not on an item whose malus was forged up: that is an over.
	both := eng.Forge(boots, &ItemMods{Lines: map[int]int{game.StatCritical: -1}, Transcendence: runeDoCri})
	if !reflect.DeepEqual(both.Issues, []string{ForgeIssueTranscendence}) {
		t.Errorf("over and rune: %v", both.Issues)
	}
}

func TestDracorunesUseTheRealRoll(t *testing.T) {
	eng := forgeEngine()
	item := *eng.Catalog.ItemByID[cloakID]
	item.Effects = append(append([]game.ItemEffect{}, item.Effects...), game.ItemEffect{
		Kind: game.EffectStat, StatID: statAirDamage, Min: 4, Max: 6,
	})
	emerald := &Draco{Rune: DracoEmerald, From: "earth", To: "air"}
	base := eng.ForgeWithDracoOptions(&item, &ItemMods{Draco: emerald})
	if !reflect.DeepEqual(base.Issues, []string{ForgeIssueDraco}) || forgedValues(base)[statAirDamage] != 6 {
		t.Fatalf("the existing Air damage must block conversion: %+v", base)
	}
	withRemoval := eng.ForgeWithDracoOptions(&item, &ItemMods{Lines: map[int]int{statAirDamage: 0}, Draco: emerald})
	values := forgedValues(withRemoval)
	if len(withRemoval.Issues) != 0 || !slices.Contains(withRemoval.DracoOptions, *emerald) ||
		values[statAgility] != 70 || values[statAirDamage] != 10 || values[game.StatStrength] != 0 {
		t.Fatalf("the zero roll frees the target element: %+v", withRemoval)
	}

	// An exo is an actual line too. It can supply or block a conversion.
	cloak := eng.Catalog.ItemByID[cloakID]
	fire := &Draco{Rune: DracoCrimson, From: "air", To: "fire"}
	converted := eng.Forge(cloak, &ItemMods{
		Lines: map[int]int{game.StatIntel: 0},
		Exos:  []Exo{{StatID: statAgility, Value: 12}}, Draco: fire,
	})
	if len(converted.Issues) != 0 || forgedValues(converted)[game.StatIntel] != 12 {
		t.Fatalf("Agility exo converted to Intelligence: %+v", converted)
	}
}

func TestDracoruneExcludedSetsKeepOrdinaryForgemagic(t *testing.T) {
	eng := forgeEngine()
	for _, tc := range []struct{ id, level int }{{210, 183}, {277, 200}, {460, 200}} {
		item := *eng.Catalog.ItemByID[cloakID]
		item.SetID, item.Level = tc.id, tc.level
		eng.Catalog.ItemByID[item.ID] = &item
		res := eng.Evaluate(Build{
			Character: Character{Level: tc.level},
			Items:     map[string]int{"cloak": item.ID},
			Mods: map[string]*ItemMods{"cloak": {
				Lines: map[int]int{game.StatStrength: 80},
				Draco: &Draco{Rune: DracoEmerald, From: "earth"},
			}},
		}, "fr")
		if res.Valid || len(res.Issues) != 1 || res.Issues[0].Code != ForgeIssueDracoSet ||
			res.Stats[game.StatStrength] != 80 || res.Stats[game.StatAgility] != 0 || len(res.DracoOptions["cloak"]) != 0 {
			t.Errorf("set %d level %d: %+v", tc.id, tc.level, res)
		}
	}
}

func TestPrimordialSetSharesTheDofusBonus(t *testing.T) {
	ds := gametest.Dataset()
	const setID, ochre, passiveID = 999, 7754, 20123
	grant := game.SetBonus{EffectID: game.EffectEquipPassive, StatID: -1, Value: passiveID}
	ap := game.SetBonus{EffectID: gametest.EffectAP, StatID: game.StatAP, Value: 1}
	two := []game.SetBonus{ap, grant}
	three := []game.SetBonus{ap, ap, grant}
	ds.Items = append(ds.Items,
		game.Item{ID: 901, Slot: game.SlotHat, SetID: setID, Level: 200},
		game.Item{ID: 902, Slot: game.SlotAmulet, SetID: setID, Level: 200},
		game.Item{ID: 903, Slot: game.SlotRing, SetID: setID, Level: 200},
		game.Item{ID: ochre, Slot: game.SlotDofus, Level: 160, Passive: &game.Passive{SpellID: passiveID},
			Effects: []game.ItemEffect{{Kind: game.EffectStat, StatID: game.StatAP, Min: 1, Max: 1}}},
	)
	ds.Sets = append(ds.Sets, game.Set{ID: setID, ItemIDs: []int{901, 902, 903}, Bonuses: [][]game.SetBonus{nil, nil, two, three}})
	ds.Spells = append(ds.Spells, game.Spell{ID: passiveID, Name: game.Texts{"fr": "Passif de test"}})
	eng := New(game.NewCatalog(ds))
	for _, tc := range []struct {
		worn map[string]int
		ap   int
	}{
		{map[string]int{"hat": 901, "amulet": 902}, 8},
		{map[string]int{"hat": 901, "dofus1": ochre}, 8},
		{map[string]int{"hat": 901, "amulet": 902, "dofus1": ochre}, 8},
		{map[string]int{"hat": 901, "amulet": 902, "ring1": 903, "dofus1": ochre}, 9},
	} {
		res := eng.Evaluate(Build{Character: Character{Level: 200}, Items: tc.worn}, "fr")
		if res.Stats[game.StatAP] != tc.ap || !slices.Equal(res.PassiveSpells, []int{passiveID}) {
			t.Errorf("%v: %d AP, passives %v", tc.worn, res.Stats[game.StatAP], res.PassiveSpells)
		}
	}
	lines := eng.SetBonusLines(eng.Catalog.SetByID[setID], 2, "fr")
	if len(lines) != 2 || lines[1].Text != "Passif de test" {
		t.Errorf("passive is missing from the set's effects: %+v", lines)
	}
}
