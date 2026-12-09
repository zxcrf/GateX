/**
 * 平台托管模式 (`gatex_managed_mode`, backend internal/gatex/managedmode): off by default. While on, members and team
 * administrators only use their keys: creating, changing and deleting their own keys, the display name and the other
 * self-service writes answer 403 GATEX_MANAGED_MODE. The platform administrator is not held, and team administrators
 * keep switching their members' keys.
 */
let managed = false

export const mockManagedMode = (): boolean => managed

export function setMockManagedMode(on: boolean): void {
  managed = on
}

export const MANAGED_MODE_REASON = 'GATEX_MANAGED_MODE'
/** managedmode.Refused(). */
export const MANAGED_MODE_MESSAGE = 'keys and account settings are managed by the platform administrator'
