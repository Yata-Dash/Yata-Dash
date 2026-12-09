// utils/hostList.ts — the allowed-hostname list edits, kept pure so the
// decisions can be tested without a page.

/** The names typed into the box: a pasted comma- or space-separated run
 *  still works, because that is how the field used to be filled in. */
export function parseHosts(input: string): string[] {
  return input.split(/[,\s]+/).map(h => h.trim().toLowerCase()).filter(Boolean);
}

/** list with the new names appended, or null when every name is already on
 *  it (compared without case). Run on the list as the saves before it left
 *  it: a name removed by a save still queued is not a duplicate. */
export function addHosts(list: string[], names: string[]): string[] | null {
  const next = [...list];
  for (const n of names) if (!next.some(h => h.toLowerCase() === n)) next.push(n);
  return next.length > list.length ? next : null;
}

/** list without host, or null when it isn't on the list (already removed).
 *  Compared without case, like addHosts. */
export function removeHost(list: string[], host: string): string[] | null {
  const name = host.toLowerCase();
  const next = list.filter(h => h.toLowerCase() !== name);
  return next.length < list.length ? next : null;
}
