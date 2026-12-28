import type { FilterState } from './ChatStore.js';

// What the sidebar's filter asks the server to search for.
//
// The server finds chats by name, goal and the person's messages, and only it
// can say which chats a person wrote in on a day, which are filed under a
// project or which changed a repository. So any of those starts a search, with
// words or without.

/** The filters only the server can answer. Each is '' while it is off. */
export const SEARCH_ONLY_FILTERS = ['project', 'repository', 'since', 'until'] as const;

/** True when a filter is on that no loaded row can be checked against: a chat
 *  then counts only once the server has named it. */
export function hasSearchOnlyFilter(filter: FilterState): boolean {
  return SEARCH_ONLY_FILTERS.some((axis) => filter[axis] !== '');
}

/** The query string of `GET /sessions/search` for this filter, '' when it asks
 *  for no search. It is also what a set of hits is remembered by, so hits are
 *  only ever shown for the question they answer.
 *
 *  The harness and machine chips go along, so the page of hits is cut from the
 *  chats they leave rather than narrowed afterwards. With a type or purpose
 *  picked, sessions no person talks in are searched too. */
export function chatSearchQuery(filter: FilterState): string {
  let query = queryByFilter.get(filter);
  if (query === undefined) {
    query = buildChatSearchQuery(filter);
    queryByFilter.set(filter, query);
  }
  return query;
}

// Kept per filter object, which is replaced and never changed: the list asks once
// for every row.
const queryByFilter = new WeakMap<FilterState, string>();

function buildChatSearchQuery(filter: FilterState): string {
  const text = filter.search.trim();
  if (!text && !hasSearchOnlyFilter(filter)) return '';
  const query = new URLSearchParams();
  if (text) query.set('q', text);
  if (filter.project) query.set('project', filter.project);
  if (filter.repository) query.set('repo', filter.repository);
  if (filter.since) query.set('since', startOfLocalDay(filter.since, 0));
  if (filter.until) query.set('until', startOfLocalDay(filter.until, 1));
  for (const harness of filter.harness) query.append('harness', harness);
  for (const instanceId of filter.machine) query.append('machine', instanceId);
  if (filter.type.some((type) => type !== 'interactive') || filter.purpose.length > 0) {
    query.set('every_session', 'true');
  }
  return query.toString();
}

/** When the day `YYYY-MM-DD` begins here, or the day that many later. */
function startOfLocalDay(day: string, daysLater: number): string {
  const start = new Date(`${day}T00:00:00`);
  start.setDate(start.getDate() + daysLater);
  return start.toISOString();
}
