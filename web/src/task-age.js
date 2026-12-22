// How long a task has been left alone, for the sidebar. See specs/103-task-age.md.
const DAY = 24 * 60 * 60 * 1000;

// "" for a task that ran in the last 48 hours, or whose time is not known.
export function taskAge(lastActiveAt, now) {
  if (!lastActiveAt) return "";
  const days = Math.floor((now - lastActiveAt) / DAY);
  if (days < 2) return "";
  if (days < 7) return `${days}d`;
  if (days < 60) return `${Math.floor(days / 7)}w`;
  if (days < 365) return `${Math.floor(days / 30)}mo`;
  return `${Math.floor(days / 365)}y`;
}
