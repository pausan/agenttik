<script setup>
import { computed, nextTick, onMounted, ref, watch } from "vue";

import {
  S,
  fail,
  moveProject,
  projectByID,
  removeProject,
  renameProject,
  setProjectArchived,
  setProjectRunMode,
  startTask,
  updateProjectPath,
} from "../store";
import { profileID, remoteID } from "../api";
import { isFlatView, loadProfiles, profiles } from "../profiles";
import FolderPicker from "./FolderPicker.vue";

// Projects move between this computer's profiles only, from a profile of
// their own rather than the flat view.
const destinations = computed(() => remoteID || isFlatView ? [] : profiles.items
  .filter((p) => p.id !== profileID)
  .map((p) => ({ label: p.name, value: p.id })));
const destination = ref("");
const moving = ref(false);
const moveError = ref("");
onMounted(() => loadProfiles().catch(fail));
watch(() => S.project?.project.id, () => {
  destination.value = "";
  moveError.value = "";
});

async function move() {
  if (!destination.value || moving.value) return;
  moving.value = true;
  moveError.value = "";
  try {
    await moveProject(S.project.project, destination.value);
  } catch (e) {
    moveError.value = e.message;
  } finally {
    moving.value = false;
  }
}

const runModes = [
  {
    label: "Automatic",
    value: "auto",
    hint: "Runs on its own; asks only about risky actions.",
    help: "Agents run commands and edit files on their own, and ask only about risky actions.",
  },
  {
    label: "Ask before changes",
    value: "guarded",
    hint: "Asks before edits and non-read-only commands.",
    help: "Agents ask before edits and before any command not known to be read-only. Unknown tools like kubectl always ask. Claude Code and Codex only.",
  },
  {
    label: "Ask for every command",
    value: "manual",
    hint: "Asks before every command and edit.",
    help: "Agents ask before every command and edit; reading files does not ask. Codex still runs a few known-safe reads such as ls. Claude Code and Codex only.",
  },
];
const runMode = computed(() =>
  runModes.find((m) => m.value === S.project?.project.run_mode) || runModes[0]);

/* A worktree goes by its branch and lives where git put it, and it is archived,
   moved or removed with its project. See specs/104-worktrees.md. */
const worktree = computed(() => !!S.project?.project.parent_project_id);

const name = ref("");
const path = ref("");
const confirming = ref(false);
const browsing = ref(false);
const picked = ref("");
const picker = ref(null);

watch(
  () => S.project?.project.name,
  (v) => (name.value = v || ""),
  { immediate: true },
);

watch(
  () => S.project?.project.path,
  (v) => (path.value = v || ""),
  { immediate: true },
);

/* The picker opens on the folder the project points at now, so the common
   case — it moved next door — is a click or two rather than a walk from
   home. */
watch(browsing, async (on) => {
  if (!on) return;
  picked.value = "";
  await nextTick();
  picker.value?.open(S.project?.project.path);
});

async function choose() {
  if (!picked.value.trim()) return;
  browsing.value = false;
  await updateProjectPath(S.project.project, picked.value);
}

async function remove() {
  confirming.value = false;
  await removeProject(S.project.project);
}

/* Archiving takes the project's rows out of the sidebar, and with them the
   only way to reach a turn and stop it. So it waits for the work to finish,
   the same rule a running task's own archive icon follows. */
const busy = computed(() => {
  const p = projectByID(S.project?.project.id);
  if (!p) return false;
  return [p, ...(p.worktrees || [])].some((p) =>
    p.recent_sessions.some((task) => task.status === "running" || task.queue_count > 0) ||
    p.schedules.some((schedule) => schedule.running)
  );
});
</script>

<template>
  <div v-if="S.project">
    <label v-if="!worktree" class="mb-3 block text-xs font-medium text-muted">
      Name
      <UInput
        v-model="name"
        class="mt-1 w-full font-normal"
        @change="renameProject(S.project.project, name)"
        @keydown.enter="$event.target.blur()"
      />
    </label>

    <div v-if="!worktree" class="mb-3 text-xs font-medium text-muted">
      <label for="project-folder">Folder</label>
      <div class="mt-1 flex gap-1">
        <UInput
          id="project-folder"
          v-model="path"
          class="min-w-0 flex-1 font-mono text-xs font-normal"
          @change="updateProjectPath(S.project.project, path)"
          @keydown.enter="$event.target.blur()"
        />
        <UButton
          color="neutral"
          variant="subtle"
          icon="i-lucide-folder-open"
          title="Browse for a folder"
          aria-label="Browse for a folder"
          @click="browsing = true"
        />
      </div>
    </div>

    <div class="mb-3 text-xs font-medium text-muted">
      <label for="project-run-mode">Running tools</label>
      <USelect
        id="project-run-mode"
        :model-value="S.project.project.run_mode || 'auto'"
        :items="runModes"
        aria-label="Running tools"
        class="mt-1 w-full font-normal"
        @update:model-value="setProjectRunMode(S.project.project, $event)"
      />
      <UTooltip :text="runMode.help" :ui="{ content: 'max-w-xs h-auto', text: 'whitespace-normal' }">
        <p class="mt-1 flex items-center gap-1 font-normal text-dimmed">
          {{ runMode.hint }}
          <UIcon name="i-lucide-info" class="size-3 shrink-0" aria-hidden="true" />
        </p>
      </UTooltip>
    </div>

    <UButton block label="New task" @click="startTask(S.project.project)" />

    <div v-if="!worktree && destinations.length && S.project.project.kind !== 'orchestrator'" class="mt-3.5">
      <label for="move-project-profile" class="text-xs font-medium text-muted">Move to profile</label>
      <USelect
        id="move-project-profile"
        v-model="destination"
        :items="destinations"
        placeholder="Choose a profile"
        aria-label="Move to profile"
        class="mt-1 w-full"
        :disabled="moving"
      />
      <p class="mt-1.5 mb-1.5 text-xs text-dimmed">
        Moves tasks, history and images. The folder stays in place. Schedules arrive paused;
        subscriptions reset to System. Configure providers in the destination before continuing.
        Open terminals close.
      </p>
      <UButton
        block
        color="neutral"
        variant="soft"
        label="Move project"
        :loading="moving"
        :disabled="!destination || busy || moving"
        :title="busy ? 'Wait for its tasks to finish, or stop them first.' : ''"
        @click="move"
      />
      <p v-if="moveError" role="alert" class="mt-1.5 text-xs text-error">{{ moveError }}</p>
    </div>

    <template v-if="!worktree">
    <p class="mt-3.5 mb-1.5 text-xs text-dimmed">
      Archiving takes the project out of the sidebar and stops its schedules. Its tasks and
      history are kept — Settings › Projects brings it back.
    </p>
    <UButton
      block
      color="neutral"
      variant="soft"
      icon="i-lucide-archive"
      label="Archive project"
      :disabled="busy"
      :title="busy ? 'Wait for its tasks to finish, or stop them first.' : ''"
      @click="setProjectArchived(S.project.project, true)"
    />

    <p class="mt-3.5 mb-1.5 text-xs text-dimmed">
      Removing the project deletes its tasks and history from agenttik. The folder on disk is untouched.
      <template v-if="S.project.project.kind === 'orchestrator'">
        Settings › Orchestrator can re-enable it with its saved name, folder and prompt.
      </template>
    </p>
    <UButton block color="error" variant="soft" label="Remove project from agenttik" @click="confirming = true" />
    </template>

    <UModal v-model:open="browsing" title="Project folder" :ui="{ content: 'max-w-lg' }">
      <template #body>
        <FolderPicker ref="picker" v-model="picked" @submit="choose" />
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton color="neutral" variant="ghost" label="Cancel" @click="browsing = false" />
          <UButton label="Select" @click="choose" />
        </div>
      </template>
    </UModal>

    <UModal v-model:open="confirming" title="Remove project from agenttik">
      <template #body>
        <p class="text-muted">
          Remove <span class="font-medium text-highlighted">{{ S.project.project.name }}</span> from agenttik?
          Its tasks and their history are deleted from agenttik. The folder on disk is untouched.
        </p>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton color="neutral" variant="ghost" label="Cancel" @click="confirming = false" />
          <UButton color="error" label="Remove" @click="remove" />
        </div>
      </template>
    </UModal>
  </div>
</template>
