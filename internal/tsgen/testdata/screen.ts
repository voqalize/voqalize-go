// Generated from screen.actions by `voqalize types`. Do not edit — regenerate with:
//   voqalize types screen.actions
//
// Every field of an action is present on the wire, `null` included, so nothing
// there is optional and no runtime validation is needed to narrow on `command`.

/** Put the table up. */
export interface ShowTable {
  rows: Row[];

  title: string;

  caption: string | null;

  urgency: Urgency;

  level: Level;

  meta: Record<string, string>;

  extra: Record<string, unknown>;

  anything: unknown;

  "data-tag": string;

  scores: (number | null)[];

  by_id: Record<string, Row>;

  tree: Node | null;

  flag: boolean;

  raw: string;

  /** Where it sits. */
  pin: Point;
}

/**
 * Take it down again.
 *
 * Answered by `table_closed`; see `Desk.on_rtvi` for what that does.
 * A comment end *​/ stays inside.
 */
export type Dismiss = Record<string, never>;

export interface OpenURL {
  url: string;

  new_tab: boolean;
}

/** The person picked a row. */
export interface RowPicked {
  row: Row;

  index: number;

  note?: string | null;

  quantity?: number;
}

export interface FilterChanged {
  filter: Filter;

  at?: Point | null;
}

export type Ping = Record<string, never>;

// ── Shapes used by the messages above ──────────────────────────────

/** What the person narrowed the list to (only an event reaches this). */
export interface Filter {
  query: string;

  limit?: number;

  tags?: string[] | null;
}

export type Level = 1 | 2;

/** A tree, so a shape can reach itself. */
export interface Node {
  name: string;

  children: Node[];
}

export interface Point {
  x: number;

  y: number;
}

/** One line of the table. */
export interface Row {
  /** What the row is called. */
  label: string;

  amount: number;

  count: number;
}

/** How loudly to show it. */
export type Urgency = 'low' | 'high' | "it's";

/** Everything the brain can put on screen, discriminated by `command`. */
export type UiAction =
  | { command: 'show_table'; payload: ShowTable }
  | { command: 'close_it'; payload: Dismiss }
  | { command: 'open_url'; payload: OpenURL };

export type UiActionCommand = UiAction['command'];

export const UI_ACTION_COMMANDS: readonly UiActionCommand[] = [
  'show_table',
  'close_it',
  'open_url',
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
  | { event: 'row_picked'; payload: RowPicked }
  | { event: 'filter_set'; payload: FilterChanged }
  | { event: 'ping'; payload: Ping };

export type AppEventName = AppEvent['event'];

export const APP_EVENT_NAMES: readonly AppEventName[] = [
  'row_picked',
  'filter_set',
  'ping',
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
