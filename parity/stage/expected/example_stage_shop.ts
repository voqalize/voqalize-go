// Generated from parity/stage/specs/example_stage_shop.json by `voqalize stage gen`. Do not edit — regenerate with:
//   voqalize stage gen parity/stage/specs/example_stage_shop.json --ts parity/stage/expected/example_stage_shop.ts --json parity/stage/expected/example_stage_shop.json --prompt parity/stage/expected/example_stage_shop.prompt
import { defineScene } from "@voqalize/stage";

/** The moves of shop, from its Stage Spec. */
export const scene = defineScene({
  "stage": 1,
  "id": "shop",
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

export const SPEC_SHA256 = "72e1aa04cf4298aba77e2e95f3a10ffa01240f68c5676b618addfaa13e87216a";
