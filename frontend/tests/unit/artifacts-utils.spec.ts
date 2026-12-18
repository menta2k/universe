import { describe, expect, it } from 'vitest'

import { ApiError } from '../../src/api/http'
import type { ProvisioningEvent } from '../../src/api/types'
import {
  composeFetchErrorText,
  describeLastFetch,
  describeMediaVerify,
  updatePackageFields,
} from '../../src/utils/artifacts'

function mediaEvent(outcome: 'ok' | 'error', detail: Record<string, unknown>): ProvisioningEvent {
  return {
    time: '2026-12-18T10:00:00Z',
    session_id: null,
    machine_mac: '',
    phase: 'media_verify',
    outcome,
    detail,
  }
}

describe('utils/artifacts (lifecycle media)', () => {
  it('explains Compose fetch failures', () => {
    expect(
      composeFetchErrorText(new ApiError('hash mismatch', 400, undefined, 'SIGNATURE_INVALID')),
    ).toMatch(/^Hash mismatch: .*SHA256SUMS/)
    expect(
      composeFetchErrorText(
        new ApiError('SHA256SUMS unreachable', 502, undefined, 'UPSTREAM_UNAVAILABLE'),
      ),
    ).toBe('Upstream unavailable: SHA256SUMS unreachable')
    expect(
      composeFetchErrorText(
        new ApiError('invalid', 422, { version: 'must look like 5.8.1' }, 'VALIDATION_FAILED'),
      ),
    ).toBe('Version: must look like 5.8.1')
    expect(composeFetchErrorText(new ApiError('boom', 500))).toBe('boom')
    expect(composeFetchErrorText('nope')).toBe('Fetch failed')
  })

  it('describes the last Flatcar or Compose fetch', () => {
    expect(describeLastFetch({ channel: 'beta', version: '4116.1.0', state: 'in_progress' })).toBe(
      'Flatcar beta 4116.1.0: already downloading',
    )
    expect(describeLastFetch({ version: '5.8.1', state: 'already_present', sha256: 'x' })).toBe(
      'Compose 5.8.1: already stored',
    )
  })

  it('labels an uploaded pinned file by its kind when the event names no file', () => {
    expect(
      describeMediaVerify(mediaEvent('ok', { kind: 'compose_sysext', version: '5.8.1' })),
    ).toBe('Compose sysext (5.8.1): verified')
    expect(
      describeMediaVerify(
        mediaEvent('error', {
          kind: 'flatcar_update',
          version: '4081.2.0',
          error: 'hash mismatch',
        }),
      ),
    ).toBe('Update payload (4081.2.0): hash mismatch')
    expect(describeMediaVerify(mediaEvent('error', {}))).toBe('file: verification failed')
  })

  it('lists the Nebraska package fields with exact values to copy', () => {
    const fields = updatePackageFields({
      version: '4081.2.0',
      channel: 'stable',
      url: '',
      filename: 'flatcar-amd64-4081.2.0.gz',
      size: 2048,
      hash: 'h',
      sha256: 's',
      published: false,
    })
    expect(fields.map((f) => f.key)).toEqual([
      'version',
      'channel',
      'url',
      'filename',
      'size',
      'hash',
      'sha256',
    ])
    expect(fields.find((f) => f.key === 'size')).toMatchObject({ value: '2048', note: '2 KiB' })
  })
})
