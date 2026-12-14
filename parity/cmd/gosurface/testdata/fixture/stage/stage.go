// Package stage is a subpackage.
package stage

import fixture "example.com/fixture"

type Move string

const MoveLeft Move = "left"

func Apply(m Move, c *fixture.Config) error { return nil }
