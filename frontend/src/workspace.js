import { createApp, h, shallowRef } from 'vue';
import { ConfigProvider } from 'tdesign-vue-next';
import enUS from 'tdesign-vue-next/es/locale/en_US.mjs';
import 'tdesign-vue-next/es/style/index.css';
import Sessions from './Sessions.vue';
import Quotas from './Quotas.vue';
import Start from './Start.vue';
import './workspace.css';

function mount(component, element, initial) {
  const state = shallowRef(initial);
  const app = createApp({
    render: () => h(ConfigProvider, { globalConfig: enUS }, { default: () => h(component, state.value) }),
  });
  app.mount(element);
  return {
    update(props) { state.value = { ...state.value, ...props }; },
    dispose() { app.unmount(); },
  };
}

export function mountSessions(element, props) {
  return mount(Sessions, element, props);
}

export function mountQuotas(element) {
  return mount(Quotas, element, { quotas: [] });
}

export function mountStart(element, props) {
  return mount(Start, element, props);
}
