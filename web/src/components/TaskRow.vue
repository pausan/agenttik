<script setup>
/* One task in a list: the sidebar's, or a project's. Its rename and archive
   controls are separate from the row button, so opening a conversation stays
   one click away.

   Renaming happens in the row: the title becomes a field, Enter or leaving it
   saves, Escape puts it back.

   A title is three to seven words the model chose, which is not always enough
   to tell two tasks apart, so hovering the row shows its opening prompt. */
import { computed, nextTick, ref } from "vue";

import { S, moveTargets, moveTaskToWorktree, projectByID, projectQueueActions, rootID, setProjectQueuePaused } from "../store";
import { taskDot } from "../task-attention.js";
import { TASK_FLAGS, nextDot, taskFlag } from "../task-flags.js";
import StatusDot from "./StatusDot.vue";

defineOptions({ inheritAttrs: false });

const props = defineProps({
  title: { type: String, default: "" },
  // The prompt the task opened with, shown on hover. Empty draws no tooltip.
  prompt: { type: String, default: "" },
  status: { type: String, default: "idle" },
  sub: { type: String, default: "" },
  // What the task came to, written when it was archived. Empty draws nothing,
  // which is every task archived before there was a summary to write.
  // See specs/051-task-outcomes.md.
  outcome: { type: String, default: "" },
  // null keeps the row out of a numbered list. 0 is a row in one that no
  // chord reaches, and holds the column so the titles still line up.
  number: { type: Number, default: null },
  // The scheduled job that spawned this task, or 0 for one started by hand.
  // Forty runs of a job share a name, so the number is what says which job
  // this is a run of. See specs/028-scheduled-jobs.md.
  job: { type: Number, default: 0 },
  // 0 when read, -1 when marked unread by hand, or the finished turn's ID.
  unread: { type: Number, default: 0 },
  // "", "star", "warn" or "danger". A mark replaces the status dot.
  flag: { type: String, default: "" },
  active: Boolean,
  archived: Boolean,
  archive: Boolean,
  // Only the project page's Tasks tab offers this — the sidebar row does
  // not pass it, so nothing there grows a destructive button unasked.
  deletable: Boolean,
  queued: { type: Number, default: 0 },
  // Background tasks the running turn still runs, and whether it takes
  // prompts meanwhile (specs/083-background-tasks.md).
  background: { type: Number, default: 0 },
  acceptsPrompts: Boolean,
  // The running turn waits on the user to allow a tool call or answer.
  approval: Boolean,
  stoppable: Boolean,
  projectId: { type: Number, default: 0 },
  // Given where the task can move to another worktree of its project.
  sessionId: { type: Number, default: 0 },
  // How long the task has been left alone, such as "3d", or "" while recent.
  // Only the sidebar passes it. null keeps the row as other lists draw it:
  // no label, and every control always in view. See specs/103-task-age.md.
  age: { type: String, default: null },
});

const emit = defineEmits(["select", "stop", "toggle-archive", "delete", "rename", "editing", "open-job", "toggle-unread", "flag"]);

const project = computed(() => projectByID(props.projectId));
const backgroundLabel = computed(() => {
  const tasks = props.background === 1 ? "1 background task running" : `${props.background} background tasks running`;
  return props.acceptsPrompts ? `${tasks} · you can keep writing` : tasks;
});
const queueAction = computed(() => projectQueueActions.value.get(props.projectId));
const mark = computed(() => taskFlag(props.flag));
const step = computed(() => nextDot(props.flag, props.unread));
const stepLabel = computed(() => step.value.flag ? `Mark ${taskFlag(step.value.flag).label.toLowerCase()}`
  : step.value.unread ? "Mark unread" : props.flag ? "Clear mark" : "Mark read");

function cycle() {
  const { flag, unread } = step.value;
  if (flag !== (props.flag || "")) emit("flag", flag);
  if (unread !== !!props.unread) emit("toggle-unread");
}

/* The other folders of the project's repository, and none for a project with
   just the one. A running task has its files open where it is. See
   specs/104-worktrees.md. */
const moveMenu = computed(() => {
  const targets = props.sessionId ? moveTargets(props.projectId) : [];
  if (!targets.length) return [];
  if (props.stoppable) return [{ label: "Move to (stop the task first)", icon: "i-lucide-folder-input", disabled: true }];
  return [{ label: "Move to", icon: "i-lucide-folder-input", children: [
    ...targets.map((w) => ({
      label: w.branch || w.path,
      description: w.path,
      icon: "i-lucide-folder-git-2",
      onSelect: () => moveTaskToWorktree(props.sessionId, w, props.projectId),
    })),
    { label: "New worktree…", icon: "i-lucide-git-branch-plus", onSelect: () => { S.newWorktree = { projectID: rootID(props.projectId), sessionID: props.sessionId }; } },
  ] }];
});

const menu = computed(() => [
  { label: "Open task", icon: "i-lucide-message-square", onSelect: () => emit("select") },
  { label: props.unread ? "Mark read" : "Mark unread", icon: props.unread ? "i-lucide-mail-open" : "i-lucide-mail", onSelect: () => emit("toggle-unread") },
  { label: "Mark", icon: mark.value?.icon || "i-lucide-star", children: TASK_FLAGS.map((f) => ({
    label: f.label,
    icon: f.icon,
    type: "checkbox",
    checked: props.flag === f.value,
    ui: { itemLeadingIcon: f.color },
    onUpdateChecked: (on) => emit("flag", on ? f.value : ""),
  })) },
  { label: "Rename task", icon: "i-lucide-pencil", onSelect: edit },
  ...moveMenu.value,
  ...(props.job ? [{ label: "Open scheduled job", icon: "i-lucide-calendar", onSelect: () => emit("open-job") }] : []),
  ...(queueAction.value ? [{
    label: queueAction.value.label,
    icon: queueAction.value.icon,
    onSelect: () => setProjectQueuePaused(project.value, queueAction.value.paused),
  }] : []),
  ...(props.stoppable ? [{ label: "Stop task", icon: "i-lucide-square", onSelect: () => emit("stop") }] : []),
  ...(props.archive ? [{ label: props.archived ? "Unarchive task" : "Archive task", icon: props.archived ? "i-lucide-archive-restore" : "i-lucide-archive", onSelect: () => emit("toggle-archive") }] : []),
  ...(props.deletable ? [{ label: "Delete task", icon: "i-lucide-trash-2", color: "error", onSelect: () => emit("delete") }] : []),
]);

const editing = ref(false);
const draft = ref("");
const field = ref(null);

/* A row in a project list is a drag handle, and dragging inside a field there
   would move the row instead of selecting text, so the lists are told when
   the field is open and stop being draggable while it is. */
function setEditing(on) {
  editing.value = on;
  emit("editing", on);
}

function edit() {
  draft.value = props.title;
  setEditing(true);
  // Selected rather than just focused: a rename usually replaces the title.
  nextTick(() => field.value?.inputRef?.select());
}

/* Escape closes the field before the blur it causes reaches commit, so a
   cancelled rename is not saved on the way out. */
function commit() {
  if (!editing.value) return;
  setEditing(false);
  emit("rename", draft.value);
}

// Let a parent start the rename from outside the row, e.g. the F2 shortcut
// aimed at whichever task is current.
defineExpose({ edit });
</script>

<template>
  <UContextMenu :items="menu" :disabled="editing" :content="{ onCloseAutoFocus: (event) => event.preventDefault() }">
  <div
    v-bind="$attrs"
    class="task-row mb-px flex items-center rounded-[var(--ui-radius)]"
    :class="[active ? 'bg-primary/10' : 'hover:bg-elevated', { 'hover-actions': age !== null }]"
  >
    <UInput
      v-if="editing"
      ref="field"
      v-model="draft"
      size="sm"
      placeholder="Untitled task"
      class="min-w-0 flex-1 cursor-text"
      @blur="commit"
      @keydown.enter.prevent="commit"
      @keydown.esc.prevent="setEditing(false)"
    />
    <template v-else>
      <UTooltip
        :disabled="!prompt"
        :delay-duration="400"
        :content="{ side: 'right', align: 'start' }"
        :ui="{ content: 'block h-auto max-w-[600px] py-1.5 text-left' }"
      >
        <div class="flex min-w-0 flex-1 items-center gap-2 px-2">
          <span
            v-if="number !== null"
            class="w-3 shrink-0 font-mono text-[10px] text-dimmed tabular-nums"
            aria-hidden="true"
          >{{ number || "" }}</span>
          <!-- Each click moves to the next step: unread, then each mark. A
               finished turn's unread is only read by the first click. A
               mark pulses like the running dot while the task runs, so
               running stays visible on a marked row. -->
          <button
            type="button"
            class="-m-1 flex size-5 shrink-0 cursor-pointer items-center justify-center rounded hover:bg-elevated focus-visible:outline-primary"
            :aria-label="stepLabel"
            :title="stepLabel"
            @click.stop="cycle"
          >
            <UIcon
              v-if="mark"
              :name="mark.icon"
              class="task-flag block size-3"
              :class="[mark.color, { 'flag-pulse': status === 'running' }]"
              :data-flag="mark.value"
            />
            <StatusDot v-else class="block" :status="taskDot(status, unread)" />
          </button>
          <button
            type="button"
            class="task-select min-w-0 flex-1 py-1 text-left"
            @click="$emit('select')"
          >
            <!-- Grey says archived: on a list holding both, the colour is what
                 separates a task still in play from one that is history. The
                 sidebar holds no archived tasks; there it says not recent. -->
            <span
              class="flex items-center gap-2 overflow-hidden"
              :class="active ? 'text-primary' : archived || age ? 'text-muted' : 'text-highlighted'"
            >
              <UIcon
                v-if="approval"
                name="i-lucide-shield-alert"
                class="size-3.5 shrink-0 text-warning"
                title="Waiting for you"
                aria-label="Waiting for you"
              />
              <span v-if="queued" class="shrink-0" title="Queued prompt">🕒</span>
              <span
                v-if="background"
                class="flex shrink-0 items-center gap-0.5 text-xs text-dimmed tabular-nums"
                :title="backgroundLabel"
                :aria-label="backgroundLabel"
              >
                <UIcon name="i-lucide-layers" class="size-3.5" aria-hidden="true" />{{ background }}
              </span>
              <span class="task-title truncate" :class="{ 'font-bold': unread }">{{ title || "Untitled task" }}</span>
            </span>
            <!-- The outcome reads in the same lighter voice the transcript
                 gives thinking: it is the row's own note on itself, not part of
                 the list's structure. Two lines at most — a summary is written
                 to a sentence, and a row is not a paragraph. -->
            <span v-if="outcome" class="mt-0.5 block line-clamp-2 text-xs text-dimmed italic">{{ outcome }}</span>
            <span v-if="sub" class="block truncate text-xs text-dimmed">{{ sub }}</span>
          </button>
        </div>
        <!-- Five lines is as much as is worth reading in a hover; the clamp
             puts the ellipsis on the last one it kept. -->
        <template #content>
          <div class="space-y-1">
            <div class="font-medium text-highlighted">{{ title || "Untitled task" }}</div>
            <div class="line-clamp-5 break-words whitespace-pre-wrap">{{ prompt }}</div>
          </div>
        </template>
      </UTooltip>
      <span
        v-if="age"
        class="task-age mr-1.5 min-w-7.5 shrink-0 cursor-pointer rounded-full border border-accented px-1.5 text-center text-[11px] leading-4 text-muted tabular-nums"
        @click="$emit('select')"
      >{{ age }}</span>
      <!-- The job this run came from. The control opens the job's run history.
           It sits in the action strip since a button inside the row's own
           button is not valid markup. -->
      <button
        v-if="job"
        type="button"
        class="mr-1 shrink-0 rounded px-1 py-0.5 font-mono text-[10px] text-dimmed tabular-nums hover:bg-elevated hover:text-primary"
        :title="`Run of scheduled job #${job} — open it`"
        @click.stop="$emit('open-job')"
      >
        #{{ job }}
      </button>
      <button
        type="button"
        class="row-action mr-1 shrink-0 rounded p-1 text-dimmed hover:text-primary"
        title="Rename task"
        @click.stop="edit"
      >
        <UIcon name="i-lucide-pencil" class="size-3.5 block" />
      </button>
      <button
        v-if="stoppable"
        type="button"
        class="mr-1 shrink-0 rounded p-1 text-dimmed hover:text-primary"
        title="Stop task"
        aria-label="Stop task"
        @click.stop="$emit('stop')"
      >
        <UIcon name="i-lucide-square" class="size-3.5 block" />
      </button>
      <button
        v-if="archive"
        type="button"
        class="row-action mr-1 shrink-0 rounded p-1 text-dimmed hover:text-primary"
        :class="archived ? 'text-primary' : ''"
        :aria-pressed="archived"
        :title="archived ? 'Unarchive task' : 'Archive task'"
        @click.stop="$emit('toggle-archive')"
      >
        <UIcon :name="archived ? 'i-lucide-archive-restore' : 'i-lucide-archive'" class="size-3.5 block" />
      </button>
      <button
        v-if="deletable"
        type="button"
        class="mr-1 shrink-0 rounded p-1 text-dimmed hover:text-error"
        title="Delete task"
        aria-label="Delete task"
        @click.stop="$emit('delete')"
      >
        <UIcon name="i-lucide-trash-2" class="size-3.5 block" />
      </button>
    </template>
  </div>
  </UContextMenu>
</template>

<style scoped>
/* The age and the controls share the end of a sidebar row: hovering it, or
   reaching it with the keyboard, swaps one for the other. A touch screen has
   no hover, so there both stay. */
@media (hover: hover) {
  /* Folded, not display: none. Focus moving between two buttons leaves the row
     without any for a moment, and a button gone by then would lose it. */
  .hover-actions:not(:hover, :has(:focus-visible)) > .row-action {
    width: 0;
    min-width: 0;
    margin: 0;
    padding: 0;
    overflow: hidden;
    opacity: 0;
  }
  .hover-actions:is(:hover, :has(:focus-visible)) > .task-age { display: none; }
}

/* Stepped like StatusDot's pulse; see specs/079-ui-performance.md. */
.flag-pulse {
  animation: flag-pulse 2s steps(4) infinite;
}
@keyframes flag-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.1; transform: scale(0.6); }
}
</style>
