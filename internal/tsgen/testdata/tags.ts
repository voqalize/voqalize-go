// Generated from tags.actions by `voqalize types`. Do not edit — regenerate with:
//   voqalize types tags.actions
//
// Every field of an action is present on the wire, `null` included, so nothing
// there is optional and no runtime validation is needed to narrow on `command`.

/** Put an item in the basket. */
export interface AddItem {
  /** The item's code. */
  sku: string;

  /** How many. */
  quantity: number;

  /** What they asked for. */
  note: string | null;

  total: number;

  price: Price;

  lines: number;
}

export interface BasketShown {
  lines: Line[];
}

export interface BasketEdited {
  /** What they changed. */
  edits: Edit[];

  page?: string;
}

// ── Shapes used by the messages above ──────────────────────────────

/** Only events reach this. */
export interface Edit {
  line: Line;

  why?: string;

  tags?: string[];
}

/** A line of the basket. Both directions reach it. */
export interface Line {
  sku: string;

  /** How many. */
  quantity: number;
}

/** Only actions reach this. */
export interface Price {
  net: number;

  gross: number;
}

/** Everything the brain can put on screen, discriminated by `command`. */
export type UiAction =
  | { command: 'add_item'; payload: AddItem }
  | { command: 'basket_shown'; payload: BasketShown };

export type UiActionCommand = UiAction['command'];

export const UI_ACTION_COMMANDS: readonly UiActionCommand[] = [
  'add_item',
  'basket_shown',
];

const _known = new Set<string>(UI_ACTION_COMMANDS);

/**
 * Narrow a `ui-command` off the wire. Returns null for a command this file
 * does not declare — a page and a brain ship separately, and an older page
 * receiving a newer action should ignore it, not throw.
 */
export function asUiAction(command: string, payload: unknown): UiAction | null {
  return _known.has(command) ? ({ command, payload } as UiAction) : null;
}

/**
 * Call this in a `switch`'s default arm. Adding an action then fails to
 * compile here until the new case is handled — which is the whole point of
 * generating this file.
 */
export function unhandledUiAction(action: never): never {
  throw new Error(`Unhandled action: ${JSON.stringify(action)}`);
}

/** Everything the person can do on screen, discriminated by `event`. */
export type AppEvent =
  | { event: 'basket_edited'; payload: BasketEdited };

export type AppEventName = AppEvent['event'];

export const APP_EVENT_NAMES: readonly AppEventName[] = [
  'basket_edited',
];

/**
 * Send one thing the person did. `send` is a pipecat client's `sendUIEvent`,
 * or null before the call connects — a gesture made off-call is dropped,
 * which is right: there is no brain that missed it.
 *
 * The name picks the payload type, so a field renamed in Python stops
 * compiling here rather than arriving as a shape the brain discards.
 */
export function sendAppEvent(
  send: ((event: string, payload?: unknown) => void) | null | undefined,
  event: AppEvent,
): void {
  send?.(event.event, event.payload);
}
