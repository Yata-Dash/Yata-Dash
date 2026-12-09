// utils/hostList.ts — the allowed-hostname field, kept pure so it can be
// tested without a page.

/** A change to the stored list, made by the server: sending the whole list
 *  would undo one made in another tab since this page loaded it. */
export interface HostEdits {
  allowed_hosts_add?: string[];
  allowed_hosts_remove?: string[];
}

/** The names typed into the box: a pasted comma- or space-separated run
 *  still works, because that is how the field used to be filled in. */
export function parseHosts(input: string): string[] {
  return input.split(/[,\s]+/).map(h => h.trim().toLowerCase()).filter(Boolean);
}

/** Whether every name is on the list, compared without case. */
export function hasHosts(list: string[], names: string[]): boolean {
  return names.every(n => list.some(h => h.toLowerCase() === n.toLowerCase()));
}
