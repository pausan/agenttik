<script setup>
/* Commit history with an optional topology graph and branch/tag refs. */
import { computed, onUnmounted, ref, watch } from "vue";

import { S, copyText, openCommitFile, toggleCommit, lookAtWorktree, rootID, workspaceProjectID, refreshLog, refreshChanged, refreshTree, refreshWorktrees } from "../store";
import { api } from "../api";
import { fuzzy, segments } from "../fuzzy";
import { commitGraph, graphColor, graphX, graphPath } from "../commitGraph";
import { useBatches } from "../batches";
import { branchOptions } from "../branches";

watch(() => S.logGraph, () => refreshLog());

const emit = defineEmits(["show-in-tree"]);

const branchSearch = ref("");
const busy = ref("");
const error = ref("");
const notice = ref("");
const operation = ref("merge");
const remoteCleanup = ref(null);
const pushConfirmation = ref(null);
const forceConfirmation = ref(null);
const switchConflict = ref(null);
const resolving = ref("");
const tagging = ref(null);
const target = ref("");
const targets = computed(() => (S.log.branches || []).filter((name) => name !== S.log.branch));
const blocked = computed(() => !!busy.value || !!S.log.operation);
watch(() => [S.log.branch, S.log.branches], () => {
  if (!targets.value.includes(target.value)) target.value = "";
});
/* Worktrees are the project's own repository's, not those of one nested in
   it. The list is read less often than the log, which knows better what is
   checked out in the folder on screen. */
const here = computed(() => S.repository === "." ? S.worktrees.find((w) => w.project_id === workspaceProjectID()) : null);
const worktrees = computed(() => here.value
  ? S.worktrees.map((w) => w === here.value ? { ...w, branch: S.log.branch || w.branch } : w) : []);
const looking = computed(() => worktrees.value.length > 1 && !here.value.own);
const NEW_WORKTREE = { label: "New worktree…", value: "new-worktree", icon: "i-lucide-git-branch-plus" };
const branches = computed(() => [
  ...branchOptions(S.log.branches, S.log.remoteBranches, branchSearch.value, worktrees.value),
  ...(S.repository === "." && !branchSearch.value ? [[NEW_WORKTREE]] : []),
]);
const branchValue = computed(() => worktrees.value.length > 1 ? `worktree:${here.value.path}`
  : S.log.branch ? `refs/heads/${S.log.branch}` : null);
onUnmounted(() => { S.branchPicker = false; });
function selectBranch(value) {
  if (value === NEW_WORKTREE.value) {
    S.newWorktree = { projectID: rootID(workspaceProjectID()) };
    return;
  }
  const worktree = branches.value.flat().find(item => item.value === value)?.worktree;
  if (worktree) return lookAtWorktree(worktree);
  const item = branches.value.flat().find(item => item.value === value);
  if (item) act("switch", item.branch, [], "", { remote: item.remote });
}
watch(() => [workspaceProjectID(), S.repository], () => {
  remoteCleanup.value = null;
  pushConfirmation.value = null;
  forceConfirmation.value = null;
  switchConflict.value = null;
  tagging.value = null;
  branchSearch.value = "";
  target.value = "";
  error.value = "";
  notice.value = "";
});
const actions = [
  { action: "fetch", icon: "i-lucide-refresh-cw", label: "Fetch remote branches" },
  { action: "pull", icon: "i-lucide-arrow-down", label: "Pull current branch" },
  { action: "push", icon: "i-lucide-arrow-up", label: "Push current branch" },
  { action: "clean", icon: "i-lucide-brush-cleaning", label: "Clean branches merged into main or master" },
];
async function act(action, branch = S.log.branch, remotes = [], hash = "", options = {}) {
  if (busy.value || (!branch && !["continue", "abort", "checkout", "fetch", "tag", "delete-tag", "push-tag", "push-branch"].includes(action))) return;
  const id = workspaceProjectID();
  const repo = S.repository;
  const stillHere = () => id === workspaceProjectID() && repo === S.repository;
  busy.value = action;
  resolving.value = options.resolve ? branch : "";
  error.value = "";
  notice.value = "";
  try {
    const result = await api("POST", `/api/projects/${id}/branches/${action}?repo=${encodeURIComponent(repo)}`, { branch, ...options, ...(action === "checkout" ? { hash } : {}), ...(action === "clean-remote" ? { remotes } : {}), ...(["merge", "rebase"].includes(action) ? { target: target.value } : {}) });
    if (stillHere()) {
      branchSearch.value = "";
      if (action === "push") {
        pushConfirmation.value = result?.confirmPush ? { branch } : null;
        forceConfirmation.value = result?.confirmForce ? { branch, ...result, setUpstream: !!options.setUpstream } : null;
      }
      if (action === "switch" && result?.conflicts) switchConflict.value = { branch, remote: options.remote, files: result.conflicts };
      if (result?.message) notice.value = result.message;
      const done = { tag: `Added tag ${options.name}.`, "delete-tag": `Deleted tag ${options.name}.`, "push-tag": `Pushed tag ${options.name} to origin.`, "push-branch": `Pushed ${options.name} to origin.` }[action];
      if (done) notice.value = done;
      if (action === "clean-remote") {
        remoteCleanup.value = null;
        notice.value = `Removed remote branches: ${result.deleted.join(", ") || "none"}`;
        if (result.error) error.value = result.error;
      }
      if (action === "clean") notice.value = result.deleted.length
        ? `Removed: ${result.deleted.join(", ")}` : "No merged local branches to remove.";
    }
    if (action === "clean" && stillHere()) {
      const checked = await api("POST", `/api/projects/${id}/branches/check-remote?repo=${encodeURIComponent(repo)}`, { branch });
      if (stillHere() && checked.remotes.length) remoteCleanup.value = { branch, remotes: checked.remotes };
    }
  } catch (e) {
    if (stillHere()) {
      if (action === "clean-remote") remoteCleanup.value = null;
      if (action === "push") pushConfirmation.value = forceConfirmation.value = null;
      error.value = e.message;
    }
  } finally {
    // The action has answered. Slow remote refreshes must not keep it spinning.
    busy.value = resolving.value = "";
    // Refresh failures too: Git may have completed part of an operation.
    if (stillHere()) {
      refreshWorktrees();
      await Promise.all([refreshLog(), refreshChanged(), refreshTree()]);
    }
  }
}
// Cancelling needs no request: the server already put everything back.
function solveSwitch() {
  const { branch, remote } = switchConflict.value;
  switchConflict.value = null;
  act("switch", branch, [], "", { remote, resolve: true });
}
// Declining reports the rejected push as a plain failure.
function declineForce() {
  error.value = forceConfirmation.value?.error || "";
  forceConfirmation.value = null;
}
function addTag() {
  const name = tagging.value?.name.trim();
  if (!name) return;
  const { hash } = tagging.value;
  tagging.value = null;
  act("tag", S.log.branch, [], "", { hash, name });
}

/* Each commit is matched once against one string. Building it per keystroke
   is cheaper than three matches per row, and it lets "pau context" find a
   commit by author and subject at the same time. */
const rows = computed(() => {
  const filter = S.logFilter.trim();
  const out = [];
  for (const commit of S.log.commits) {
    if (!filter) {
      out.push({ commit });
      continue;
    }
    const m = fuzzy(`${commit.subject} ${commit.author} ${commit.hash}`, filter);
    if (m) out.push({ commit, score: m.score });
  }
  if (filter && !S.logGraph) out.sort((a, b) => a.score - b.score);
  return out;
});

const graph = computed(() => S.logGraph
  ? commitGraph(S.log.commits, new Set(rows.value.map(({ commit }) => commit.hash)))
  : null);

/* The subject is highlighted on its own, so the letters that matched the
   author or the hash do not light up arbitrary characters in the title. */
function subjectParts(commit) {
  const filter = S.logFilter.trim();
  if (!filter) return [{ text: commit.subject, hit: false }];
  const m = fuzzy(commit.subject, filter);
  return segments(commit.subject, m?.hits);
}

const filesOf = (hash) => S.logFiles[hash] || null;
const { visible: visibleFiles, more: moreFiles, showMore } = useBatches(
  () => S.logOpen ? filesOf(S.logOpen) : null,
);

/* One menu for the whole list, aimed by the event on its way to the trigger,
   the way Message.vue answers its file links with a single listener: a menu
   component per row would be 500 of them for a full log, and only the row
   under the pointer has anything to offer. A right click that lands beside
   the rows aims at nothing, and the item greys out rather than copying
   whatever was aimed at last. */
const aimed = ref({ hash: "", path: "" });
function aim(e) {
  aimed.value = {
    hash: e.target.closest("[data-hash]")?.dataset.hash || "",
    path: e.target.closest("[data-path]")?.dataset.path || "",
  };
}

// Only local branches can be pushed: remote ones are already there.
const aimedCommit = computed(() => aimed.value.hash ? S.log.commits.find(commit => commit.hash === aimed.value.hash) : null);
const menu = computed(() => [[
  {
    label: "Copy hash",
    icon: "i-lucide-copy",
    disabled: !aimed.value.hash,
    onSelect: () => copyText(aimed.value.hash),
  },
  {
    label: "Checkout commit",
    icon: "i-lucide-git-commit-horizontal",
    disabled: !aimed.value.hash || blocked.value,
    onSelect: () => act("checkout", S.log.branch, [], aimed.value.hash),
  },
  {
    label: "Add tag…",
    icon: "i-lucide-tag",
    disabled: !aimed.value.hash || !!busy.value,
    onSelect: () => { tagging.value = { hash: aimed.value.hash, name: "" }; },
  },
], [
  ...(aimedCommit.value?.branches || []).filter(name => S.log.branches?.includes(name)).map(name => ({
    label: `Push branch ${name} to origin`,
    icon: "i-lucide-arrow-up",
    disabled: !!busy.value,
    onSelect: () => act("push-branch", S.log.branch, [], "", { name }),
  })),
  ...(aimedCommit.value?.tags || []).map(name => ({
    label: `Push tag ${name} to origin`,
    icon: "i-lucide-arrow-up",
    disabled: !!busy.value,
    onSelect: () => act("push-tag", S.log.branch, [], "", { name }),
  })),
  ...(aimedCommit.value?.tags || []).map(name => ({
    label: `Delete tag ${name}`,
    icon: "i-lucide-trash-2",
    disabled: !!busy.value,
    onSelect: () => act("delete-tag", S.log.branch, [], "", { name }),
  })),
], S.look ? [] : [
  {
    label: "Show in tree",
    icon: "i-lucide-folder-tree",
    disabled: !aimed.value.path,
    onSelect: () => emit("show-in-tree", aimed.value.path),
  },
]].filter(group => group.length));
</script>

<template>
  <div class="flex min-h-0 flex-col gap-2">
    <div class="flex shrink-0 items-center gap-1">
      <USelectMenu
        v-model:open="S.branchPicker"
        :model-value="branchValue"
        v-model:search-term="branchSearch"
        :items="branches"
        value-key="value"
        ignore-filter
        :icon="looking ? 'i-lucide-folder-git-2' : 'i-lucide-git-branch'"
        :placeholder="S.log.head ? 'detached' : 'no branch'"
        aria-label="Current branch"
        :search-input="{ placeholder: 'Search branches…' }"
        :disabled="blocked || (!S.log.branches?.length && !S.log.remoteBranches?.length)"
        class="min-w-0 flex-1"
        :ui="{ base: 'font-mono text-xs' }"
        @update:model-value="selectBranch"
      />
      <UTooltip v-for="item in actions" :key="item.action" :text="item.label">
        <UButton
          :icon="item.icon"
          :aria-label="item.label"
          size="xs"
          variant="ghost"
          color="neutral"
          :loading="busy === item.action"
          :disabled="blocked || (!S.log.branch && item.action !== 'fetch')"
          @click="act(item.action)"
        />
      </UTooltip>
    </div>
    <UModal :open="!!pushConfirmation" title="Push branch to origin?" @update:open="(open) => { if (!open) pushConfirmation = null; }">
      <template #body>
        <p class="text-sm">This branch has no upstream branch. Push <span class="font-mono">{{ pushConfirmation?.branch }}</span> to origin with the same name and set it as the upstream?</p>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="Cancel" :disabled="!!busy" @click="pushConfirmation = null" />
        <UButton label="Push to origin" :loading="busy === 'push'" :disabled="!!busy" @click="act('push', pushConfirmation.branch, [], '', { setUpstream: true })" />
      </template>
    </UModal>
    <UModal :open="!!forceConfirmation" title="Force push branch?" @update:open="(open) => { if (!open) declineForce(); }">
      <template #body>
        <p class="text-sm">The remote branch has commits that <span class="font-mono">{{ forceConfirmation?.branch }}</span> does not, as after a rebase. Force push to <span class="font-mono">{{ forceConfirmation?.remote }}</span>? Remote commits missing locally will be lost. The push is refused if the remote changes again first.</p>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="Cancel" :disabled="!!busy" @click="declineForce" />
        <UButton color="error" label="Force push" :loading="busy === 'push'" :disabled="!!busy" @click="act('push', forceConfirmation.branch, [], '', { setUpstream: forceConfirmation.setUpstream, force: forceConfirmation.tip })" />
      </template>
    </UModal>
    <UModal :open="!!switchConflict" title="Local changes conflict" @update:open="(open) => { if (!open) switchConflict = null; }">
      <template #body>
        <p class="text-sm">Your uncommitted changes conflict with <span class="font-mono">{{ switchConflict?.branch }}</span> in these files. Nothing has changed yet. AI can solve the conflicts using the model in Settings → Models; your original changes are kept in a Git stash.</p>
        <ul class="mt-3 max-h-64 overflow-auto font-mono text-xs">
          <li v-for="file in switchConflict?.files || []" :key="file">{{ file }}</li>
        </ul>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="Cancel" @click="switchConflict = null" />
        <UButton icon="i-lucide-sparkle" label="Switch & solve conflicts" :disabled="!!busy" @click="solveSwitch" />
      </template>
    </UModal>
    <UModal :open="!!tagging" title="Add tag" @update:open="(open) => { if (!open) tagging = null; }">
      <template #body>
        <form @submit.prevent="addTag">
          <UInput v-if="tagging" v-model="tagging.name" autofocus placeholder="Tag name" aria-label="Tag name" class="w-full" :ui="{ base: 'font-mono' }" />
          <p class="mt-2 text-xs text-dimmed">Adds a lightweight tag to commit <span class="font-mono">{{ tagging?.hash }}</span>.</p>
        </form>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="Cancel" @click="tagging = null" />
        <UButton label="Add tag" icon="i-lucide-tag" :disabled="!tagging?.name.trim()" @click="addTag" />
      </template>
    </UModal>
    <UModal :open="!!remoteCleanup" title="Delete merged remote branches?" @update:open="(open) => { if (!open) remoteCleanup = null; }">
      <template #body>
        <p class="text-sm">Local cleanup is complete. These branches are merged into their remote's main or master. Delete them from the remote?</p>
        <ul class="mt-3 max-h-64 overflow-auto font-mono text-xs">
          <li v-for="item in remoteCleanup?.remotes || []" :key="`${item.remote}/${item.branch}`">{{ item.remote }}/{{ item.branch }}</li>
        </ul>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" label="No, keep remote branches" :disabled="!!busy" @click="remoteCleanup = null" />
        <UButton color="error" label="Yes, delete all listed branches" :loading="busy === 'clean-remote'" :disabled="!!busy" @click="act('clean-remote', remoteCleanup.branch, remoteCleanup.remotes)" />
      </template>
    </UModal>
    <details v-show="!S.log.operation" class="group shrink-0">
      <summary class="flex cursor-pointer list-none items-center gap-1 text-xs text-dimmed [&::-webkit-details-marker]:hidden">
        <UIcon name="i-lucide-chevron-right" class="size-3 shrink-0 group-open:rotate-90" />
        Merge / rebase
      </summary>
      <div class="mt-2 space-y-2">
        <div class="flex shrink-0 items-center gap-1">
          <USelect v-model="operation" :items="[{ label: 'merge into', value: 'merge' }, { label: 'rebase onto', value: 'rebase' }]"
            aria-label="Branch operation" size="sm" :disabled="!!busy" class="shrink-0" />
          <USelectMenu v-model="target" :items="targets" icon="i-lucide-git-branch"
            aria-label="Destination branch" placeholder="Select branch" :search-input="{ placeholder: 'Search destination branches…' }"
            :disabled="!!busy || !S.log.branch" class="min-w-0 flex-1" :ui="{ base: 'font-mono text-xs' }" />
        </div>
        <div class="shrink-0 space-y-1">
          <div class="flex justify-end">
            <UTooltip :ui="{ content: 'max-w-xs h-auto', text: 'whitespace-normal' }" text="Changed files will be stashed temporarily. If there are conflicts, AI will solve them using the model in Settings → Models.">
              <UButton icon="i-lucide-sparkle" :label="`${operation === 'merge' ? 'Merge' : 'Rebase'} & solve conflicts`"
                size="sm" :loading="busy === operation" :disabled="!!busy || !target || target === S.log.branch"
                @click="act(operation)" />
            </UTooltip>
          </div>
          <p v-if="target" class="text-xs text-dimmed">{{ operation === 'merge'
            ? `Merge ${S.log.branch} into ${target}. Updates and checks out ${target}.`
            : `Replay ${S.log.branch} onto ${target}. Rewrites ${S.log.branch}; ${target} stays unchanged.` }}</p>
        </div>
      </div>
    </details>
    <div v-if="S.log.operation" class="shrink-0 space-y-1">
      <p role="status" class="text-xs text-dimmed">{{ S.log.operation === 'merge' ? 'Merge' : 'Rebase' }} in progress.</p>
      <div class="flex flex-wrap gap-1">
        <UButton icon="i-lucide-sparkle" label="Retry solving conflicts" size="xs" :loading="!!busy && busy !== 'abort'"
          :disabled="!!busy" @click="act('continue')" />
        <UButton label="Abort" color="neutral" variant="outline" size="xs" :disabled="!!busy" @click="act('abort')" />
      </div>
    </div>
    <div class="min-h-4 shrink-0">
      <p v-if="resolving" role="status" class="flex items-center gap-1 text-xs text-dimmed">
        <UIcon name="i-lucide-loader-circle" class="size-3 shrink-0 animate-spin" />
        Switching to {{ resolving }} and solving conflicts…
      </p>
      <p v-if="error" role="alert" class="text-xs text-error">{{ error }}</p>
      <p v-if="notice" role="status" class="text-xs text-dimmed">{{ notice }}</p>
    </div>

    <div class="flex shrink-0 items-center gap-1">
      <UInput
        v-model="S.logFilter"
        icon="i-lucide-search"
        placeholder="Filter commits"
        class="min-w-0 flex-1"
        :ui="{ base: 'text-xs' }"
      />
      <UTooltip text="Show commit graph">
        <UButton
          icon="i-lucide-git-fork"
          aria-label="Show commit graph"
          :aria-pressed="S.logGraph"
          :color="S.logGraph ? 'primary' : 'neutral'"
          :variant="S.logGraph ? 'soft' : 'ghost'"
          size="xs"
          @click="S.logGraph = !S.logGraph"
        />
      </UTooltip>
    </div>

    <p v-if="!S.log.commits.length" class="px-3 py-5 text-center text-dimmed">
      No commits to show.
    </p>
    <p v-else-if="!rows.length" class="px-3 py-5 text-center text-dimmed">
      Nothing matches “{{ S.logFilter }}”.
    </p>

    <!-- The trigger is the scroller itself: as-child, so it adds no element
         and the pane keeps its one flex column. -->
    <UContextMenu v-else :items="menu">
      <div class="min-h-0 flex-1 overflow-auto" @contextmenu="aim">
        <div v-for="{ commit } in rows" :key="commit.hash" :data-hash="commit.hash" class="relative"
          :style="graph ? { paddingLeft: `${graph.width}px` } : undefined">
          <svg v-if="graph" aria-hidden="true" class="pointer-events-none absolute left-0 top-0 h-full"
            :width="graph.width" fill="none" stroke-width="1.5">
            <g v-for="(edge, i) in graph.rows.get(commit.hash).edges" :key="i" :stroke="graphColor(edge.color)">
              <path :d="graphPath(edge)" />
              <line v-if="edge.kind !== 'in'" :x1="graphX(edge.to)" y1="32" :x2="graphX(edge.to)" y2="100%" />
            </g>
            <rect :x="graphX(graph.rows.get(commit.hash).column) - 3" y="13" width="6" height="6" rx="1"
              :fill="commit.parents?.length > 1 ? 'var(--ui-bg)' : graphColor(graph.rows.get(commit.hash).color)"
              :stroke="graphColor(graph.rows.get(commit.hash).color)" />
          </svg>
          <button
            type="button"
            class="w-full rounded-[var(--ui-radius)] px-1.5 py-1 text-left hover:bg-elevated"
            :class="commit.hash === S.log.head ? 'bg-primary/10 border-l-2 border-primary' : ''"
            :aria-current="commit.hash === S.log.head ? 'true' : undefined"
            :aria-expanded="S.logOpen === commit.hash"
            @click="toggleCommit(commit.hash)"
          >
            <span class="flex items-center gap-1 text-xs text-highlighted">
              <span class="min-w-0 truncate" :title="commit.message || commit.subject">
                <span v-for="(part, i) in subjectParts(commit)" :key="i" :class="part.hit ? 'text-primary' : ''">{{ part.text }}</span>
              </span>
              <span class="shrink-0 rounded bg-elevated px-1 text-[10px] text-muted tabular-nums"
                :aria-label="`${commit.fileCount ?? 0} files affected`">[{{ commit.fileCount ?? 0 }}]</span>
            </span>
            <!-- Wraps rather than truncates: the hash, the author and the date
                 need not fit one narrow line, and a panel that hides half of
                 them is worse than one that uses two. -->
            <span class="block font-mono text-[11px] leading-snug text-dimmed tabular-nums">
              {{ commit.hash }} · {{ commit.author }} · {{ commit.date }}
            </span>
            <span v-if="commit.branches?.length || commit.tags?.length" class="mt-1 flex flex-wrap gap-1">
              <UBadge v-for="branch in commit.branches" :key="`branch:${branch}`" color="primary" variant="subtle" size="xs" icon="i-lucide-git-branch">{{ branch }}</UBadge>
              <UBadge v-for="tag in commit.tags" :key="`tag:${tag}`" color="secondary" variant="subtle" size="xs" icon="i-lucide-tag">{{ tag }}</UBadge>
            </span>
          </button>

          <div v-if="S.logOpen === commit.hash" class="mb-1 ml-2 border-l border-default pl-2">
            <p v-if="!filesOf(commit.hash)" class="px-1.5 py-1 text-xs text-dimmed">Loading…</p>
            <p
              v-else-if="!filesOf(commit.hash).length"
              class="px-1.5 py-1 text-xs text-dimmed"
            >
              No files changed.
            </p>
            <button
              v-for="file in visibleFiles"
              :key="file.path"
              type="button"
              class="flex w-full select-none items-center gap-1.5 rounded-[var(--ui-radius)] px-1.5 py-0.5 text-left font-mono text-xs hover:bg-elevated hover:text-highlighted"
              :title="file.path"
              :data-path="file.path"
              @click="openCommitFile(commit.hash, file.path)"
              @dblclick="openCommitFile(commit.hash, file.path, true)"
            >
              <span class="w-8 shrink-0 text-primary">{{ file.status }}</span>
              <span class="path-clip min-w-0 flex-1 truncate"><span>{{ file.path }}</span></span>
              <span v-if="file.binary" class="shrink-0 text-dimmed">bin</span>
              <template v-else>
                <span class="shrink-0 text-success tabular-nums">+{{ file.additions }}</span>
                <span class="shrink-0 text-error tabular-nums">−{{ file.deletions }}</span>
              </template>
            </button>
            <button
              v-if="moreFiles"
              type="button"
              class="w-full rounded-[var(--ui-radius)] px-1.5 py-1 text-left text-xs text-primary hover:bg-elevated"
              @click="showMore"
            >… See {{ moreFiles }} more …</button>
          </div>
        </div>
      </div>
    </UContextMenu>
  </div>
</template>
