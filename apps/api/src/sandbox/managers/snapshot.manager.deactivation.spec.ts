/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SnapshotManager } from './snapshot.manager'

// 0G: SNAPSHOT_DEACTIVATION_ENABLED=false switches the deactivation cron off.
describe('SnapshotManager.deactivateOldSnapshots', () => {
  function manager(enabled: boolean | undefined) {
    const conditions: string[] = []
    const qb: any = {
      leftJoin: () => qb,
      where: (sql: string) => (conditions.push(sql), qb),
      andWhere: (sql: string) => (conditions.push(sql), qb),
      take: () => qb,
      getMany: async () => [],
    }
    const m = Object.create(SnapshotManager.prototype)
    m.activeJobs = new Set()
    m.logger = { debug: jest.fn(), log: jest.fn(), warn: jest.fn(), error: jest.fn() }
    m.redisLockProvider = { lock: jest.fn(async () => true), unlock: async () => undefined }
    m.configService = { get: (key: string) => (key === 'snapshotDeactivationEnabled' ? enabled : undefined) }
    m.snapshotRepository = { createQueryBuilder: jest.fn(() => qb) }
    return { m, conditions }
  }

  it('when switched off, looks for nothing to deactivate', async () => {
    const { m } = manager(false)
    await m.deactivateOldSnapshots()
    expect(m.logger.error).not.toHaveBeenCalled()
    expect(m.redisLockProvider.lock).not.toHaveBeenCalled()
    expect(m.snapshotRepository.createQueryBuilder).not.toHaveBeenCalled()
  })

  it.each([[true], [undefined]])('with %p, runs Daytona’s query unchanged', async (enabled) => {
    const { m, conditions } = manager(enabled)
    await m.deactivateOldSnapshots()
    expect(m.logger.error).not.toHaveBeenCalled()
    expect(m.snapshotRepository.createQueryBuilder).toHaveBeenCalled()
    expect(conditions.join('\n')).toContain('COALESCE(org."snapshot_deactivation_timeout_minutes", 20160)')
  })
})
