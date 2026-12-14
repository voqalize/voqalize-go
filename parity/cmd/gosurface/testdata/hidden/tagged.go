//go:build mytag

package hidden

// Tagged needs a custom build tag.
type Tagged struct{}

// TagConst and TagVar too.
const TagConst, tagConst = 1, 2

var TagVar, tagVar int

func (Tagged) Method() {}

func (*hiddenT) Exported() {}

type hiddenT struct{}
