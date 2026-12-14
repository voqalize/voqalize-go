package stage

import (
	"slices"
	"sort"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pystr"
	"github.com/voqalize/voqalize-go/wire"
)

// Internal seam between SP (spec) and GN (gen): the spec as pydantic dumps
// it. See doc/phase3-seams.md.

// tree returns s as Python's
// s.model_dump(mode="json", by_alias=True, exclude_defaults=True) returns it:
// keys in the models' field order (by alias: "class", "$schema",
// "deadline_ms"), every field equal to its Python default left out (a
// default-valued nested model is still written, with its own defaults left
// out), integers as integers and floats as floats ([Value]), durations as
// whole milliseconds. "$schema" is kept when set; Canonical and PageSpec
// remove it. Owner: SP. Used by Canonical (SP) and PageSpec (GN).
func (s *StageSpec) tree() pyjson.Object {
	o := pyjson.Object{}
	put := func(key string, v any, keep bool) {
		if keep {
			o = append(o, pyjson.Member{Key: key, Value: v})
		}
	}
	put("$schema", s.Schema, s.Schema != "")
	put("stage", int64(s.Stage), true)
	put("id", s.ID, true)
	put("languages", strList(s.Languages), len(s.Languages) > 0)
	put("kits", list(s.Kits, dumpKitUse), len(s.Kits) > 0)
	put("moves", list(s.Moves, dumpMove), len(s.Moves) > 0)
	put("slices", list(s.Slices, dumpSlice), len(s.Slices) > 0)
	put("events", list(s.Events, dumpEvent), len(s.Events) > 0)
	put("plugins", list(s.Plugins, dumpPlugin), len(s.Plugins) > 0)
	return o
}

// members builds an Object, leaving out each member whose keep is false.
type members pyjson.Object

func (m *members) put(key string, v any, keep bool) {
	if keep {
		*m = append(*m, pyjson.Member{Key: key, Value: v})
	}
}

func list[T any](xs []T, dump func(T) pyjson.Object) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = dump(x)
	}
	return out
}

func strList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func dumpKitUse(u KitUse) pyjson.Object {
	var m members
	m.put("id", u.ID, true)
	m.put("major", int64(u.Major), true)
	m.put("moves", strList(u.Moves), u.Moves != nil)
	keys := u.eventOrder
	if len(keys) != len(u.Events) || slices.ContainsFunc(keys, func(k string) bool { _, ok := u.Events[k]; return !ok }) {
		keys = make([]string, 0, len(u.Events))
		for k := range u.Events {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	events := pyjson.Object{}
	for _, k := range keys {
		r := u.Events[k]
		var rm members
		rm.put("react", r.React, true)
		rm.put("ask", r.Ask, r.Ask != "")
		events = append(events, pyjson.Member{Key: k, Value: pyjson.Object(rm)})
	}
	m.put("events", events, len(events) > 0)
	return pyjson.Object(m)
}

func dumpItem(it ItemSpec) pyjson.Object {
	var m members
	m.put("type", string(it.Type), it.Type != "" && it.Type != ScalarString)
	m.put("enum", strList(it.Enum), it.Enum != nil)
	return pyjson.Object(m)
}

func dumpArg(a ArgSpec) pyjson.Object {
	var m members
	m.put("name", a.Name, true)
	m.put("type", a.Type, a.Type != "" && a.Type != "string")
	if a.Items != nil {
		m.put("items", dumpItem(*a.Items), true)
	}
	m.put("enum", strList(a.Enum), a.Enum != nil)
	m.put("optional", true, a.Optional)
	m.put("default", treeValue(a.Default), a.Default != nil)
	m.put("doc", a.Doc, a.Doc != "")
	return pyjson.Object(m)
}

// treeValue is a Value as pyjson writes it: Go's other int and float kinds
// as int64 and float64.
func treeValue(v Value) any {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case uint:
		return uint64(x)
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case float32:
		return float64(x)
	}
	return v
}

func dumpMove(mv MoveSpec) pyjson.Object {
	var m members
	m.put("id", mv.ID, true)
	m.put("verb", mv.Verb, mv.Verb != "")
	m.put("class", string(mv.Class), true)
	m.put("args", list(mv.Args, dumpArg), len(mv.Args) > 0)
	m.put("say", mv.Say, mv.Say != "")
	m.put("claims", strList(mv.Claims), len(mv.Claims) > 0)
	m.put("objects", strList(mv.Objects), len(mv.Objects) > 0)
	m.put("doc", mv.Doc, mv.Doc != "")
	m.put("notes", strList(mv.Notes), len(mv.Notes) > 0)
	return pyjson.Object(m)
}

func dumpField(f FieldSpec) pyjson.Object {
	var m members
	m.put("name", f.Name, true)
	m.put("type", f.Type, f.Type != "" && f.Type != "string")
	if f.Items != nil {
		m.put("items", dumpItem(*f.Items), true)
	}
	m.put("fields", list(f.Fields, dumpField), f.Fields != nil)
	m.put("enum", strList(f.Enum), f.Enum != nil)
	m.put("optional", true, f.Optional)
	m.put("private", true, f.Private)
	m.put("doc", f.Doc, f.Doc != "")
	return pyjson.Object(m)
}

func dumpSlice(s SliceSpec) pyjson.Object {
	var m members
	m.put("id", s.ID, true)
	m.put("fields", list(s.Fields, dumpField), true)
	m.put("window", int64(s.Window), s.Window != 0 && s.Window != Window)
	m.put("doc", s.Doc, s.Doc != "")
	return pyjson.Object(m)
}

func dumpEvent(e EventSpec) pyjson.Object {
	var m members
	m.put("id", e.ID, true)
	m.put("slice", e.Slice, true)
	m.put("op", e.Op, e.Op != "" && e.Op != "merge")
	m.put("note", e.Note, e.Note != "")
	m.put("react", e.React, e.React != "" && e.React != "note")
	m.put("ask", e.Ask, e.Ask != "")
	m.put("doc", e.Doc, e.Doc != "")
	return pyjson.Object(m)
}

func dumpPlugin(p PluginSpec) pyjson.Object {
	var m members
	m.put("name", p.Name, true)
	m.put("major", int64(p.Major), true)
	m.put("side", string(p.Side), true)
	m.put("class", string(p.Class), true)
	m.put("args", list(p.Args, dumpArg), len(p.Args) > 0)
	m.put("output", list(p.Output, dumpField), len(p.Output) > 0)
	m.put("egress", strList(p.Egress), len(p.Egress) > 0)
	m.put("deadline_ms", p.Deadline.Milliseconds(), true)
	m.put("pii", true, p.PII)
	m.put("doc", p.Doc, p.Doc != "")
	return pyjson.Object(m)
}

// ─── stage.schema.json ───────────────────────────────────────────────────────

// SpecSchema returns stage.schema.json: the JSON Schema of a spec, as
// Python's spec_schema() builds it from pydantic's model_json_schema (by
// alias, validation mode), with "$schema" and "title" first. The keys are in
// Python's order; `voqalize stage schema` writes it with
// json.dumps(indent=2, ensure_ascii=False).
func SpecSchema() wire.JSON {
	defs := map[string]pyjson.Object{}
	top := modelSchema(stageSpecModel, defs)
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	defsObj := pyjson.Object{}
	for _, name := range names {
		defsObj = append(defsObj, pyjson.Member{Key: name, Value: defs[name]})
	}
	body := sortSchema(append(top, pyjson.Member{Key: "$defs", Value: defsObj})).(pyjson.Object)
	out := pyjson.Object{
		{Key: "$schema", Value: "https://json-schema.org/draft/2020-12/schema"},
		{Key: "title", Value: "Stage Spec"},
	}
	for _, m := range body {
		if m.Key != "title" {
			out = append(out, m)
		}
	}
	b, err := pyjson.Dump(out)
	if err != nil {
		panic("stage: SpecSchema: " + err.Error())
	}
	return wire.JSON(b)
}

// modelSchema is pydantic's schema of model m (its $defs entry), adding the
// models it refers to into defs.
func modelSchema(m *model, defs map[string]pyjson.Object) pyjson.Object {
	props := pyjson.Object{}
	var required []any
	for _, f := range m.fields {
		props = append(props, pyjson.Member{Key: f.key, Value: fieldSchema(f, defs)})
		if !f.hasDef {
			required = append(required, f.key)
		}
	}
	o := pyjson.Object{
		{Key: "additionalProperties", Value: false},
		{Key: "description", Value: m.doc},
		{Key: "properties", Value: props},
	}
	if len(required) > 0 {
		o = append(o, pyjson.Member{Key: "required", Value: required})
	}
	return append(o, pyjson.Member{Key: "title", Value: m.name}, pyjson.Member{Key: "type", Value: "object"})
}

// fieldSchema is one property: its type's schema, its constraints, its
// default and (unless it is a model or enum reference, as pydantic leaves
// it out there) its title.
func fieldSchema(f field, defs map[string]pyjson.Object) pyjson.Object {
	o := typeSchema(f.t, defs)
	if f.pattern != "" {
		p := f.pattern
		if p == semverPattern {
			p = semverPatternPython
		}
		o = append(o, pyjson.Member{Key: "pattern", Value: p})
	}
	if f.ge != nil {
		o = append(o, pyjson.Member{Key: "minimum", Value: *f.ge})
	}
	if f.le != nil {
		o = append(o, pyjson.Member{Key: "maximum", Value: *f.le})
	}
	if f.hasDef && !f.factory {
		o = append(o, pyjson.Member{Key: "default", Value: f.def})
	}
	t := f.t
	if t.kind == kOpt {
		t = t.elem
	}
	if t.kind != kModel && t.kind != kEnum {
		o = append(o, pyjson.Member{Key: "title", Value: pystr.FieldTitle(f.key)})
	}
	return o
}

func typeSchema(t *ftype, defs map[string]pyjson.Object) pyjson.Object {
	typ := func(name string) pyjson.Object { return pyjson.Object{{Key: "type", Value: name}} }
	switch t.kind {
	case kStr:
		return typ("string")
	case kInt:
		return typ("integer")
	case kBool:
		return typ("boolean")
	case kOne:
		return pyjson.Object{{Key: "const", Value: int64(1)}, {Key: "type", Value: "integer"}}
	case kLit:
		var alts []any
		for _, g := range t.lits {
			if len(g) == 1 {
				alts = append(alts, pyjson.Object{{Key: "const", Value: g[0]}, {Key: "type", Value: "string"}})
			} else {
				alts = append(alts, pyjson.Object{{Key: "enum", Value: strList(g)}, {Key: "type", Value: "string"}})
			}
		}
		if len(alts) == 1 {
			return alts[0].(pyjson.Object)
		}
		return pyjson.Object{{Key: "anyOf", Value: alts}}
	case kEnum:
		defs["MoveClass"] = pyjson.Object{
			{Key: "description", Value: "How much a move changes, from nothing to something the person owns."},
			{Key: "enum", Value: strList(moveClassValues)},
			{Key: "title", Value: "MoveClass"},
			{Key: "type", Value: "string"},
		}
		return pyjson.Object{{Key: "$ref", Value: "#/$defs/MoveClass"}}
	case kOpt:
		return pyjson.Object{{Key: "anyOf", Value: []any{typeSchema(t.elem, defs), typ("null")}}}
	case kTuple:
		return pyjson.Object{{Key: "items", Value: typeSchema(t.elem, defs)}, {Key: "type", Value: "array"}}
	case kDict:
		return pyjson.Object{{Key: "additionalProperties", Value: typeSchema(t.elem, defs)}, {Key: "type", Value: "object"}}
	case kModel:
		m := t.model()
		if _, done := defs[m.name]; !done {
			defs[m.name] = nil // a model that holds itself refers to itself
			defs[m.name] = modelSchema(m, defs)
		}
		return pyjson.Object{{Key: "$ref", Value: "#/$defs/" + m.name}}
	case kValue:
		var alts []any
		for _, name := range []string{"string", "integer", "number", "boolean", "null"} {
			alts = append(alts, typ(name))
		}
		return pyjson.Object{{Key: "anyOf", Value: alts}}
	}
	panic("stage: typeSchema: unknown kind")
}

// sortSchema sorts every object's keys, as pydantic's GenerateJsonSchema
// does, except the members of "properties" (kept in field order) and a
// "default" value (kept as it is).
func sortSchema(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sortSchema(e)
		}
		return out
	case pyjson.Object:
		out := slices.Clone(x)
		slices.SortStableFunc(out, func(a, b pyjson.Member) int { return strings.Compare(a.Key, b.Key) })
		for i, m := range out {
			switch m.Key {
			case "default":
			case "properties":
				props := slices.Clone(m.Value.(pyjson.Object))
				for j, p := range props {
					props[j].Value = sortSchema(p.Value)
				}
				out[i].Value = props
			default:
				out[i].Value = sortSchema(m.Value)
			}
		}
		return out
	}
	return v
}
