import { fuzzy } from "./fuzzy.js";
import { worktreeGroup } from "./worktrees.js";

/* Keep local branches first, even when a remote branch is a closer match. A
   branch with a worktree is looked at rather than switched to, so once the
   repository has several they are a group of their own above the rest. */
export function branchOptions(local = [], remote = [], search = "", worktrees = []) {
  const query = search.trim();
  const matches = (items) => query ? items.map(item => ({ item, match: fuzzy(item.label, query) }))
    .filter(row => row.match).sort((a, b) => a.match.score - b.match.score).map(row => row.item) : items;
  const taken = worktrees.length < 2 ? [] : worktrees.map((w) => w.branch);
  const groups = new Map([[taken.length ? "Branches" : "Local", local.filter((branch) => !taken.includes(branch))
    .map(branch => ({ label: branch, value: `refs/heads/${branch}`, branch }))]]);
  for (const item of remote) {
    if (!groups.has(item.remote)) groups.set(item.remote, []);
    groups.get(item.remote).push({ label: `${item.remote}/${item.branch}`, value: `refs/remotes/${item.remote}/${item.branch}`, branch: item.branch, remote: item.remote });
  }
  return [...worktreeGroup(worktrees, matches), ...[...groups].flatMap(([label, items]) => {
    const found = matches(items);
    return found.length ? [[{ type: "label", label }, ...found]] : [];
  })];
}
