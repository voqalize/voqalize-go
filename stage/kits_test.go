package stage

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of Python's tests/unit/stage/test_kits.py: kits and plugins.

func specDoc(t *testing.T, more map[string]any) []byte {
	t.Helper()
	doc := map[string]any{"stage": 1, "id": "shop"}
	maps.Copy(doc, more)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustSpec(t *testing.T, data []byte) *StageSpec {
	t.Helper()
	s, err := LoadSpec(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func kitIDs(t *testing.T) []string {
	t.Helper()
	files, err := fs.Glob(Kits, "*.json")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(f, ".json"))
	}
	slices.Sort(ids)
	return ids
}

func TestEveryShippedKitLoadsAndChecksClean(t *testing.T) {
	kits := kitIDs(t)
	if !slices.Contains(kits, "commerce") {
		t.Fatalf("kits %v", kits)
	}
	var specs []*StageSpec
	for _, id := range kits {
		kit, err := LoadKit(id)
		if err != nil {
			t.Fatal(err)
		}
		major, _ := strconv.Atoi(strings.SplitN(kit.Version, ".", 2)[0])
		specs = append(specs, mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": id, "major": major}}})))
	}
	needs(t, func() {
		for i, spec := range specs {
			for _, f := range CheckSpec(spec, PromptBudgetTokens) {
				if f.Level == "error" {
					t.Errorf("%s: %v", kits[i], f)
				}
			}
		}
	})
}

func TestASpecTakesAKitWholeOrInPart(t *testing.T) {
	whole := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1}}}))
	set := whole.MoveSet()
	if !set.Has("commerce.filter") {
		t.Fatal("no commerce.filter")
	}
	verbs := set.Verbs()
	if !slices.Contains(verbs, "filter") || !slices.Contains(verbs, "sort") {
		t.Fatalf("verbs %v", verbs)
	}
	sliceIDs := func(s *StageSpec) []string {
		var ids []string
		for _, sl := range s.Slices {
			ids = append(ids, sl.ID)
		}
		slices.Sort(ids)
		return ids
	}
	if got := sliceIDs(whole); !slices.Equal(got, []string{"cart", "listing"}) {
		t.Fatalf("slices %v", got)
	}
	part := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1, "moves": []string{"commerce.sort"}}}}))
	if len(part.Moves) != 1 || part.Moves[0].ID != "commerce.sort" {
		t.Fatalf("moves %v", part.Moves)
	}
	if got := sliceIDs(part); !slices.Equal(got, []string{"cart", "listing"}) {
		t.Fatalf("slices %v", got) // its moves report into them
	}
}

// test_a_kit_merged_once_survives_a_dump_and_a_load: Python dumps with
// model_dump_json(by_alias=True) (defaults written); Go has no such dump, so
// the spec is dumped as tree() writes it (defaults left out), which loads to
// the same spec.
func TestAKitMergedOnceSurvivesADumpAndALoad(t *testing.T) {
	spec := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1}}}))
	dumped, err := pyjson.Dump(spec.tree())
	if err != nil {
		t.Fatal(err)
	}
	again := mustSpec(t, dumped)
	if !reflect.DeepEqual(again, spec) {
		t.Fatal("the spec changed through a dump and a load")
	}
	if again.SHA256() != spec.SHA256() {
		t.Fatal("hash changed")
	}
}

func TestCommerce12CuesCompareVariantAndCart(t *testing.T) {
	kit, err := LoadKit("commerce")
	if err != nil {
		t.Fatal(err)
	}
	if kit.Version != "1.2.0" {
		t.Fatalf("version %s", kit.Version)
	}
	moves := map[string]MoveSpec{}
	type cue struct {
		verb, cls string
		args      string
	}
	cues := map[string]cue{}
	for _, m := range kit.Moves {
		moves[m.ID] = m
		if m.Verb != "" {
			var names []string
			for _, a := range m.Args {
				names = append(names, a.Name)
			}
			cues[m.ID] = cue{m.Verb, string(m.Class), strings.Join(names, ",")}
		}
	}
	want := map[string]cue{
		"commerce.filter":    {"filter", "reversible", "facet,value,path"},
		"commerce.sort":      {"sort", "reversible", "order,path"},
		"commerce.compare":   {"compare", "look", "first,second,third,fourth"},
		"commerce.variant":   {"variant", "reversible", "option,value"},
		"commerce.cart_show": {"cart", "look", "open"},
	}
	if !maps.Equal(cues, want) {
		t.Fatalf("cues %v", cues)
	}
	// Two cards at least: the third and fourth may be left out.
	var required []bool
	for _, a := range moves["commerce.compare"].Args {
		required = append(required, a.Required())
		if a.Type != "integer" {
			t.Fatalf("type %s", a.Type)
		}
	}
	if !slices.Equal(required, []bool{true, true, false, false}) {
		t.Fatalf("required %v", required)
	}
	// The ones that change what the person owns stay tools.
	if moves["commerce.cart_add"].Verb != "" || moves["commerce.cart_update"].Verb != "" {
		t.Fatal("a confirmed move has a verb")
	}
	spec := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1}}}))
	lines := spec.PromptLines()
	for _, verb := range []string{"compare", "variant", "cart"} {
		if _, ok := spec.MoveSet().ByVerb(verb); !ok {
			t.Fatalf("no verb %s", verb)
		}
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "{"+verb) }) {
			t.Fatalf("no prompt line for %s", verb)
		}
	}
}

func TestCommerceClaimsHearTheirPromise(t *testing.T) {
	kit, err := LoadKit("commerce")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		move, sentence string
		promised       bool
	}{
		{"commerce.compare", "Let me compare the first and the third.", true},
		{"commerce.compare", "Te comparo las dos sábanas.", true},
		{"commerce.compare", "The first is cheaper than the third.", false},
		{"commerce.variant", "I'm choosing the King size for you.", true},
		{"commerce.variant", "Elijo la talla M.", true},
		{"commerce.variant", "I'll pick the variant in blue.", true},
		{"commerce.variant", "It comes in Queen and King.", false},
		{"commerce.cart_show", "Te abro el carro.", true},
		{"commerce.cart_show", "I'm opening your cart now.", true},
		{"commerce.cart_show", "Your cart has two sheets.", false},
	}
	needs(t, func() {
		for _, c := range cases {
			i := slices.IndexFunc(kit.Moves, func(m MoveSpec) bool { return m.ID == c.move })
			move := kit.Moves[i].Move()
			said := slices.ContainsFunc(move.Claims, func(claim string) bool { return ClaimIn(claim, c.sentence) })
			if !said {
				_, said = PromiseIn(move.Objects, c.sentence)
			}
			if said != c.promised {
				t.Errorf("%s %q: %v", c.move, c.sentence, said)
			}
		}
	})
}

func TestAKitTakenWrongIsRefused(t *testing.T) {
	cases := []struct {
		kits, moves []any
		why         string
	}{
		{[]any{map[string]any{"id": "bank", "major": 1}}, []any{}, "no kit 'bank'"},
		{[]any{map[string]any{"id": "commerce", "major": 2}}, []any{}, "the spec wants 2.x"},
		{[]any{map[string]any{"id": "commerce", "major": 1, "moves": []string{"commerce.teleport"}}}, []any{}, "has no move"},
		{[]any{map[string]any{"id": "commerce", "major": 1}}, []any{map[string]any{"id": "commerce.sort", "verb": "sort", "class": "look"}}, "is kit 'commerce''s"},
		{[]any{map[string]any{"id": "commerce", "major": 1}}, []any{map[string]any{"id": "shop.sort", "verb": "sort", "class": "reversible"}}, "share the verb"},
	}
	for _, c := range cases {
		_, err := LoadSpec(specDoc(t, map[string]any{"kits": c.kits, "moves": c.moves}))
		wantErr(t, err, c.why)
	}
}

func TestAKitEventFoldsIntoItsSlice(t *testing.T) {
	spec := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1}}}))
	needs(t, func() {
		folded, ok := NewMirror(spec).Fold(StageEvent{Name: "listing.filtered", Data: map[string]wire.JSON{
			"path": wire.JSON(`"/s"`), "title": wire.JSON(`"Sábanas"`), "count": wire.JSON(`9`),
		}})
		if !ok || folded.Note != "[The visitor changed the listing's filters: 9 products]" {
			t.Fatalf("%+v %v", folded, ok)
		}
	})
}

var prices = map[string]any{
	"name":        "magento.prices",
	"major":       1,
	"side":        "page",
	"class":       "look",
	"args":        []any{map[string]any{"name": "paths", "type": "array"}},
	"output":      []any{map[string]any{"name": "path"}, map[string]any{"name": "price", "type": "number"}},
	"egress":      []string{"https://www.cannonhome.cl"},
	"deadline_ms": 3000,
}

func TestAPluginIsDeclaredWithItsBounds(t *testing.T) {
	spec := mustSpec(t, specDoc(t, map[string]any{"plugins": []any{prices}}))
	if !slices.Equal(spec.Plugins[0].Egress, []string{"https://www.cannonhome.cl"}) || spec.Plugins[0].Deadline.Milliseconds() != 3000 {
		t.Fatalf("%+v", spec.Plugins[0])
	}
	needs(t, func() {
		ts := RenderTypeScript(spec, "s", "c")
		if !strings.Contains(ts, `"egress"`) || !strings.Contains(ts, `"magento.prices"`) {
			t.Fatal(ts)
		}
	})
}

func TestAPluginOutOfBoundsIsRefused(t *testing.T) {
	cases := []struct {
		change map[string]any
		why    string
	}{
		{map[string]any{"class": "confirmed"}, "a page plugin may be look, navigate, reversible, not confirmed"},
		{map[string]any{"side": "brain", "egress": []any{}}, ""},
		{map[string]any{"side": "brain", "egress": []any{}, "class": "reversible"}, "a brain plugin may be look"},
		{map[string]any{"side": "brain", "deadline_ms": 20}, "never reaches a customer's site"},
		{map[string]any{"deadline_ms": 9000}, "within 5000 ms"},
		{map[string]any{"side": "brain", "egress": []any{}, "deadline_ms": 50}, "within 20 ms"},
		{map[string]any{"egress": []string{"http://www.cannonhome.cl"}}, "must be an https origin"},
		{map[string]any{"egress": []string{"https://www.cannonhome.cl/graphql"}}, "must be an https origin"},
	}
	for _, c := range cases {
		plugin := maps.Clone(prices)
		maps.Copy(plugin, c.change)
		if c.why == "" {
			plugin["deadline_ms"] = 20
			spec := mustSpec(t, specDoc(t, map[string]any{"plugins": []any{plugin}}))
			if spec.Plugins[0].Side != PluginSideBrain {
				t.Fatal("side")
			}
			continue
		}
		_, err := LoadSpec(specDoc(t, map[string]any{"plugins": []any{plugin}}))
		wantErr(t, err, c.why)
	}
}

// Go's own: LoadKit's refusal, and a kit read strictly.

func TestLoadKitRefusesAnUnknownKit(t *testing.T) {
	for _, id := range []string{"bank", "", "../kits/commerce", "commerce.json"} {
		if _, err := LoadKit(id); !errors.Is(err, ErrNoKit) {
			t.Errorf("%q: %v", id, err)
		}
	}
}

func TestAKitIsReadStrictly(t *testing.T) {
	if _, err := loadKit([]byte(`{"kit":1,"id":"k","version":"1.0.0","moves":[{"id":"other.x","class":"look"}]}`)); err == nil ||
		!strings.Contains(err.Error(), "kit 'k': move 'other.x' must be named k.…") {
		t.Fatal(err)
	}
	if _, err := loadKit([]byte(`{"kit":1,"id":"k","version":"1.0","extra":1}`)); err == nil {
		t.Fatal("accepted")
	}
}
