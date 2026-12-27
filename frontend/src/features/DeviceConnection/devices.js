import { shallowRef, ref } from 'vue'
import * as api from '../../../bindings/hreader/internal/app/networkservice.js'

export const syncDevice = ref('')
export const state = shallowRef({})
export const error = ref('')
export const notice = ref('')
let timeout
export function show(message) {
  notice.value = message
  clearTimeout(timeout)
  timeout = setTimeout(() => notice.value = '', 4200)
}
export async function poll() {
  try {
    const next = JSON.parse(await api.Status())
    if (next.serial && state.value.serial !== next.serial) show(next.notice)
    state.value = next
  } catch (e) {
    error.value = String(e)
  }
}
export async function run(action, message) {
  error.value = ''
  try {
    await action()
    if (message) show(message)
    return true
  } catch (e) {
    error.value = String(e)
    show(error.value)
    return false
  }
}
export { api }
