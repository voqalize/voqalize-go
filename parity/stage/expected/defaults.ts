// Generated from parity/stage/specs/defaults.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/defaults.json --ts parity/stage/expected/defaults.ts --json parity/stage/expected/defaults.json --prompt parity/stage/expected/defaults.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of defaults, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "defaults",
  "moves": [
    {
      "id": "a.show",
      "verb": "show",
      "class": "look",
      "args": [
        {
          "name": "x"
        }
      ]
    },
    {
      "id": "a.go",
      "class": "navigate"
    },
    {
      "id": "b.go",
      "class": "navigate",
      "args": [
        {
          "name": "n",
          "type": "integer",
          "default": 1.0
        },
        {
          "name": "m",
          "type": "number",
          "default": 1
        },
        {
          "name": "on",
          "type": "boolean",
          "default": 1
        }
      ]
    }
  ],
  "slices": [
    {
      "id": "s",
      "fields": [
        {
          "name": "f"
        },
        {
          "name": "g",
          "type": "array",
          "items": {}
        }
      ]
    }
  ],
  "events": [
    {
      "id": "s.x",
      "slice": "s"
    }
  ],
  "plugins": [
    {
      "name": "p",
      "major": 1,
      "side": "page",
      "class": "look",
      "deadline_ms": 10
    }
  ]
});

export const SPEC_SHA256 = "926cb1aa719a2cac4819071e5b35d6261c6045e66e2ff57312953de012c7c927";
