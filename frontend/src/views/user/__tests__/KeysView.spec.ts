import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'

import type { ApiKey } from '@/types'
import { keysAPI } from '@/api'
import * as downloads from '@/features/onboarding/downloads'
import * as platform from '@/features/onboarding/platform'
import * as resources from '@/features/onboarding/useDownloadResources'
import KeysView from '../KeysView.vue'

const {
  listKeys,
  updateKey,
  getPublicSettings,
  getDashboardApiKeysUsage,
  getAvailableGroups,
  getUserGroupRates,
  showError,
  showSuccess,
  copyToClipboard,
  isCurrentStep,
  nextStep,
} = vi.hoisted(() => ({
  listKeys: vi.fn(),
  updateKey: vi.fn(),
  getPublicSettings: vi.fn(),
  getDashboardApiKeysUsage: vi.fn(),
  getAvailableGroups: vi.fn(),
  getUserGroupRates: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  copyToClipboard: vi.fn(),
  isCurrentStep: vi.fn(),
  nextStep: vi.fn(),
}))

const messages: Record<string, string> = {
  'common.actions': 'Actions',
  'common.name': 'Name',
  'common.refresh': 'Refresh',
  'common.status': 'Status',
  'keys.apiKey': 'API Key',
  'keys.allGroups': 'All Groups',
  'keys.allStatus': 'All Status',
  'keys.columnSettings': 'Column Settings',
  'keys.createKey': 'Create API Key',
  'keys.created': 'Created',
  'keys.expiresAt': 'Expires',
  'keys.group': 'Group',
  'keys.id': 'ID',
  'keys.currentConcurrency': 'Current Concurrency',
  'keys.lastUsedAt': 'Last Used',
  'keys.lastUsedIP': 'Last Used IP',
  'keys.rateLimitColumn': 'Rate Limit',
  'keys.searchPlaceholder': 'Search name or key...',
  'keys.status.active': 'Active',
  'keys.status.expired': 'Expired',
  'keys.status.inactive': 'Inactive',
  'keys.status.quota_exhausted': 'Quota exhausted',
  'keys.usage': 'Usage',
}

vi.mock('@/api', () => ({
  keysAPI: {
    list: listKeys,
    create: vi.fn(),
    update: updateKey,
    delete: vi.fn(),
    toggleStatus: vi.fn(),
  },
  authAPI: {
    getPublicSettings,
  },
  usageAPI: {
    getDashboardApiKeysUsage,
  },
  userGroupsAPI: {
    getAvailable: getAvailableGroups,
    getUserGroupRates,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

const guide = vi.hoisted(() => ({
  active: false, step: 'welcome', client: null, notifyKeyCreated: vi.fn(), go: vi.fn(), importDialogOpen: false,
}))
vi.mock('@/features/onboarding/guideStore', () => ({
  useGuideStore: () => guide,
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep,
    nextStep,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard,
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

const createApiKey = (): ApiKey => ({
  id: 1,
  user_id: 1,
  key: 'sk-test-key',
  name: 'test-key',
  group_id: null,
  status: 'active',
  ip_whitelist: [],
  ip_blacklist: [],
  last_used_at: null,
  last_used_ip: null,
  quota: 0,
  quota_used: 0,
  expires_at: null,
  created_at: '2026-06-27T00:00:00Z',
  updated_at: '2026-06-27T00:00:00Z',
  current_concurrency: 3,
  rate_limit_5h: 0,
  rate_limit_1d: 0,
  rate_limit_7d: 0,
  usage_5h: 0,
  usage_1d: 0,
  usage_7d: 0,
  window_5h_start: null,
  window_1d_start: null,
  window_7d_start: null,
  reset_5h_at: null,
  reset_1d_at: null,
  reset_7d_at: null,
})

const AppLayoutStub = {
  template: '<div><slot /></div>',
}

const TablePageLayoutStub = {
  template: `
    <div>
      <slot name="filters" />
      <slot name="actions" />
      <slot name="table" />
      <slot name="pagination" />
    </div>
  `,
}

const DataTableStub = {
  name: 'DataTable',
  props: { columns: Array, data: Array, selectedKeys: Array, selectable: Boolean, loading: Boolean },
  emits: ['sort', 'update:selectedKeys'],
  template: `
    <div>
      <div data-test="columns">{{ columns.map((col) => col.key).join(',') }}</div>
      <div data-test="columns-meta">{{ JSON.stringify(columns.map((col) => ({ key: col.key, sortable: !!col.sortable }))) }}</div>
      <button data-test="sort-current-concurrency" @click="$emit('sort', 'current_concurrency', 'asc')">
        Sort Current Concurrency
      </button>
      <div v-for="row in data" :key="row.id">
        <div
          v-if="columns.some((col) => col.key === 'id')"
          data-test="key-id"
        >
          <slot name="cell-id" :value="row.id" :row="row" />
        </div>
        <slot name="cell-name" :value="row.name" :row="row" />
        <slot name="cell-actions" :row="row" />
        <div data-test="group-cell">
          <slot name="cell-group" :value="row.group_id" :row="row" />
        </div>
        <div data-test="current-concurrency">
          <slot name="cell-current_concurrency" :value="row.current_concurrency" :row="row" />
        </div>
        <div data-test="usage">
          <slot name="cell-usage" :row="row" />
        </div>
        <div
          v-if="columns.some((col) => col.key === 'last_used_ip')"
          data-test="last-used-ip"
        >
          <slot name="cell-last_used_ip" :value="row.last_used_ip" :row="row" />
        </div>
      </div>
      <slot name="empty" />
    </div>
  `,
}

const SelectStub = {
  name: 'Select',
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"></select>',
}

const SearchInputStub = {
  name: 'SearchInput',
  props: ['modelValue'],
  emits: ['update:modelValue', 'search'],
  template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const PaginationStub = {
  name: 'Pagination',
  props: ['page', 'total', 'pageSize'],
  emits: ['update:page', 'update:pageSize'],
  template: `
    <div>
      <button data-test="page-size-50" @click="$emit('update:pageSize', 50)">50</button>
      <button data-test="page-2" @click="$emit('update:page', 2)">Page 2</button>
    </div>
  `,
}

const IconStub = {
  props: ['name'],
  template: '<span data-test="icon">{{ name }}</span>',
}

const mountView = async () => {
  const wrapper = mount(KeysView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: PaginationStub,
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show" role="dialog"><button data-test="close-dialog" @click="$emit(\'close\')">Close</button><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: true,
        EmptyState: true,
        Select: SelectStub,
        SearchInput: SearchInputStub,
        Icon: IconStub,
        UseKeyModal: true,
        BulkEditKeysModal: true,
        EndpointPopover: true,
        GroupBadge: true,
        GroupOptionItem: true,
        Teleport: true,
      },
    },
  })
  await flushPromises()
  await nextTick()
  return wrapper
}

const visibleColumnKeys = (wrapper: VueWrapper) =>
  wrapper.get('[data-test="columns"]').text().split(',').filter(Boolean)

const visibleColumnMeta = (wrapper: VueWrapper): Array<{ key: string; sortable: boolean }> =>
  JSON.parse(wrapper.get('[data-test="columns-meta"]').text())

const getButtonByText = (wrapper: VueWrapper, text: string) => {
  const button = wrapper.findAll('button').find((item) => item.text().includes(text))
  if (!button) {
    throw new Error(`Button not found: ${text}`)
  }
  return button
}

describe('user KeysView column settings', () => {
  beforeEach(() => {
    localStorage.clear()

    listKeys.mockReset()
    updateKey.mockReset()
    vi.mocked(keysAPI.create).mockReset()
    getPublicSettings.mockReset()
    getDashboardApiKeysUsage.mockReset()
    getAvailableGroups.mockReset()
    getUserGroupRates.mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    copyToClipboard.mockReset()
    isCurrentStep.mockReset()
    nextStep.mockReset()

    listKeys.mockResolvedValue({
      items: [createApiKey()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getPublicSettings.mockResolvedValue({})
    getDashboardApiKeysUsage.mockResolvedValue({ stats: {} })
    getAvailableGroups.mockResolvedValue([])
    getUserGroupRates.mockResolvedValue({})
    isCurrentStep.mockReturnValue(false)
  })

  it.each([
    { initialStatus: 'quota_exhausted', status: 'active', formStatus: 'active' },
    { initialStatus: 'inactive', status: 'inactive', formStatus: 'inactive' },
    { initialStatus: 'active', status: 'active', formStatus: 'inactive' },
  ] as const)('syncs quota reset from $initialStatus to $status with form status $formStatus', async ({ initialStatus, status, formStatus }) => {
    const key: ApiKey = {
      ...createApiKey(), group_id: 1, quota: 10, quota_used: 10,
      status: initialStatus,
    }
    listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
    updateKey.mockResolvedValue({ ...key, status, quota_used: 0 })
    const wrapper = await mountView()
    await getButtonByText(wrapper, 'common.edit').trigger('click')
    await wrapper.get('[data-tour="key-form-name"]').setValue('Unsaved name')
    const statusSelect = wrapper.findAllComponents({ name: 'Select' })
      .find((select) => select.props('options').length === 2 &&
        select.props('options')[0].value === 'active')!
    statusSelect.vm.$emit('update:modelValue', 'inactive')
    await wrapper.get('button[title="keys.resetQuotaUsed"]').trigger('click')
    const confirmation = wrapper.findAllComponents({ name: 'ConfirmDialog' })
      .find((dialog) => dialog.props('title') === 'keys.resetQuotaTitle')!
    confirmation.vm.$emit('confirm')
    await flushPromises()

    expect(updateKey).toHaveBeenNthCalledWith(1, key.id, { reset_quota: true })
    expect(wrapper.findComponent({ name: 'DataTable' }).props('data')[0])
      .toMatchObject({ status, quota_used: 0 })
    expect(statusSelect.props('modelValue')).toBe(formStatus)
    expect((wrapper.get('[data-tour="key-form-name"]').element as HTMLInputElement).value)
      .toBe('Unsaved name')

    await wrapper.get('#key-form').trigger('submit')
    await flushPromises()
    expect(updateKey).toHaveBeenNthCalledWith(2, key.id, expect.objectContaining({ name: 'Unsaved name', status: formStatus }))
    wrapper.unmount()
  })

  it('uses the default API key columns with low-frequency columns hidden', async () => {
    const wrapper = await mountView()

    expect(visibleColumnKeys(wrapper)).toEqual([
      'name',
      'key',
      'group',
      'current_concurrency',
      'usage',
      'expires_at',
      'status',
      'created_at',
      'actions',
    ])
    expect(visibleColumnKeys(wrapper)).not.toContain('rate_limit')
    expect(visibleColumnKeys(wrapper)).not.toContain('last_used_at')
    expect(visibleColumnKeys(wrapper)).not.toContain('last_used_ip')
    expect(visibleColumnKeys(wrapper)).not.toContain('id')
  })

  it('opens bulk editing with only selected visible keys', async () => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    expect(table.props('selectable')).toBe(true)
    table.vm.$emit('update:selectedKeys', [1, 99])
    await nextTick()
    await wrapper.get('[data-test="bulk-edit-keys"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'BulkEditKeysModal' })
    expect(modal.props('show')).toBe(true)
    expect(modal.props('selectedKeys').map((key: ApiKey) => key.id)).toEqual([1])
    wrapper.unmount()
  })

  it.each(['filter', 'page size', 'sort'])('clears selection on %s changes', async (change) => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    if (change === 'filter') {
      wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('search')
    } else if (change === 'page size') {
      await wrapper.get('[data-test="page-size-50"]').trigger('click')
    } else {
      table.vm.$emit('sort', 'created_at', 'asc')
    }
    await flushPromises()
    expect(table.props('selectedKeys')).toEqual([])
    expect(wrapper.find('[data-test="bulk-edit-keys"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('removes successful keys from the selection and refreshes the table', async () => {
    listKeys.mockResolvedValue({
      items: [createApiKey(), { ...createApiKey(), id: 2, name: 'Second' }],
      total: 2, pages: 1
    })
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1, 2])
    await nextTick()
    await wrapper.get('[data-test="bulk-edit-keys"]').trigger('click')
    wrapper.findComponent({ name: 'BulkEditKeysModal' }).vm.$emit('updated', [1])
    await flushPromises()
    expect(listKeys).toHaveBeenCalledTimes(2)
    expect(table.props('selectedKeys')).toEqual([2])
    wrapper.unmount()
  })

  it('drops keys that are no longer visible after a refresh', async () => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    listKeys.mockResolvedValue({ items: [], total: 0, pages: 0 })
    await wrapper.get('button[title="Refresh"]').trigger('click')
    await flushPromises()
    expect(table.props('selectedKeys')).toEqual([])
    wrapper.unmount()
  })

  it('shows a hidden column when toggled and persists the preference', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'Rate Limit').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('rate_limit')
    expect(localStorage.getItem('api-key-hidden-columns')).toBe(
      JSON.stringify(['id', 'last_used_at', 'last_used_ip'])
    )
    expect(localStorage.getItem('api-key-column-settings-version')).toBe('3')
  })

  it('shows the API key ID column when toggled', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'ID').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('id')
    expect(wrapper.get('[data-test="key-id"]').text()).toBe('#1')
    expect(visibleColumnMeta(wrapper).find((column) => column.key === 'id')?.sortable).toBe(true)
  })

  it('shows the last used IP column when toggled', async () => {
    listKeys.mockResolvedValueOnce({
      items: [{ ...createApiKey(), last_used_ip: '203.0.113.10' }],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'Last Used IP').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('last_used_ip')
    expect(wrapper.get('[data-test="last-used-ip"]').text()).toBe('203.0.113.10')
  })

  it('restores column preferences from localStorage on mount', async () => {
    localStorage.setItem('api-key-hidden-columns', JSON.stringify(['group', 'created_at']))
    localStorage.setItem('api-key-column-settings-version', '1')

    const wrapper = await mountView()

    expect(visibleColumnKeys(wrapper)).toEqual([
      'name',
      'key',
      'current_concurrency',
      'usage',
      'rate_limit',
      'expires_at',
      'status',
      'last_used_at',
      'actions',
    ])
    expect(localStorage.getItem('api-key-hidden-columns')).toBe(
      JSON.stringify(['group', 'created_at', 'last_used_ip', 'id'])
    )
    expect(localStorage.getItem('api-key-column-settings-version')).toBe('3')
  })

  it('does not include always-visible columns in the toggleable menu', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await nextTick()

    const columnMenuText = wrapper.text()
    expect(columnMenuText).toContain('API Key')
    expect(columnMenuText).toContain('ID')
    expect(columnMenuText).toContain('Current Concurrency')
    expect(columnMenuText).toContain('Rate Limit')
    expect(columnMenuText).toContain('Last Used IP')
    expect(columnMenuText).not.toContain('Name')
    expect(columnMenuText).not.toContain('Actions')
  })

  it('renders the current concurrency value', async () => {
    const wrapper = await mountView()

    expect(wrapper.get('[data-test="current-concurrency"]').text()).toBe('3')
  })

  it('marks current concurrency as sortable', async () => {
    const wrapper = await mountView()

    const currentConcurrencyColumn = visibleColumnMeta(wrapper).find(
      (column) => column.key === 'current_concurrency'
    )
    expect(currentConcurrencyColumn?.sortable).toBe(true)
  })

  it.each([
    { key: 'current_concurrency', order: 'asc' },
    { key: 'group', order: 'asc' },
    { key: 'group', order: 'desc' },
  ] as const)('keeps filters and resets pagination and selection when sorting $key $order', async ({ key, order }) => {
    getAvailableGroups.mockResolvedValue([{ id: 42, name: 'OpenAI' }])
    const wrapper = await mountView()

    await wrapper.get('[data-test="page-size-50"]').trigger('click')
    await flushPromises()

    await wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('update:modelValue', 'target')
    await wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('search')
    await flushPromises()

    const selects = wrapper.findAllComponents({ name: 'Select' })
    await selects[0].vm.$emit('update:modelValue', 42)
    await flushPromises()
    await selects[1].vm.$emit('update:modelValue', 'active')
    await flushPromises()

    await wrapper.get('[data-test="page-2"]').trigger('click')
    await flushPromises()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    expect(table.props('selectedKeys')).toEqual([1])
    expect(visibleColumnMeta(wrapper).find((column) => column.key === key)?.sortable).toBe(true)
    listKeys.mockClear()

    table.vm.$emit('sort', key, order)
    await flushPromises()

    expect(table.props('selectedKeys')).toEqual([])
    expect(listKeys).toHaveBeenLastCalledWith(
      1,
      50,
      {
        search: 'target',
        status: 'active',
        group_id: 42,
        sort_by: key,
        sort_order: order,
      },
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  })

  describe('create provider selection', () => {
    const platforms = ['anthropic', 'openai', 'kimi', 'zhipu', 'deepseek', 'minimax', 'gemini', 'grok', 'antigravity', 'composite', 'opencode_go', 'typesafe']
    const availableGroups = platforms.map((platform, index) => ({
      id: index + 1,
      // Deliberately ambiguous names: classification must follow the platform.
      name: `Shared group ${index + 1}`,
      platform,
      rate_multiplier: 1,
      subscription_type: 'standard',
    }))
    const groupSelect = (wrapper: VueWrapper) => wrapper.findComponent('[data-tour="key-form-group"]')
    const optionIds = (wrapper: VueWrapper) => groupSelect(wrapper).props('options').map((option: { value: number }) => option.value)
    const chooseProvider = (wrapper: VueWrapper, value: string) => wrapper.get(`input[name="key-provider"][value="${value}"]`).setValue()
    const openCreate = async () => {
      const wrapper = await mountView()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      return wrapper
    }

    beforeEach(() => {
      getAvailableGroups.mockResolvedValue(availableGroups)
    })

    it('classifies all configured platforms and retains the complete table filter', async () => {
      const wrapper = await openCreate()
      expect(wrapper.findAll('input[name="key-provider"]')).toHaveLength(4)
      expect(optionIds(wrapper)).toEqual([1])
      await chooseProvider(wrapper, 'openai')
      expect(optionIds(wrapper)).toEqual([2])
      await chooseProvider(wrapper, 'domestic')
      expect(optionIds(wrapper)).toEqual([3, 4, 5, 6])
      await chooseProvider(wrapper, 'other')
      expect(optionIds(wrapper)).toEqual([7, 8, 9, 10, 11, 12])
      expect(wrapper.findAllComponents({ name: 'Select' })[0].props('options')).toHaveLength(14)
    })

    it('clears the previous group on provider change and submits only the newly selected group', async () => {
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('My key')
      await groupSelect(wrapper).vm.$emit('update:modelValue', 1)
      await chooseProvider(wrapper, 'domestic')
      expect(groupSelect(wrapper).props('modelValue')).toBeNull()
      await wrapper.get('#key-form').trigger('submit')
      expect(keysAPI.create).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith('keys.groupRequired')

      await groupSelect(wrapper).vm.$emit('update:modelValue', 5)
      vi.mocked(keysAPI.create).mockResolvedValue({ ...createApiKey(), group_id: 5 })
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(keysAPI.create).toHaveBeenCalledOnce()
      expect(vi.mocked(keysAPI.create).mock.calls[0].slice(0, 2)).toEqual(['My key', 5])
    })

    describe('multi-group keys', () => {
      const extraBoxes = (wrapper: VueWrapper) => wrapper.findAll<HTMLInputElement>('[data-test="extra-group-checkbox"]')

      const capabilityGroups = [
        { id: 15, name: 'GPT welfare', platform: 'openai', model_families: ['openai-chat'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 16, name: 'GPT Pro', platform: 'openai', model_families: ['openai-chat'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 55, name: 'GPT clean', platform: 'openai', model_families: ['openai-chat'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 45, name: 'Image', platform: 'openai', model_families: ['openai-image'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 59, name: 'Image 4K', platform: 'openai', model_families: ['openai-image'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 61, name: 'Gemini Ultra', platform: 'openai', model_families: ['gemini'], rate_multiplier: 1, subscription_type: 'standard' },
        { id: 20, name: 'Claude', platform: 'anthropic', model_families: ['claude'], rate_multiplier: 1, subscription_type: 'standard' }
      ]

      it('hides same-family GPT groups while keeping image, Gemini, and Claude choices', async () => {
        getAvailableGroups.mockResolvedValue(capabilityGroups)
        const wrapper = await openCreate()
        await chooseProvider(wrapper, 'openai')
        await groupSelect(wrapper).vm.$emit('update:modelValue', 16)
        await nextTick()
        const ids = extraBoxes(wrapper).map((box) => Number(box.element.value))
        expect(ids).toEqual([45, 59, 61, 20])
      })

      it('hides a conflicting image option when selected and restores it when unchecked', async () => {
        getAvailableGroups.mockResolvedValue(capabilityGroups)
        const wrapper = await openCreate()
        await chooseProvider(wrapper, 'openai')
        await groupSelect(wrapper).vm.$emit('update:modelValue', 16)
        await nextTick()
        const checkbox = (id: number) => extraBoxes(wrapper).find((box) => Number(box.element.value) === id)!
        await checkbox(45).setValue(true)
        expect(extraBoxes(wrapper).map((box) => Number(box.element.value))).toEqual([45, 61, 20])
        await checkbox(45).setValue(false)
        expect(extraBoxes(wrapper).map((box) => Number(box.element.value))).toContain(59)
      })

      it('drops extras that conflict with a newly selected primary group', async () => {
        getAvailableGroups.mockResolvedValue(capabilityGroups)
        const key: ApiKey = { ...createApiKey(), group_id: 15, group_ids: [15, 16, 45] }
        listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
        const wrapper = await mountView()
        await getButtonByText(wrapper, 'common.edit').trigger('click')
        await groupSelect(wrapper).vm.$emit('update:modelValue', 16)
        await nextTick()
        expect(extraBoxes(wrapper).filter((box) => box.element.checked).map((box) => Number(box.element.value))).toEqual([45])
      })

      it('shows legacy conflicting selections and asks the user to remove one', async () => {
        getAvailableGroups.mockResolvedValue(capabilityGroups)
        const key: ApiKey = { ...createApiKey(), group_id: 15, group_ids: [15, 16, 45] }
        listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
        const wrapper = await mountView()
        await getButtonByText(wrapper, 'common.edit').trigger('click')
        expect(extraBoxes(wrapper).filter((box) => box.element.checked).map((box) => Number(box.element.value))).toEqual([16, 45])
        expect(wrapper.get('[data-test="extra-groups-conflict"]').text()).toContain('keys.extraGroups.conflictWarning')
      })

      it('hides the extra group picker until a primary group is chosen, then lists every other group', async () => {
        const wrapper = await openCreate()
        expect(wrapper.find('[data-test="extra-groups"]').exists()).toBe(false)
        await groupSelect(wrapper).vm.$emit('update:modelValue', 1)
        await nextTick()
        expect(wrapper.find('[data-test="extra-groups"]').exists()).toBe(true)
        // 11 其他分组，不含主分组；跨供应商也可选。
        expect(extraBoxes(wrapper)).toHaveLength(availableGroups.length - 1)
        expect(extraBoxes(wrapper).map((box) => Number(box.element.value))).not.toContain(1)
      })

      it('creates a key bound to the primary group plus the checked extra groups', async () => {
        const wrapper = await openCreate()
        await wrapper.get('[data-tour="key-form-name"]').setValue('Everything')
        await groupSelect(wrapper).vm.$emit('update:modelValue', 1)
        await nextTick()
        const box = (id: number) => extraBoxes(wrapper).find((b) => Number(b.element.value) === id)!
        await box(2).setValue(true)
        await box(7).setValue(true)
        vi.mocked(keysAPI.create).mockResolvedValue({ ...createApiKey(), group_id: 1 })
        await wrapper.get('#key-form').trigger('submit')
        await flushPromises()
        const call = vi.mocked(keysAPI.create).mock.calls[0]
        expect(call.slice(0, 2)).toEqual(['Everything', 1])
        expect(call[8]).toEqual([2, 7])
      })

      it('sends no extra groups for an ordinary single-group key', async () => {
        const wrapper = await openCreate()
        await wrapper.get('[data-tour="key-form-name"]').setValue('Single')
        await groupSelect(wrapper).vm.$emit('update:modelValue', 1)
        vi.mocked(keysAPI.create).mockResolvedValue({ ...createApiKey(), group_id: 1 })
        await wrapper.get('#key-form').trigger('submit')
        await flushPromises()
        expect(vi.mocked(keysAPI.create).mock.calls[0][8]).toEqual([])
      })

      it('preloads the bound groups when editing and submits them together with the primary group', async () => {
        const key: ApiKey = { ...createApiKey(), group_id: 1, group_ids: [1, 2, 3] }
        listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
        updateKey.mockResolvedValue(key)
        const wrapper = await mountView()
        await getButtonByText(wrapper, 'common.edit').trigger('click')
        const checked = extraBoxes(wrapper).filter((b) => b.element.checked).map((b) => Number(b.element.value))
        expect(checked).toEqual([2, 3])
        await wrapper.get('#key-form').trigger('submit')
        await flushPromises()
        expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ group_id: 1, group_ids: [1, 2, 3] }))
      })

      it('keeps the single-group payload when editing a key without extra groups', async () => {
        const key: ApiKey = { ...createApiKey(), group_id: 1, group_ids: [1] }
        listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
        updateKey.mockResolvedValue(key)
        const wrapper = await mountView()
        await getButtonByText(wrapper, 'common.edit').trigger('click')
        await wrapper.get('#key-form').trigger('submit')
        await flushPromises()
        const payload = updateKey.mock.calls[0][1]
        expect(payload.group_id).toBe(1)
        expect('group_ids' in payload).toBe(false)
      })

      it('shows how many extra groups a key is bound to in the table', async () => {
        const key: ApiKey = { ...createApiKey(), group_id: 1, group_ids: [1, 2, 3] }
        listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
        const wrapper = await mountView()
        expect(wrapper.get('[data-test="extra-group-count"]').text()).toBe('keys.extraGroups.more')
      })
    })

    it('defaults to a provider with available groups and disables empty categories', async () => {
      getAvailableGroups.mockResolvedValue([availableGroups[5]])
      const wrapper = await openCreate()
      expect(wrapper.get<HTMLInputElement>('input[value="domestic"]').element.checked).toBe(true)
      expect(wrapper.get<HTMLInputElement>('input[value="anthropic"]').element.disabled).toBe(true)
      expect(optionIds(wrapper)).toEqual([6])
    })

    it('shows the empty state when no groups are available', async () => {
      getAvailableGroups.mockResolvedValue([])
      const wrapper = await openCreate()
      expect(wrapper.get('[data-tour="key-form-provider"]').text()).toContain('common.noGroupsAvailable')
      expect(optionIds(wrapper)).toEqual([])
      expect(wrapper.findAll<HTMLInputElement>('input[name="key-provider"]').every((input) => input.element.disabled)).toBe(true)
    })

    it('selects an available provider when groups arrive after opening', async () => {
      let resolveGroups!: (value: typeof availableGroups) => void
      getAvailableGroups.mockReturnValue(new Promise((resolve) => { resolveGroups = resolve }))
      const wrapper = await openCreate()
      resolveGroups([availableGroups[1]])
      await flushPromises()
      expect(wrapper.get<HTMLInputElement>('input[value="openai"]').element.checked).toBe(true)
      expect(optionIds(wrapper)).toEqual([2])
    })

    it('resets provider and group when reopening create, and preserves edit options', async () => {
      const wrapper = await openCreate()
      await chooseProvider(wrapper, 'domestic')
      await groupSelect(wrapper).vm.$emit('update:modelValue', 5)
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      expect(optionIds(wrapper)).toEqual([1])
      expect(groupSelect(wrapper).props('modelValue')).toBeNull()
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(wrapper.find('[data-tour="key-form-provider"]').exists()).toBe(false)
      expect(optionIds(wrapper)).toHaveLength(12)
    })
  })

  describe('usage stats loading', () => {
    it('renders the key list without waiting for slow usage stats', async () => {
      let resolveUsage!: (value: { stats: Record<string, unknown> }) => void
      getDashboardApiKeysUsage.mockReturnValue(new Promise((resolve) => { resolveUsage = resolve }))
      const wrapper = await mountView()

      const table = wrapper.findComponent({ name: 'DataTable' })
      expect(table.props('loading')).toBe(false)
      expect(table.props('data')).toHaveLength(1)
      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(true)

      resolveUsage({
        stats: { 1: { api_key_id: 1, today_actual_cost: 0.5, total_actual_cost: 12.25 } },
      })
      await flushPromises()
      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(false)
      expect(wrapper.get('[data-test="usage"]').text()).toContain('$12.2500')
    })

    it('stops showing usage placeholders when the usage request fails', async () => {
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
      getDashboardApiKeysUsage.mockRejectedValue(new Error('timeout'))
      const wrapper = await mountView()

      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(false)
      const usage = () => wrapper.get('[data-test="usage"]').text()
      expect(usage()).not.toContain('$')
      expect(usage()).toContain('—')

      getDashboardApiKeysUsage.mockResolvedValueOnce({
        stats: { 1: { api_key_id: 1, today_actual_cost: 0, total_actual_cost: 12 } },
      })
      await wrapper.get('button[title="Refresh"]').trigger('click')
      await flushPromises()
      expect(usage()).toContain('$0.0000')
      expect(usage()).toContain('$12.0000')

      await wrapper.get('button[title="Refresh"]').trigger('click')
      await flushPromises()
      expect(usage()).not.toContain('$')
      consoleError.mockRestore()
    })
  })
})

describe('CC Switch import dialog', () => {
  const gpt = { id: 16, name: 'GPT', platform: 'openai', available_models: ['gpt-6', 'gpt-6.3-astra'] }
  const gemini = {
    id: 78, name: 'Gemini 测试', platform: 'openai', model_families: ['gemini'],
    available_models: ['gemini-4-hydrogen', 'gemini-helium'],
  }

  async function openDialog(groups: Array<Partial<typeof gemini> & { status?: string; allow_messages_dispatch?: boolean }>, separateExtras = false) {
    listKeys.mockResolvedValue({
      items: [{
        ...createApiKey(), group_id: groups[0]?.id,
        ...(separateExtras ? { extra_group_ids: groups.slice(1).map(g => g.id) } : { group_ids: groups.map(g => g.id) }),
        group: groups[0],
      }],
      total: 1, page: 1, page_size: 20, pages: 1,
    })
    getAvailableGroups.mockResolvedValue(groups)
    getPublicSettings.mockResolvedValue({ site_name: 'Stone', api_base_url: 'https://example.test/' })
    const wrapper = await mountView()
    await wrapper.get('[data-tour="key-import-ccs"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="dialog"]').exists()).toBe(true)
    return wrapper
  }

  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    vi.spyOn(window, 'open').mockReturnValue(null)
    getDashboardApiKeysUsage.mockResolvedValue({ stats: {} })
    getUserGroupRates.mockResolvedValue({})
  })
  afterEach(() => {
    guide.active = false
    guide.step = 'welcome'
    vi.restoreAllMocks()
  })

  it.each([
    { platform: 'openai', choice: 'codex', app: 'codex', webSocket: false },
    { platform: 'openai', choice: 'codex-websocket', app: 'codex', webSocket: true },
    { platform: 'antigravity', choice: 'gemini', app: 'gemini', webSocket: undefined },
  ])('imports and copies the $platform key after choosing $choice', async ({ platform, choice, app, webSocket }) => {
    const wrapper = await openDialog([platform === 'openai' ? gpt : { ...gemini, platform }])
    await wrapper.get('[data-test="close-dialog"]').trigger('click')
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(window.open).not.toHaveBeenCalled()

    await wrapper.get('[data-tour="key-import-ccs"]').trigger('click')
    await wrapper.get(`[data-client="${choice}"]`).trigger('click')
    expect(window.open).toHaveBeenCalledOnce()
    const [url, target] = vi.mocked(window.open).mock.calls[0]
    expect(target).toBe('_self')
    expect(url).toMatch(/^ccswitch:\/\/v1\/import\?/)
    const params = new URL(String(url)).searchParams
    expect(params.get('app')).toBe(app)
    if (webSocket === undefined) {
      expect(params.get('endpoint')).toBe('https://example.test/antigravity')
      expect(params.has('config')).toBe(false)
    } else {
      const { config } = JSON.parse(atob(params.get('config')!))
      const [, provider] = config.split('[model_providers.sub2api]\n')
      expect(provider).toContain(`\nsupports_websockets = ${webSocket}\n`)
      expect(provider).toContain('base_url = "https://example.test"')
      expect(provider).toContain('experimental_bearer_token = "sk-test-key"')
      expect(params.get('model')).toBe('gpt-6.3-astra')
      expect(params.get('apiFormat')).toBe('openai_responses')
    }
    // Keep the copy fallback available if the external handler did not open.
    await wrapper.get('[data-test="ccs-copy"]').trigger('click')
    expect(copyToClipboard.mock.calls[0][0]).toBe(url)
    wrapper.unmount()
  })

  it.each([
    { app: 'claude', model: 'claude-sonnet-4', format: 'anthropic' },
    { app: 'codex', model: 'gpt-6.3-astra', format: 'openai_responses' },
    { app: 'gemini', model: 'gemini-helium', format: 'gemini_native' },
  ])('imports a composite key as $app with the selected model', async ({ app, model, format }) => {
    const wrapper = await openDialog([{
      ...gpt, platform: 'composite', allow_messages_dispatch: true,
      available_models: ['claude-sonnet-4', 'gpt-6.3-astra', 'gemini-helium'],
    }])
    expect(window.open).not.toHaveBeenCalled()
    expect(wrapper.find('[data-client="codex-websocket"]').exists()).toBe(false)
    await wrapper.get('[data-test="ccs-model"]').setValue(model)
    await wrapper.get(`[data-client="${app}"]`).trigger('click')
    expect(window.open).toHaveBeenCalledOnce()
    const params = new URL(String(vi.mocked(window.open).mock.calls[0][0])).searchParams
    expect(Object.fromEntries(params)).toMatchObject({ app, model, apiFormat: format, endpoint: 'https://example.test' })
    if (app === 'codex') {
      const { config } = JSON.parse(atob(params.get('config')!))
      const [, provider] = config.split('[model_providers.sub2api]\n')
      expect(provider).toContain('\nsupports_websockets = false\n')
      expect(provider).toContain('base_url = "https://example.test"')
      expect(provider).toContain('experimental_bearer_token = "sk-test-key"')
    } else {
      expect(params.has('config')).toBe(false)
    }
    wrapper.unmount()
  })

  it('resets WS on group change and keeps secondary composite import behind dispatch and primary gates', async () => {
    const wrapper = await openDialog([gpt, { ...gemini, platform: 'composite', allow_messages_dispatch: false }])
    await wrapper.get('[data-test="ccs-copy-app"]').setValue('codex-websocket')
    await wrapper.get('[data-test="ccs-group"]').setValue('78')
    for (const client of ['gemini', 'claude', 'codex-websocket']) {
      expect(wrapper.find(`[data-client="${client}"]`).exists()).toBe(false)
    }
    await wrapper.get('[data-test="ccs-copy"]').trigger('click')
    expect(new URL(copyToClipboard.mock.calls[0][0]).searchParams.get('app')).toBe('agy')
    await wrapper.get('[data-client="codex"]').trigger('click')
    const params = new URL(String(vi.mocked(window.open).mock.calls[0][0])).searchParams
    expect(params.get('model')).toBe('gemini-helium')
    expect(JSON.parse(atob(params.get('config')!)).config).toContain('supports_websockets = false')
    wrapper.unmount()
  })

  it('switches group, model, protocol and copied client without leaking the key into the dialog', async () => {
    const wrapper = await openDialog([gpt, gemini])
    expect(window.open).not.toHaveBeenCalled()
    const model = () => wrapper.get<HTMLSelectElement>('[data-test="ccs-model"]')
    const copy = () => wrapper.get<HTMLSelectElement>('[data-test="ccs-copy-app"]')
    expect(model().element.value).toBe('gpt-6.3-astra')
    expect(copy().element.value).toBe('codex')
    await wrapper.get('[data-test="ccs-group"]').setValue('78')
    expect(model().element.value).toBe('gemini-helium')
    expect(copy().element.value).toBe('agy')
    await model().setValue('gemini-4-hydrogen')
    await wrapper.get('[data-client="agy"]').trigger('click')
    const [url, target] = vi.mocked(window.open).mock.calls[0]
    const params = new URL(String(url)).searchParams
    expect(target).toBe('_self')
    expect(params.get('name')).toContain('Gemini 测试')
    expect(params.get('apiFormat')).toBe('openai_chat')
    expect(params.get('endpoint')).toBe('https://example.test')
    expect(JSON.parse(atob(params.get('config')!)).gateway).toEqual({
      defaultModel: 'gemini-4-hydrogen', models: ['gemini-4-hydrogen', 'gemini-helium'],
    })
    await wrapper.get('[data-test="ccs-copy"]').trigger('click')
    expect(copyToClipboard.mock.calls[0][0]).toBe(url)
    await copy().setValue('opencode')
    await wrapper.get('[data-test="ccs-copy"]').trigger('click')
    expect(new URL(copyToClipboard.mock.calls[1][0]).searchParams.get('app')).toBe('opencode')
    expect(wrapper.get('[role="dialog"]').html()).not.toContain('sk-test-key')
    expect(window.open).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('keeps native Gemini off secondary groups supplied as extra_group_ids', async () => {
    const wrapper = await openDialog([gpt, { ...gemini, id: 76, platform: 'gemini' }], true)
    await wrapper.get('[data-test="ccs-group"]').setValue('76')
    expect(wrapper.find('[data-client="gemini"]').exists()).toBe(false)
    await wrapper.get('[data-client="agy"]').trigger('click')
    expect(String(vi.mocked(window.open).mock.calls[0][0])).toContain('apiFormat=openai_chat')
    wrapper.unmount()
  })

  it('selects the first authorized extra group when an active-looking primary disappears during loading', async () => {
    let resolveGroups!: (groups: unknown[]) => void
    getAvailableGroups.mockReturnValueOnce(new Promise(resolve => { resolveGroups = resolve }))
    const secondary = { ...gemini, id: 76, platform: 'gemini' }
    const wrapper = await openDialog([{ ...gpt, status: 'active' }, secondary, gemini])
    expect(wrapper.find('[data-client]').exists()).toBe(false)
    resolveGroups([gemini, secondary])
    await flushPromises()
    const select = wrapper.get<HTMLSelectElement>('[data-test="ccs-group"]')
    expect(select.element.value).toBe('76')
    expect(select.element.options[0].disabled).toBe(true)
    expect(wrapper.get('[role="dialog"]').text()).not.toContain('keys.ccsClientSelect.noGroup')
    expect(wrapper.find('[data-client="gemini"]').exists()).toBe(false)
    await wrapper.get('[data-client="agy"]').trigger('click')
    const params = new URL(String(vi.mocked(window.open).mock.calls[0][0])).searchParams
    expect(params.get('apiFormat')).toBe('openai_chat')
    expect(params.get('model')).toBe('gemini-helium')
    wrapper.unmount()
  })

  it('treats an empty authorized response as authoritative even with a cached active group', async () => {
    getAvailableGroups.mockResolvedValueOnce([])
    const wrapper = await openDialog([{ ...gpt, status: 'active' }])
    expect(wrapper.get('[role="dialog"]').text()).toContain('keys.ccsClientSelect.noGroup')
    expect(wrapper.find('[data-client]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['active', 'disabled', 'inactive'])('checks the %s row status on a failed group request', async status => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    getAvailableGroups.mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = await openDialog([{ ...gpt, status }])
    expect(wrapper.find('[data-client="codex"]').exists()).toBe(status === 'active')
    expect(wrapper.find('[data-test="ccs-copy"]').exists()).toBe(status === 'active')
    wrapper.unmount()
  })

  it('falls back to the current origin for a whitespace-only base URL', async () => {
    getPublicSettings.mockResolvedValueOnce({ api_base_url: '   ' })
    const wrapper = await openDialog([gpt])
    await wrapper.get('[data-client="agy"]').trigger('click')
    const params = new URL(String(vi.mocked(window.open).mock.calls[0][0])).searchParams
    expect(params.get('homepage')).toBe(window.location.origin)
    expect(params.get('endpoint')).toBe(window.location.origin)
    wrapper.unmount()
  })

  it('explains the legacy Antigravity restriction on secondary groups', async () => {
    const wrapper = await openDialog([gpt, { ...gemini, platform: 'antigravity' }])
    await wrapper.get('[data-test="ccs-group"]').setValue('78')
    expect(wrapper.get('[role="dialog"]').text()).toContain('keys.ccsClientSelect.primaryOnly')
    expect(wrapper.findAll('[data-client]').map(el => el.attributes('data-client'))).toEqual(['claude'])
    wrapper.unmount()
  })

  it('discards a late download manifest after unmounting', async () => {
    let finish!: (value: null) => void
    vi.spyOn(platform, 'detectOS').mockReturnValue('mac')
    vi.spyOn(platform, 'detectArch').mockResolvedValue('arm64')
    vi.spyOn(resources, 'loadCcSwitchManifest').mockReturnValue(new Promise(resolve => { finish = resolve }))
    const build = vi.spyOn(downloads, 'buildCcSwitchBlock')
    const wrapper = await openDialog([gpt])
    expect(resources.loadCcSwitchManifest).toHaveBeenCalledOnce()
    wrapper.unmount()
    finish(null)
    await flushPromises()
    expect(build).not.toHaveBeenCalled()
    expect(guide.importDialogOpen).toBe(false)
  })

  it('only advances onboarding after launching a client', async () => {
    guide.active = true
    guide.step = 'import'
    const wrapper = await openDialog([gpt])
    expect(guide.importDialogOpen).toBe(true)
    expect(guide.go).not.toHaveBeenCalled()
    expect(wrapper.find('[data-test="ccs-group"]').exists()).toBe(false)
    await wrapper.get('[data-client="codex"]').trigger('click')
    expect(guide.go).toHaveBeenCalledWith('imported')
    expect(guide.importDialogOpen).toBe(false)
    wrapper.unmount()
  })

  it('allows a manual model when a Gemini relay has no concrete IDs', async () => {
    const wrapper = await openDialog([{ ...gemini, available_models: [] }])
    const launch = wrapper.get('[data-client="agy"]')
    expect(launch.attributes('disabled')).toBeDefined()
    for (const value of ['gemini-*', 'gemini-?', '界'.repeat(86), 'gpt-image-1']) {
      await wrapper.get('[data-test="ccs-manual"]').setValue(value)
      expect(launch.attributes('disabled')).toBeDefined()
    }
    await wrapper.get('[data-test="ccs-manual"]').setValue('gemini-helium')
    await launch.trigger('click')
    expect(String(vi.mocked(window.open).mock.calls[0][0])).toContain('model=gemini-helium')
    wrapper.unmount()
  })

  it('offers no import for image-only keys', async () => {
    const wrapper = await openDialog([{ ...gpt, model_families: ['openai-image'] }])
    expect(wrapper.get('[role="dialog"]').text()).toContain('keys.ccsClientSelect.unsupported')
    expect(wrapper.find('[data-client]').exists()).toBe(false)
    expect(wrapper.find('[data-test="ccs-copy"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
