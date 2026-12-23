<script setup>
import { computed, nextTick, onUnmounted, ref } from "vue";

import {
  PROJECT_KEYS,
  S,
  TAB_CHORDS,
  defaultProjectID,
  openInSystem,
  pickProject,
  openSchedule,
  pickTask,
  renameSchedule,
  renameTask,
  reorderProjects,
  reorderSidebarTasks,
  scheduleLabel,
  setScheduleArchived,
  setSchedulePaused,
  setTaskArchived,
  setTaskFlag,
  toggleTaskUnread,
  moveTaskTo,
  pickWorktree,
  projectByID,
  rootID,
  setProjectHidden,
  showWorktrees,
  setProjectQueuePaused,
  projectQueueActions,
  stopTask,
  toggleProjectTasks,
  toggleWorktreeTasks,
} from "../store";
import { isMobile, SEGMENTED } from "../ui";
import { beginDrag } from "../drag";
import { projectDot } from "../task-attention";
import { strongestDot, worktreeRows } from "../worktrees.js";
import { taskAge } from "../task-age.js";
import { sourceLabel } from "../profiles";
import FileTree from "./FileTree.vue";
import ProfilePicker from "./ProfilePicker.vue";
import HiddenProjectsMenu from "./HiddenProjectsMenu.vue";
import ScheduleRow from "./ScheduleRow.vue";
import TaskRow from "./TaskRow.vue";
import StatusDot from "./StatusDot.vue";

const emit = defineEmits(["add-project", "setup", "shortcuts", "navigate", "workspace"]);

async function navigate(action, id) {
  await action(id);
  emit("navigate");
}

async function listWorktrees(id) {
  await showWorktrees(id);
  emit("workspace");
}

const tab = ref("projects");
const fileTree = ref(null);

const tabs = [
  { label: "Projects", value: "projects" },
  { label: "Tree", value: "tree" },
];

/* Opening Tree focuses its filter, including when it is already in front. */
async function show(which, path = "") {
  tab.value = which;
  if (which === "projects") return;
  await nextTick();
  if (path) return fileTree.value?.show(path);
  if (!isMobile()) fileTree.value?.focus();
}

// One TaskRow per open task and one ScheduleRow per job, so F2 can reach the
// row for whatever is current without a dialog of its own.
const taskRows = new Map();
function setTaskRow(id, el) {
  if (el) taskRows.set(id, el);
  else taskRows.delete(id);
}

const scheduleRows = new Map();
function setScheduleRow(id, el) {
  if (el) scheduleRows.set(id, el);
  else scheduleRows.delete(id);
}

/* F2 edits the row of whatever is in front — a task, or a scheduled job,
   which is named and renamed exactly as a task is. The row may be behind
   Tree, or folded away under its project, so both are opened first: the same
   way a click would have to. */
async function editCurrent() {
  const schedule = S.owner?.kind === "schedule" ? S.owner : null;
  const session = schedule ? null : S.detail?.session;
  const projectID = schedule ? schedule.projectID : session?.project_id;
  const project = projectByID(projectID);
  if (!project) return;
  show("projects");
  S.collapsedProjects.delete(rootID(projectID));
  S.collapsedWorktrees.delete(projectID);
  await nextTick();
  if (schedule) scheduleRows.get(schedule.scheduleID)?.edit();
  else taskRows.get(session.id)?.edit();
}

defineExpose({
  showProjects: () => show("projects"),
  showTree: (path = "") => show("tree", path),
  editCurrent,
});


const renaming = ref(""); // the task whose title is being edited

/* Ages count in days, so a slow clock is enough. A task running or waiting in
   the queue is in play however long ago it last started. */
const now = ref(Date.now());
const clock = setInterval(() => { now.value = Date.now(); }, 10 * 60 * 1000);
onUnmounted(() => clearInterval(clock));
const ageOf = (s) => s.status === "running" || s.queue_count > 0 ? "" : taskAge(s.last_active_at, now.value);

/* Folded projects live in the store, since Alt and a project's letter folds
   it as well as the chevron does. */
const folded = (p) => S.collapsedProjects.has(p.id);
const foldedWorktree = (p) => S.collapsedWorktrees.has(p.id);

const groups = computed(() => new Map(S.projects.map((p) => [p.id, worktreeRows(p, S.activeProjectID)])));
// What git says of each folder, known for the project in front.
const states = computed(() => new Map(S.worktrees.filter((w) => w.project_id).map((w) => [w.project_id, w])));

/* The first eight rows answer to Alt and a letter, so the letter is where the
   row is, and dragging a project changes it. */
const projectKey = (i) => PROJECT_KEYS[i] || "";

/* A menu per project row, unlike the Tree's one menu for every file: a
   sidebar holds a handful of projects, and each one already knows which it
   is without a click having to be aimed at it. */
const projectMenu = (p) => [
  {
    label: "Open in system browser",
    icon: "i-lucide-external-link",
    onSelect: () => openInSystem("", p.id),
  },
];

/* A number in the sidebar is the task shortcut number:
   Alt and that digit go there. It is the task top-to-bottom position in
   this project list, whether or not its context is currently visible. Rows
   after the first nine keep the blank column and use Ctrl+PageUp/PageDown.

   One pass over the selected project keeps every sidebar row aligned. */
const numbers = computed(() => {
  const found = new Map();
  const project = projectByID(S.activeProjectID);
  project?.recent_sessions.slice(0, TAB_CHORDS).forEach((task, i) => {
    found.set(task.id, i + 1);
  });
  return found;
});

/* Every row keeps the number column, whether or not a chord reaches it, so
   selecting another project does not slide its titles left as the numbers
   leave. */
const taskNumber = (project, task) =>
  S.activeProjectID === project.id ? numbers.value.get(task.id) || 0 : 0;

const dotOf = (project) => projectDot(project, S.unreadTasks, S.approvals);
const projectDots = computed(() => new Map(
  S.projects.map((project) => [project.id, strongestDot([project, ...(project.worktrees || [])].map(dotOf))]),
));

/* The schedule tab in front, so its sidebar row is highlighted the way an
   open conversation's is. */
const activeSchedule = computed(() =>
  S.owner?.kind === "schedule" ? S.owner.scheduleID : 0,
);

function onProjectStart(e, id) {
  if (S.projects.find((p) => p.id === id)?.kind === "orchestrator") {
    e.preventDefault();
    return;
  }
  beginDrag(e, (from, to) => {
    S.projects.splice(to, 0, ...S.projects.splice(from, 1));
    reorderProjects(S.projects.map((p) => p.id));
  });
}

/* A task can also be dropped on another worktree of its project, which moves
   it there. A running one only takes a new place in its list. */
function onTaskStart(e, projectID, task) {
  const idle = task.status !== "running" && !task.queue_count;

  beginDrag(e, (from, to) => {
    const project = projectByID(projectID);
    if (!project) return;
    project.recent_sessions.splice(to, 0, ...project.recent_sessions.splice(from, 1));
    reorderSidebarTasks(project, project.recent_sessions.map((s) => s.id));
  }, { into: idle && ((id) => moveTaskTo(task.id, id)) });
}
</script>

<template>
  <aside class="flex min-h-0 flex-col bg-muted">
    <div v-if="S.instanceInfo.name" class="mx-3 mt-3 truncate text-xs text-muted" :title="S.instanceInfo.name + ' · agenttik ' + S.instanceInfo.version">
      {{ S.instanceInfo.name }}
    </div>
    <UTabs
      :model-value="tab"
      :items="tabs"
      :content="false"
      size="sm"
      class="mx-2.5 mt-3 mb-2 shrink-0"
      :ui="SEGMENTED"
      @update:model-value="show(String($event))"
    >
      <template #default="{ item }">
        <template v-if="item.value === 'projects'"><span class="underline">P</span>rojects</template>
        <template v-else-if="item.value === 'sessions'"><span class="underline">S</span>asks</template>
        <template v-else><span class="underline">T</span>ree</template>
      </template>
    </UTabs>

    <!-- Projects -->
    <template v-if="tab === 'projects'">
      <div class="min-h-0 flex-1 overflow-auto">
        <div
          v-for="(p, i) in S.projects"
          :key="p.id"
          class="px-2.5 py-1 not-first:border-t not-first:border-muted"
          :data-drag-index="p.kind === 'orchestrator' ? null : i"
        >
          <!-- The menu wraps the project row itself, not the block around
               it: what follows are the project's jobs and tasks, and a right
               click on one of those is not aimed at the project. -->
          <UContextMenu :items="projectMenu(p)" :ui="{ content: 'w-56' }">
            <div
              :draggable="p.kind !== 'orchestrator'"
              class="sidebar-project mb-0.5 flex items-start gap-1 rounded-[var(--ui-radius)] px-1.5 py-1"
              :class="[S.activeProjectID === p.id && !groups.get(p.id).rows.length ? 'bg-primary/10' : 'hover:bg-elevated', p.kind === 'orchestrator' ? 'cursor-default' : 'cursor-grab active:cursor-grabbing']"
              @dragstart="onProjectStart($event, p.id)"
            >
              <button
                type="button"
                class="mt-0.5 shrink-0"
                :title="`${folded(p) ? 'Expand' : 'Collapse'} tasks`"
                :aria-expanded="!folded(p)"
                @click.stop="toggleProjectTasks(p.id)"
              >
                <UIcon
                  :name="folded(p) ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'"
                  class="size-3.5 block text-dimmed"
                />
              </button>
              <!-- A click on another project's row goes back to where that
                   project was left; on the selected one it opens the page,
                   the only way back to it once a conversation is on top. -->
              <button
                type="button"
                class="min-w-0 flex-1 text-left"
                :title="projectKey(i) ? `${p.name}  (Alt+${projectKey(i)})` : p.name"
                @click="navigate(pickProject, p.id)"
              >
                <span class="flex items-center gap-1.5">
                  <span
                    class="w-2.5 shrink-0 font-mono text-[10px] text-dimmed"
                    aria-hidden="true"
                    >{{ projectKey(i) }}</span
                  >
                  <span
                    class="min-w-0 flex-1 truncate font-semibold"
                    :class="rootID(S.activeProjectID) === p.id ? 'text-primary' : 'text-highlighted'"
                  >{{ p.name }}</span>
                  <UIcon
                    v-if="p.kind === 'orchestrator'"
                    name="i-lucide-pin"
                    class="size-3 shrink-0 text-dimmed"
                    title="Orchestrator · pinned first"
                    aria-label="Orchestrator · pinned first"
                  />
                  <StatusDot v-if="projectDots.get(p.id)" :status="projectDots.get(p.id)" />
                </span>
                <span class="block truncate pl-4 text-xs text-dimmed"
                  ><span v-if="p.source" class="text-muted" data-project-source>{{ sourceLabel(p.source) }} · </span
                  >{{ p.path }}</span>
              </button>
              <UButton
                v-if="projectQueueActions.get(p.id)"
                type="button"
                size="xs"
                color="neutral"
                variant="ghost"
                :icon="projectQueueActions.get(p.id).icon"
                class="mt-0.5 shrink-0"
                :title="projectQueueActions.get(p.id).hint"
                :aria-label="projectQueueActions.get(p.id).label"
                @click.stop="setProjectQueuePaused(p, projectQueueActions.get(p.id).paused)"
              />
              <UButton
                v-if="groups.get(p.id).rows.length || groups.get(p.id).more"
                type="button"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-git-branch-plus"
                class="mt-0.5 shrink-0"
                title="Add worktree"
                aria-label="Add worktree"
                @click.stop="S.newWorktree = { projectID: p.id }"
              />
              <UButton
                type="button"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-eye-off"
                class="mt-0.5 shrink-0"
                :title="`Hide ${p.name}`"
                aria-label="Hide project"
                @click.stop="setProjectHidden(p, true)"
              />
            </div>
          </UContextMenu>
          <!-- Once a worktree is in use, each folder has a row of its own with
               its tasks under it; before that they sit right under the
               project. See specs/104-worktrees.md. -->
          <template v-if="!folded(p)">
            <div
              v-for="w in groups.get(p.id).rows.length ? groups.get(p.id).rows : [p]"
              :key="'folder' + w.id"
              :data-worktree="groups.get(p.id).rows.length ? w.id : null"
              :data-worktree-of="groups.get(p.id).rows.length ? p.id : null"
              class="rounded-[var(--ui-radius)]"
            >
              <div
                v-if="groups.get(p.id).rows.length"
                class="sidebar-worktree mb-px flex items-center gap-1 rounded-[var(--ui-radius)] px-1.5 py-1"
                :class="S.activeProjectID === w.id ? 'bg-primary/10' : 'hover:bg-elevated'"
              >
                <button
                  type="button"
                  class="shrink-0"
                  :title="`${foldedWorktree(w) ? 'Expand' : 'Collapse'} tasks`"
                  :aria-expanded="!foldedWorktree(w)"
                  @click="toggleWorktreeTasks(w.id)"
                >
                  <UIcon :name="foldedWorktree(w) ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'" class="block size-3.5 text-dimmed" />
                </button>
                <button
                  type="button"
                  class="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                  :title="w.missing ? `${w.path} is no longer there` : w.path"
                  @click="navigate(pickWorktree, w.id)"
                >
                  <UIcon :name="w.missing ? 'i-lucide-folder-x' : w === p ? 'i-lucide-folder' : 'i-lucide-folder-git-2'" class="size-3.5 shrink-0 text-dimmed" />
                  <span
                    class="min-w-0 flex-1 truncate"
                    :class="[S.activeProjectID === w.id ? 'text-primary' : 'text-default', { 'line-through': w.missing }]"
                  >{{ w.branch || w.name }}</span>
                  <span v-if="states.get(w.id)?.changed" class="shrink-0 text-[11px] text-dimmed tabular-nums">{{ states.get(w.id).changed }} changed</span>
                  <span
                    v-if="states.get(w.id)?.ahead || states.get(w.id)?.behind"
                    class="shrink-0 text-[11px] text-dimmed tabular-nums"
                    :title="`${states.get(w.id).ahead} commits ahead of the main branch, ${states.get(w.id).behind} behind`"
                  >{{ states.get(w.id).ahead ? `↑${states.get(w.id).ahead}` : "" }}{{ states.get(w.id).behind ? ` ↓${states.get(w.id).behind}` : "" }}</span>
                  <StatusDot v-if="foldedWorktree(w) && dotOf(w)" :status="dotOf(w)" />
                </button>
                <UButton
                  v-if="w !== p && projectQueueActions.get(w.id)"
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  :icon="projectQueueActions.get(w.id).icon"
                  class="shrink-0"
                  :title="projectQueueActions.get(w.id).hint"
                  :aria-label="projectQueueActions.get(w.id).label"
                  @click="setProjectQueuePaused(w, projectQueueActions.get(w.id).paused)"
                />
              </div>
              <div v-if="!groups.get(p.id).rows.length || !foldedWorktree(w)" :class="{ 'pl-3': groups.get(p.id).rows.length }">
              <ScheduleRow
                v-for="sched in w.schedules"
                :key="'sched' + sched.id"
                :ref="(el) => setScheduleRow(sched.id, el)"
                :schedule="sched"
                :active="activeSchedule === sched.id"
                @select="navigate(openSchedule, sched.id)"
                @toggle-paused="setSchedulePaused(sched, !sched.paused)"
                @toggle-archive="setScheduleArchived(sched, true)"
                @rename="renameSchedule(sched, $event)"
              />
              <div
                v-for="(s, j) in w.recent_sessions"
                :key="s.id"
                :class="renaming === s.id ? '' : 'cursor-grab active:cursor-grabbing'"
                :draggable="renaming !== s.id"
                :data-drag-index="j"
                @dragstart.stop="onTaskStart($event, w.id, s)"
              >
                <TaskRow
                  :ref="(el) => setTaskRow(s.id, el)"
                  :title="s.title"
                  :prompt="s.prompt"
                  :status="s.status"
                  :unread="S.unreadTasks[s.id] || 0"
                  @toggle-unread="toggleTaskUnread(s.id)"
                  :flag="s.flag"
                  @flag="setTaskFlag(s, $event)"
                  :queued="s.queue_count"
                  :background="s.background_tasks || 0"
                  :accepts-prompts="!!s.accepts_prompts"
                  :approval="!!S.approvals[s.id]"
                  :active="S.detail?.session.id === s.id"
                  :number="taskNumber(w, s)"
                  :job="s.schedule_id"
                  :project-id="w.id"
                  :session-id="s.id"
                  :age="ageOf(s)"
                  :stoppable="s.status === 'running' || s.queue_count > 0"
                  :archive="s.status !== 'running' && s.queue_count === 0"
                  @stop="stopTask(s.id)"
                  @select="navigate(pickTask, s.id)"
                  @open-job="navigate(openSchedule, s.schedule_id)"
                  @toggle-archive="setTaskArchived(s, true)"
                  @rename="renameTask(s, $event)"
                  @editing="renaming = $event ? s.id : ''"
                />
              </div>
              </div>
            </div>
            <button
              v-if="groups.get(p.id).more"
              type="button"
              class="flex w-full items-center gap-1.5 rounded-[var(--ui-radius)] px-1.5 py-1 text-left text-xs text-dimmed hover:bg-elevated hover:text-primary"
              title="Show them in the branch list"
              @click="listWorktrees(p.id)"
            >
              <UIcon name="i-lucide-folder-git-2" class="size-3.5 shrink-0" />
              {{ groups.get(p.id).more }} more {{ groups.get(p.id).more === 1 ? "worktree" : "worktrees" }}
            </button>
          </template>
        </div>
        <!-- The orchestrator is there from the first launch; it is not a
             project of the user's own. -->
        <p v-if="!defaultProjectID()" class="px-3 py-5 text-center text-dimmed">
          No projects yet. Add the folder you want to work in.
        </p>
      </div>
    </template>


    <!-- Tree -->
    <template v-else>
      <div class="min-h-0 flex-1 overflow-auto p-2.5">
        <FileTree ref="fileTree" class="min-h-0 flex-1" />
      </div>
    </template>

    <footer class="flex shrink-0 items-center gap-1 border-t border-default p-2.5">
      <UButton
        color="primary"
        variant="ghost"
        icon="i-lucide-folder-plus"
        title="Add project"
        aria-label="Add project"
        @click="$emit('add-project')"
      />
      <HiddenProjectsMenu />
      <UButton
        block
        color="neutral"
        variant="ghost"
        icon="i-lucide-settings"
        label="Settings"
        class="min-w-0 flex-1"
        @click="$emit('setup')"
      />
      <ProfilePicker />
      <UButton
        color="neutral"
        variant="ghost"
        icon="i-lucide-keyboard"
        title="Keyboard shortcuts"
        aria-label="Keyboard shortcuts"
        @click="$emit('shortcuts')"
      />
    </footer>
  </aside>
</template>
