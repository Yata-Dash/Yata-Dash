// utils/elements.ts — read and write an element by id. Each does nothing
// when the element is missing, so a form whose parts depend on the tracker
// type needs no checks.

export function setEl(id: string, text: string) {
  const el = document.getElementById(id);
  if (el) el.textContent = text;
}
export function setVal(id: string, val: string) {
  const el = document.getElementById(id) as HTMLInputElement | null;
  if (el) el.value = val;
}
/** The field's value, trimmed; '' when there is no such field. */
export function getVal(id: string): string {
  return (document.getElementById(id) as HTMLInputElement | null)?.value?.trim() ?? '';
}
export function setPlaceholder(id: string, ph: string) {
  const el = document.getElementById(id) as HTMLInputElement | null;
  if (el) el.placeholder = ph;
}
export function show(id: string) {
  const el = document.getElementById(id);
  if (el) el.style.display = '';
}
export function hide(id: string) {
  const el = document.getElementById(id);
  if (el) el.style.display = 'none';
}
