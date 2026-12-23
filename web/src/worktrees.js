/* A worktree in use is a project of its own that the server lists inside the
   project it belongs to. These helpers read that nesting; the store keeps
   the state. See specs/104-worktrees.md. */

// Every project and worktree, in sidebar order.
export const allProjects = (projects) => projects.flatMap((p) => [p, ...(p.worktrees || [])]);

export const findProject = (projects, id) => allProjects(projects).find((p) => p.id === id);

// The project a worktree belongs to, or the project itself.
export function rootProject(projects, id) {
  return projects.find((p) => p.id === id || p.worktrees?.some((w) => w.id === id));
}

const inUse = (p) => p.recent_sessions.length > 0 || p.schedules.length > 0;

/* What the sidebar draws under a project. rows is empty while no worktree is
   in use, and its tasks then sit right under it as they always have. A
   worktree has a row for as long as it has tasks or jobs, or is the one
   selected. more counts the folders that have none. */
export function worktreeRows(project, activeID) {
  const used = (project.worktrees || []).filter((w) => w.id === activeID || inUse(w));
  const more = Math.max(0, (project.worktree_count || 0) - used.filter((w) => !w.missing).length);
  return { rows: used.length ? [project, ...used] : [], more };
}

/* What the branch picker lists for looking into a folder: every worktree,
   once there is more than the project's own. */
export function worktreeGroup(worktrees, matches) {
  if (worktrees.length < 2) return [];
  const items = matches(worktrees.map((w) => ({
    label: w.branch, value: `worktree:${w.path}`, description: w.name, icon: w.own ? "i-lucide-folder" : "i-lucide-folder-git-2", worktree: w,
  })));
  return items.length ? [[{ type: "label", label: "Has a worktree" }, ...items]] : [];
}

// feat/login -> login: a folder name for a branch, beside the project's own.
export function worktreeFolder(projectPath, branch) {
  const slug = branch.trim().split("/").pop().replace(/[^\w.-]+/g, "-").replace(/^[-.]+|[-.]+$/g, "");
  const cut = Math.max(projectPath.lastIndexOf("/"), projectPath.lastIndexOf("\\"));
  return slug && `${projectPath.slice(0, cut + 1)}${projectPath.slice(cut + 1)}-${slug}`;
}

/* A project row stands for its worktrees too: the strongest of their dots,
   and running beside something unread is drawn as both. */
const DOTS = ["paused", "running", "unread", "unread-running"];
export function strongestDot(dots) {
  const best = dots.reduce((a, b) => (DOTS.indexOf(b) > DOTS.indexOf(a) ? b : a), null);
  return best === "unread" && dots.includes("running") ? "unread-running" : best;
}
