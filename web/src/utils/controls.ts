// utils/controls.ts — keeping custom-looking controls usable from the keyboard
// and a screen reader. Every on/off switch is a <button role="switch">; these
// keep what it shows and what it announces in step, and keep focus on a
// control a re-render replaced.

/** The parts of an element these helpers touch, so tests can pass a fake. */
interface SwitchEl {
  classList: { toggle(token: string, force?: boolean): boolean; contains(token: string): boolean };
  setAttribute(name: string, value: string): void;
}

/** Sets a switch on or off: the look (.on) and aria-checked together. Setting
 *  className instead would leave a screen reader announcing the old state. */
export function setSwitch(el: SwitchEl | null | undefined, on: boolean | undefined): void {
  if (!el) return;
  el.classList.toggle('on', !!on);
  el.setAttribute('aria-checked', String(!!on));
}

/** Flips a switch and returns its new state. */
export function flipSwitch(el: SwitchEl): boolean {
  const on = !el.classList.contains('on');
  setSwitch(el, on);
  return on;
}

interface FocusDoc {
  activeElement: unknown;
  querySelectorAll(selector: string): ArrayLike<unknown>;
}

type Keyed = { dataset?: Record<string, string | undefined>; focus?(): void } | null;

function focusKeyOf(el: unknown): string | undefined {
  return (el as Keyed)?.dataset?.['focusKey'];
}

/** A control's own key, then its data-focus-then keys: where focus goes when
 *  a render replaces it, in order of preference. */
export function focusKeysOf(el: unknown): string[] {
  const key = focusKeyOf(el);
  if (!key) return [];
  return [key, ...((el as Keyed)?.dataset?.['focusThen'] ?? '').split(/\s+/).filter(Boolean)];
}

/** Focuses the first control with one of keys, trying them in order, and
 *  says whether one took it. A control that can't (disabled, or in a view
 *  that is hidden) is passed over, so a key the table and the grid share
 *  finds the one on screen. */
export function focusByKey(keys: readonly string[], doc: FocusDoc = document): boolean {
  const els = Array.from(doc.querySelectorAll('[data-focus-key]')) as Keyed[];
  for (const key of keys) {
    for (const el of els) {
      if (focusKeyOf(el) !== key) continue;
      el?.focus?.();
      if (doc.activeElement === el) return true;
    }
  }
  return false;
}

/** Runs a render that replaces the focused control, then focuses its
 *  replacement: the control with the same data-focus-key or, when the render
 *  took it away (Delete became a confirmation, a Retry that worked), the
 *  first of its data-focus-then keys on the page. Without this, sorting,
 *  expanding a row or a refresh drops keyboard focus to the top of the page. */
export function keepFocus(render: () => void, doc: FocusDoc = document): void {
  const keys = focusKeysOf(doc.activeElement);
  render();
  if (!keys.length || focusKeyOf(doc.activeElement) === keys[0]) return;
  focusByKey(keys, doc);
}
