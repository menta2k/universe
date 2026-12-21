/**
 * ScriptService client (005): store/version/publish/withdraw bash scripts,
 * assign them to a host or group, and read the execution audit. All calls go
 * through the shared http helper and the standard response envelope.
 */
import { request } from './http'
import type {
  Assignment,
  AssignmentRerunRule,
  AssignmentTargetKind,
  AssignmentVersionMode,
  Execution,
  ExecutionOutcome,
  HostGroup,
  Script,
} from './types'

const BASE = '/api/v1/scripts'

export interface CreateScriptInput {
  readonly name: string
  readonly description?: string
  readonly content: string
}

export interface SaveVersionInput {
  readonly content: string
}

export interface CreateAssignmentInput {
  readonly target_kind: AssignmentTargetKind
  readonly target_id: string
  readonly version_mode: AssignmentVersionMode
  readonly pinned_version?: number
  readonly rerun_rule?: AssignmentRerunRule
}

export interface ExecutionFilters {
  readonly machine_id?: string
  readonly script_id?: string
  readonly outcome?: ExecutionOutcome
}

export function listScripts(): Promise<readonly Script[]> {
  return request<readonly Script[]>(BASE)
}

export function getScript(id: string): Promise<Script> {
  return request<Script>(`${BASE}/${id}`)
}

export function createScript(input: CreateScriptInput): Promise<Script> {
  return request<Script>(BASE, { method: 'POST', body: input })
}

export function saveVersion(id: string, input: SaveVersionInput): Promise<Script> {
  return request<Script>(`${BASE}/${id}`, { method: 'PUT', body: input })
}

export function getVersion(
  id: string,
  version: number,
): Promise<{ readonly version: number; readonly content: string }> {
  return request(`${BASE}/${id}/versions/${version}`)
}

export function publishVersion(id: string, version: number): Promise<Script> {
  return request<Script>(`${BASE}/${id}/versions/${version}/publish`, { method: 'POST' })
}

export function withdrawVersion(id: string, version: number): Promise<Script> {
  return request<Script>(`${BASE}/${id}/versions/${version}/withdraw`, { method: 'POST' })
}

export function listAssignments(id: string): Promise<readonly Assignment[]> {
  return request<readonly Assignment[]>(`${BASE}/${id}/assignments`)
}

export function createAssignment(id: string, input: CreateAssignmentInput): Promise<Assignment> {
  return request<Assignment>(`${BASE}/${id}/assignments`, { method: 'POST', body: input })
}

export function revokeAssignment(id: string, assignmentId: string): Promise<void> {
  return request<void>(`${BASE}/${id}/assignments/${assignmentId}`, { method: 'DELETE' })
}

export function listExecutions(filters: ExecutionFilters = {}): Promise<readonly Execution[]> {
  return request<readonly Execution[]>('/api/v1/executions', { query: { ...filters } })
}

export function listMachineExecutions(machineId: string): Promise<readonly Execution[]> {
  return request<readonly Execution[]>(`/api/v1/machines/${machineId}/executions`)
}

const GROUPS = '/api/v1/host-groups'

export interface CreateGroupInput {
  readonly name: string
  readonly members?: readonly string[]
}

export function listGroups(): Promise<readonly HostGroup[]> {
  return request<readonly HostGroup[]>(GROUPS)
}

export function createGroup(input: CreateGroupInput): Promise<HostGroup> {
  return request<HostGroup>(GROUPS, { method: 'POST', body: input })
}

export function setGroupMembers(id: string, members: readonly string[]): Promise<HostGroup> {
  return request<HostGroup>(`${GROUPS}/${id}/members`, { method: 'PUT', body: { members } })
}
