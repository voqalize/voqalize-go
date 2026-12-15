package pyunicode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type answers struct {
	In       string   `json:"in"`
	NFC      string   `json:"nfc"`
	NFD      string   `json:"nfd"`
	NFKC     string   `json:"nfkc"`
	NFKD     string   `json:"nfkd"`
	CaseFold string   `json:"casefold"`
	Repr     string   `json:"repr"`
	Split    []string `json:"split"`
	Strip    string   `json:"strip"`
}

func (a answers) diff(t *testing.T) {
	t.Helper()
	split := Fields(a.In)
	if split == nil {
		split = []string{}
	}
	for _, c := range []struct{ name, got, want string }{
		{"NFC", NFC(a.In), a.NFC},
		{"NFD", NFD(a.In), a.NFD},
		{"NFKC", NFKC(a.In), a.NFKC},
		{"NFKD", NFKD(a.In), a.NFKD},
		{"CaseFold", CaseFold(a.In), a.CaseFold},
		{"Repr", Repr(a.In), a.Repr},
		{"Strip", Strip(a.In), a.Strip},
	} {
		if c.got != c.want {
			t.Errorf("%s(%+q) = %+q, Python %+q", c.name, a.In, c.got, c.want)
		}
	}
	if !slices.Equal(split, a.Split) {
		t.Errorf("Fields(%+q) = %+q, Python %+q", a.In, split, a.Split)
	}
}

// TestCommittedCases compares against Python's answers recorded in
// testdata/cases.json (gen/oracle.py cases).
func TestCommittedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Unicode string    `json:"unicode"`
		Cases   []answers `json:"cases"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if file.Unicode != UnicodeVersion {
		t.Fatalf("cases are Unicode %s, tables %s", file.Unicode, UnicodeVersion)
	}
	if len(file.Cases) < 600 {
		t.Fatalf("only %d cases", len(file.Cases))
	}
	for _, a := range file.Cases {
		a.diff(t)
	}
}

func TestPythonWhitespaceIsNotGos(t *testing.T) {
	for _, r := range []rune{0x1c, 0x1d, 0x1e, 0x1f, 0x85, 0xa0, 0x3000, 0x2028} {
		if !IsSpace(r) {
			t.Errorf("IsSpace(%U) false", r)
		}
	}
	for _, r := range []rune{0x180e, 0x200b, 0xfeff, 'a', 0} {
		if IsSpace(r) {
			t.Errorf("IsSpace(%U) true", r)
		}
	}
	if got := Fields("a\x1cb\u0085c d"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Errorf("Fields = %q", got)
	}
}

func TestNewerCodePointsAreUnassigned(t *testing.T) {
	// Assigned by Unicode 16 or 17 (Go 1.27 knows them), not by Python's 15.0.0.
	for _, r := range []rune{0x0897, 0x1c89, 0x16d63, 0x105c0, 0x1fae9} {
		if c := Category(r); c != "Cn" {
			t.Errorf("Category(%U) = %s, Python Cn", r, c)
		}
		if s := string(r); NFKC(s) != s || NFD(s) != s || CaseFold(s) != s {
			t.Errorf("%U is changed by normalization or folding", r)
		}
	}
	if Category(-1) != "Cn" || Category(0x110000) != "Cn" || Category(0xd800) != "Cs" || Category('a') != "Ll" {
		t.Error("Category edges")
	}
}

// python is PARITY_PYTHON (a relative path is from the repository root), or
// skips the test.
func python(t *testing.T) string {
	t.Helper()
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.ContainsRune(py, filepath.Separator) {
		py = filepath.Join("..", "..", py)
	}
	return py
}

func run(t *testing.T, py string, stdin []byte, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(py, append([]string{"-I"}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", py, args, err, stderr.String())
	}
	return out
}

// TestTablesAreCurrent reruns gen/gen.py and gen/oracle.py cases and fails
// when tables.go or testdata/cases.json differ from what they write.
func TestTablesAreCurrent(t *testing.T) {
	py := python(t)
	for _, c := range []struct {
		file string
		args []string
	}{
		{"tables.go", []string{"gen/gen.py"}},
		{"testdata/cases.json", []string{"gen/oracle.py", "cases"}},
	} {
		want := run(t, py, nil, c.args...)
		got, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from what %v writes now: regenerate it", c.file, c.args)
		}
	}
}

func hexes(s string) string {
	parts := make([]string, 0, len(s))
	for _, r := range s {
		parts = append(parts, fmt.Sprintf("%X", r))
	}
	return strings.Join(parts, " ")
}

// TestEveryCodePoint compares every code point's answers with Python's.
func TestEveryCodePoint(t *testing.T) {
	py := python(t)
	if testing.Short() {
		t.Skip("-short")
	}
	out := run(t, py, nil, "gen/oracle.py", "every")
	sc := bufio.NewScanner(bytes.NewReader(out))
	n, bad := 0, 0
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		cp, err := strconv.ParseInt(f[0], 16, 32)
		if err != nil || len(f) != 10 {
			t.Fatalf("bad line %q", sc.Text())
		}
		r := rune(cp)
		s := string(r)
		b2i := map[bool]string{false: "0", true: "1"}
		got := []string{f[0], hexes(NFC(s)), hexes(NFD(s)), hexes(NFKC(s)), hexes(NFKD(s)), hexes(CaseFold(s)),
			Category(r), b2i[IsSpace(r)], b2i[IsPrintable(r)], hexes(Repr(s))}
		if !slices.Equal(got, f) {
			bad++
			if bad <= 20 {
				t.Errorf("%U: Go %q\n        Python %q", r, got, f)
			}
		}
		n++
	}
	if n != 0x110000-0x800 {
		t.Fatalf("Python listed %d code points", n)
	}
	if bad > 0 {
		t.Errorf("%d code points differ", bad)
	}
}

// TestRandomStringsAgainstPython compares random strings, drawn from the
// code points gen/oracle.py's pool holds, with Python's answers.
func TestRandomStringsAgainstPython(t *testing.T) {
	py := python(t)
	var pool []rune
	if err := json.Unmarshal(run(t, py, nil, "gen/oracle.py", "pool"), &pool); err != nil {
		t.Fatal(err)
	}
	seed := uint64(1)
	if s := os.Getenv("PYUNICODE_SEED"); s != "" {
		seed, _ = strconv.ParseUint(s, 10, 64)
	}
	rng := rand.New(rand.NewPCG(seed, 15))
	ins := make([]string, 20000)
	for i := range ins {
		rs := make([]rune, 1+rng.IntN(16))
		for j := range rs {
			rs[j] = pool[rng.IntN(len(pool))]
		}
		ins[i] = string(rs)
	}
	in, _ := json.Marshal(ins)
	var got []answers
	if err := json.Unmarshal(run(t, py, in, "gen/oracle.py", "eval"), &got); err != nil {
		t.Fatal(err)
	}
	for _, a := range got {
		a.diff(t)
		if t.Failed() {
			return
		}
	}
}
