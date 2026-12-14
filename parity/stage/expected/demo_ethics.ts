// Generated from parity/stage/specs/demo_ethics.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/demo_ethics.json --ts parity/stage/expected/demo_ethics.ts --json parity/stage/expected/demo_ethics.json --prompt parity/stage/expected/demo_ethics.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of ethics, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "ethics",
  "moves": [
    {
      "id": "site.go",
      "class": "navigate",
      "args": [
        {
          "name": "page",
          "enum": [
            "contact",
            "speakup"
          ]
        }
      ]
    },
    {
      "id": "intake.show",
      "verb": "show",
      "class": "look",
      "args": [
        {
          "name": "target"
        }
      ]
    },
    {
      "id": "intake.begin",
      "class": "reversible",
      "args": [
        {
          "name": "track",
          "enum": [
            "ethics",
            "danger",
            "service",
            "hr"
          ]
        }
      ]
    },
    {
      "id": "intake.step",
      "class": "navigate",
      "args": [
        {
          "name": "step"
        }
      ]
    },
    {
      "id": "intake.category",
      "class": "reversible",
      "args": [
        {
          "name": "category",
          "enum": [
            "posh",
            "bribery",
            "fraud",
            "coi",
            "safety",
            "labour",
            "harassment",
            "data",
            "retaliation",
            "product",
            "conduct"
          ]
        },
        {
          "name": "issue_types",
          "type": "array",
          "optional": true
        }
      ]
    },
    {
      "id": "intake.choose",
      "class": "reversible",
      "args": [
        {
          "name": "field"
        },
        {
          "name": "options",
          "type": "array"
        }
      ]
    },
    {
      "id": "intake.text",
      "class": "reversible",
      "args": [
        {
          "name": "field"
        },
        {
          "name": "text"
        },
        {
          "name": "mode",
          "enum": [
            "replace",
            "append"
          ],
          "default": "replace"
        }
      ]
    },
    {
      "id": "intake.number",
      "class": "reversible",
      "args": [
        {
          "name": "field"
        },
        {
          "name": "value",
          "type": "integer"
        },
        {
          "name": "approx",
          "type": "boolean",
          "default": true
        }
      ]
    },
    {
      "id": "intake.when",
      "class": "reversible",
      "args": [
        {
          "name": "kind",
          "enum": [
            "date",
            "period",
            "ongoing",
            "unsure"
          ]
        },
        {
          "name": "start",
          "optional": true
        },
        {
          "name": "end",
          "optional": true
        },
        {
          "name": "note",
          "optional": true
        }
      ]
    },
    {
      "id": "intake.where",
      "class": "reversible",
      "args": [
        {
          "name": "unit_code",
          "optional": true
        },
        {
          "name": "field",
          "enum": [
            "where",
            "store",
            "hr_unit"
          ],
          "default": "where"
        },
        {
          "name": "city",
          "optional": true
        },
        {
          "name": "pin",
          "optional": true
        },
        {
          "name": "note",
          "optional": true
        }
      ]
    },
    {
      "id": "intake.person",
      "class": "reversible",
      "args": [
        {
          "name": "kind",
          "enum": [
            "subject",
            "witness",
            "affected"
          ]
        },
        {
          "name": "role"
        },
        {
          "name": "name",
          "optional": true
        },
        {
          "name": "unit_code",
          "optional": true
        },
        {
          "name": "note",
          "optional": true
        }
      ]
    },
    {
      "id": "intake.anonymity",
      "class": "reversible",
      "args": [
        {
          "name": "mode",
          "enum": [
            "named",
            "confidential",
            "anonymous"
          ]
        }
      ]
    },
    {
      "id": "intake.review",
      "class": "reversible",
      "args": [
        {
          "name": "title"
        },
        {
          "name": "summary"
        },
        {
          "name": "timeline",
          "type": "array"
        },
        {
          "name": "statements",
          "type": "array",
          "optional": true
        },
        {
          "name": "triage",
          "type": "array"
        },
        {
          "name": "next_steps",
          "type": "array"
        },
        {
          "name": "questions",
          "type": "array"
        }
      ]
    },
    {
      "id": "intake.noted",
      "class": "reversible",
      "args": [
        {
          "name": "summary"
        },
        {
          "name": "order_ref",
          "optional": true
        }
      ]
    }
  ],
  "slices": [
    {
      "id": "screen",
      "fields": [
        {
          "name": "path"
        },
        {
          "name": "page"
        }
      ]
    },
    {
      "id": "intake",
      "fields": [
        {
          "name": "track",
          "optional": true
        },
        {
          "name": "step",
          "optional": true
        },
        {
          "name": "field",
          "optional": true
        },
        {
          "name": "value",
          "optional": true
        },
        {
          "name": "values",
          "type": "array",
          "optional": true
        },
        {
          "name": "count",
          "type": "integer",
          "optional": true
        },
        {
          "name": "names",
          "type": "array",
          "optional": true
        },
        {
          "name": "ref",
          "optional": true
        },
        {
          "name": "pin",
          "optional": true
        },
        {
          "name": "kind",
          "optional": true
        },
        {
          "name": "label",
          "optional": true
        }
      ]
    }
  ],
  "events": [
    {
      "id": "screen.viewed",
      "slice": "screen",
      "op": "set"
    },
    {
      "id": "intake.opened",
      "slice": "intake"
    },
    {
      "id": "intake.step_opened",
      "slice": "intake"
    },
    {
      "id": "intake.changed",
      "slice": "intake"
    },
    {
      "id": "person.changed",
      "slice": "intake"
    },
    {
      "id": "evidence.changed",
      "slice": "intake"
    },
    {
      "id": "contact.changed",
      "slice": "intake"
    },
    {
      "id": "case.submitted",
      "slice": "intake"
    },
    {
      "id": "case.noted",
      "slice": "intake"
    }
  ]
});

export const SPEC_SHA256 = "12a479c73b21744d07ce72cdd3e0b8fcd5d2080f393fca4d4bb08553ad7de43f";
