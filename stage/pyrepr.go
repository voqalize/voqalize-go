package stage

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// Python's repr and str of the values the director and the mirror log and
// say, so a log line or a note reads as Python's does.

// pyRepr is Python's repr of a str (Unicode 15.0.0's printable set).
func pyRepr(s string) string { return pyunicode.Repr(s) }

// pyStrList is Python's str of a list of str: ['a', 'b'].
func pyStrList(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = pyRepr(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// pyFloatStr is Python's str (and repr) of a float: inf, nan, 1.0, 1e+16.
func pyFloatStr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	return pyjson.FormatFloat(f)
}

// pyNumberStr is Python's str of the number a JSON number reads as.
func pyNumberStr(n pyjson.Number) string {
	if n.IsInt() {
		if b, ok := new(big.Int).SetString(string(n), 10); ok {
			return b.String()
		}
		return string(n)
	}
	f, _ := n.Float64()
	return pyFloatStr(f)
}

// pyTreeRepr is Python's repr of a json.loads value (a value tree).
func pyTreeRepr(x any) string {
	switch x := x.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return pyRepr(goStr(x))
	case pyjson.Number:
		return pyNumberStr(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = pyTreeRepr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case pyjson.Object:
		parts := make([]string, len(x))
		for i, m := range x {
			parts[i] = pyRepr(goStr(m.Key)) + ": " + pyTreeRepr(m.Value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(x)
}

// goStr is a tree string with each lone surrogate (kept as WTF-8, as
// Python keeps it) as one U+FFFD, and any other byte that is not UTF-8 as
// one too: a Go string cannot hold a surrogate, so a Mirror's Read, Value,
// notes and logs say U+FFFD where Python would keep the surrogate.
func goStr(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b.WriteRune(utf8.RuneError)
			if s[i] == 0xED && i+2 < len(s) && s[i+1]&0xE0 == 0xA0 && s[i+2]&0xC0 == 0x80 {
				n = 3 // a WTF-8 surrogate is one code point
			}
		} else {
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// goTree is x (a value tree) with every string, keys included, as goStr
// writes it.
func goTree(x any) any {
	switch x := x.(type) {
	case string:
		return goStr(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = goTree(e)
		}
		return out
	case pyjson.Object:
		out := make(pyjson.Object, len(x))
		for i, m := range x {
			out[i] = pyjson.Member{Key: goStr(m.Key), Value: goTree(m.Value)}
		}
		return out
	}
	return x
}

// pyArgRepr is Python's repr of an ArgValue.
func pyArgRepr(v ArgValue) string {
	if v == nil {
		return "None"
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Bool:
		if rv.Bool() {
			return "True"
		}
		return "False"
	case reflect.String:
		return pyRepr(rv.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32:
		g, _ := strconv.ParseFloat(strconv.FormatFloat(rv.Float(), 'g', -1, 32), 64)
		return pyFloatStr(g)
	case reflect.Float64:
		return pyFloatStr(rv.Float())
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.String {
			if rv.IsNil() {
				return "None"
			}
			items := make([]string, rv.Len())
			for i := range items {
				items[i] = rv.Index(i).String()
			}
			return pyStrList(items)
		}
	}
	return fmt.Sprint(v)
}

// pyArgsRepr is Python's str of a dict of tool arguments: {'size': 'L'}.
func pyArgsRepr(args ToolArgs) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = pyRepr(a.Name) + ": " + pyArgRepr(a.Value)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// checkArg reports whether v is an ArgValue: nil, a string, a bool, any
// integer, a float, or a []string (named types of those kinds too).
func checkArg(v ArgValue) error {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return nil
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.String {
			return nil
		}
	}
	return fmt.Errorf("a %T is not an ArgValue (a string, an integer, a float, a bool, a []string or nil)", v)
}

// checkArgs checks every value of args.
func checkArgs(args ToolArgs) error {
	for _, a := range args {
		if err := checkArg(a.Value); err != nil {
			return fmt.Errorf("stage: argument %s: %w", pyRepr(a.Name), err)
		}
	}
	return nil
}

// argsEqual is Python's == of two dicts of tool arguments: the same names,
// in any order, each value equal as Python compares them (1 == 1.0 == True).
func argsEqual(a, b ToolArgs) bool {
	a, b = a.dict(), b.dict()
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		y, ok := b.Get(x.Name)
		if !ok || !argEqual(x.Value, y) {
			return false
		}
	}
	return true
}

// argEqual is Python's == of two ArgValues.
func argEqual(x, y ArgValue) bool {
	if x == nil || y == nil {
		return x == nil && y == nil
	}
	xv, yv := reflect.ValueOf(x), reflect.ValueOf(y)
	if xv.Kind() == reflect.String || yv.Kind() == reflect.String {
		return xv.Kind() == reflect.String && yv.Kind() == reflect.String && xv.String() == yv.String()
	}
	if xv.Kind() == reflect.Slice || yv.Kind() == reflect.Slice {
		if xv.Kind() != reflect.Slice || yv.Kind() != reflect.Slice || xv.Len() != yv.Len() {
			return false
		}
		for i := range xv.Len() {
			if !argEqual(xv.Index(i).Interface(), yv.Index(i).Interface()) {
				return false
			}
		}
		return true
	}
	xn, xok := argNumber(xv)
	yn, yok := argNumber(yv)
	return xok && yok && numEqual(xn, yn)
}

// pyNum is a Python bool, int or float, for comparing.
type pyNum struct {
	isFloat bool
	i       *big.Int
	f       float64
}

func argNumber(v reflect.Value) (pyNum, bool) {
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			return pyNum{i: big.NewInt(1)}, true
		}
		return pyNum{i: big.NewInt(0)}, true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return pyNum{i: big.NewInt(v.Int())}, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return pyNum{i: new(big.Int).SetUint64(v.Uint())}, true
	case reflect.Float32:
		g, _ := strconv.ParseFloat(strconv.FormatFloat(v.Float(), 'g', -1, 32), 64)
		return pyNum{isFloat: true, f: g}, true
	case reflect.Float64:
		return pyNum{isFloat: true, f: v.Float()}, true
	}
	return pyNum{}, false
}

// numEqual compares two numbers exactly, as Python compares an int with a
// float (never through a rounding conversion); NaN equals nothing.
func numEqual(a, b pyNum) bool {
	if !a.isFloat && !b.isFloat {
		return a.i.Cmp(b.i) == 0
	}
	if a.isFloat && b.isFloat {
		return a.f == b.f
	}
	if b.isFloat {
		a, b = b, a
	}
	// a is a float, b an int.
	if math.IsNaN(a.f) || math.IsInf(a.f, 0) || a.f != math.Trunc(a.f) {
		return false
	}
	ai, _ := new(big.Float).SetFloat64(a.f).Int(nil)
	return ai.Cmp(b.i) == 0
}

// treeEqual is Python's == of two json.loads values: dicts in any order,
// numbers by value (1 == 1.0 == True), and NaN equal to NaN: json.loads
// gives every NaN it reads as one float object, and Python's == of two
// dicts or lists takes the same object as equal, so a page that sends NaN
// again has not changed it.
func treeEqual(x, y any) bool {
	switch xv := x.(type) {
	case nil:
		return y == nil
	case string:
		ys, ok := y.(string)
		return ok && xv == ys
	case []any:
		ys, ok := y.([]any)
		if !ok || len(xv) != len(ys) {
			return false
		}
		for i := range xv {
			if !treeEqual(xv[i], ys[i]) {
				return false
			}
		}
		return true
	case pyjson.Object:
		ys, ok := y.(pyjson.Object)
		if !ok || len(xv) != len(ys) {
			return false
		}
		for _, m := range xv {
			v, ok := ys.Get(m.Key)
			if !ok || !treeEqual(m.Value, v) {
				return false
			}
		}
		return true
	}
	xn, xok := treeNumber(x)
	yn, yok := treeNumber(y)
	if xok && yok && xn.isFloat && yn.isFloat && math.IsNaN(xn.f) && math.IsNaN(yn.f) {
		return true
	}
	return xok && yok && numEqual(xn, yn)
}

func treeNumber(x any) (pyNum, bool) {
	switch x := x.(type) {
	case bool:
		return argNumber(reflect.ValueOf(x))
	case pyjson.Number:
		if x.IsInt() {
			n, ok := new(big.Int).SetString(string(x), 10)
			return pyNum{i: n}, ok
		}
		f, err := x.Float64()
		return pyNum{isFloat: true, f: f}, err == nil
	}
	return pyNum{}, false
}
