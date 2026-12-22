// utils/origin.ts — whether two addresses are the same place

/** Same origin, tolerating the half-typed URLs this runs against on every
 *  keystroke — an unparseable value is not the stored one. */
export function sameOrigin(a: string, b: string): boolean {
  if (!a || !b) return false;
  try { return new URL(a).origin === new URL(b).origin; } catch { return a === b; }
}
