// utils/actions.ts — the page's event handlers. An element names what it does
// in a data attribute named for the event (data-click, data-input,
// data-change, data-keydown, data-submit, data-toggle, data-error), with its
// arguments in other data attributes (data-id). One listener per event type
// finds the nearest such element and runs the action registered under that
// name. The markup carries no script, so the Content-Security-Policy can
// forbid inline script.
//
// The listener is on window in the capture phase: it runs before any other,
// so an element marked data-stop can keep the click from the listeners that
// close a menu on an outside click. It also sees events that don't bubble,
// such as an image's error or a <details> toggle.
//
// A component registers the actions its own markup names, next to that
// markup; main.ts registers the page's own (templates/index.html) and the
// ones that need its shared state.

export type Action = (el: HTMLElement, e: Event) => void;

/** The data-id an action's element carries, or '' without one. */
export const idOf = (el: HTMLElement): string => el.dataset['id'] ?? '';

const tables = new Map<string, Map<string, Action>>();

/** Registers the actions elements can name in their data-<type> attribute.
 *  A name registered twice for one event type is a mistake, and throws. */
export function registerActions(type: string, actions: Record<string, Action>): void {
  let table = tables.get(type);
  if (!table) {
    table = new Map();
    tables.set(type, table);
    window.addEventListener(type, e => runAction(type, e), true);
  }
  for (const [name, action] of Object.entries(actions)) {
    if (table.has(name)) throw new Error(`action ${type}:${name} is registered twice`);
    table.set(name, action);
  }
}

function runAction(type: string, e: Event): void {
  const target = e.target as Element | null;
  const el = target?.closest?.<HTMLElement>(`[data-${type}]`);
  if (!el) return;
  const action = tables.get(type)?.get(el.getAttribute(`data-${type}`) ?? '');
  if (!action) return;
  action(el, e);
  if (el.hasAttribute('data-stop')) e.stopPropagation();
}
