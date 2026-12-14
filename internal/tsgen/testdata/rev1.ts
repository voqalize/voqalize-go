// Generated from rev1.actions by `voqalize types`. Do not edit — regenerate with:
//   voqalize types rev1.actions
//
// Every field of an action is present on the wire, `null` included, so nothing
// there is optional and no runtime validation is needed to narrow on `command`.

/** Place it. */
export interface PlaceOrder {
  id: string;

  created: string;

  branch: Branch;

  boxed: Box_Leaf_;

  boxed_str: Box_str_;

  maybe_strs: (string | null)[] | null;

  /**
   * Line one.
   * Line two.
   */
  twice: number | null;

  weight: number;
}

export interface HTTPRequestSent {
  url: string;
}

export type Get2FACode = Record<string, never>;

export interface TreeChanged {
  branch: Branch;

  leaf?: Leaf | null;

  labels?: string[];

  counts?: Record<string, number>;

  extra_note?: string;
}

// ── Shapes used by the messages above ──────────────────────────────

export interface Box_Leaf_ {
  item: Leaf;

  items: Leaf[];
}

export interface Box_str_ {
  item: string;

  items: string[];
}

export interface Branch {
  leaf: Leaf;

  leaves: Leaf[][];

  maybe: Leaf | null;

  maybe_list: Leaf[] | null;

  by_key: Record<string, Leaf | null>;

  deep: Record<string, Record<string, number>[]>;
}

/**
 * A leaf.
 *
 * Second paragraph with `a.b.Leaf` and `code`.
 */
export interface Leaf {
  v: number;

  note: string | null;
}

/** Everything the brain can put on screen, discriminated by `command`. */
export type UiAction =
  | { command: 'place_order'; payload: PlaceOrder }
  | { command: 'http_request_sent'; payload: HTTPRequestSent }
  | { command: 'get2_fa_code'; payload: Get2FACode };

export type UiActionCommand = UiAction['command'];

export const UI_ACTION_COMMANDS: readonly UiActionCommand[] = [
  'place_order',
  'http_request_sent',
  'get2_fa_code',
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
  | { event: 'tree_changed'; payload: TreeChanged };

export type AppEventName = AppEvent['event'];

export const APP_EVENT_NAMES: readonly AppEventName[] = [
  'tree_changed',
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
