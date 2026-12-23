<script setup>
/* What the right panel says while it shows a worktree the open task does not
   work in, and the ways on from there. See specs/104-worktrees.md. */
import { computed, ref } from "vue";

import { S, currentProjectID, fail, projectByID, removeWorktree, workInFolder } from "../store";

const looked = computed(() => S.worktrees.find((w) => w.project_id === S.look));
const project = computed(() => projectByID(S.look));
const path = computed(() => looked.value?.path || project.value?.path || "");
const current = computed(() => projectByID(currentProjectID())?.path || "");
const busy = ref(false);
// Asked again with the new count when files changed since the dialog opened.
const removing = ref(null);

// One with tasks or jobs would leave them without a folder.
const removable = computed(() => looked.value && !looked.value.own && !looked.value.main && !looked.value.external &&
  !project.value?.recent_sessions.length && !project.value?.schedules.length);

async function remove() {
  busy.value = true;
  try {
    const { worktree, changed } = removing.value;
    const left = await removeWorktree(worktree, changed > 0);
    removing.value = left ? { worktree, changed: left } : null;
  } catch (e) {
    removing.value = null;
    fail(e);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <div role="status" class="rounded-[var(--ui-radius)] bg-info/10 px-2.5 py-2 text-xs">
    <p>
      Looking at <span class="font-mono break-all">{{ path }}</span>.
      {{ S.detail ? "The open task works" : "You work" }} in <span class="font-mono break-all">{{ current }}</span>.
    </p>
    <div class="mt-1.5 flex items-center gap-1">
      <UButton size="xs" label="Work here" :title="`Open a task in ${path}`" @click="workInFolder(S.look)" />
      <UButton v-if="removable" size="xs" color="neutral" variant="ghost" label="Remove…" @click="removing = { worktree: looked, changed: looked.changed }" />
      <UButton size="xs" color="neutral" variant="ghost" label="Back" :title="`Show ${current} again`" @click="S.look = 0" />
    </div>
    <UModal :open="!!removing" title="Remove this worktree?" @update:open="(open) => { if (!open) removing = null; }">
      <template #body>
        <p class="text-sm">The folder <span class="font-mono break-all">{{ removing?.worktree.path }}</span> will be deleted. The branch <span class="font-mono">{{ removing?.worktree.branch }}</span> stays.</p>
        <p v-if="removing?.changed" class="mt-2 text-sm text-error">{{ removing.changed === 1 ? "1 file has" : `${removing.changed} files have` }} uncommitted changes. They will be lost.</p>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="Cancel" :disabled="busy" @click="removing = null" />
        <UButton color="error" label="Remove worktree" :loading="busy" @click="remove" />
      </template>
    </UModal>
  </div>
</template>
