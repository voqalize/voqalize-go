package stage

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
)

//go:embed kits/*.json
var kitFiles embed.FS

// Kits holds the kits this SDK ships, by id: <id>.json at its root
// (commerce.json, watch.json), byte for byte the files Python ships in
// KITS_DIR.
var Kits fs.FS = mustSub(kitFiles, "kits")

func mustSub(f fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// ErrNoKit is what LoadKit returns (wrapped, with the id) when this SDK ships
// no kit by that id (Python's KeyError).
var ErrNoKit = errors.New("stage: no such kit")

// LoadKit returns a kit this SDK ships, read strictly from [Kits]; an error
// wrapping [ErrNoKit] when there is none by that id.
func LoadKit(id string) (*KitSpec, error) {
	data, err := fs.ReadFile(Kits, id+".json")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoKit, repr(id))
	}
	return loadKit(data)
}
