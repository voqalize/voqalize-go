package stage

import "github.com/voqalize/voqalize-go/internal/pyjson"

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
	panic("voqalize: not implemented")
}
