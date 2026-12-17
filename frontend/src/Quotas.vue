<script setup>
import { Progress, Tag } from 'tdesign-vue-next';

defineProps({ quotas: { type: Array, default: () => [] } });

const percent = value => Math.max(0, Math.min(100, Number(value) || 0));
</script>

<template>
  <div class="td-quota-list">
    <article v-for="quota in quotas" :key="quota.id" class="quota-card">
      <div class="quota-head">
        <h3 class="quota-name">{{ quota.title }}</h3>
        <Tag v-if="quota.plan" variant="light" size="small">{{ quota.plan }}</Tag>
      </div>
      <div v-for="(window, index) in quota.windows" :key="index" class="quota-window">
        <div class="quota-window-head">
          <span>{{ window.label }}</span>
          <strong class="quota-percent">{{ percent(window.pct) }}% used</strong>
        </div>
        <Progress :percentage="percent(window.pct)" :label="false" :stroke-width="6"
          :status="window.pct >= 100 ? 'error' : window.pct >= 80 ? 'warning' : 'active'" />
        <div v-if="window.amount || window.reset" class="quota-window-sub">
          <span>{{ window.amount }}</span><span>{{ window.reset }}</span>
        </div>
      </div>
      <div v-if="quota.extra" class="quota-extra"><span>{{ quota.extra.label }}</span><span>{{ quota.extra.amount }}</span></div>
      <p v-if="quota.note" class="quota-note">{{ quota.note }}</p>
    </article>
  </div>
</template>
