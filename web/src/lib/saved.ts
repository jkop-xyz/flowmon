/**
 * The cached list after a save, with the server's answer in it. A form opened before the list is
 * fetched again then starts from what was saved, not from what was there before.
 */
export const withSaved = <T extends { id: string }>(list: T[] | undefined, saved: T): T[] | undefined =>
  list?.some((x) => x.id === saved.id) ? list.map((x) => (x.id === saved.id ? saved : x)) : list && [...list, saved]
