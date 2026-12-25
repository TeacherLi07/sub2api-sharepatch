import { apiClient } from '@/api/client'

export type AllocationMode = 'linear' | 'nonlinear_v1'

export interface SharepatchCycle {
  allocation_mode: AllocationMode
  id: number
  pool_id: number
  starts_at: string
  ends_at?: string
  amount_cny: string
  status: 'current' | 'settled'
}

export interface SharepatchLine {
  user_id: number
  email: string
  status?: string
  created_at?: string
  usd_usage: string
  external_usd?: string
  share_percent: string
  fee_percent: string
  amount_cny: string
}

export interface SharepatchCurrentLine extends Omit<SharepatchLine, 'amount_cny'> {
  external_status?: 'ready' | 'pending' | 'estimated'
  external_unavailable?: boolean
  external_notes?: { reason: string; quoted_at?: string }[]
  amount_cny: string | null
  nonlinear_amount_cny?: string
  prorated_amount_cny: string | null
}

export interface SharepatchPreview {
  cycle?: SharepatchCycle
  total_usd: string
  as_of: string
  estimated_ends_at: string
  lines: SharepatchCurrentLine[]
}

export interface SharepatchPeriod {
  cycle: SharepatchCycle
  lines: SharepatchLine[]
}

export interface SharepatchPool {
  id: number
  name: string
  is_default: boolean
  created_at: string
}

export interface SharepatchPoolLedger {
  pool: SharepatchPool
  current?: SharepatchPreview
  history: SharepatchPeriod[]
}

export interface SharepatchDashboard {
  active: boolean
  timezone: string
  pools: SharepatchPoolLedger[]
}

export interface SharepatchBlocker {
  code: string
  count?: number
  text: string
}

export interface SharepatchBackfillUser {
  user_id: number
  email: string
  status: string
  created_at: string
  balance_now: string
  balance_after_activation: string
  usage_log_count: number
  usd_usage: string
}

export interface SharepatchActivationPreview {
  active: boolean
  starts_at: string
  cutoff_at: string
  total_cny: string
  users: SharepatchBackfillUser[]
  blockers: SharepatchBlocker[]
  requires_usage_log_integrity_confirmation: boolean
}

export const sharepatchAPI = {
  getPools: async () => {
    const response = await apiClient.get<SharepatchPool[]>('/admin/sharepatch/pools')
    return response.data
  },
  getDashboard: async () => {
    const response = await apiClient.get<SharepatchDashboard>('/sharepatch/dashboard')
    return response.data
  },
  previewActivation: async (startsAt: string, totalCNY: string) => {
    const response = await apiClient.post<SharepatchActivationPreview>('/admin/sharepatch/activation-preview', {
      starts_at: startsAt,
      total_cny: totalCNY,
    })
    return {
      ...response.data,
      users: response.data.users ?? [],
      blockers: response.data.blockers ?? [],
    }
  },
  activate: async (startsAt: string, totalCNY: string) => {
    const response = await apiClient.post<SharepatchCycle>('/admin/sharepatch/activate', {
      starts_at: startsAt,
      total_cny: totalCNY,
      confirm_usage_log_integrity: true,
    })
    return response.data
  },
  createPool: async (name: string, totalCNY: string) => {
    const response = await apiClient.post<SharepatchPool>('/admin/sharepatch/pools', { name, total_cny: totalCNY })
    return response.data
  },
  setCurrentAmount: async (poolID: number, totalCNY: string) => {
    const response = await apiClient.put<SharepatchCycle>(`/admin/sharepatch/pools/${poolID}/current-amount`, { total_cny: totalCNY })
    return response.data
  },
  setAllocationMode: async (poolID: number, cycleID: number, mode: AllocationMode) => {
    await apiClient.put(`/admin/sharepatch/pools/${poolID}/allocation-mode`, {
      cycle_id: cycleID,
      allocation_mode: mode,
    })
  },
  settle: async (poolID: number, idempotencyKey: string, cycle: SharepatchCycle, confirmCycle?: string) => {
    const response = await apiClient.post<SharepatchPeriod>(`/admin/sharepatch/pools/${poolID}/settlements`, undefined, {
      headers: { 'Idempotency-Key': idempotencyKey },
      params: { cycle_id: cycle.id, allocation_mode: cycle.allocation_mode, confirm_external_cycle: confirmCycle },
    })
    return response.data
  },
}

export interface SharepatchAccount {
  id: number
  name: string
  pool: {
    id: number
    name: string
  } | null
  capacities: {
    label: string
    current: number | null
    limit: number
    currency: boolean
  }[]
  status: string
  resumes_at: string | null
  windows: {
    label: string
    utilization: number
    unknown: boolean
    resets_at: string | null
  }[]
  usage_unavailable: boolean
  usage_updated_at: string | null
  last_used_at: string | null
  visible?: boolean
  external?: { enabled: boolean; failed: boolean; synced: string; reason?: string }
}

export interface SharepatchAccountsPage {
  items: SharepatchAccount[]
  total: number
  page: number
  page_size: number
}

export const sharepatchAccountsAPI = {
  list: async (admin: boolean, page: number) => {
    const response = await apiClient.get<SharepatchAccountsPage>(
      admin ? '/admin/sharepatch/accounts' : '/sharepatch/accounts',
      { params: { page, page_size: 20 } },
    )
    return response.data
  },
  setExternal: async (id: number, enabled: boolean) => {
    await apiClient.put(`/admin/sharepatch/accounts/${id}/external`, { enabled })
  },
  setVisibility: async (id: number, visible: boolean) => {
    await apiClient.put(`/admin/sharepatch/accounts/${id}/visibility`, { visible })
  },
}
