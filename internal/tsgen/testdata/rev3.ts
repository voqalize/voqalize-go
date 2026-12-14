// Generated from rev3.actions by `voqalize types`. Do not edit — regenerate with:
//   voqalize types rev3.actions
//
// Every field of an action is present on the wire, `null` included, so nothing
// there is optional and no runtime validation is needed to narrow on `command`.

/** From elsewhere. */
export interface Ping {
  n: number;
}

export interface Show {
  payload: Payload;

  "data-x": string;

  "2x": number;

  $ok: string;

  _u: string;
}

/**
 * Clicked it.
 *
 * See `do_it` and `x.y`.
 */
export interface Clicked {
  payload: Payload;

  extra: EventOnly;

  when?: string | null;
}

export interface Typed {
  /** What was typed *​/ here. */
  text: string;
}

// ── Shapes used by the messages above ──────────────────────────────

export interface EventOnly {
  c?: number;

  d: Pos;

  e?: string[] | null;
}

/** Both directions reach this. */
export interface Payload {
  a: number;

  b: string | null;
}

export interface Pos {
  x: number;
}

/** Everything the brain can put on screen, discriminated by `command`. */
export type UiAction =
  | { command: 'ping'; payload: Ping }
  | { command: 'show'; payload: Show };

export type UiActionCommand = UiAction['command'];

export const UI_ACTION_COMMANDS: readonly UiActionCommand[] = [
  'ping',
  'show',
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
  | { event: 'ui.clicked'; payload: Clicked }
  | { event: 'typed'; payload: Typed };

export type AppEventName = AppEvent['event'];

export const APP_EVENT_NAMES: readonly AppEventName[] = [
  'ui.clicked',
  'typed',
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
