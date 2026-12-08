// Fork-only (LichKing-2234/sub2api): strings of the request archive card, kept
// next to the component so the shared locale files need no fork edits.

const en = {
  title: 'Request archive',
  description:
    'Uploads every gateway request (headers and full body, credentials redacted) to object storage as zstd JSON Lines for offline analysis. Shares the S3 client with backups and takes effect on save — no restart needed.',
  enabled: 'Archive requests',
  reuseBackupS3: 'Reuse the backup S3 configuration above (different bucket/prefix only)',
  bucket: 'Bucket',
  bucketInherited: 'Leave empty to use the backup bucket',
  prefix: 'Key prefix',
  retentionDays: 'Retention (days, 0 keeps forever)',
  endpoint: 'Endpoint',
  region: 'Region',
  accessKeyId: 'Access Key ID',
  secretAccessKey: 'Secret Access Key',
  secretConfigured: 'Already configured, leave empty to keep',
  forcePathStyle: 'Force Path Style',
  statusActive: 'Archiving',
  statusInactive: 'Not archiving',
  statusCounts: '{records} requests in {objects} objects ({size}) uploaded since start',
  statusDropped: '{count} requests dropped (busy or upload failed)',
  lastUpload: 'Last upload: {time}',
  lastError: 'Last error: {error}',
  testConnection: 'Test Connection',
  testSuccess: 'S3 connection test successful',
  testFailed: 'S3 connection test failed',
  save: 'Save',
  loading: 'Loading...',
  saved: 'Request archive settings saved',
  networkError: 'Network error, please try again',
  stepUpNotEnabled: 'This operation requires two-factor authentication; enable TOTP first',
  stepUpAdminApiKeyForbidden: 'This operation cannot be performed with an admin API key',
}

export type RequestArchiveMessageKey = keyof typeof en

const zh: Record<RequestArchiveMessageKey, string> = {
  title: '请求归档',
  description:
    '开启后，每个网关请求（请求头和完整请求体，凭据已脱敏）以 zstd 压缩的 JSON Lines 上传到对象存储，供离线分析。与备份共用同一套 S3 客户端，保存后立即生效，无需重启。',
  enabled: '归档请求',
  reuseBackupS3: '复用上方备份的 S3 配置（只用不同的存储桶/前缀）',
  bucket: '存储桶',
  bucketInherited: '留空则沿用备份存储桶',
  prefix: 'Key 前缀',
  retentionDays: '保留天数（0 表示永久保留）',
  endpoint: 'Endpoint',
  region: '区域',
  accessKeyId: 'Access Key ID',
  secretAccessKey: 'Secret Access Key',
  secretConfigured: '已配置，留空则保持不变',
  forcePathStyle: '强制路径风格（Path Style）',
  statusActive: '正在归档',
  statusInactive: '未在归档',
  statusCounts: '启动以来已上传 {records} 个请求，{objects} 个对象（{size}）',
  statusDropped: '{count} 个请求未归档（繁忙或上传失败）',
  lastUpload: '最近上传：{time}',
  lastError: '最近错误：{error}',
  testConnection: '测试连接',
  testSuccess: 'S3 连接测试成功',
  testFailed: 'S3 连接测试失败',
  save: '保存',
  loading: '加载中...',
  saved: '请求归档配置已保存',
  networkError: '网络错误，请重试',
  stepUpNotEnabled: '此操作需要两步验证，请先启用 TOTP',
  stepUpAdminApiKeyForbidden: '管理员 API Key 不能执行此操作',
}

export function requestArchiveMessage(
  locale: string,
  key: RequestArchiveMessageKey,
  params?: Record<string, string | number>,
): string {
  let text = (locale.toLowerCase().startsWith('zh') ? zh : en)[key]
  for (const [name, value] of Object.entries(params ?? {})) {
    text = text.split(`{${name}}`).join(String(value))
  }
  return text
}
