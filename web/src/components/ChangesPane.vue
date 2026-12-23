<script setup>
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { api } from "../api";
import { S, workspaceProjectID, refreshChanged, refreshLog } from "../store";
import FileList from "./FileList.vue";
import { ROW_BUTTON } from "../ui";

const emit = defineEmits(["show-in-tree"]);
const staged = computed(() => S.changed.filter((f) => f.staged));
const unstaged = computed(() => S.changed.filter((f) => f.unstaged));
const expanded = ref(true);
const messageKey = computed(() => JSON.stringify([workspaceProjectID(), S.repository]));
function setMessage(key, text) {
  if (text) S.commitDrafts[key] = text;
  else delete S.commitDrafts[key];
}
const message = computed({
  get: () => S.commitDrafts[messageKey.value] || "",
  set: (text) => setMessage(messageKey.value, text),
});
const busy = ref(false);
const error = ref("");
const generating = ref(false);
let contextVersion = 0;
watch(() => [workspaceProjectID(), S.repository], () => {
  contextVersion++;
  error.value = "";
}, { flush: "sync" });
onBeforeUnmount(() => { contextVersion++; });
async function generateMessage() {
  if (busy.value || !staged.value.length) return;
  const version = contextVersion;
  busy.value = generating.value = true;
  error.value = "";
  try {
    const result = await api("POST", `/api/projects/${workspaceProjectID()}/commit-message?repo=${encodeURIComponent(S.repository)}`, {
    });
    if (version === contextVersion) message.value = result.message;
  } catch (e) {
    if (version === contextVersion) error.value = e.message;
  } finally {
    busy.value = generating.value = false;
  }
}
async function act(action, path) {
  if (busy.value) return;
  const id = workspaceProjectID();
  const repo = S.repository;
  const key = messageKey.value;
  const submitted = message.value;
  busy.value = true;
  error.value = "";
  try {
    await api("POST", `/api/projects/${id}/${action}?repo=${encodeURIComponent(repo)}`,
      action === "commit" ? { message: submitted } : { path });
    // Clear the committed draft even after navigation, keeping any new edits.
    if (action === "commit" && S.commitDrafts[key] === submitted) {
      setMessage(key, "");
    }
  } catch (e) {
    if (id === workspaceProjectID() && repo === S.repository) error.value = e.message;
  } finally {
    // Only the Git request keeps the controls busy, not the remote reads.
    busy.value = false;
    // Failed hooks or Git commands may still have changed the checkout.
    if (id === workspaceProjectID() && repo === S.repository) {
      await Promise.all([refreshChanged(), refreshLog()]);
    }
  }
}
</script>

<template>
  <div class="space-y-3">
    <div class="space-y-2">
      <div class="flex flex-col items-end gap-2">
        <textarea v-model="message" :disabled="generating || !S.repository" aria-label="Commit message" placeholder="Commit message" rows="2" class="w-full min-h-14 resize-y rounded-md border border-default bg-default p-2 font-mono text-xs" />
        <div class="flex w-full items-center gap-1">
          <span class="mr-auto min-w-0 truncate text-xs text-muted" aria-label="Current branch" :title="S.log.branch">{{ S.log.branch }}</span>
          <UButton class="shrink-0" icon="i-lucide-sparkle" aria-label="Generate commit message" title="Generate or rewrite the message from staged changes using the model in Settings → Models → Automatic actions. Does not commit." size="sm" variant="ghost" color="neutral" :loading="generating" :disabled="busy || !staged.length" @click="generateMessage" />
          <UButton icon="i-lucide-git-commit-horizontal" label="Commit" title="Commit staged changes with this message" size="sm" class="shrink-0" :loading="busy && !generating" :disabled="busy || !staged.length || !message.trim()" @click="act('commit')" />
        </div>
      </div>
      <p v-if="error" role="alert" class="text-xs text-error">{{ error }}</p>
    </div>
    <section>
      <div class="flex items-center justify-between">
        <button type="button" class="flex items-center gap-1 text-xs font-semibold" :aria-expanded="expanded" @click="expanded = !expanded">
          <UIcon :name="expanded ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'" />
          Staged <span class="text-dimmed">{{ staged.length }}</span>
        </button>
        <UButton icon="i-lucide-minus" aria-label="Unstage all files" title="Unstage all files" size="xs" variant="ghost" color="neutral" :disabled="busy || !staged.length" @click="act('unstage')" />
      </div>
      <FileList allow-revert side="staged" :disabled="busy" v-if="expanded" :files="staged" compact-empty empty="No staged files." @show-in-tree="emit('show-in-tree', $event)">
        <template #actions="{ file }">
          <button type="button" :class="ROW_BUTTON" :aria-label="`Unstage ${file.path}`" :title="`Unstage ${file.path}`" :disabled="busy" @click="act('unstage', file.path)">
            <UIcon name="i-lucide-minus" class="size-4 shrink-0" />
          </button>
        </template>
      </FileList>
    </section>
    <section>
      <div class="flex items-center justify-between">
        <span class="text-xs font-semibold">Changes <span class="text-dimmed">{{ unstaged.length }}</span></span>
        <UButton icon="i-lucide-plus" aria-label="Stage all files" title="Stage all files" size="xs" variant="ghost" color="neutral" :disabled="busy || !unstaged.length" @click="act('stage')" />
      </div>
      <FileList allow-revert allow-rename side="unstaged" :disabled="busy" :files="unstaged" empty="No edited files." @show-in-tree="emit('show-in-tree', $event)">
        <template #actions="{ file }">
          <button type="button" :class="ROW_BUTTON" :aria-label="`Stage ${file.path}`" :title="`Stage ${file.path}`" :disabled="busy" @click="act('stage', file.path)">
            <UIcon name="i-lucide-plus" class="size-4 shrink-0" />
          </button>
        </template>
      </FileList>
    </section>
  </div>
</template>
