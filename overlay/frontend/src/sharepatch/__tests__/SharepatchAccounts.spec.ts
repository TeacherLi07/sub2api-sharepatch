import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import SharepatchAccounts from '../SharepatchAccounts.vue'
import { sharepatchAccountsAPI, type SharepatchAccountsPage } from '../api'

const auth = vi.hoisted(() => ({ isAdmin: false }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('../api', () => ({ sharepatchAccountsAPI: { list: vi.fn(), setVisibility: vi.fn(), setExternal: vi.fn() } }))

function overview(): SharepatchAccountsPage {
  return {
    items: [{ id: 1, name: '共享账号', pool: { id: 2, name: 'Claude' }, capacities: [{ label: '并发', current: null, limit: 4, currency: false }], status: 'active', resumes_at: null,
      windows: [], usage_unavailable: true, usage_updated_at: null, last_used_at: null, visible: true }],
    total: 1, page: 1, page_size: 20,
  }
}

describe('shared billing account overview', () => {
  let wrapper: VueWrapper | undefined
  beforeEach(() => {
    vi.clearAllMocks()
    auth.isAdmin = false
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValue(overview())
  })
  afterEach(() => wrapper?.unmount())
  const render = () => mount(SharepatchAccounts, { global: { stubs: { UsageProgressBar: true } } })

  it('shows a read-only overview and unknown capacity without administrator controls', async () => {
    wrapper = render()
    await flushPromises()
    expect(sharepatchAccountsAPI.list).toHaveBeenCalledWith(false, 1)
    expect(wrapper.findAll('th').map(item => item.text())).toEqual(['账号', '分摊池', '容量', '状态', '用量窗口', '最近使用'])
    expect(wrapper.text()).toContain('共享账号')
    expect(wrapper.text()).toContain('Claude')
    expect(wrapper.text()).toContain('暂无用量数据')
    expect(wrapper.find('input').exists()).toBe(false)
    expect(wrapper.get('tbody tr').text()).toContain('—')
  })

  it('marks unassigned accounts without exposing an editable pool control', async () => {
    const data = overview()
    data.items[0]!.pool = null
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValue(data)
    wrapper = render()
    await flushPromises()
    expect(wrapper.get('tbody tr').text()).toContain('不参与分摊')
    expect(wrapper.find('select').exists()).toBe(false)
  })

  it('shows the last successful sync in browser local time after a failure', async () => {
    auth.isAdmin = true
    const page = overview()
    const synced = '2026-01-01T19:30:00Z'
    page.items[0]!.external = { enabled: true, failed: true, synced }
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValue(page)
    wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('同步失败 · 上次成功 ' + new Date(synced).toLocaleString('zh-CN', { hour12: false }))
    expect(wrapper.text()).not.toContain(' UTC')
  })

  it('explains an incomplete breakdown without claiming a successful sync', async () => {
    auth.isAdmin = true
    const page = overview()
    const reason = '上游分客户端用量数据不完整或异常'
    page.items[0]!.external = { enabled: true, failed: true, synced: '', reason }
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValue(page)
    wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain(reason + ' · 等待首次同步')
  })

  it('opts in one subscription independently of visibility', async () => {
    auth.isAdmin = true
    const page = overview()
    page.items[0]!.external = { enabled: false, failed: false, synced: '' }
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValue(page)
    wrapper = render()
    await flushPromises()
    const input = wrapper.get('label input')
    expect((input.element as HTMLInputElement).checked).toBe(false)
    await input.setValue(true)
    await flushPromises()
    expect(sharepatchAccountsAPI.setExternal).toHaveBeenCalledWith(1, true)
    expect(sharepatchAccountsAPI.setVisibility).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('等待首次同步')
  })

  it('lets administrators hide and re-show an account while keeping it manageable', async () => {
    auth.isAdmin = true
    vi.mocked(sharepatchAccountsAPI.setVisibility).mockResolvedValue(undefined)
    wrapper = render()
    await flushPromises()
    expect(sharepatchAccountsAPI.list).toHaveBeenCalledWith(true, 1)
    expect(wrapper.text()).toContain('Claude')
    await wrapper.get('input').setValue(false)
    await flushPromises()
    expect(sharepatchAccountsAPI.setVisibility).toHaveBeenCalledWith(1, false)
    expect(wrapper.text()).toContain('已从成员概览中隐藏')
    expect(wrapper.find('tbody tr').exists()).toBe(true)
    expect((wrapper.get('input').element as HTMLInputElement).checked).toBe(false)
    await wrapper.get('input').setValue(true)
    await flushPromises()
    expect(sharepatchAccountsAPI.setVisibility).toHaveBeenLastCalledWith(1, true)
  })

  it('restores the displayed visibility if saving fails', async () => {
    auth.isAdmin = true
    vi.mocked(sharepatchAccountsAPI.setVisibility).mockRejectedValue(new Error('offline'))
    wrapper = render()
    await flushPromises()
    await wrapper.get('input').setValue(false)
    await flushPromises()
    expect((wrapper.get('input').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.get('[role="alert"]').text()).toContain('保存展示设置失败')
  })

  it('keeps a previous snapshot visible when a refresh fails', async () => {
    wrapper = render()
    await flushPromises()
    vi.mocked(sharepatchAccountsAPI.list).mockRejectedValue(new Error('offline'))
    await wrapper.findAll('button')[0]!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('共享账号')
    expect(wrapper.get('[role="alert"]').text()).toContain('读取账号概览失败')
  })

  it('returns to page one if the last page is removed', async () => {
    const first = overview()
    first.total = 21
    vi.mocked(sharepatchAccountsAPI.list).mockResolvedValueOnce(first)
      .mockResolvedValueOnce({ items: [], total: 0, page: 2, page_size: 20 })
      .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20 })
    wrapper = render()
    await flushPromises()
    await wrapper.findAll('button').at(-1)!.trigger('click')
    await flushPromises()
    expect(sharepatchAccountsAPI.list).toHaveBeenLastCalledWith(false, 1)
    expect(wrapper.text()).toContain('1 / 1')
  })
})
