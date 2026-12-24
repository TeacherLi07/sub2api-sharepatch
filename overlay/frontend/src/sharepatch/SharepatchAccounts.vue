<template>
  <section aria-label="账号概览" class="space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-sm dark:border-gray-700 dark:bg-gray-800">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">账号概览</h2>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          只读展示池归属、容量、状态、用量窗口和最近使用。Codex 优先读取最近采样，过旧时限频补采。
          <span v-if="isAdmin">勾选「展示」后所有成员可见，新增账号默认展示。非 CLI 用量默认不计。开启后从本期起计入 ID 最小的在用管理员，重新开启会补算暂停期间。</span>
        </p>
      </div>
      <button class="btn btn-secondary" :disabled="loading || savingId !== null" @click="load(page)">刷新</button>
    </div>
    <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    <p v-if="notice" role="status" class="text-sm text-emerald-700 dark:text-emerald-400">{{ notice }}</p>
    <div :aria-busy="loading" class="max-h-96 overflow-auto rounded-lg border border-gray-200 dark:border-gray-700">
      <table class="min-w-full text-left text-sm">
        <thead class="sticky top-0 z-10 bg-gray-50 text-xs text-gray-500 dark:bg-gray-700 dark:text-gray-300">
          <tr>
            <th class="px-4 py-3">账号</th>
            <th class="px-4 py-3">分摊池</th>
            <th class="px-4 py-3">容量</th>
            <th class="px-4 py-3">状态</th>
            <th class="min-w-52 px-4 py-3">用量窗口</th>
            <th class="whitespace-nowrap px-4 py-3">最近使用</th>
            <th v-if="isAdmin" class="px-4 py-3">展示</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-gray-100 dark:divide-gray-700">
          <tr v-for="account in accounts" :key="account.id" :class="{ 'opacity-60': isAdmin && !account.visible }">
            <td class="max-w-48 break-words px-4 py-3 text-gray-900 dark:text-white">{{ account.name || `账号 #${account.id}` }}
              <div v-if="isAdmin && account.external" class="mt-2 text-xs">
                <label class="flex items-center gap-1" title="归入 ID 最小的在用管理员，从当前周期起统计，重新开启会补算停用期间">
                  <input type="checkbox" :checked="account.external.enabled" :disabled="loading || savingId !== null" @change="setExternal(account, $event)" />
                  非 CLI 用量计入管理员
                </label>
                <p v-if="account.external.enabled" class="mt-1 text-gray-500">
                  <span v-if="account.external.reason || account.external.failed" class="text-amber-700 dark:text-amber-300">{{ account.external.reason || '同步失败' }} · </span>{{ account.external.synced ? '上次成功 ' + formatDate(account.external.synced) : '等待首次同步' }}
                </p>
              </div>
            </td>
            <td class="whitespace-nowrap px-4 py-3">
              <span
                v-if="account.pool"
                class="badge bg-indigo-50 text-xs text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-300"
              >{{ account.pool.name }}</span>
              <span v-else class="text-xs text-gray-500 dark:text-gray-400">不参与分摊</span>
            </td>
            <td class="px-4 py-3">
              <div class="flex flex-col items-start gap-1">
                <CapacityBadge
                  v-for="capacity in account.capacities" :key="capacity.label"
                  :color-class="capacity.current !== null && capacity.limit > 0 && capacity.current >= capacity.limit
                    ? 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
                    : 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300'"
                  :current="formatCapacity(capacity.current, capacity.currency)"
                  :max="formatCapacity(capacity.limit, capacity.currency)"
                >{{ capacity.label }}</CapacityBadge>
              </div>
            </td>
            <td class="whitespace-nowrap px-4 py-3">
              <span :class="['badge text-xs', account.status === 'active' ? 'badge-success' : 'badge-warning']">{{ statusLabel(account.status) }}</span>
              <p v-if="account.resumes_at" class="mt-1 text-xs text-gray-500">{{ formatDate(account.resumes_at) }} 恢复</p>
            </td>
            <td class="px-4 py-3">
              <div class="space-y-1.5">
                <UsageProgressBar
                  v-for="window in account.windows" :key="window.label"
                  :label="window.label" :utilization="window.utilization" :utilization-unknown="window.unknown"
                  :resets-at="window.resets_at" color="indigo" label-width="auto"
                />
                <p v-if="account.usage_unavailable" class="text-xs text-amber-600 dark:text-amber-400">
                  {{ account.windows.length ? '部分用量暂不可用' : '暂无用量数据' }}
                </p>
                <span v-else-if="!account.windows.length" class="text-gray-400">—</span>
                <p v-if="account.usage_updated_at" class="text-xs text-gray-400">记录于 {{ formatDate(account.usage_updated_at) }}</p>
              </div>
            </td>
            <td class="whitespace-nowrap px-4 py-3 text-xs text-gray-500 dark:text-gray-400">{{ formatDate(account.last_used_at) }}</td>
            <td v-if="isAdmin" class="px-4 py-3">
              <input
                type="checkbox" :checked="account.visible" :aria-label="`展示 ${account.name || `账号 #${account.id}`}`"
                :disabled="loading || savingId !== null" @change="setVisibility(account, $event)"
              />
            </td>
          </tr>
          <tr v-if="!accounts.length">
            <td :colspan="isAdmin ? 7 : 6" class="px-4 py-6 text-center text-gray-500">
              {{ loading ? '正在读取账号…' : error ? '读取失败，请刷新重试' : '暂无可展示的账号' }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="flex items-center justify-between gap-3 text-xs text-gray-500 dark:text-gray-400">
      <span>{{ total }} 个账号<span v-if="updatedAt"> · 读取于 {{ formatDate(updatedAt) }}</span></span>
      <div class="flex items-center gap-3">
        <button class="btn btn-secondary" :disabled="page <= 1 || loading || savingId !== null" @click="load(page - 1)">上一页</button>
        <span>{{ page }} / {{ Math.max(1, Math.ceil(total / pageSize)) }}</span>
        <button class="btn btn-secondary" :disabled="page * pageSize >= total || loading || savingId !== null" @click="load(page + 1)">下一页</button>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import CapacityBadge from '@/components/account/CapacityBadge.vue'
import UsageProgressBar from '@/components/account/UsageProgressBar.vue'
import { sharepatchAccountsAPI, type SharepatchAccount } from './api'

const authStore = useAuthStore()
const isAdmin = computed(() => authStore.isAdmin)
const accounts = ref<SharepatchAccount[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const savingId = ref<number | null>(null)
const error = ref('')
const notice = ref('')
const updatedAt = ref<string | null>(null)
let requestVersion = 0
onBeforeUnmount(() => { requestVersion++ })

async function load(targetPage = 1) {
  const version = ++requestVersion
  loading.value = true
  error.value = ''
  try {
    const result = await sharepatchAccountsAPI.list(isAdmin.value, targetPage)
    if (version !== requestVersion) return
    if (result.items.length === 0 && targetPage > Math.max(1, Math.ceil(result.total / result.page_size))) {
      await load(Math.max(1, Math.ceil(result.total / result.page_size)))
      return
    }
    accounts.value = result.items
    total.value = result.total
    page.value = result.page
    pageSize.value = result.page_size
    updatedAt.value = new Date().toISOString()
  } catch {
    if (version === requestVersion) error.value = '读取账号概览失败，请刷新重试。'
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

async function setExternal(account: SharepatchAccount, event: Event) {
  if (!isAdmin.value || !account.external || savingId.value !== null) return
  const input = event.target as HTMLInputElement
  const enabled = input.checked
  input.checked = account.external.enabled
  savingId.value = account.id
  error.value = notice.value = ''
  try {
    await sharepatchAccountsAPI.setExternal(account.id, enabled)
    account.external.enabled = enabled
    notice.value = enabled ? '已开启，非 CLI 用量计入 ID 最小的在用管理员。' : '已暂停，重新开启会补算停用期间。'
  } catch {
    error.value = '保存失败，请检查当前周期、分摊池及订阅账号是否重复。'
  } finally {
    savingId.value = null
  }
}

async function setVisibility(account: SharepatchAccount, event: Event) {
  const input = event.target as HTMLInputElement
  const visible = input.checked
  input.checked = account.visible ?? true
  if (!isAdmin.value || savingId.value !== null) return
  savingId.value = account.id
  error.value = ''
  notice.value = ''
  try {
    await sharepatchAccountsAPI.setVisibility(account.id, visible)
    account.visible = visible
    notice.value = visible ? '该账号已向所有成员展示。' : '该账号已从成员概览中隐藏。'
  } catch {
    error.value = '保存展示设置失败，请重试。'
  } finally {
    input.checked = account.visible ?? true
    savingId.value = null
  }
}

watch(isAdmin, () => {
  accounts.value = []
  notice.value = ''
  updatedAt.value = null
  void load(1)
}, { immediate: true })

function formatDate(value: string | null) {
  if (!value) return '—'
  return new Date(value).toLocaleString('zh-CN', { hour12: false })
}

function formatCapacity(value: number | null, currency: boolean) {
  if (value === null) return '—'
  return currency ? `$${value.toFixed(2)}` : String(value)
}

function statusLabel(status: string) {
  const labels: Record<string, string> = {
    active: '正常', inactive: '停用', disabled: '已禁用', error: '异常', expired: '已过期',
    rate_limited: '限流中', overloaded: '过载中', temporarily_unavailable: '临时不可用', unschedulable: '暂停调度',
  }
  return labels[status] ?? '不可用'
}
</script>
