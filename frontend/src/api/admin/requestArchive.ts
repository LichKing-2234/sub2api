// Fork-only (LichKing-2234/sub2api): request archive settings API.
import { apiClient } from '../client'

export interface RequestArchiveConfig {
  enabled: boolean
  reuse_backup_s3: boolean
  bucket: string
  prefix: string
  retention_days: number
  endpoint: string
  region: string
  access_key_id: string
  secret_access_key?: string
  force_path_style: boolean
}

export interface RequestArchiveStatus {
  active: boolean
  note?: string
  bucket?: string
  prefix?: string
  retention_days: number
  captured: number
  uploaded_records: number
  uploaded_objects: number
  uploaded_bytes: number
  dropped_budget: number
  dropped_queue: number
  dropped_upload: number
  dropped_inactive: number
  encode_errors: number
  expired_objects: number
  queued_records: number
  reserved_bytes: number
  last_upload_at?: string
  last_error?: string
}

export interface RequestArchiveConfigResponse {
  config: RequestArchiveConfig
  secret_configured: boolean
  status: RequestArchiveStatus
}

export interface RequestArchiveTestResponse {
  ok: boolean
  message: string
}

export async function getRequestArchiveConfig(): Promise<RequestArchiveConfigResponse> {
  const { data } = await apiClient.get<RequestArchiveConfigResponse>('/admin/backups/request-archive')
  return data
}

export async function updateRequestArchiveConfig(config: RequestArchiveConfig): Promise<RequestArchiveConfig> {
  const { data } = await apiClient.put<RequestArchiveConfig>('/admin/backups/request-archive', config)
  return data
}

export async function testRequestArchiveConnection(config: RequestArchiveConfig): Promise<RequestArchiveTestResponse> {
  const { data } = await apiClient.post<RequestArchiveTestResponse>('/admin/backups/request-archive/test', config)
  return data
}

export const requestArchiveAPI = {
  getRequestArchiveConfig,
  updateRequestArchiveConfig,
  testRequestArchiveConnection,
}

export default requestArchiveAPI
