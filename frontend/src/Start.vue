<script setup>
import { onMounted, ref } from 'vue';

const props = defineProps({
  mountComposer: { type: Function, required: true },
});

const composer = ref(null);
onMounted(() => props.mountComposer(composer.value));
</script>

<template>
  <section ref="composer" class="agent-home" aria-labelledby="agent-home-title"></section>
</template>
