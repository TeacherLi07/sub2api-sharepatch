import { apiClient } from '@/api/client'

export interface SharepatchCycle {
  id: number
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
  share_percent: string
  amount_cny: string
}

export interface SharepatchCurrentLine extends Omit<SharepatchLine, 'amount_cny'> {
  amount_cny: string | null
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

export interface SharepatchDashboard {
  active: boolean
  timezone: string
  current?: SharepatchPreview
  history: SharepatchPeriod[]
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
  setCurrentAmount: async (totalCNY: string) => {
    const response = await apiClient.put<SharepatchCycle>('/admin/sharepatch/current-amount', { total_cny: totalCNY })
    return response.data
  },
  settle: async (idempotencyKey: string) => {
    const response = await apiClient.post<SharepatchPeriod>('/admin/sharepatch/settlements', undefined, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
    return response.data
  },
}

export interface SharepatchAccount {
  id: number
  name: string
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
  setVisibility: async (id: number, visible: boolean) => {
    await apiClient.put(`/admin/sharepatch/accounts/${id}/visibility`, { visible })
  },
}
