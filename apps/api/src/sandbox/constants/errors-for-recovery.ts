/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

// Substrings in an error message that should trigger an automatic restore
export const RECOVERY_ERROR_SUBSTRINGS: string[] = ['Can not connect to the Docker daemon']

// Substrings that indicate the API should recover by archiving and restoring from backup
// rather than delegating to the runner for an in-place fix.
const API_RECOVERABLE_SUBSTRINGS: string[] = [
  'timeout while creating',
  'timeout while starting',
  'timeout while pulling',
  'job timed out',
]

export function isApiRecoverableError(errorReason: string | null | undefined): boolean {
  if (!errorReason) {
    return false
  }
  const lower = errorReason.toLowerCase()
  return API_RECOVERABLE_SUBSTRINGS.some((s) => lower.includes(s))
}

// Whether the runner answered that it does not have the container of this sandbox.
export function isContainerGoneError(errorReason: string | null | undefined, sandboxId: string): boolean {
  return Boolean(errorReason?.toLowerCase().includes(`no such container: ${sandboxId.toLowerCase()}`))
}

// What a registry answers when it does not hold the image that it was asked for.
const NOT_IN_REGISTRY_SUBSTRINGS: string[] = ['manifest unknown', 'name unknown', ': not found']

// Every other failure (the registry is away, the runner did not answer in time) says nothing about the image.
export function isNotInRegistryError(errorReason: string | null | undefined): boolean {
  const lower = errorReason?.toLowerCase() ?? ''
  return NOT_IN_REGISTRY_SUBSTRINGS.some((s) => lower.includes(s))
}
