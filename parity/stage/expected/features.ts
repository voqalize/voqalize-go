// Generated from parity/stage/specs/features.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/features.json --ts parity/stage/expected/features.ts --json parity/stage/expected/features.json --prompt parity/stage/expected/features.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of features, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "features",
  "moves": [
    {
      "id": "core.show",
      "verb": "show",
      "class": "look",
      "args": [
        {
          "name": "target"
        }
      ]
    },
    {
      "id": "trip.pick",
      "verb": "pick",
      "class": "navigate",
      "args": [
        {
          "name": "place",
          "enum": [
            "Málaga",
            "São Paulo",
            "東京",
            "a b",
            "",
            "1st"
          ]
        },
        {
          "name": "nights",
          "type": "integer",
          "optional": true
        },
        {
          "name": "adults",
          "type": "integer",
          "default": 2
        },
        {
          "name": "budget",
          "type": "number",
          "default": 99.5
        }
      ]
    },
    {
      "id": "trip.filter",
      "class": "reversible",
      "args": [
        {
          "name": "tags",
          "type": "array"
        },
        {
          "name": "colors",
          "type": "array",
          "items": {
            "enum": [
              "red",
              "dark-blue"
            ]
          },
          "optional": true
        },
        {
          "name": "sizes",
          "type": "array",
          "items": {
            "type": "integer"
          }
        },
        {
          "name": "weights",
          "type": "array",
          "items": {
            "type": "number"
          },
          "optional": true
        },
        {
          "name": "flags",
          "type": "array",
          "items": {
            "type": "boolean"
          }
        },
        {
          "name": "exact",
          "type": "boolean",
          "default": false
        },
        {
          "name": "rated",
          "type": "boolean",
          "default": true
        },
        {
          "name": "zero",
          "type": "number",
          "default": 0.0
        },
        {
          "name": "zeroint",
          "type": "integer",
          "default": 0
        },
        {
          "name": "neg",
          "type": "number",
          "default": -1e-07
        },
        {
          "name": "big",
          "type": "number",
          "default": 1e+16
        },
        {
          "name": "label",
          "default": "all `of` them"
        }
      ]
    },
    {
      "id": "trip.book",
      "class": "confirmed",
      "args": [
        {
          "name": "trip_id"
        },
        {
          "name": "when",
          "optional": true
        }
      ]
    },
    {
      "id": "trip.print",
      "class": "look"
    },
    {
      "id": "commerce.sort",
      "verb": "sort",
      "class": "reversible",
      "args": [
        {
          "name": "order",
          "enum": [
            "price_asc",
            "price_desc",
            "relevance",
            "newest"
          ]
        },
        {
          "name": "path",
          "optional": true
        }
      ]
    },
    {
      "id": "commerce.cart_add",
      "class": "confirmed",
      "args": [
        {
          "name": "path"
        },
        {
          "name": "qty",
          "type": "integer",
          "default": 1
        }
      ]
    }
  ],
  "slices": [
    {
      "id": "trip",
      "fields": [
        {
          "name": "place"
        },
        {
          "name": "nights",
          "type": "integer",
          "optional": true
        },
        {
          "name": "price",
          "type": "number"
        },
        {
          "name": "open",
          "type": "boolean"
        },
        {
          "name": "kind",
          "enum": [
            "beach",
            "city"
          ]
        },
        {
          "name": "email",
          "private": true
        },
        {
          "name": "tags",
          "type": "array",
          "items": {}
        },
        {
          "name": "rooms",
          "type": "array",
          "fields": [
            {
              "name": "name"
            },
            {
              "name": "beds",
              "type": "object",
              "fields": [
                {
                  "name": "count",
                  "type": "integer"
                }
              ]
            }
          ]
        },
        {
          "name": "owner",
          "type": "object",
          "fields": [
            {
              "name": "name"
            }
          ]
        }
      ]
    },
    {
      "id": "notes",
      "fields": []
    },
    {
      "id": "listing",
      "fields": [
        {
          "name": "path"
        },
        {
          "name": "title"
        },
        {
          "name": "count",
          "type": "integer",
          "optional": true
        },
        {
          "name": "filters",
          "type": "array",
          "fields": [
            {
              "name": "facet"
            },
            {
              "name": "on",
              "type": "array"
            },
            {
              "name": "options",
              "type": "array"
            }
          ]
        },
        {
          "name": "sort",
          "optional": true
        },
        {
          "name": "items",
          "type": "array",
          "fields": [
            {
              "name": "path"
            },
            {
              "name": "name"
            },
            {
              "name": "price",
              "type": "number",
              "optional": true
            },
            {
              "name": "regular_price",
              "type": "number",
              "optional": true
            }
          ]
        }
      ]
    },
    {
      "id": "cart",
      "fields": [
        {
          "name": "count",
          "type": "integer"
        },
        {
          "name": "subtotal",
          "type": "number",
          "optional": true
        },
        {
          "name": "items",
          "type": "array",
          "fields": [
            {
              "name": "path"
            },
            {
              "name": "name"
            },
            {
              "name": "qty",
              "type": "integer"
            },
            {
              "name": "price",
              "type": "number",
              "optional": true
            }
          ]
        },
        {
          "name": "free_shipping_left",
          "type": "number",
          "optional": true
        }
      ]
    },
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
      "id": "trip.shown",
      "slice": "trip",
      "op": "set"
    },
    {
      "id": "trip.changed",
      "slice": "trip"
    },
    {
      "id": "trip.cleared",
      "slice": "trip",
      "op": "clear"
    },
    {
      "id": "notes.set",
      "slice": "notes"
    },
    {
      "id": "listing.shown",
      "slice": "listing",
      "op": "set"
    },
    {
      "id": "listing.filtered",
      "slice": "listing",
      "op": "set"
    },
    {
      "id": "listing.sorted",
      "slice": "listing",
      "op": "set"
    },
    {
      "id": "cart.changed",
      "slice": "cart",
      "op": "set"
    },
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
  ],
  "plugins": [
    {
      "name": "trip.prices",
      "major": 2,
      "side": "page",
      "class": "reversible",
      "args": [
        {
          "name": "ids",
          "type": "array"
        }
      ],
      "output": [
        {
          "name": "price",
          "type": "number"
        },
        {
          "name": "rows",
          "type": "array",
          "fields": [
            {
              "name": "id"
            }
          ]
        }
      ],
      "egress": [
        "https://api.example.com",
        "https://cdn.example.com:8443"
      ],
      "deadline_ms": 5000,
      "pii": true
    },
    {
      "name": "math.sum",
      "major": 1,
      "side": "brain",
      "class": "look",
      "deadline_ms": 1
    }
  ]
});

export const SPEC_SHA256 = "012f18e0c437c02af9c46fe1e90bf947fd3590a630c54bc13d6857f73ee5f301";
