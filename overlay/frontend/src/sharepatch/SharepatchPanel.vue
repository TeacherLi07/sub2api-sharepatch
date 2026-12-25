<template>
  <section class="space-y-5 rounded-xl border border-gray-200 bg-white p-5 shadow-sm dark:border-gray-700 dark:bg-gray-800">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">共同账单</h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">每个池独立记录账号的 USD 用量，按本池设定的计费模式分摊 CNY 总额。</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button v-if="isAdmin && dashboard?.active" class="btn btn-secondary" :disabled="busy" @click="showCreatePool = !showCreatePool">新建池</button>
        <button class="btn btn-secondary" :disabled="loading || busy" @click="loadDashboard">刷新</button>
      </div>
    </div>

    <div v-if="error" class="rounded-lg bg-red-50 px-4 py-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">{{ error }}</div>
    <div v-if="notice" class="rounded-lg bg-green-50 px-4 py-3 text-sm text-green-700 dark:bg-green-900/20 dark:text-green-300">{{ notice }}</div>
    <div v-if="loading" class="py-5 text-center text-sm text-gray-500">正在读取账单…</div>

    <template v-else-if="dashboard">
      <div v-if="!dashboard.active" class="rounded-lg border border-amber-300 bg-amber-50 p-4 dark:bg-amber-900/10">
        <p class="font-medium text-amber-900 dark:text-amber-200">共享计费尚未激活</p>
        <p class="mt-1 text-sm text-amber-800 dark:text-amber-300">网关请求目前暂停。管理员完成首次回填和检查后会开放计费。</p>
      </div>

      <template v-else>
        <form v-if="isAdmin && showCreatePool" class="grid gap-3 rounded-lg border border-blue-200 bg-blue-50/50 p-4 dark:border-blue-900 dark:bg-blue-900/10 sm:grid-cols-[1fr_12rem_auto]" @submit.prevent="createPool">
          <label class="text-sm"><span class="mb-1 block text-gray-600 dark:text-gray-300">池名称</span><input v-model="newPoolName" class="input w-full" maxlength="64" placeholder="例如：Claude 共享账号" /></label>
          <label class="text-sm"><span class="mb-1 block text-gray-600 dark:text-gray-300">首期 CNY 总额</span><input v-model="newPoolAmount" class="input w-full" inputmode="decimal" placeholder="0.00" /></label>
          <button class="btn btn-primary self-end" :disabled="busy || !newPoolName.trim() || !validCNY(newPoolAmount)" type="submit">创建并开始周期</button>
          <p class="text-xs text-gray-500 dark:text-gray-400 sm:col-span-3">新池从创建时开始第一个周期。全部用户自动参加；尚未归入该池的账号不会产生本池用量。</p>
        </form>

        <div v-if="dashboard.pools.length" class="flex flex-wrap gap-2">
          <button v-for="entry in dashboard.pools" :key="entry.pool.id" type="button" :class="['rounded-lg border px-3 py-2 text-left text-sm transition-colors', entry.pool.id === selectedPoolID ? 'border-primary-400 bg-primary-50 text-primary-700 dark:border-primary-600 dark:bg-primary-900/20 dark:text-primary-300' : 'border-gray-200 text-gray-700 hover:bg-gray-50 dark:border-gray-700 dark:text-gray-200 dark:hover:bg-gray-700/50']" :disabled="busy" @click="selectPool(entry.pool.id)">
            <span class="font-medium">{{ entry.pool.name }}</span>
            <span v-if="entry.current?.cycle" class="ml-2 font-mono text-xs">¥{{ entry.current.cycle.amount_cny }}</span>
          </button>
        </div>
        <p v-else class="rounded-lg border border-dashed border-gray-300 p-5 text-center text-sm text-gray-500 dark:border-gray-700">当前没有分摊池。</p>

        <template v-if="selectedPool?.current?.cycle">
          <div class="grid gap-3 sm:grid-cols-3">
            <div class="rounded-lg bg-gray-50 p-4 dark:bg-gray-700/50">
              <p class="text-xs text-gray-500 dark:text-gray-400">当前周期 · {{ nonlinear ? '非线性' : '线性' }}分摊</p>
              <p class="mt-1 font-medium text-gray-900 dark:text-white">{{ selectedPool.pool.name }} · {{ formatDate(selectedPool.current.cycle.starts_at) }} 起</p>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">自然月预计结束：{{ formatDate(selectedPool.current.estimated_ends_at) }}</p>
            </div>
            <div class="rounded-lg bg-gray-50 p-4 dark:bg-gray-700/50">
              <p class="text-xs text-gray-500 dark:text-gray-400">本池 USD 用量</p>
              <p class="mt-1 font-mono text-gray-900 dark:text-white">${{ formatTwoDecimals(selectedPool.current.total_usd) }}</p>
            </div>
            <div class="rounded-lg bg-gray-50 p-4 dark:bg-gray-700/50">
              <p class="text-xs text-gray-500 dark:text-gray-400">本周期 CNY 总额</p>
              <p class="mt-1 font-mono text-gray-900 dark:text-white">¥{{ selectedPool.current.cycle.amount_cny }}</p>
            </div>
          </div>

          <div v-if="isAdmin" class="rounded-lg border border-blue-200 bg-blue-50/50 p-4 dark:border-blue-900 dark:bg-blue-900/10">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <h3 class="font-medium text-gray-900 dark:text-white">管理员结算 · {{ selectedPool.pool.name }}</h3>
              <div class="flex items-center gap-2 text-sm text-gray-600 dark:text-gray-300">
                <span :class="{ 'font-semibold text-primary-700 dark:text-primary-300': !nonlinear }">线性</span>
                <button type="button" role="switch" aria-label="非线性分摊" :aria-checked="nonlinear" :disabled="busy"
                  class="inline-flex h-5 w-9 items-center rounded-full p-0.5 transition-colors focus-visible:ring-2 focus-visible:ring-primary-500 disabled:opacity-50"
                  :class="nonlinear ? 'bg-primary-600' : 'bg-gray-400 dark:bg-gray-500'" @click="toggleAllocationMode">
                  <span class="h-4 w-4 rounded-full bg-white shadow transition-transform" :class="{ 'translate-x-4': nonlinear }" />
                </button>
                <span :class="{ 'font-semibold text-primary-700 dark:text-primary-300': nonlinear }">非线性</span>
              </div>
            </div>
            <div class="mt-3 flex flex-wrap items-end gap-3">
              <label class="min-w-44 flex-1 text-sm"><span class="mb-1 block text-gray-600 dark:text-gray-300">本周期 CNY 总额</span><input v-model="amountCNY" class="input w-full" inputmode="decimal" placeholder="0.00" /></label>
              <button class="btn btn-secondary" :disabled="busy || !validCNY(amountCNY)" @click="saveAmount">保存总额</button>
              <button class="btn btn-primary" :disabled="busy || zeroUsageBlocked" @click="settle">结算本池并开启下一周期</button>
            </div>
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">本期按{{ nonlinear ? '非线性' : '线性' }}模式结算。切换后立即对本池所有成员生效，下一周期继承本池总额和模式。</p>
            <p v-if="zeroUsageBlocked" class="mt-2 text-xs text-amber-700 dark:text-amber-300">本池用量为零，无法按非线性模式分摊非零总额，请核对用量或调整总额。</p>
          </div>

          <div class="overflow-x-auto rounded-lg border border-gray-200 dark:border-gray-700">
            <table class="min-w-full divide-y divide-gray-200 text-sm dark:divide-gray-700">
              <thead class="bg-gray-50 text-left text-xs uppercase text-gray-500 dark:bg-gray-700/60 dark:text-gray-300">
                <tr>
                  <th class="px-4 py-3">成员</th>
                  <th class="px-4 py-3 text-right">USD 用量</th>
                  <th class="px-4 py-3 text-right">用量占比</th>
                  <th class="whitespace-nowrap px-4 py-3 text-right">预估已消费（元）<HelpTooltip width-class="w-80" :content="consumedHint" /></th>
                  <th class="whitespace-nowrap px-4 py-3 text-right">预估总均摊（元）<HelpTooltip :content="totalHint" /></th>
                  <th v-if="!nonlinear" class="whitespace-nowrap bg-gray-100/50 px-4 py-3 text-right font-medium text-gray-500 dark:bg-gray-800/40 dark:text-gray-400">
                    非线性试算（元）<HelpTooltip :content="nonlinearHint + ' 此列仅供实验公示，本期仍按线性模式结算。'" />
                  </th>
                </tr>
              </thead>
              <tbody class="divide-y divide-gray-100 dark:divide-gray-700">
                <tr v-for="line in selectedPool.current.lines" :key="line.user_id">
                  <td class="px-4 py-3 text-gray-900 dark:text-white">{{ line.email }}</td>
                  <td class="px-4 py-3 text-right font-mono text-gray-700 dark:text-gray-200">
                    ${{ formatTwoDecimals(line.usd_usage) }}
                    <span v-if="line.external_usd && (line.external_status || /[1-9]/.test(line.external_usd))" :title="externalHint(line.external_notes)" class="block text-xs text-gray-500">
                      含外部 {{ line.external_unavailable ? '—' : '$' + formatTwoDecimals(line.external_usd) }}<template v-if="line.external_status === 'pending'">（有账号待换算）</template><template v-else-if="line.external_status === 'estimated'">（估计）</template>
                    </span>
                  </td>
                  <td class="px-4 py-3 text-right text-gray-700 dark:text-gray-200">{{ formatTwoDecimals(line.share_percent) }}%</td>
                  <td class="px-4 py-3 text-right font-mono text-gray-900 dark:text-white">{{ line.prorated_amount_cny === null ? '—' : `¥${line.prorated_amount_cny}` }}</td>
                  <td class="px-4 py-3 text-right font-mono text-gray-900 dark:text-white">{{ line.amount_cny === null ? '—' : `¥${line.amount_cny}` }}
                    <span v-if="nonlinear && line.amount_cny !== null" class="block text-xs text-gray-500 dark:text-gray-400">费用占比 {{ formatTwoDecimals(line.fee_percent) }}%</span>
                  </td>
                  <td v-if="!nonlinear" class="bg-gray-50/60 px-4 py-3 text-right font-mono text-gray-500 dark:bg-gray-700/20 dark:text-gray-400">
                    {{ line.nonlinear_amount_cny ? `¥${line.nonlinear_amount_cny}` : '—' }}
                  </td>
                </tr>
                <tr v-if="selectedPool.current.lines.length === 0"><td :colspan="nonlinear ? 5 : 6" class="px-4 py-5 text-center text-gray-500">当前没有参与成员</td></tr>
              </tbody>
            </table>
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">数据时间：{{ formatDate(selectedPool.current.as_of) }}（{{ dashboard.timezone }}）。刷新后更新用量与时间折算；实际结算时间由管理员决定。</p>

          <div v-if="selectedPool.history.length" class="space-y-3">
            <h3 class="font-medium text-gray-900 dark:text-white">{{ selectedPool.pool.name }} 历史结算账单</h3>
            <details v-for="period in selectedPool.history" :key="period.cycle.id" class="rounded-lg border border-gray-200 dark:border-gray-700">
              <summary class="cursor-pointer px-4 py-3 text-sm text-gray-800 dark:text-gray-100">
                {{ formatDate(period.cycle.starts_at) }} – {{ period.cycle.ends_at ? formatDate(period.cycle.ends_at) : '' }}
                <span class="ml-2">{{ period.cycle.allocation_mode === 'nonlinear_v1' ? '非线性' : '线性' }}分摊</span>
                <span class="ml-2 font-mono">总额 ¥{{ period.cycle.amount_cny }}</span>
              </summary>
              <div class="overflow-x-auto border-t border-gray-200 dark:border-gray-700">
                <table class="min-w-full divide-y divide-gray-100 text-sm dark:divide-gray-700">
                  <thead class="bg-gray-50 text-left text-xs text-gray-500 dark:bg-gray-700/60 dark:text-gray-300"><tr><th class="px-4 py-2">成员快照</th><th class="px-4 py-2 text-right">USD 用量</th><th class="px-4 py-2 text-right">用量占比</th><th class="px-4 py-2 text-right">最终 CNY</th></tr></thead>
                  <tbody class="divide-y divide-gray-100 dark:divide-gray-700">
                    <tr v-for="line in period.lines" :key="line.user_id">
                      <td class="px-4 py-2 text-gray-800 dark:text-gray-100">{{ line.email }}</td>
                      <td class="px-4 py-2 text-right font-mono">
                        ${{ formatTwoDecimals(line.usd_usage) }}
                        <span v-if="line.external_usd && /[1-9]/.test(line.external_usd)" class="block text-xs text-gray-500">含外部 ${{ formatTwoDecimals(line.external_usd) }}</span>
                      </td>
                      <td class="px-4 py-2 text-right">{{ formatTwoDecimals(line.share_percent) }}%</td>
                      <td class="px-4 py-2 text-right font-mono">
                        ¥{{ line.amount_cny }}
                        <span v-if="period.cycle.allocation_mode === 'nonlinear_v1'" class="block text-xs text-gray-500 dark:text-gray-400">费用占比 {{ formatTwoDecimals(line.fee_percent) }}%</span>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </details>
          </div>
        </template>

      </template>

      <div v-if="isAdmin && !dashboard.active" class="rounded-lg border border-gray-200 p-4 dark:border-gray-700">
        <h3 class="font-medium text-gray-900 dark:text-white">首次启用与余额回填</h3>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">起始时间按浏览器本地时区选择，提交时转换为带 UTC 时区的时间。</p>
        <div class="mt-3 grid gap-3 sm:grid-cols-2"><label class="text-sm"><span class="mb-1 block text-gray-600 dark:text-gray-300">本周期开始时间</span><input v-model="startsAt" type="datetime-local" class="input w-full" /></label><label class="text-sm"><span class="mb-1 block text-gray-600 dark:text-gray-300">本周期 CNY 总额</span><input v-model="initialAmountCNY" class="input w-full" inputmode="decimal" placeholder="0.00" /></label></div>
        <div class="mt-3 flex flex-wrap gap-2"><button class="btn btn-secondary" :disabled="busy || !startsAt || !validCNY(initialAmountCNY)" @click="previewActivation">生成迁移预览</button></div>
        <div v-if="activationPreview" class="mt-4 space-y-3">
          <div class="text-sm text-gray-700 dark:text-gray-200">预览区间：{{ formatDate(activationPreview.starts_at) }} – {{ formatDate(activationPreview.cutoff_at) }}；拟纳入 {{ activationPreview.users.length }} 位成员。</div>
          <ul v-if="activationPreview.blockers.length" class="space-y-1 rounded-lg bg-red-50 p-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300"><li v-for="blocker in activationPreview.blockers" :key="blocker.code">{{ blocker.text }}<span v-if="blocker.count">（{{ blocker.count }}）</span></li></ul>
          <div class="max-h-64 overflow-auto rounded-lg border border-gray-200 dark:border-gray-700"><table class="min-w-full text-sm"><thead class="sticky top-0 bg-gray-50 text-left text-xs text-gray-500 dark:bg-gray-700 dark:text-gray-300"><tr><th class="px-3 py-2">成员</th><th class="px-3 py-2 text-right">日志数</th><th class="px-3 py-2 text-right">回填 USD</th><th class="px-3 py-2 text-right">新余额</th></tr></thead><tbody class="divide-y divide-gray-100 dark:divide-gray-700"><tr v-for="user in activationPreview.users" :key="user.user_id"><td class="px-3 py-2">{{ user.email }}</td><td class="px-3 py-2 text-right">{{ user.usage_log_count }}</td><td class="px-3 py-2 text-right font-mono">${{ formatTwoDecimals(user.usd_usage) }}</td><td class="px-3 py-2 text-right font-mono">${{ user.balance_after_activation }}</td></tr></tbody></table></div>
          <label class="flex items-start gap-2 text-sm text-gray-700 dark:text-gray-200"><input v-model="confirmIntegrity" type="checkbox" class="mt-1" /><span>我已备份数据库、停止旧实例并等待在途请求和异步日志完成，已暂停日志清理，并从备份或可核验来源确认所选区间的余额计费日志完整。</span></label>
          <button class="btn btn-primary" :disabled="busy || !confirmIntegrity || activationPreview.blockers.length > 0 || activationPreview.active" @click="activate">确认回填并激活</button>
        </div>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { sharepatchAPI, type SharepatchActivationPreview, type SharepatchDashboard, type SharepatchCurrentLine } from './api'
import { sharepatchLog } from './logging'

const authStore = useAuthStore()
const isAdmin = computed(() => authStore.isAdmin)
const dashboard = ref<SharepatchDashboard | null>(null)
const activationPreview = ref<SharepatchActivationPreview | null>(null)
const selectedPoolID = ref<number | null>(null)
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const showCreatePool = ref(false)
const newPoolName = ref('')
const newPoolAmount = ref('0.00')
const startsAt = ref('')
const initialAmountCNY = ref('0.00')
const amountCNY = ref('0.00')
const confirmIntegrity = ref(false)

const selectedPool = computed(() => dashboard.value?.pools.find((entry) => entry.pool.id === selectedPoolID.value) ?? null)

const nonlinear = computed(() => selectedPool.value?.current?.cycle?.allocation_mode === 'nonlinear_v1')
const zeroUsageBlocked = computed(() => {
  const current = selectedPool.value?.current
  return nonlinear.value && !/[1-9]/.test(current?.total_usd ?? '') && /[1-9]/.test(current?.cycle?.amount_cny ?? '')
})
const nonlinearHint = '以有用量成员的平均用量为基准，低于 1.4 倍的成员按曲线加价，用于抵扣高于 1.4 倍的部分。超出部分最多减免 50%，零用量不收费。'
const consumedHint = computed(() => nonlinear.value
  ? '非线性预估总均摊 ×（周期已过时长 ÷ 自然月周期时长），时间比例最高 100%，仅供费用参考。'
  : '（个人用量 ÷ 全体用量）×（周期已过时长 ÷ 自然月周期时长）× 周期总额。假设总额随时间均匀发生，按当前用量占比分摊截至数据时间的折算总额，仅供费用参考。')
const totalHint = computed(() => nonlinear.value
  ? nonlinearHint
  : '个人用量 ÷ 全体用量 × 周期总额。表示按当前用量占比分摊整月总额的预计负担，周期初期较高。')

function validCNY(value: string): boolean {
  return /^\d+(?:\.\d{1,2})?$/.test(value.trim())
}

function formatTwoDecimals(value: string | number | null | undefined): string {
  const amount = Number(value)
  return Number.isFinite(amount) ? amount.toFixed(2) : '0.00'
}

function externalHint(notes: SharepatchCurrentLine['external_notes']) {
  return notes?.map(({ reason, quoted_at }) => quoted_at
    ? `${reason}（上次换算 ${new Date(quoted_at).toLocaleString('zh-CN', { hour12: false })}）`
    : reason).join('\n')
}

function formatDate(value: string): string {
  const timezone = dashboard.value?.timezone || 'Asia/Shanghai'
  return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: timezone }).format(new Date(value))
}

function apiError(err: unknown): string {
  if (err && typeof err === 'object' && 'message' in err && typeof err.message === 'string') return err.message
  return '请求失败，请稍后重试。'
}

function pendingKey(poolID: number): string {
  return `sharepatch.pending-settlement-key.${poolID}`
}

function loadPendingSettlementKey(poolID: number): string | null {
  try { return sessionStorage.getItem(pendingKey(poolID)) } catch { return null }
}

function savePendingSettlementKey(poolID: number, key: string | null) {
  try {
    if (key) sessionStorage.setItem(pendingKey(poolID), key)
    else sessionStorage.removeItem(pendingKey(poolID))
  } catch { /* retry remains available in memory */ }
}

function selectPool(poolID: number) {
  selectedPoolID.value = poolID
  const entry = dashboard.value?.pools.find((item) => item.pool.id === poolID)
  amountCNY.value = entry?.current?.cycle?.amount_cny ?? '0.00'
}

async function loadDashboard() {
  loading.value = true
  error.value = ''
  try {
    dashboard.value = await sharepatchAPI.getDashboard()
    if (!dashboard.value.pools.some((entry) => entry.pool.id === selectedPoolID.value)) {
      selectedPoolID.value = dashboard.value.pools[0]?.pool.id ?? null
    }
    if (selectedPoolID.value !== null) selectPool(selectedPoolID.value)
  } catch (err) {
    error.value = apiError(err)
    sharepatchLog.error('dashboard load failed', err)
  } finally { loading.value = false }
}

async function createPool() {
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const pool = await sharepatchAPI.createPool(newPoolName.value.trim(), newPoolAmount.value.trim())
    selectedPoolID.value = pool.id
    newPoolName.value = ''
    newPoolAmount.value = '0.00'
    showCreatePool.value = false
    notice.value = `已创建分摊池“${pool.name}”。`
    await loadDashboard()
  } catch (err) { error.value = apiError(err) } finally { busy.value = false }
}

async function previewActivation() {
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const localDate = new Date(startsAt.value)
    if (Number.isNaN(localDate.getTime())) throw new Error('请选择有效的周期开始时间。')
    activationPreview.value = await sharepatchAPI.previewActivation(localDate.toISOString(), initialAmountCNY.value.trim())
    confirmIntegrity.value = false
  } catch (err) { error.value = apiError(err) } finally { busy.value = false }
}

async function activate() {
  if (!confirmIntegrity.value) return
  busy.value = true
  error.value = ''
  try {
    await sharepatchAPI.activate(new Date(startsAt.value).toISOString(), initialAmountCNY.value.trim())
    notice.value = '共享计费已激活。'
    activationPreview.value = null
    await loadDashboard()
  } catch (err) { error.value = apiError(err) } finally { busy.value = false }
}

async function saveAmount() {
  if (selectedPoolID.value === null) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await sharepatchAPI.setCurrentAmount(selectedPoolID.value, amountCNY.value.trim())
    notice.value = '本周期总额已更新。'
    await loadDashboard()
  } catch (err) { error.value = apiError(err) } finally { busy.value = false }
}

async function toggleAllocationMode() {
  const cycle = selectedPool.value?.current?.cycle
  if (!cycle || busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    await sharepatchAPI.setAllocationMode(cycle.pool_id, cycle.id, nonlinear.value ? 'linear' : 'nonlinear_v1')
    // Refresh the server estimates without clearing the unsaved amount input.
    dashboard.value = await sharepatchAPI.getDashboard()
    if (selectedPool.value?.current?.cycle?.id !== cycle.id) selectPool(cycle.pool_id)
  } catch (err) { error.value = apiError(err) } finally { busy.value = false }
}

async function settle() {
  const displayed = selectedPool.value?.current?.cycle
  if (!displayed || busy.value || zeroUsageBlocked.value) return
  const poolID = displayed.pool_id
  busy.value = true
  error.value = ''
  notice.value = ''
  const key = loadPendingSettlementKey(poolID) ?? (globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`)
  savePendingSettlementKey(poolID, key)
  try {
    const ledger = await sharepatchAPI.settle(poolID, key, displayed).catch(async (err: unknown) => {
      const cycle = /^EXTERNAL_CONFIRM:(\d+)$/.exec(apiError(err))?.[1]
      if (!cycle) throw err
      if (cycle !== String(displayed.id)) {
        throw new Error('账单周期已变化，请刷新后重试。')
      }
      if (!window.confirm(`本池第 ${cycle} 期仍有账号无法完成外部用量换算。继续结算将采用本期上次成功的估计值，没有估计值的部分暂不计入。数据补齐后将在后续周期补差或抵扣。是否继续？`)) {
        return null
      }
      return sharepatchAPI.settle(poolID, key, displayed, cycle)
    })
    if (!ledger) return
    savePendingSettlementKey(poolID, null)
    notice.value = `${selectedPool.value?.pool.name ?? '本池'}周期 #${ledger.cycle.id} 的账单已按${ledger.cycle.allocation_mode === 'nonlinear_v1' ? '非线性' : '线性'}模式固化。`
    await loadDashboard()
  } catch (err) {
    error.value = `${apiError(err)} 再次尝试会复用同一结算请求，避免重复结算。`
  } finally { busy.value = false }
}

watch(() => selectedPool.value?.current?.cycle?.amount_cny, (value) => { if (value) amountCNY.value = value })
onMounted(() => { void loadDashboard() })
</script>
