// utils/dialog.ts — keyboard focus for dialogs. A modal keeps focus inside
// while it is open, with the page behind it inert, and gives focus back to
// whatever opened it when it closes; a popover takes focus when it opens and
// gives it back when it closes.

import { focusByKey, focusKeysOf } from './controls';

/** Where Tab goes when it would leave the dialog: from the last control to
 *  the first, from the first back to the last, and from outside its controls
 *  (the dialog itself) to one end. null: inside, the browser's own order. */
export function nextInCycle<T>(items: readonly T[], current: T | null, back: boolean): T | null {
  if (!items.length) return null;
  const i = current == null ? -1 : items.indexOf(current);
  if (i === -1) return back ? items[items.length - 1] : items[0];
  if (back && i === 0) return items[items.length - 1];
  if (!back && i === items.length - 1) return items[0];
  return null;
}

const FOCUSABLE = [
  'a[href]', 'button:not([disabled])', 'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])', 'textarea:not([disabled])', '[tabindex]:not([tabindex="-1"])',
].join(',');

/** The controls in root a keyboard can reach now, in order. */
export function focusables(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE))
    .filter(el => !el.closest('[inert]') && (el.checkVisibility
      ? el.checkVisibility({ visibilityProperty: true })
      : el.getClientRects().length > 0));
}

/** What had focus before, if it is still on the page to go back to. */
function returnTo(el: Element | null): HTMLElement | null {
  return el instanceof HTMLElement && el.isConnected && el !== document.body ? el : null;
}

/** Gives focus back to the control that opened a dialog. A refresh while it
 *  was open may have replaced that control (the table rebuilds Customize):
 *  then its replacement, found by data-focus-key, gets focus instead of the
 *  page. */
function giveBack(el: HTMLElement, preventScroll = false): void {
  if (el.isConnected) el.focus({ preventScroll });
  else focusByKey(focusKeysOf(el));
}

/** A modal dialog's focus. open() when it shows, close() when it hides. */
export class ModalFocus {
  private opener: HTMLElement | null = null;
  private inerted: HTMLElement[] = [];
  private shown = false;
  private readonly root: HTMLElement;

  constructor(root: HTMLElement) { this.root = root; }

  private readonly onKey = (e: KeyboardEvent): void => {
    if (e.key !== 'Tab' || !this.shown) return;
    const next = nextInCycle(focusables(this.root), document.activeElement as HTMLElement | null, e.shiftKey);
    if (next) { e.preventDefault(); next.focus(); }
  };

  get isOpen(): boolean { return this.shown; }

  /** first: the control to start on (default: the first one). */
  open(first?: HTMLElement | null): void {
    if (this.shown) return;
    this.shown = true;
    this.opener = returnTo(document.activeElement);
    // The rest of the page goes inert: no focus, no clicks, and out of a
    // screen reader's reach. Toasts stay readable.
    for (const el of Array.from(document.body.children)) {
      if (!(el instanceof HTMLElement) || el.contains(this.root) || el.id === 'toast-container'
        || el.tagName === 'SCRIPT' || el.inert) continue;
      el.inert = true;
      this.inerted.push(el);
    }
    document.addEventListener('keydown', this.onKey, true);
    (first ?? focusables(this.root)[0] ?? this.root).focus();
  }

  close(): void {
    if (!this.shown) return;
    this.shown = false;
    for (const el of this.inerted) el.inert = false;
    this.inerted = [];
    document.removeEventListener('keydown', this.onKey, true);
    const back = this.opener;
    this.opener = null;
    if (back) giveBack(back);
  }
}

const modals = new WeakMap<HTMLElement, ModalFocus>();

/** The one ModalFocus for a dialog element, whichever module opens or
 *  closes it. null when the element isn't on the page. */
export function modalFocusFor(root: HTMLElement | null): ModalFocus | null {
  if (!root) return null;
  let m = modals.get(root);
  if (!m) { m = new ModalFocus(root); modals.set(root, m); }
  return m;
}

/** A popover's focus: open() moves it in, close() gives it back to the
 *  control that opened it if focus is inside, so call close() before hiding
 *  the popover. A click elsewhere has already put focus where the user
 *  wanted it, and close() leaves it there. */
export class PopoverFocus {
  private opener: HTMLElement | null = null;
  private readonly root: () => HTMLElement | null;

  constructor(root: () => HTMLElement | null) { this.root = root; }

  open(opener: HTMLElement | null, first?: HTMLElement | null): void {
    this.opener = returnTo(opener);
    const root = this.root();
    if (root) (first ?? focusables(root)[0] ?? root).focus();
  }

  close(): void {
    const back = this.opener;
    this.opener = null;
    // preventScroll: a click outside closes it on mousedown, and the page
    // must not jump to the opener under the pointer.
    if (back && this.root()?.contains(document.activeElement)) giveBack(back, true);
  }
}
