// Generated from parity/stage/specs/kit_watch.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/kit_watch.json --ts parity/stage/expected/kit_watch.ts --json parity/stage/expected/kit_watch.json --prompt parity/stage/expected/kit_watch.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of watch_kit, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "watch_kit",
  "slices": [
    {
      "id": "view",
      "fields": [
        {
          "name": "thing"
        },
        {
          "name": "label"
        }
      ]
    },
    {
      "id": "form",
      "fields": [
        {
          "name": "form"
        },
        {
          "name": "filled",
          "type": "array"
        },
        {
          "name": "missing",
          "type": "array"
        },
        {
          "name": "left",
          "type": "integer"
        },
        {
          "name": "done",
          "type": "boolean"
        }
      ]
    }
  ],
  "events": [
    {
      "id": "view.changed",
      "slice": "view",
      "op": "set"
    },
    {
      "id": "form.changed",
      "slice": "form",
      "op": "set"
    }
  ]
});

export const SPEC_SHA256 = "1446764afc69f30b5e41337d82fd8dc38656ef5e2a20e5585237f2cc7d8c690e";
