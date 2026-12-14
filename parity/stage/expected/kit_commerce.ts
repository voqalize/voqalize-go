// Generated from parity/stage/specs/kit_commerce.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/kit_commerce.json --ts parity/stage/expected/kit_commerce.ts --json parity/stage/expected/kit_commerce.json --prompt parity/stage/expected/kit_commerce.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of commerce_kit, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "commerce_kit",
  "moves": [
    {
      "id": "commerce.filter",
      "verb": "filter",
      "class": "reversible",
      "args": [
        {
          "name": "facet"
        },
        {
          "name": "value",
          "optional": true
        },
        {
          "name": "path",
          "optional": true
        }
      ]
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
      "id": "commerce.search",
      "class": "reversible",
      "args": [
        {
          "name": "query"
        },
        {
          "name": "open_index",
          "type": "integer",
          "optional": true
        }
      ]
    },
    {
      "id": "commerce.compare",
      "verb": "compare",
      "class": "look",
      "args": [
        {
          "name": "first",
          "type": "integer"
        },
        {
          "name": "second",
          "type": "integer"
        },
        {
          "name": "third",
          "type": "integer",
          "optional": true
        },
        {
          "name": "fourth",
          "type": "integer",
          "optional": true
        }
      ]
    },
    {
      "id": "commerce.open_item",
      "class": "navigate",
      "args": [
        {
          "name": "path"
        }
      ]
    },
    {
      "id": "commerce.variant",
      "verb": "variant",
      "class": "reversible",
      "args": [
        {
          "name": "option"
        },
        {
          "name": "value"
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
    },
    {
      "id": "commerce.cart_update",
      "class": "confirmed",
      "args": [
        {
          "name": "path"
        },
        {
          "name": "qty",
          "type": "integer"
        }
      ]
    },
    {
      "id": "commerce.cart_show",
      "verb": "cart",
      "class": "look",
      "args": [
        {
          "name": "open",
          "type": "boolean",
          "default": true
        }
      ]
    }
  ],
  "slices": [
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
    }
  ],
  "events": [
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
    }
  ]
});

export const SPEC_SHA256 = "4d91845556ce5caf5c113dd1fca1254dbb0d3792f58c62694e6be25681b6dc83";
