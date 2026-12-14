package pystr

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// fieldTitles are names with what Python 3.12 (Unicode 15.0) writes for
// name.title().replace('_', ' ').strip(); TestFieldTitlesAreCurrent
// recomputes them with PARITY_PYTHON.
var fieldTitles = [][2]string{
	{"x2y", "X2Y"}, {"by_id", "By Id"}, {"_u", "U"}, {"data-x", "Data-X"}, {"2x", "2X"}, {"$ok", "$Ok"},
	{"o'neil", "O'Neil"}, {"straße", "Straße"}, {"ﬁle_ﬂow", "File Flow"},
	{"ΑΣ", "Ας"}, {"ΟΔΟΣ_ΟΔΟΣ", "Οδος Οδος"},
	{"ΑΣ'", "Ας'"}, {"ΑΣ'Α", "Ασ'Α"}, {"ʰΣ", "ʰσ"},
	{"İstanbul_İ", "İstanbul İ"}, {"camelCase", "Camelcase"}, {"HTTPServer", "Httpserver"},
	{"a__b", "A  B"}, {"__dunder__", "Dunder"}, {"ǆemal", "ǅemal"}, {"ǅx", "ǅx"},
	{"ʰa", "ʰa"}, {"x́y", "X́Y"}, {"ab.cd", "Ab.Cd"}, {"ID", "Id"}, {"url_path_2", "Url Path 2"},
	{" lead_ ", "Lead"}, {"émile_zola", "Émile Zola"}, {"ŉ", "ʼN"}, {"ᾳx", "ᾼx"},
	{"\u001ctab\u001f", "Tab"}, {"x y", "X Y"}, {"URLPath", "Urlpath"}, {"Aİ", "Ai̇"},
}

func TestFieldTitleIsPythons(t *testing.T) {
	for _, c := range fieldTitles {
		if got := FieldTitle(c[0]); got != c[1] {
			t.Errorf("FieldTitle(%q) = %q, Python %q", c[0], got, c[1])
		}
	}
}

// TestFieldTitlesAreCurrent asks the Python PARITY_PYTHON names (a relative
// path is from the repository root) for every title in fieldTitles.
func TestFieldTitlesAreCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the recorded Python titles")
	}
	if !filepath.IsAbs(py) && filepath.Base(py) != py {
		py = filepath.Join("..", "..", py)
	}
	names := make([]string, len(fieldTitles))
	for i, c := range fieldTitles {
		names[i] = c[0]
	}
	in, _ := json.Marshal(names)
	cmd := exec.Command(py, "-I", "-c",
		"import json,sys; print(json.dumps([n.title().replace('_',' ').strip() for n in json.loads(sys.argv[1])]))", string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	for i, c := range fieldTitles {
		if want[i] != c[1] {
			t.Errorf("%q: Python now writes %q, recorded %q", c[0], want[i], c[1])
		}
	}
}

func TestGenericNamesArePydantics(t *testing.T) {
	for _, c := range []struct {
		name       string
		args       []string
		title, key string
	}{
		{"Box", []string{Str}, "Box[str]", "Box_str_"},
		{"Box", []string{List(Int)}, "Box[list[int]]", "Box_list_int__"},
		{"Pair", []string{Int, Str}, "Pair[int, str]", "Pair_int_str_"},
		{"Box", []string{GenericTitle("Pair", []string{Int, Str})}, "Box[Pair[int, str]]", "Box_Pair_int__str__"},
		{"Box", []string{Dict(Str, List("Leaf"))}, "Box[dict[str, list[Leaf]]]", "Box_dict_str__list_Leaf___"},
		{"Box", []string{Optional(Optional("Leaf"))}, "Box[Union[Leaf, NoneType]]", "Box_Union_Leaf__NoneType__"},
		{"Pair", []string{List(Int), Dict(Str, Optional("Leaf"))},
			"Pair[list[int], dict[str, Union[Leaf, NoneType]]]", "Pair_list_int__dict_str__Union_Leaf__NoneType___"},
		{"Leaf", nil, "Leaf", "Leaf"},
	} {
		if c.args != nil {
			if got := GenericTitle(c.name, c.args); got != c.title {
				t.Errorf("GenericTitle = %q, want %q", got, c.title)
			}
		}
		if got := DefKey(c.name, c.args); got != c.key {
			t.Errorf("DefKey(%s %q) = %q, want %q", c.name, c.args, got, c.key)
		}
	}
}
