/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { AppService } from './app.service'
import { SandboxService } from './sandbox/services/sandbox.service'
import { BadRequestError } from './exceptions/bad-request.exception'

// 0G: a deployment may have no default snapshot (DEFAULT_SNAPSHOT empty).
describe('DEFAULT_SNAPSHOT', () => {
  const saved = process.env.DEFAULT_SNAPSHOT

  afterEach(() => {
    if (saved === undefined) {
      delete process.env.DEFAULT_SNAPSHOT
    } else {
      process.env.DEFAULT_SNAPSHOT = saved
    }
  })

  it.each([
    ['   ', ''],
    [' daytonaio/sandbox:0.5.0-slim ', 'daytonaio/sandbox:0.5.0-slim'],
  ])('reads %p as %p', async (raw, expected) => {
    process.env.DEFAULT_SNAPSHOT = raw
    await jest.isolateModulesAsync(async () => {
      const { configuration } = await import('./config/configuration')
      expect(configuration.defaultSnapshot).toBe(expected)
    })
  })
})

describe('without a default snapshot', () => {
  it.each([[undefined], ['']])('creates none at boot (%p)', async (configured) => {
    const app = Object.create(AppService.prototype)
    app.logger = { log: jest.fn(), error: jest.fn() }
    app.configService = { get: () => configured, getOrThrow: () => configured }
    app.organizationService = { findPersonal: jest.fn() }
    app.snapshotService = { getSnapshotByName: jest.fn(), createFromPull: jest.fn() }

    await app.initializeDefaultSnapshot()

    expect(app.organizationService.findPersonal).not.toHaveBeenCalled()
    expect(app.snapshotService.createFromPull).not.toHaveBeenCalled()
  })

  it('still creates the configured one', async () => {
    const app = Object.create(AppService.prototype)
    app.logger = { log: jest.fn(), error: jest.fn() }
    app.configService = { get: () => 'daytonaio/sandbox:0.5.0-slim' }
    app.organizationService = { findPersonal: async () => ({ id: 'admin-org' }) }
    app.snapshotService = {
      getSnapshotByName: async () => {
        throw new Error('not found')
      },
      createFromPull: jest.fn(async () => undefined),
    }

    await app.initializeDefaultSnapshot()

    expect(app.snapshotService.createFromPull).toHaveBeenCalledWith(
      { id: 'admin-org' },
      { name: 'daytonaio/sandbox:0.5.0-slim', imageName: 'daytonaio/sandbox:0.5.0-slim' },
      true,
    )
  })

  it.each([[undefined], [''], ['  ']])('refuses a sandbox create that names no snapshot (%p)', async (snapshot) => {
    const sandboxes = Object.create(SandboxService.prototype)
    sandboxes.getValidatedOrDefaultRegion = async () => ({ id: 'region-1' })
    sandboxes.configService = { get: () => '', getOrThrow: () => '' }

    await expect(sandboxes.createFromSnapshot({ snapshot }, { id: 'org-1' })).rejects.toThrow(
      new BadRequestError('Specify a snapshot: this deployment has no default snapshot'),
    )
  })
})
