import { createApp } from 'vue'
import * as service from '../bindings/hreader/services/config/preferenceservice.js'
import { Status } from '../bindings/hreader/internal/app/migrationservice.js'
import * as promptService from '../bindings/hreader/services/config/promptservice.js'
import { initializePrompts } from './prompts.js'
import { initializePreferences } from './preferences.js'

async function start() {
  const initial = await Status()
  if (initial.state !== 'ready') {
    const { default: Migration } = await import('./features/Migration/Migration.vue')
    await new Promise(resolve => {
      const screen = createApp(Migration, { initial, onReady: () => { screen.unmount(); resolve() } })
      screen.mount('#app')
    })
  }
  await initializePreferences(service)
  await initializePrompts(promptService)
  const { default: App } = await import('./App.vue')
  createApp(App).mount('#app')
}

start().catch(error => {
  document.getElementById('app').textContent = '启动失败，请检查配置后重启 H-Reader。' + String(error)
})
