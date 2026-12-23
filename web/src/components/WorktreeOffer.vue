<script setup>
/* A task that made a worktree can move there: offered once its turn ends,
   until it is answered. Nothing moves by itself. See specs/104-worktrees.md. */
import { computed } from "vue";

import { S, dismissWorktreeOffer, moveTaskToWorktree } from "../store";

// Only a folder still there, and not the one the task is in already.
const worktree = computed(() => {
  const session = S.detail?.session;
  if (!session?.worktree_offer || S.detail.running) return null;
  return S.worktrees.find((w) => w.path === session.worktree_offer && !w.external && w.project_id !== session.project_id);
});
</script>

<template>
  <div v-if="worktree" role="status" class="mx-3 shrink-0 max-md:text-xs">
    <div class="mx-auto flex max-w-[860px] flex-wrap items-center gap-2 pr-8">
      <UIcon name="i-lucide-folder-git-2" class="size-4 shrink-0 text-info" />
      <span class="min-w-0 flex-1 truncate" :title="worktree.path">This task created <span class="font-mono">{{ worktree.branch }}</span>.</span>
      <UButton size="xs" label="Move task there" :title="`Continue this task in ${worktree.path}`" @click="moveTaskToWorktree(S.detail.session.id, worktree)" />
      <UButton size="xs" color="neutral" variant="ghost" label="Not now" @click="dismissWorktreeOffer" />
    </div>
  </div>
</template>
