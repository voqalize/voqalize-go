package pyjson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestDumpWithIsPythons: DumpWith against json.dumps over
// testdata/dumpwith.json (written by testdata/gen_dumpwith.py with the
// pinned Python): every value with every option set.
func TestDumpWithIsPythons(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "dumpwith.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In   string `json:"in"`
		Opts struct {
			Indent  int  `json:"indent"`
			Compact bool `json:"compact"`
			NoASCII bool `json:"noascii"`
			Sort    bool `json:"sort"`
		} `json:"opts"`
		Want string `json:"want"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		v, err := Parse([]byte(c.In))
		if err != nil {
			t.Fatal(err)
		}
		o := DumpOptions{Indent: c.Opts.Indent, Compact: c.Opts.Compact, NoASCII: c.Opts.NoASCII, SortKeys: c.Opts.Sort}
		got, err := DumpWith(v, o)
		if err != nil {
			t.Errorf("%s %+v: %v", c.In, o, err)
			continue
		}
		if string(got) != c.Want {
			t.Errorf("%s %+v:\n got %s\nwant %s", c.In, o, got, c.Want)
		}
	}
}

func TestDumpWithZeroOptionsIsDump(t *testing.T) {
	v, _ := Parse([]byte(`{"a":[1,2.5,"é"],"b":{}}`))
	a, _ := Dump(v)
	b, _ := DumpWith(v, DumpOptions{})
	if string(a) != string(b) {
		t.Fatalf("%s != %s", a, b)
	}
}

func TestDumpWithNoASCIIKeepsLoneSurrogateEscape(t *testing.T) {
	v, _ := Parse([]byte(`"a\ud800b"`))
	got, err := DumpWith(v, DumpOptions{NoASCII: true})
	if err != nil || string(got) != `"a\ud800b"` {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := DumpWith("\xff", DumpOptions{NoASCII: true}); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}
