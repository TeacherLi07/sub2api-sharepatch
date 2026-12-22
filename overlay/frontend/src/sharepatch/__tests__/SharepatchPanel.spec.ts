import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SharepatchPanel from '../SharepatchPanel.vue'
import { sharepatchAPI, type SharepatchDashboard } from '../api'

const auth = vi.hoisted(() => ({ isAdmin: false }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('../api', () => ({ sharepatchAPI: { getDashboard: vi.fn(), settle: vi.fn() } }))

function dashboard(): SharepatchDashboard {
  return {
    active: true,
    timezone: 'Asia/Shanghai',
    pools: [{
      pool: { id: 1, name: 'GPT', is_default: true, created_at: '2026-01-01T00:00:00Z' },
      current: {
        cycle: { id: 1, pool_id: 1, starts_at: '2026-01-31T06:15:00Z', amount_cny: '300.00', status: 'current' },
        as_of: '2026-02-01T06:15:00Z',
        estimated_ends_at: '2026-02-28T06:15:00Z',
        total_usd: '1.00000000',
        lines: [{ user_id: 1, email: 'member@example.test', usd_usage: '1.00000000', share_percent: '100.00000000', amount_cny: '300.00', prorated_amount_cny: '10.71' }],
      },
      history: [],
    }],
  }
}

describe('shared billing estimates', () => {
  let wrapper: VueWrapper | undefined

  beforeEach(() => vi.clearAllMocks())
  afterEach(() => {
    auth.isAdmin = false
    vi.restoreAllMocks()
    wrapper?.unmount()
    document.body.innerHTML = ''
  })

  it('shows the estimate and last conversion in browser time', async () => {
    const data = dashboard()
    const line = data.pools[0]!.current!.lines[0]!
    const quoted_at = '2026-02-02T18:30:00Z'
    line.external_status = 'estimated'
    line.external_usd = '0.25'
    line.external_notes = [{ reason: '同步失败', quoted_at }]
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(data)
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    expect(wrapper.text()).toContain('含外部 $0.25（估计）')
    expect(wrapper.get('tbody span[title]').attributes('title')).toContain(new Date(quoted_at).toLocaleString('zh-CN', { hour12: false }))
  })

  it('only confirms the displayed cycle and reuses the settlement key', async () => {
    auth.isAdmin = true
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(dashboard())
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
    const settle = vi.mocked(sharepatchAPI.settle)
      .mockRejectedValueOnce(new Error('EXTERNAL_CONFIRM:1'))
      .mockRejectedValueOnce(new Error('EXTERNAL_CONFIRM:1'))
      .mockResolvedValueOnce({ cycle: dashboard().pools[0]!.current!.cycle!, lines: [] })
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    const button = wrapper.findAll('button').find(item => item.text().includes('结算本池'))!
    await button.trigger('click')
    await flushPromises()
    expect(settle).toHaveBeenCalledTimes(1)
    await button.trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(2)
    expect(settle).toHaveBeenLastCalledWith(1, settle.mock.calls[0]![1], '1')
  })

  it('keeps the external breakdown through pending and zero refreshes', async () => {
    const response = (external_usd: string, external_status: 'pending' | 'ready') => {
      const data = dashboard()
      Object.assign(data.pools[0]!.current!.lines[0]!, { external_usd, external_status })
      return data
    }
    vi.mocked(sharepatchAPI.getDashboard)
      .mockResolvedValueOnce(response('0.25', 'ready'))
      .mockResolvedValueOnce(response('0', 'pending'))
      .mockResolvedValueOnce(response('0', 'ready'))
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    expect(wrapper.text()).toContain('含外部 $0.25')
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('含外部 $0.00（有账号待换算）')
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('含外部 $0.00')
    expect(wrapper.text()).not.toContain('待换算')
  })

  it('shows both amounts and explains their distinct meaning on hover', async () => {
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(dashboard())
    wrapper = mount(SharepatchPanel, { attachTo: document.body })
    await flushPromises()
    const headers = wrapper.get('thead tr').findAll('th')
    expect(headers.map(header => header.text())).toEqual([
      '成员', 'USD 用量', '用量占比', '预估已消费（元）', '预估总均摊（元）',
    ])
    const cells = wrapper.findAll('tbody tr')[0]!.findAll('td')
    expect(cells[3]!.text()).toBe('¥10.71')
    expect(cells[4]!.text()).toBe('¥300.00')
    expect(wrapper.text()).toContain('自然月预计结束')
    expect(wrapper.text()).toContain('数据时间')
    const consumedHint = headers[3]!.getComponent(HelpTooltip)
    const totalHint = headers[4]!.getComponent(HelpTooltip)
    for (const hint of [consumedHint, totalHint]) {
      await hint.trigger('mouseenter')
      const visible = [...document.body.querySelectorAll<HTMLElement>('[role="tooltip"]')].filter(el => el.style.display !== 'none')
      expect(visible).toHaveLength(1)
      expect(visible[0]!.textContent).toContain('个人用量 ÷ 全体用量')
      expect(visible[0]!.textContent).toContain(hint === consumedHint ? '仅供费用参考。' : '周期初期较高')
      await hint.trigger('mouseleave')
    }
    expect(consumedHint.props('content')).toContain('（周期已过时长 ÷ 自然月周期时长）')
    expect(totalHint.props('content')).toContain('个人用量 ÷ 全体用量 × 周期总额')
  })

  it('shows placeholders for both zero-usage estimates and retains historical amounts', async () => {
    const data = dashboard()
    const current = data.pools[0]!.current!
    current.total_usd = '0.00000000'
    const line = current.lines[0]!
    line.usd_usage = '0.00000000'
    line.share_percent = '0.00000000'
    line.amount_cny = null
    line.prorated_amount_cny = null
    data.pools[0]!.history = [{ cycle: { ...current.cycle!, id: 0, ends_at: current.cycle!.starts_at, status: 'settled' }, lines: [{ ...line, amount_cny: '300.00' }] }]
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(data)
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    const cells = wrapper.findAll('tbody tr')[0]!.findAll('td')
    expect(cells[3]!.text()).toBe('—')
    expect(cells[4]!.text()).toBe('—')
    expect(wrapper.get('details tbody').text()).toContain('¥300.00')
    expect(wrapper.get('details thead tr').findAll('th')).toHaveLength(4)
  })

  it('refreshes estimates from the same snapshot and spans all five columns for no members', async () => {
    const data = dashboard()
    const updated = dashboard()
    updated.pools[0]!.current!.as_of = updated.pools[0]!.current!.estimated_ends_at
    updated.pools[0]!.current!.lines[0]!.prorated_amount_cny = '300.00'
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValueOnce(data).mockResolvedValueOnce(updated)
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    const cells = wrapper.findAll('tbody tr')[0]!.findAll('td')
    expect(cells[3]!.text()).toBe(cells[4]!.text())
    const empty = dashboard()
    empty.pools[0]!.current!.lines = []
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValueOnce(empty)
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.get('tbody td').attributes('colspan')).toBe('5')
  })

  it('keeps each pool preview and amount independent', async () => {
    const data = dashboard()
    data.pools.push({
      pool: { id: 2, name: 'Claude', is_default: false, created_at: '2026-02-01T00:00:00Z' },
      current: {
        cycle: { id: 2, pool_id: 2, starts_at: '2026-02-01T00:00:00Z', amount_cny: '200.00', status: 'current' },
        as_of: '2026-02-10T00:00:00Z',
        estimated_ends_at: '2026-03-01T00:00:00Z',
        total_usd: '2.00000000',
        lines: [{ user_id: 1, email: 'member@example.test', usd_usage: '2.00000000', share_percent: '100.00000000', amount_cny: '200.00', prorated_amount_cny: '64.29' }],
      },
      history: [],
    })
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(data)
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    const claude = wrapper.findAll('button').find((button) => button.text().includes('Claude'))
    expect(claude).toBeDefined()
    await claude!.trigger('click')
    expect(wrapper.text()).toContain('Claude ·')
    expect(wrapper.text()).toContain('¥200.00')
    expect(wrapper.findAll('tbody tr')[0]!.text()).toContain('$2.00')
  })
})
