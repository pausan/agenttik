<script setup>
/* A new branch in a folder of its own, beside the project. See
   specs/104-worktrees.md. */
import { computed, ref, watch } from "vue";

import { api } from "../api";
import { S, createWorktree, projectByID } from "../store";
import { worktreeFolder } from "../worktrees";

const target = S.newWorktree;
const project = projectByID(target.projectID);
const branch = ref("");
const from = ref("");
const starts = ref([]);
const folder = ref("");
// The folder follows the branch until it is typed over.
const edited = ref(false);
const setup = ref(project?.worktree_setup || "");
const busy = ref(false);
const error = ref("");
const ready = computed(() => branch.value.trim() && folder.value.trim() && !busy.value);

watch(branch, (name) => { if (!edited.value) folder.value = worktreeFolder(project?.path || "", name); });

api("GET", `/api/projects/${target.projectID}/log?repo=.&graph=false`).then((log) => {
  from.value ||= log.branch || log.head;
  starts.value = [...new Set([from.value, ...(log.branches || []), ...(log.remoteBranches || []).map((b) => `${b.remote}/${b.branch}`)])].filter(Boolean);
}).catch((e) => { error.value = e.message; });

function close() {
  if (!busy.value) S.newWorktree = null;
}

async function create() {
  if (!ready.value) return;
  busy.value = true;
  error.value = "";
  try {
    await createWorktree(target, { branch: branch.value.trim(), from: from.value, folder: folder.value.trim(), setup: setup.value.trim() });
    S.newWorktree = null;
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <UModal :open="true" title="New worktree" @update:open="(open) => { if (!open) close(); }">
    <template #body>
      <form id="new-worktree" class="space-y-3 text-sm" @submit.prevent="create">
        <label class="block">
          New branch
          <UInput v-model="branch" autofocus autocomplete="off" spellcheck="false" placeholder="feat/login" class="mt-1 w-full" :ui="{ base: 'font-mono' }" />
        </label>
        <div>
          <span id="worktree-from">Start from</span>
          <USelectMenu v-model="from" :items="starts" aria-labelledby="worktree-from" icon="i-lucide-git-branch" :search-input="{ placeholder: 'Search branches…' }" class="mt-1 w-full" :ui="{ base: 'font-mono' }" />
        </div>
        <label class="block">
          Folder
          <UInput v-model="folder" autocomplete="off" spellcheck="false" class="mt-1 w-full" :ui="{ base: 'font-mono' }" @input="edited = true" />
        </label>
        <label class="block">
          Run once after creating it (saved for this project)
          <UInput v-model="setup" autocomplete="off" spellcheck="false" placeholder="npm install" class="mt-1 w-full" :ui="{ base: 'font-mono' }" />
        </label>
        <p v-if="error" role="alert" class="text-error">{{ error }}</p>
      </form>
    </template>
    <template #footer>
      <UButton color="neutral" variant="ghost" label="Cancel" :disabled="busy" @click="close" />
      <UButton type="submit" form="new-worktree" label="Create worktree" :loading="busy" :disabled="!ready" />
    </template>
  </UModal>
</template>
