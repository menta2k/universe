import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import type { ProvisioningEvent, ProvisioningSession } from '../../src/api/types'
import SessionStateChip from '../../src/components/SessionStateChip.vue'
import SessionTimeline from '../../src/components/SessionTimeline.vue'

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

class MockEventSource {
  constructor() {}
  addEventListener(): void {}
  removeEventListener(): void {}
  close(): void {}
}

function baseSession(overrides: Partial<ProvisioningSession> = {}): ProvisioningSession {
  return {
    id: 's-1',
    machine_id: 'm-1',
    machine_name: 'node-01',
    machine_mac: 'aa:bb:cc:dd:ee:ff',
    profile_id: 'p-1',
    profile_version: 1,
    state: 'completed',
    started_at: '2026-07-18T10:00:00Z',
    ended_at: '2026-07-18T10:05:00Z',
    failure_phase: null,
    data_wipe_requested: false,
    ...overrides,
  }
}

function event(time: string, phase: string): ProvisioningEvent {
  return {
    time,
    session_id: 's-1',
    machine_mac: 'aa:bb:cc:dd:ee:ff',
    phase: phase as ProvisioningEvent['phase'],
    outcome: 'ok',
    detail: {},
  }
}

function mountTimeline(props: {
  session: ProvisioningSession | null
  timeline: readonly ProvisioningEvent[]
  evidence: Record<string, unknown>
}) {
  const vuetify = createVuetify({ components, directives })
  return mount(SessionTimeline, { props, global: { plugins: [vuetify] } })
}

describe('components/SessionTimeline', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('EventSource', MockEventSource)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders phase events ordered oldest-first regardless of input order', () => {
    const wrapper = mountTimeline({
      session: baseSession(),
      timeline: [
        event('2026-07-18T10:00:03Z', 'tftp_transfer'),
        event('2026-07-18T10:00:01Z', 'dhcp_discover'),
        event('2026-07-18T10:00:02Z', 'dhcp_ack'),
      ],
      evidence: {},
    })

    const text = wrapper.text()
    const first = text.indexOf('dhcp discover')
    const second = text.indexOf('dhcp ack')
    const third = text.indexOf('tftp transfer')
    expect(first).toBeGreaterThanOrEqual(0)
    expect(first).toBeLessThan(second)
    expect(second).toBeLessThan(third)
  })

  it('shows the evidence viewer for a failed session', () => {
    const wrapper = mountTimeline({
      session: baseSession({ state: 'failed', failure_phase: 'install_report' }),
      timeline: [event('2026-07-18T10:00:01Z', 'install_report')],
      evidence: { last_error: 'disk full' },
    })

    expect(wrapper.text()).toContain('Failure evidence')
    expect(wrapper.text()).toContain('disk full')
  })

  it('hides the evidence viewer for a completed session', () => {
    const wrapper = mountTimeline({
      session: baseSession({ state: 'completed' }),
      timeline: [event('2026-07-18T10:00:01Z', 'session_completed')],
      evidence: { note: 'ok' },
    })

    expect(wrapper.text()).not.toContain('Failure evidence')
  })

  it('renders a verify_report event as a pass/fail check list with details', () => {
    const verify: ProvisioningEvent = {
      ...event('2026-07-18T10:00:09Z', 'verify_report'),
      outcome: 'error',
      detail: {
        checks: [
          { name: 'ssh_listening', ok: true, detail: '' },
          { name: 'firewall_active', ok: false, detail: 'nftables.service inactive' },
        ],
        ssh_probe: { target: '10.0.0.10:22', ok: true },
      },
    }
    const wrapper = mountTimeline({
      session: baseSession({ state: 'failed', failure_phase: 'verify_report' }),
      timeline: [verify],
      evidence: {},
    })

    const items = wrapper.findAll('[data-test="verify-check"]')
    expect(items).toHaveLength(3)
    expect(items[0].text()).toContain('ssh_listening')
    expect(items[0].attributes('data-ok')).toBe('true')
    expect(items[1].text()).toContain('firewall_active')
    expect(items[1].text()).toContain('nftables.service inactive')
    expect(items[1].attributes('data-ok')).toBe('false')
    expect(items[2].text()).toContain('SSH probe')
    expect(items[2].text()).toContain('10.0.0.10:22')
    // The raw JSON dump is replaced by the list.
    expect(wrapper.text()).not.toContain('"checks"')
  })

  it('marks a session that wiped the data disk', () => {
    const wiped = mountTimeline({
      session: baseSession({ data_wipe_requested: true }),
      timeline: [],
      evidence: {},
    })
    expect(wiped.get('[data-testid="data-wipe-chip"]').text()).toBe('Data disk wiped')

    const kept = mountTimeline({ session: baseSession(), timeline: [], evidence: {} })
    expect(kept.find('[data-testid="data-wipe-chip"]').exists()).toBe(false)
  })

  it('shows the pinned image version for a cloud-image session', () => {
    const seed: ProvisioningEvent = {
      ...event('2026-07-18T10:00:02Z', 'seed_served'),
      detail: { os_family: 'ubuntu_cloud', image_version: '20261211' },
    }
    const wrapper = mountTimeline({
      session: baseSession({ state: 'verifying', ended_at: null }),
      timeline: [event('2026-07-18T10:00:01Z', 'ipxe_script'), seed],
      evidence: {},
    })
    expect(wrapper.get('[data-testid="image-version-chip"]').text()).toContain('20261211')
  })

  it('omits the image-version chip when no event carries one', () => {
    const wrapper = mountTimeline({
      session: baseSession(),
      timeline: [event('2026-07-18T10:00:01Z', 'ipxe_script')],
      evidence: {},
    })
    expect(wrapper.find('[data-testid="image-version-chip"]').exists()).toBe(false)
  })

  it('subscribes to live updates while verifying', () => {
    const wrapper = mountTimeline({
      session: baseSession({ state: 'verifying', ended_at: null }),
      timeline: [],
      evidence: {},
    })
    expect(wrapper.text()).toContain('Live')
  })
})

describe('components/SessionStateChip', () => {
  beforeEach(() => vi.stubGlobal('ResizeObserver', ResizeObserverStub))
  afterEach(() => vi.unstubAllGlobals())

  it('renders the verifying state as an info chip labelled Verifying', () => {
    const vuetify = createVuetify({ components, directives })
    const wrapper = mount(SessionStateChip, {
      props: { state: 'verifying' },
      global: { plugins: [vuetify] },
    })
    expect(wrapper.text()).toBe('Verifying')
    expect(wrapper.find('.v-chip').classes().join(' ')).toContain('text-info')
  })
})
