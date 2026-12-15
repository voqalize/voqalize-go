package stage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode"
)

// formatMap and pyUpper against the pinned Python.

var formatTemplates = []string{
	"{a}", "{{a}}", "{a!r}", "{a!s}", "{a!a}", "{a:>5}", "{a:<5}|", "{a:^7}", "{a:*^6}", "{a:05}", "{a:.1}",
	"{a:10.3}", "{a:s}", "{Z}", "{}", "{0}", "{a.b}", "{a[0]}", "{a[1]}", "{a[9]}", "{a[x]}", "}", "{", "x}y",
	"{a!x}", "{a:d}", "{a:+}", "{a:,}", "{a:=5}", "{a:#}", "{ a}", "{a-b}", "{a!r:>9}", "{a:{w}}", "{a:{a}}",
	"{by} filled {missing} of {total}", "{{{a}}}", "{u}", "{u!r}", "{u!a}", "{u:>4}", "{a:.}", "{a:1.2.3}",
	// A '{' in a field name, outside brackets, is refused; inside them it
	// is part of the key.
	"{by{}}", "{zz{a}}", "{a{:}}", "{x1{9}", "{a[{]}", "{a[x}", "{a[0]x}", "{a[0]{}", "{a!}", "{a!r", "{a!rx}",
	"{a!\u00e9}", "{a!\x01}", "{a:{w}", "{a:{w}{w}}", "{a:{w:{w}}}", "{a:z}", "{a: }", "{a:-}", "{a:^07}",
	"{a:*^07}", "{a:07s}", "{a:,s}", "{a:_}", "{a:,_}", "{a:_,}", "{a:.0}", "{a:.x}", "{a:x\u00e9}", "{a:\u00e9}",
	"{\u0663}", "{a[\u0661]}", "{a[99999999999999999999]}", "{a:99999999999999999999}", "{a.}", "{a..b}",
	"{a[0].b}", "{a[]}", "{u:\u00e9^5}",
}

func TestFormatMapIsPythons(t *testing.T) {
	values := map[string]string{"a": "xy", "w": "6", "by": "The visitor", "missing": "3", "u": "é\n"}
	vb, _ := json.Marshal(values)
	tb, _ := json.Marshal(formatTemplates)
	out := python(t, fmt.Sprintf(`
import json
class B(dict):
    def __missing__(self, k): return ""
b = B(json.loads(%q))
for t in json.loads(%q):
    try: print(json.dumps(["ok", t.format_map(b)]))
    except Exception as e: print(json.dumps(["error", str(e)]))
`, vb, tb))
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, tmpl := range formatTemplates {
		var want [2]string
		if err := json.Unmarshal([]byte(lines[i]), &want); err != nil {
			t.Fatal(err)
		}
		got, err := formatMap(tmpl, values)
		switch {
		case want[0] == "ok" && (err != nil || got != want[1]):
			t.Errorf("%q: %q %v, want %q", tmpl, got, err, want[1])
		case want[0] == "error" && err == nil:
			t.Errorf("%q: %q, want Python's error %q", tmpl, got, want[1])
		case want[0] == "error" && err.Error() != want[1]:
			t.Errorf("%q: error %q, Python's %q", tmpl, err, want[1])
		}
	}
}

// Random templates over the characters format_map gives meaning to, each
// written by Go and by Python: the same text, or the same error.
func TestFormatMapRandomTemplatesArePythons(t *testing.T) {
	out := python(t, `
import json, random
random.seed(7)
class B(dict):
    def __missing__(self, k): return ""
vals = {"a": "hello", "b": "\u00fcn\u00ef\U0001f600", "by": "The visitor", "x1": "", "zz": "[1, 'x']", "w": "7"}
names = ["a", "b", "by", "x1", "zz", "w"]
alpha = list("{}[]!:.<>^=0123456789,_ +-#zsrafxb*") + names * 3
cases = []
for i in range(20000):
    t = "".join(random.choice(alpha) for _ in range(random.randint(1, 12)))
    if random.random() < 0.6:
        t = "{" + random.choice(names) + t + "}"
    try:
        cases.append([t, "ok", t.format_map(B(vals))])
    except Exception as e:
        cases.append([t, "error", str(e)])
print(json.dumps({"vals": vals, "cases": cases}))
`)
	var c struct {
		Vals  map[string]string `json:"vals"`
		Cases [][3]string       `json:"cases"`
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil {
		t.Fatal(err)
	}
	bad := 0
	for _, x := range c.Cases {
		got, err := formatMap(x[0], c.Vals)
		ok := (x[1] == "ok" && err == nil && got == x[2]) || (x[1] == "error" && err != nil && err.Error() == x[2])
		if !ok {
			if bad++; bad <= 20 {
				t.Errorf("%q: go %q %v, python %s %q", x[0], got, err, x[1], x[2])
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d differ", bad, len(c.Cases))
	}
}

func TestPyUpper(t *testing.T) {
	// Every code point whose Python upper() differs from Go's, as one string.
	out := python(t, `
import json
print(json.dumps([[i, chr(i).upper()] for i in range(0x110000)
    if not 0xD800 <= i <= 0xDFFF and chr(i).upper() != chr(i)]))
`)
	var pairs [][2]any
	if err := json.Unmarshal([]byte(out), &pairs); err != nil {
		t.Fatal(err)
	}
	mapped := map[rune]bool{}
	for _, p := range pairs {
		r := rune(p[0].(float64))
		mapped[r] = true
		if got := pyUpper(string(r)); got != p[1].(string) {
			t.Errorf("U+%04X: %q, Python %q", r, got, p[1])
		}
	}
	// And none Python leaves alone.
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF || mapped[r] {
			continue
		}
		if pyUpper(string(r)) != string(r) {
			t.Errorf("U+%04X: changed, Python leaves it", r)
		}
	}
}
