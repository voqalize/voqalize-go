// Generated from parity/stage/specs/findings.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/findings.json --ts parity/stage/expected/findings.ts --json parity/stage/expected/findings.json --prompt parity/stage/expected/findings.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of findings, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "findings",
  "moves": [
    {
      "id": "f.untaught",
      "verb": "ring",
      "class": "look"
    },
    {
      "id": "f.miss",
      "verb": "miss",
      "class": "navigate"
    },
    {
      "id": "f.wrong",
      "verb": "tell",
      "class": "look",
      "args": [
        {
          "name": "topic"
        }
      ]
    },
    {
      "id": "f.other",
      "verb": "mark",
      "class": "look"
    },
    {
      "id": "f.fence",
      "verb": "fence",
      "class": "look",
      "args": [
        {
          "name": "code",
          "enum": [
            "```py"
          ]
        }
      ]
    },
    {
      "id": "f.leak",
      "verb": "leak",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": [
            "x"
          ]
        },
        {
          "name": "b",
          "enum": [
            "certain_tool_call"
          ]
        }
      ]
    },
    {
      "id": "f.api",
      "verb": "api",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": [
            "DEFAULT_APİ.read",
            "z"
          ]
        }
      ]
    },
    {
      "id": "f.json",
      "verb": "json",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": [
            "{'Name' :1 \t"
          ]
        }
      ]
    },
    {
      "id": "f.tag",
      "verb": "tag",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": [
            "<Tool_Code>\n​😀é͸"
          ]
        }
      ]
    },
    {
      "id": "f.word",
      "verb": "word",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": [
            "xcertain_tool_call",
            "y"
          ]
        }
      ]
    },
    {
      "id": "f.empty",
      "verb": "nothing",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": []
        }
      ]
    },
    {
      "id": "f.emptytool",
      "class": "look",
      "args": [
        {
          "name": "a",
          "enum": []
        },
        {
          "name": "b",
          "enum": [
            "it's \"q\""
          ]
        }
      ]
    },
    {
      "id": "f.bare",
      "class": "confirmed"
    },
    {
      "id": "f.nav",
      "class": "navigate"
    },
    {
      "id": "f.ok",
      "class": "reversible"
    },
    {
      "id": "f.look",
      "class": "look"
    }
  ],
  "slices": [
    {
      "id": "lonely",
      "fields": [
        {
          "name": "a"
        }
      ]
    },
    {
      "id": "used",
      "fields": []
    }
  ],
  "events": [
    {
      "id": "used.set",
      "slice": "used",
      "op": "set"
    }
  ]
});

export const SPEC_SHA256 = "0cb67927643d64eb9863ed6d41700dd5a6e485f2af4356a455bb0ce7f2fdda4f";
