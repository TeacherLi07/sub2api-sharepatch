import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SharepatchPanel from '../SharepatchPanel.vue'
import { sharepatchAPI, type SharepatchDashboard } from '../api'

const auth = vi.hoisted(() => ({ isAdmin: false }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('../api', () => ({ sharepatchAPI: { getDashboard: vi.fn(), setAllocationMode: vi.fn(), settle: vi.fn() } }))

function dashboard(): SharepatchDashboard {
  return {
    active: true,
    timezone: 'Asia/Shanghai',
    pools: [{
      pool: { id: 1, name: 'GPT', is_default: true, created_at: '2026-01-01T00:00:00Z' },
      current: {
        cycle: { allocation_mode: 'linear', id: 1, pool_id: 1, starts_at: '2026-01-31T06:15:00Z', amount_cny: '300.00', status: 'current' },
        as_of: '2026-02-01T06:15:00Z',
        estimated_ends_at: '2026-02-28T06:15:00Z',
        total_usd: '1.00000000',
        lines: [{ user_id: 1, email: 'member@example.test', usd_usage: '1.00000000', share_percent: '100.00000000', fee_percent: '100.00000000', nonlinear_amount_cny: '300.00', amount_cny: '300.00', prorated_amount_cny: '10.71' }],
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
    expect(settle).toHaveBeenLastCalledWith(1, settle.mock.calls[0]![1], expect.objectContaining({ id: 1, allocation_mode: 'linear' }), '1')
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
      '成员', 'USD 用量', '用量占比', '预估已消费（元）', '预估总均摊（元）', '非线性试算（元）',
    ])
    const cells = wrapper.findAll('tbody tr')[0]!.findAll('td')
    expect(cells[3]!.text()).toBe('¥10.71')
    expect(cells[4]!.text()).toBe('¥300.00')
    expect(cells[5]!.text()).toBe('¥300.00')
    expect(cells[5]!.classes()).toContain('text-gray-500')
    expect(wrapper.find('[role="switch"]').exists()).toBe(false)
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
    delete line.nonlinear_amount_cny
    line.amount_cny = null
    line.prorated_amount_cny = null
    data.pools[0]!.history = [{ cycle: { ...current.cycle!, id: 0, ends_at: current.cycle!.starts_at, status: 'settled' }, lines: [{ ...line, amount_cny: '300.00' }] }]
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(data)
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    const cells = wrapper.findAll('tbody tr')[0]!.findAll('td')
    expect(cells[3]!.text()).toBe('—')
    expect(cells[4]!.text()).toBe('—')
    expect(cells[5]!.text()).toBe('—')
    expect(wrapper.get('details tbody').text()).toContain('¥300.00')
    expect(wrapper.get('details thead tr').findAll('th')).toHaveLength(4)
  })

  it('refreshes estimates from the same snapshot and spans all six columns for no members', async () => {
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
    expect(wrapper.get('tbody td').attributes('colspan')).toBe('6')
  })

  it('switches the selected cycle and uses its saved allocation mode at settlement', async () => {
    auth.isAdmin = true
    const before = dashboard()
    const after = dashboard()
    const current = after.pools[0]!.current!
    current.cycle!.allocation_mode = 'nonlinear_v1'
    Object.assign(before.pools[0]!.current!.lines[0]!, { share_percent: '75', amount_cny: '225.00', nonlinear_amount_cny: '217.50' })
    Object.assign(current.lines[0]!, { share_percent: '75', fee_percent: '72.5', amount_cny: '217.50', prorated_amount_cny: '7.77' })
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValueOnce(before).mockResolvedValue(after)
    vi.mocked(sharepatchAPI.settle).mockResolvedValueOnce({ cycle: current.cycle!, lines: [] })
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    const toggle = '[role="switch"]'
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
    expect(wrapper.get('tbody td:nth-child(5)').text()).toBe('¥225.00')
    expect(wrapper.get('tbody td:nth-child(6)').text()).toBe('¥217.50')
    await wrapper.get(toggle).trigger('click')
    await flushPromises()
    expect(sharepatchAPI.setAllocationMode).toHaveBeenCalledWith(1, 1, 'nonlinear_v1')
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('true')
    expect(wrapper.text()).not.toContain('非线性试算')
    expect(wrapper.get('tbody td:nth-child(3)').text()).toBe('75.00%')
    expect(wrapper.get('tbody td:nth-child(4)').text()).toBe('¥7.77')
    expect(wrapper.get('tbody td:nth-child(5)').text()).toContain('¥217.50')
    expect(wrapper.get('tbody td:nth-child(5)').text()).toContain('费用占比 72.50%')
    expect(wrapper.get('th:nth-child(4)').getComponent(HelpTooltip).props('content')).toContain('非线性预估总均摊 ×')
    await wrapper.findAll('button').find(b => b.text().includes('结算本池'))!.trigger('click')
    await flushPromises()
    expect(sharepatchAPI.settle).toHaveBeenCalledWith(1, expect.any(String), current.cycle)
    await wrapper.get(toggle).trigger('click')
    await flushPromises()
    expect(sharepatchAPI.setAllocationMode).toHaveBeenLastCalledWith(1, 1, 'linear')
  })

  it('blocks a positive nonlinear bill with no usage and keeps the mode on save failure', async () => {
    auth.isAdmin = true
    const data = dashboard()
    const current = data.pools[0]!.current!
    current.cycle!.allocation_mode = 'nonlinear_v1'
    current.total_usd = '0.00000000'
    current.lines = []
    vi.mocked(sharepatchAPI.getDashboard).mockResolvedValue(data)
    vi.mocked(sharepatchAPI.setAllocationMode).mockRejectedValueOnce(new Error('账单周期已变化'))
    wrapper = mount(SharepatchPanel)
    await flushPromises()
    expect(wrapper.text()).toContain('本池用量为零')
    expect(wrapper.get('tbody td').attributes('colspan')).toBe('5')
    expect(wrapper.findAll('button').find(b => b.text().includes('结算本池'))!.attributes('disabled')).toBeDefined()
    await wrapper.get('[role="switch"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('账单周期已变化')
    expect(wrapper.get('[role="switch"]').attributes('aria-checked')).toBe('true')
  })

  it('keeps each pool preview and amount independent', async () => {
    const data = dashboard()
    data.pools.push({
      pool: { id: 2, name: 'Claude', is_default: false, created_at: '2026-02-01T00:00:00Z' },
      current: {
        cycle: { allocation_mode: 'linear', id: 2, pool_id: 2, starts_at: '2026-02-01T00:00:00Z', amount_cny: '200.00', status: 'current' },
        as_of: '2026-02-10T00:00:00Z',
        estimated_ends_at: '2026-03-01T00:00:00Z',
        total_usd: '2.00000000',
        lines: [{ user_id: 1, email: 'member@example.test', usd_usage: '2.00000000', share_percent: '100.00000000', fee_percent: '100.00000000', nonlinear_amount_cny: '200.00', amount_cny: '200.00', prorated_amount_cny: '64.29' }],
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
