package voqalize

import (
	"fmt"
	"reflect"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// A tool's arguments are read by the same lax reader as an app event's
// payload (Python: the tool's argument model's model_validate over the dict
// json.loads made), for voqalize/voice through internal/laxhook.

func init() { laxhook.Decode = decodeLaxArguments }

// decodeLaxArguments is laxhook.Decode.
func decodeLaxArguments(raw []byte, ptr any) error {
	tree, err := pyjson.Parse(raw)
	if err != nil {
		return fmt.Errorf("arguments are not JSON: %w", err)
	}
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return fmt.Errorf("arguments must be a JSON object, got %s", pyunicode.Repr(string(raw)))
	}
	v := reflect.ValueOf(ptr)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return fmt.Errorf("voqalize: arguments are read into a non-nil pointer, not %T", ptr)
	}
	v = v.Elem()
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		v = v.Elem()
	}
	t := v.Type()
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("voqalize: arguments are read into a struct, not %s", t)
	}
	sf, _ := nestedStructs.Load(t)
	if sf == nil {
		sf, _ = nestedStructs.LoadOrStore(t, describeStruct(t))
	}
	r := laxReader{enums: true}
	return r.fill(sf.(structFields), obj, v, r.strictType(t))
}
