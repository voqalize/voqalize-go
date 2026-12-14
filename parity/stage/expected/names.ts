// Generated from parity/stage/specs/names.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/names.json --ts parity/stage/expected/names.ts --json parity/stage/expected/names.json --prompt parity/stage/expected/names.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of type, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "type",
  "moves": [
    {
      "id": "a.open",
      "verb": "open",
      "class": "navigate",
      "args": [
        {
          "name": "page"
        }
      ]
    },
    {
      "id": "b.open",
      "class": "navigate"
    },
    {
      "id": "moves",
      "class": "look"
    },
    {
      "id": "spec",
      "class": "look"
    },
    {
      "id": "x.sort",
      "verb": "sort",
      "class": "reversible",
      "args": [
        {
          "name": "order",
          "enum": [
            "a-b",
            "a_b",
            "AB",
            "x 1",
            "x1"
          ]
        }
      ]
    },
    {
      "id": "sort_order",
      "class": "look",
      "args": [
        {
          "name": "x_1"
        },
        {
          "name": "x1"
        }
      ]
    },
    {
      "id": "read_request",
      "class": "look"
    }
  ],
  "slices": [
    {
      "id": "i_d",
      "fields": [
        {
          "name": "x"
        }
      ]
    },
    {
      "id": "id",
      "fields": []
    }
  ],
  "events": [
    {
      "id": "i_d.set",
      "slice": "i_d",
      "op": "set"
    }
  ]
});

export const SPEC_SHA256 = "a8b72b99978e6e48e5dde2635768053004edfdc396afe658cf602224709a4129";
