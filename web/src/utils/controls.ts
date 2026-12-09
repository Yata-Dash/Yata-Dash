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

function focusKeyOf(el: unknown): string | undefined {
  return (el as { dataset?: Record<string, string | undefined> } | null)?.dataset?.['focusKey'];
}

/** Runs a render that replaces the focused control, then focuses its
 *  replacement: the element with the same data-focus-key. Without this,
 *  expanding a table row or sorting a column from the keyboard drops focus
 *  to the top of the page. */
export function keepFocus(render: () => void, doc: FocusDoc = document): void {
  const key = focusKeyOf(doc.activeElement);
  render();
  if (!key || focusKeyOf(doc.activeElement) === key) return;
  for (const el of Array.from(doc.querySelectorAll('[data-focus-key]'))) {
    if (focusKeyOf(el) === key) { (el as { focus(): void }).focus(); return; }
  }
}
