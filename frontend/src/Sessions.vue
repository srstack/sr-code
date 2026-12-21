<script setup>
import { computed, ref, watch } from 'vue';
import { Button, Checkbox, Input, RadioButton, RadioGroup, Select, Tag } from 'tdesign-vue-next';

const props = defineProps({
  sessions: { type: Array, default: () => [] },
  loading: Boolean,
  error: String,
  deleteSessions: { type: Function, required: true },
  backendIcon: { type: Function, required: true },
  timeLabel: { type: Function, required: true },
});

const search = ref('');
const folder = ref('');
const filter = ref('recent');
const selecting = ref(false);
const selected = ref(new Set());
const deleting = ref(false);

const active = session => session.status === 'running' || session.review;
const current = computed(() => props.sessions.filter(session => !session.archived));
const recent = computed(() => current.value.filter(session => !session.is_automation));
const automations = computed(() => current.value.length - recent.value.length);
const workInProgress = computed(() => recent.value.filter(active)
  .sort((a, b) => Number(b.review) - Number(a.review)));
const spotlight = computed(() => filter.value === 'recent' && !search.value.trim() && !folder.value &&
  !selecting.value ? workInProgress.value.slice(0, 4) : []);
const folders = computed(() => [
  { label: 'All folders', value: '' },
  ...[...new Set(props.sessions.map(session => session.cwd).filter(Boolean))].sort()
    .map(value => ({ label: value, value })),
]);
const tabs = computed(() => [
  { label: 'Recent', value: 'recent' },
  { label: 'Active', value: 'active', count: recent.value.filter(active).length },
  { label: 'Unread', value: 'unread', count: recent.value.filter(session => session.unread).length },
  { label: 'Review', value: 'review', count: current.value.filter(session => session.review).length },
  ...(automations.value || filter.value === 'automations'
    ? [{ label: 'Automations', value: 'automations', count: automations.value }] : []),
  { label: 'Archived', value: 'archived' },
]);
const visible = computed(() => {
  const terms = search.value.toLocaleLowerCase().trim().split(/\s+/).filter(Boolean);
  return props.sessions.filter(session => {
    if (filter.value === 'archived' ? !session.archived : session.archived) return false;
    if (filter.value === 'automations' && !session.is_automation) return false;
    if (session.is_automation && (filter.value === 'active' || filter.value === 'unread' ||
      (filter.value === 'recent' && !terms.length && !folder.value))) return false;
    if (filter.value === 'active' && !active(session)) return false;
    if (filter.value === 'unread' && !session.unread) return false;
    if (filter.value === 'review' && !session.review) return false;
    if (folder.value && session.cwd !== folder.value) return false;
    return terms.every(term => session.search.includes(term));
  });
});
const rows = computed(() => {
  const featured = new Set(spotlight.value.map(session => session.id));
  return visible.value.filter(session => !featured.has(session.id));
});
const selectable = computed(() => rows.value.filter(session => !session.read_only));
const selectedVisible = computed(() => selectable.value.filter(session => selected.value.has(session.id)).length);

watch(() => props.sessions, sessions => {
  const allowed = new Set(sessions.filter(session => !session.read_only).map(session => session.id));
  selected.value = new Set([...selected.value].filter(id => allowed.has(id)));
  if (!folders.value.some(option => option.value === folder.value)) folder.value = '';
});

function toggleSelection() {
  selecting.value = !selecting.value;
  if (!selecting.value) selected.value = new Set();
}

function check(id, value) {
  if (value) selected.value.add(id);
  else selected.value.delete(id);
}

function checkAll(value) {
  for (const session of selectable.value) check(session.id, value);
}

async function removeSelected() {
  deleting.value = true;
  try {
    if (await props.deleteSessions([...selected.value])) selected.value = new Set();
  } finally {
    deleting.value = false;
  }
}
</script>

<template>
  <div class="td-workspace session-index">
    <div class="td-workspace-heading">
      <h1>Sessions</h1>
      <Button theme="primary" href="#/new">
        <template #icon><span class="td-workspace-plus" aria-hidden="true">+</span></template>
        New session
      </Button>
    </div>
    <div class="td-workspace-tools">
      <div class="td-workspace-segments">
        <RadioGroup v-model="filter" variant="outline" aria-label="Filter sessions by status">
          <RadioButton v-for="tab in tabs" :key="tab.value" :value="tab.value">
            {{ tab.label }}
            <Tag v-if="tab.count" class="td-workspace-count" size="small" variant="light">{{ tab.count }}</Tag>
          </RadioButton>
        </RadioGroup>
      </div>
      <div class="td-workspace-filters">
        <div class="td-workspace-search">
          <Input v-model="search" clearable aria-label="Search sessions" placeholder="Search sessions…" />
        </div>
        <div class="td-workspace-folder">
          <Select v-model="folder" :options="folders" aria-label="Filter by folder" placeholder="All folders" />
        </div>
      </div>
    </div>
    <section v-if="spotlight.length" class="td-workspace-active" aria-labelledby="workspace-active-title">
      <div class="td-workspace-section-title">
        <h2 id="workspace-active-title">In progress</h2>
        <Button v-if="workInProgress.length > spotlight.length" variant="text" @click="filter = 'active'">View all</Button>
      </div>
      <ul class="td-active-grid">
        <li v-for="session in spotlight" :key="session.id">
          <a :href="'#/s/' + encodeURIComponent(session.id)" class="td-active-card" :class="{ 'needs-review': session.review }">
            <span class="td-active-card-top">
              <span aria-hidden="true" class="session-agent-icon" v-html="backendIcon(session.backend)"></span>
              <span class="td-active-status">{{ session.review ? 'Needs attention' : 'Running' }}</span>
            </span>
            <strong class="td-active-title">{{ session.title }}</strong>
            <span class="td-active-meta">{{ session.backendLabel }}<span v-if="session.cwd"> · {{ session.cwd }}</span></span>
          </a>
        </li>
      </ul>
    </section>
    <section class="td-workspace-history" aria-labelledby="workspace-history-title">
      <div class="td-workspace-section-title">
        <h2 id="workspace-history-title">Session history</h2>
        <Button variant="text" :aria-pressed="String(selecting)" @click="toggleSelection">
          {{ selecting ? 'Done' : 'Select' }}
        </Button>
      </div>
      <div v-if="selecting" class="td-workspace-selection">
        <Checkbox
          :checked="selectable.length > 0 && selectedVisible === selectable.length"
          :indeterminate="selectedVisible > 0 && selectedVisible < selectable.length"
          :disabled="selectable.length === 0"
          @change="checkAll"
        >Select all</Checkbox>
        <span>{{ selected.size }} selected</span>
        <Button theme="danger" variant="outline" size="small" :disabled="!selected.size" :loading="deleting" @click="removeSelected">Delete</Button>
        <Button variant="text" size="small" @click="selected.clear()">Clear</Button>
      </div>
      <ul v-if="rows.length" class="td-workspace-results" aria-label="Sessions">
        <li v-for="session in rows" :key="session.id" class="td-workspace-row" :class="{ 'is-selected': selected.has(session.id) }">
          <Checkbox v-if="selecting" class="td-workspace-check" :aria-label="'Select ' + session.title"
            :checked="selected.has(session.id)" :disabled="session.read_only" @change="value => check(session.id, value)" />
          <a :href="'#/s/' + encodeURIComponent(session.id)" class="td-workspace-row-link">
            <span aria-hidden="true" class="session-agent-icon" v-html="backendIcon(session.backend)"></span>
            <span class="session-entry-main">
              <strong class="session-entry-title">{{ session.title }}</strong>
              <span class="session-entry-meta">
                <span>{{ session.backendLabel }}</span>
                <span v-if="session.cwd" class="session-entry-path" :title="session.cwd">{{ session.cwd }}</span>
              </span>
            </span>
            <span class="td-workspace-row-tail">
              <Tag v-if="session.review" theme="warning" variant="light" size="small">Needs attention</Tag>
              <Tag v-else-if="session.status === 'running'" theme="primary" variant="light" size="small">Running</Tag>
              <Tag v-else-if="session.unread" theme="primary" variant="light" size="small">Unread</Tag>
              <time v-if="session.last_event_at" :datetime="session.last_event_at">{{ timeLabel(session.last_event_at) }}</time>
            </span>
          </a>
          <Button variant="text" shape="square" class="kebab-btn td-workspace-more" :aria-label="'Actions for ' + session.title"
            :data-id="session.id" :data-cwd="session.cwd" :data-status="session.status"
            :data-archived="session.archived ? '1' : '0'" :data-pinned="session.pinned ? '1' : '0'"
            :data-readonly="session.read_only ? '1' : '0'">⋮</Button>
        </li>
      </ul>
      <p v-else class="td-workspace-empty" role="status">
        {{ loading ? 'Loading sessions…' : error || (search || folder ? 'No sessions match these filters.' :
          filter === 'unread' ? 'No unread replies.' : filter === 'review' ? 'No sessions need attention.' : filter === 'active' ? 'No sessions are active.' :
          filter === 'archived' ? 'No archived sessions.' : filter === 'automations' ? 'No automation runs.' :
          spotlight.length ? 'All recent sessions are in progress.' :
          automations ? 'Open Automations to see scheduled runs.' : 'No sessions yet.') }}
      </p>
    </section>
  </div>
</template>
