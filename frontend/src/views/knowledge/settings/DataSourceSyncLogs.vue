<script setup lang="ts">
import { ref, watch, computed, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { getSyncLogs, type SyncLog, type SyncItemError, type SyncDeletedItem, type SyncDocumentResult } from '@/api/datasource'
import AssistantActionButton from '@/components/assistant/AssistantActionButton.vue'

const props = defineProps<{
  dataSourceId: string
  dataSourceName?: string
  knowledgeBaseId?: string
}>()
const visible = defineModel<boolean>('visible', { default: false })
const { t } = useI18n()

const logs = ref<SyncLog[]>([])
const loading = ref(false)
const loadingMore = ref(false)
const hasMore = ref(false)
const expandedId = ref('')
const detailTabs = ref<Record<string, 'all' | 'synced' | 'failed'>>({})
const pageSize = 50
const loadError = ref('')
let requestSeq = 0
let pollTimer: ReturnType<typeof setTimeout> | undefined
function stopPolling() { if (pollTimer && typeof clearTimeout === 'function') clearTimeout(pollTimer); pollTimer = undefined }
onBeforeUnmount(stopPolling)
const stages: Record<string, string> = { queued: '等待执行', reading: '搜索并核对微盘文件', syncing: '同步文档', parsing: '等待解析可用', finished: '处理结束' }
const itemStates: Record<string, string> = { syncing: '正在入库', parsing: '正在解析', ready: '已入库', unchanged: '未变化', failed: '失败' }
const actions: Record<string, string> = { read: '读取', created: '新增', updated: '更新', unchanged: '未变化' }

async function fetchLogs(reset = true, silent = false) {
  if (!props.dataSourceId) return

  stopPolling()
  const dataSourceId = props.dataSourceId
  const request = ++requestSeq
  const isCurrent = () => (
    request === requestSeq
    && visible.value
    && props.dataSourceId === dataSourceId
  )

  if (reset && !silent) {
    loading.value = true
    loadingMore.value = false
  } else if (!reset) {
    loadingMore.value = true
  }

  try {
    const offset = reset ? 0 : logs.value.length
    const res = await getSyncLogs(dataSourceId, pageSize, offset)
    if (!isCurrent()) return
    const items = res?.data || res || []
    const previousLatestId = logs.value[0]?.id
    if (reset && silent) {
      const incomingIds = new Set(items.map((item: SyncLog) => item.id))
      logs.value = [...items, ...logs.value.filter(item => !incomingIds.has(item.id))]
    } else {
      logs.value = reset ? items : [...logs.value, ...items]
      hasMore.value = items.length === pageSize
    }
    loadError.value = ''
    if ((reset && !silent) || (silent && previousLatestId !== items[0]?.id)) expandedId.value = items[0]?.id || ''
  } catch { loadError.value = '同步记录刷新失败，请重试' }

  if (!isCurrent()) return
  if (reset) {
    loading.value = false
  } else {
    loadingMore.value = false
  }
  if (visible.value && typeof setTimeout === 'function') pollTimer = setTimeout(() => fetchLogs(true, true), logs.value.some(log => log.status === 'running') ? 3000 : 15000)
}

watch([visible, () => props.dataSourceId], ([v, dataSourceId], [, previousDataSourceId]) => {
  requestSeq++
  stopPolling()
  loading.value = false
  loadingMore.value = false
  if (dataSourceId !== previousDataSourceId) {
    logs.value = []
    hasMore.value = false
    detailTabs.value = {}
  }
  if (!v) return
  expandedId.value = ''
  void fetchLogs(true)
}, { flush: 'sync' })

function toggleExpand(id: string) {
  expandedId.value = expandedId.value === id ? '' : id
}

function getDetailTab(logId: string): 'all' | 'synced' | 'failed' {
  return detailTabs.value[logId] || 'all'
}

function setDetailTab(logId: string, tab: 'all' | 'synced' | 'failed') {
  detailTabs.value[logId] = tab
}

function loadMore() {
  if (loading.value || loadingMore.value || !hasMore.value) return
  fetchLogs(false)
}

// --- Stats ---
const stats = computed(() => {
  const total = logs.value.length
  const success = logs.value.filter(l => l.status === 'success').length
  const failed = logs.value.filter(l => l.status === 'failed' || l.status === 'partial').length
  const totalItems = logs.value.reduce((acc, l) => acc + (l.items_created || 0) + (l.items_updated || 0), 0)
  return { total, success, failed, totalItems }
})

// --- Helpers ---
function statusColor(status: string) {
  switch (status) {
    case 'success': return 'var(--td-success-color)'
    case 'running': return 'var(--td-brand-color)'
    case 'failed': return 'var(--td-error-color)'
    case 'partial': return 'var(--td-warning-color)'
    default: return 'var(--td-text-color-placeholder)'
  }
}

function formatTime(ts: string | null) {
  if (!ts) return '--'
  const d = new Date(ts)
  if (isNaN(d.getTime())) return '--'
  return d.toLocaleString(undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}

function formatDate(ts: string | null) {
  if (!ts) return ''
  const d = new Date(ts)
  if (isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

function formatHourMin(ts: string | null) {
  if (!ts) return ''
  const d = new Date(ts)
  if (isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function duration(log: SyncLog) {
  if (!log.started_at || !log.finished_at) return '--'
  const ms = new Date(log.finished_at).getTime() - new Date(log.started_at).getTime()
  if (ms < 0) return '--'
  if (ms < 1000) return `<1s`
  const sec = Math.round(ms / 1000)
  if (sec < 60) return `${sec}s`
  return `${Math.floor(sec / 60)}m${sec % 60}s`
}

function hasPills(log: SyncLog) {
  return log.items_created > 0 || log.items_updated > 0 || log.items_deleted > 0 || log.items_skipped > 0 || log.items_failed > 0
}

// Cap the per-item lists so a sync with thousands of documents stays responsive;
// the true counts always come from items_created/updated/failed.
const FAILED_ITEMS_CAP = 50
const SYNCED_ITEMS_CAP = 100

function syncedItems(log: SyncLog): SyncDocumentResult[] {
  return (log.result?.items || [])
    .filter(item => item.status !== 'failed')
    .slice(0, SYNCED_ITEMS_CAP)
}

function syncedTotalCount(log: SyncLog): number {
  const fromItems = (log.result?.items || []).filter(item => item.status !== 'failed').length
  const fromCounters = (log.items_created || 0) + (log.items_updated || 0) + (log.items_skipped || 0)
  return Math.max(fromItems, fromCounters)
}

function failedItems(log: SyncLog): SyncItemError[] {
  const errors = log.result?.errors || []
  if (errors.length > 0) {
    return errors.slice(0, FAILED_ITEMS_CAP)
  }
  // Fallback for connectors (e.g. wecom_drive_im) that store failures on result.items
  const fromItems = (log.result?.items || [])
    .filter(item => item.status === 'failed')
    .map(item => ({
      title: item.path || item.title,
      message: item.error || '',
    }))
  return fromItems.slice(0, FAILED_ITEMS_CAP)
}

function deletedItems(log: SyncLog): SyncDeletedItem[] {
  return (log.result?.deleted_items || []).slice(0, FAILED_ITEMS_CAP)
}

function deletedItemsCount(log: SyncLog): number {
  return Math.max(log.items_deleted || 0, (log.result?.deleted_items || []).length)
}

function formatDeletedItem(item: SyncDeletedItem): string {
  const title = (item.title || '').trim()
  const id = (item.external_id || item.source_resource_id || '').trim()
  if (title && id && title !== id) return `${title} (${id})`
  return title || id
}

function resolveErrorReason(e: SyncItemError): string {
  if (e.code) {
    const key = `datasource.syncError.${e.code}`
    const localised = t(key, (e.params || {}) as Record<string, unknown>)
    return localised === key ? (e.message || e.code) : localised
  }
  const msg = (e.message || '').trim()
  // Translate legacy bare WeCom API error strings in older sync logs
  if (msg.includes('WeCom API error 640008')) {
    const key = 'datasource.syncError.wecom_drive_doc_not_joined'
    const localised = t(key)
    return localised === key ? '机器人创建者暂未加入该在线文档（640008），请先打开/加入文档后重试。' : localised
  }
  if (msg.includes('WeCom API error 640459')) {
    const key = 'datasource.syncError.wecom_drive_daily_limit_exceeded'
    const localised = t(key)
    return localised === key ? '当前用户通过机器人读取在线文档内容已超过当日最大次数限制（640459），请次日重试。' : localised
  }
  if (msg.includes('WeCom API error 850003')) {
    const key = 'datasource.syncError.wecom_drive_auth_expired'
    const localised = t(key)
    return localised === key ? '企业微信能力授权已过期或不可用（850003），请在机器人授权管理中续期。' : localised
  }
  if (msg.includes('WeCom API error 850005')) {
    const key = 'datasource.syncError.wecom_drive_rate_limited'
    const localised = t(key)
    return localised === key ? '超过企业微信机器人接口调用频率限制（850005），系统稍后将自动重试。' : localised
  }
  return msg
}

// Render one failure sample. The backend sends a stable i18n `code` (+ params)
// so the reason is localised to the viewer's language; `message` is the fallback
// for old logs / codes this client doesn't know. The document title is kept
// separate and prefixed as "title — reason".
function formatSyncError(e: SyncItemError): string {
  const reason = resolveErrorReason(e)
  return e.title ? (reason ? `${e.title} — ${reason}` : e.title) : reason
}

function failureReasonSummary(log: SyncLog): { reason: string; count: number }[] {
  const counts = new Map<string, number>()
  const list = log.result?.errors?.length ? log.result.errors : failedItems(log)
  for (const e of list) {
    const reason = resolveErrorReason(e) || '同步失败'
    counts.set(reason, (counts.get(reason) || 0) + 1)
  }
  return Array.from(counts.entries())
    .map(([reason, count]) => ({ reason, count }))
    .sort((a, b) => b.count - a.count)
    .slice(0, 5)
}

function previewItems(log: SyncLog): { title: string; label: string; isFailed: boolean }[] {
  const out: { title: string; label: string; isFailed: boolean }[] = []
  for (const item of syncedItems(log).slice(0, 2)) {
    out.push({
      title: item.title || item.path,
      label: actions[item.action] || item.action,
      isFailed: false,
    })
  }
  for (const err of failedItems(log).slice(0, Math.max(1, 3 - out.length))) {
    out.push({
      title: err.title || '文档',
      label: '失败',
      isFailed: true,
    })
  }
  return out.slice(0, 3)
}

// Group logs by date
const groupedLogs = computed(() => {
  const groups: { date: string; logs: SyncLog[] }[] = []
  let currentDate = ''
  for (const log of logs.value) {
    const d = formatDate(log.started_at)
    if (d !== currentDate) {
      currentDate = d
      groups.push({ date: d, logs: [] })
    }
    groups[groups.length - 1].logs.push(log)
  }
  return groups
})
</script>

<template>
  <t-drawer
    v-model:visible="visible"
    size="740px"
    placement="right"
    attach="body"
    :z-index="2500"
    :footer="false"
    :close-btn="true"
    destroy-on-close
    class="ds-logs-drawer"
  >
    <template #header>
      <div class="logs-drawer-header">
        <div class="logs-drawer-title-group">
          <t-icon name="history" class="logs-drawer-icon" />
          <span class="logs-drawer-title">
            {{ props.dataSourceName ? `${t('datasource.syncHistory')} · ${props.dataSourceName}` : t('datasource.syncHistory') }}
          </span>
        </div>
        <t-button
          size="small"
          variant="outline"
          :loading="loading"
          class="logs-refresh-btn"
          @click="fetchLogs(true)"
        >
          <template #icon><t-icon name="refresh" /></template>
          刷新记录
        </t-button>
      </div>
    </template>

    <t-alert v-if="loadError" theme="warning" :message="loadError" class="logs-alert" />
    <div v-if="loading" class="logs-loading"><t-loading /></div>

    <div v-else-if="logs.length === 0" class="logs-empty">
      <t-icon name="root-list" size="40px" />
      <p>{{ t('datasource.noLogs') }}</p>
    </div>

    <template v-else>
      <!-- Summary -->
      <div class="logs-summary">
        <div class="summary-stat">
          <span class="stat-num">{{ stats.total }}</span>
          <span class="stat-label">已加载记录</span>
        </div>
        <div class="summary-stat">
          <span class="stat-num success">{{ stats.success }}</span>
          <span class="stat-label">{{ t('datasource.logSummary.success') }}</span>
        </div>
        <div class="summary-stat">
          <span class="stat-num error">{{ stats.failed }}</span>
          <span class="stat-label">异常 / 部分失败</span>
        </div>
        <div class="summary-stat">
          <span class="stat-num">{{ stats.totalItems }}</span>
          <span class="stat-label">新增 / 更新文档</span>
        </div>
      </div>

      <!-- Timeline grouped by date -->
      <div class="timeline">
        <div v-for="group in groupedLogs" :key="group.date" class="timeline-group">
          <div class="timeline-date">{{ group.date }}</div>

          <div
            v-for="log in group.logs"
            :key="log.id"
            class="timeline-item"
            :class="{ 'timeline-item--expanded': expandedId === log.id }"
          >
            <!-- Dot -->
            <div class="tl-dot-col">
              <span class="tl-dot" :style="{ background: statusColor(log.status) }" />
            </div>

            <!-- Content -->
            <div class="tl-content">
              <div class="tl-card-head" @click="toggleExpand(log.id)">
                <div class="tl-header">
                  <span v-if="log.result?.trigger" class="tl-trigger">
                    {{ log.result.trigger === 'manual' ? '手动同步' : '定时同步' }}
                  </span>
                  <span class="tl-status" :style="{ color: statusColor(log.status) }">
                    <t-icon v-if="log.status === 'running'" name="loading" size="13px" class="tl-status-spin" />
                    {{ t(`datasource.logStatus.${log.status}`) }}
                  </span>
                  <span class="tl-time">{{ formatHourMin(log.started_at) }}</span>
                  <span v-if="log.finished_at" class="tl-duration">{{ duration(log) }}</span>
                  <t-button
                    variant="text"
                    size="small"
                    class="tl-expand"
                    :aria-expanded="expandedId === log.id"
                    @click.stop="toggleExpand(log.id)"
                  >
                    {{ expandedId === log.id ? '收起明细' : '查看文档明细' }}
                  </t-button>
                </div>

                <!-- Pills -->
                <div v-if="hasPills(log)" class="tl-pills">
                  <span v-if="log.items_created > 0" class="pill created">新增 {{ log.items_created }} 份</span>
                  <span v-if="log.items_updated > 0" class="pill updated">更新 {{ log.items_updated }} 份</span>
                  <span v-if="log.items_deleted > 0" class="pill deleted">删除 {{ log.items_deleted }} 份</span>
                  <span v-if="log.items_skipped > 0" class="pill skipped">未变化 {{ log.items_skipped }} 份</span>
                  <span v-if="log.items_failed > 0" class="pill failed">失败 {{ log.items_failed }} 份</span>
                </div>

                <!-- Collapsed document preview -->
                <div v-if="expandedId !== log.id && previewItems(log).length" class="tl-document-preview">
                  <div v-for="(p, idx) in previewItems(log)" :key="idx" class="tl-preview-row">
                    <span class="tl-preview-tag" :class="{ 'tl-preview-tag--failed': p.isFailed }">{{ p.label }}</span>
                    <span class="tl-preview-title" :title="p.title">{{ p.title }}</span>
                  </div>
                </div>
              </div>

              <!-- Expanded -->
              <div v-if="expandedId === log.id" class="tl-detail" @click.stop>
                <div v-if="log.result?.discovery" class="discovery-summary">
                  <strong>搜索范围核对</strong>
                  <div>已请求 {{ log.result.discovery.queries }} 次，发现 {{ log.result.discovery.found }} 份不同文件；确认位于配置目录 {{ log.result.discovery.matched }} 份，其中补搜找回 {{ log.result.discovery.recovered }} 份。</div>
                  <div v-if="log.result.discovery.keywords?.length">补搜关键词：{{ log.result.discovery.keywords.join('、') }}</div>
                  <div v-if="log.result.discovery.unlocated">{{ log.result.discovery.unlocated }} 份搜索结果仍无法确认所在目录，未导入；这些文件不一定属于本同步目录。</div>
                  <div v-if="log.result.discovery.lookup_limit_reached">名称复查已达到本次上限，请补充关键词后重试。</div>
                  <div v-if="!log.result.discovery.complete">搜索不保证目录清单完整。“成功”仅表示已发现的文档处理成功，请结合微盘实际目录核对。</div>
                </div>

                <!-- Metadata grid -->
                <div class="detail-meta-grid">
                  <div class="detail-meta-item">
                    <span class="detail-label">{{ t('datasource.logDetail.startTime') }}</span>
                    <span class="detail-value">{{ formatTime(log.started_at) }}</span>
                  </div>
                  <div class="detail-meta-item">
                    <span class="detail-label">{{ t('datasource.logDetail.endTime') }}</span>
                    <span class="detail-value">{{ formatTime(log.finished_at) }}</span>
                  </div>
                  <div v-if="log.items_total > 0" class="detail-meta-item">
                    <span class="detail-label">{{ t('datasource.logMetric.total') }}</span>
                    <span class="detail-value">{{ log.items_total }} 份</span>
                  </div>
                  <div v-if="log.result?.stage" class="detail-meta-item">
                    <span class="detail-label">当前阶段</span>
                    <span class="detail-value">{{ stages[log.result.stage] || log.result.stage }}</span>
                  </div>
                </div>

                <!-- Failure summary + top reasons -->
                <div v-if="log.items_failed > 0 || log.error_message" class="tl-error-box">
                  <div class="tl-error-head">
                    <span class="tl-error-summary">
                      {{ log.items_failed > 0 ? t('datasource.logDetail.docsFailedSummary', { n: log.items_failed }) : log.error_message }}
                    </span>
                    <AssistantActionButton
                      v-if="log.status === 'failed' || log.status === 'partial' || log.items_failed > 0"
                      :label="t('assistant.actions.diagnose')"
                      :query="t('assistant.prompts.syncFailure', { source: props.dataSourceName || props.dataSourceId, id: props.dataSourceId, log: log.id })"
                      :selection="{
                        field: t('datasource.syncHistory'),
                        text: JSON.stringify({
                          data_source_id: props.dataSourceId,
                          sync_log_id: log.id,
                          status: log.status,
                          started_at: log.started_at,
                          items_total: log.items_total,
                          items_failed: log.items_failed,
                          error_message: log.error_message.slice(0, 1000),
                          error_samples: failedItems(log).slice(0, 5).map(e => formatSyncError(e).slice(0, 300)),
                        }, null, 2),
                      }"
                    />
                  </div>
                  <div v-if="failureReasonSummary(log).length" class="reason-summary-list">
                    <div v-for="(entry, idx) in failureReasonSummary(log)" :key="idx" class="reason-summary-item">
                      <span class="reason-summary-text">{{ entry.reason }}</span>
                      <span class="reason-summary-count">样本 {{ entry.count }} 份</span>
                    </div>
                  </div>
                </div>

                <!-- Filter tabs for synced / failed docs -->
                <div v-if="syncedItems(log).length || failedItems(log).length" class="doc-filter-bar">
                  <button
                    type="button"
                    class="doc-filter-tab"
                    :class="{ active: getDetailTab(log.id) === 'all' }"
                    @click="setDetailTab(log.id, 'all')"
                  >
                    全部明细
                  </button>
                  <button
                    type="button"
                    class="doc-filter-tab"
                    :class="{ active: getDetailTab(log.id) === 'synced' }"
                    @click="setDetailTab(log.id, 'synced')"
                  >
                    已同步文档 ({{ syncedTotalCount(log) }})
                  </button>
                  <button
                    type="button"
                    class="doc-filter-tab"
                    :class="{ active: getDetailTab(log.id) === 'failed' }"
                    @click="setDetailTab(log.id, 'failed')"
                  >
                    失败文档 ({{ log.items_failed || failedItems(log).length }})
                  </button>
                </div>

                <!-- Synced documents section -->
                <div
                  v-if="(getDetailTab(log.id) === 'all' || getDetailTab(log.id) === 'synced') && syncedItems(log).length"
                  class="doc-section"
                >
                  <div class="doc-section-title doc-section-title--synced">
                    已同步文档（展示 {{ syncedItems(log).length }} / 共 {{ syncedTotalCount(log) }} 份）
                  </div>
                  <div class="doc-list">
                    <div
                      v-for="(item, idx) in syncedItems(log)"
                      :key="item.external_id || `${item.title}-${idx}`"
                      class="sync-doc-row"
                    >
                      <div class="sync-doc-main">
                        <span class="doc-action-badge" :class="`doc-action-badge--${item.action || 'created'}`">
                          {{ actions[item.action] || item.action || '已同步' }}
                        </span>
                        <div class="sync-doc-info">
                          <div class="sync-doc-title" :title="item.title">{{ item.title || item.path }}</div>
                          <div v-if="item.path && item.path !== item.title" class="sync-doc-path" :title="item.path">
                            {{ item.path }}
                          </div>
                        </div>
                      </div>
                      <div class="sync-doc-side">
                        <span class="sync-doc-state">{{ itemStates[item.status] || item.status }}</span>
                        <router-link
                          v-if="item.knowledge_id && knowledgeBaseId"
                          :to="{ path: `/platform/knowledge-bases/${knowledgeBaseId}`, query: { knowledge_id: item.knowledge_id } }"
                          target="_blank"
                          class="document-link"
                        >
                          查看文档
                        </router-link>
                      </div>
                    </div>
                  </div>
                  <div v-if="syncedTotalCount(log) > syncedItems(log).length" class="doc-list-more">
                    另有 {{ syncedTotalCount(log) - syncedItems(log).length }} 份已同步文档未展开，可前往知识库文档列表查看
                  </div>
                </div>

                <!-- Failed documents section -->
                <div
                  v-if="(getDetailTab(log.id) === 'all' || getDetailTab(log.id) === 'failed') && failedItems(log).length"
                  class="doc-section"
                >
                  <div class="doc-section-title doc-section-title--failed">
                    {{ t('datasource.logDetail.failedItems') }}（展示 {{ failedItems(log).length }} / 共 {{ log.items_failed || failedItems(log).length }} 份）
                  </div>
                  <div class="doc-list">
                    <div v-for="(e, i) in failedItems(log)" :key="i" class="failed-doc-row">
                      <div class="failed-doc-title" :title="e.title || formatSyncError(e)">
                        {{ e.title || '未命名文档' }}
                      </div>
                      <div class="failed-doc-reason">
                        {{ resolveErrorReason(e) || e.message || '同步失败' }}
                      </div>
                    </div>
                  </div>
                  <div v-if="log.items_failed > failedItems(log).length" class="doc-list-more">
                    {{ t('datasource.logDetail.failedItemsMore', { n: (log.items_failed - failedItems(log).length) }) }}
                  </div>
                </div>

                <!-- Empty detail hint for legacy running/historical logs without per-doc payload -->
                <div
                  v-if="!syncedItems(log).length && !failedItems(log).length && (log.items_total > 0 || log.items_failed > 0)"
                  class="doc-empty-hint"
                >
                  {{ log.status === 'running' ? '正在采集文档明细，请稍候自动刷新…' : '该历史记录未保存逐篇文档明细，请重新同步一次以查看完整文档与失败原因。' }}
                </div>

                <!-- Per-item source deletions -->
                <div v-if="deletedItems(log).length" class="tl-deleted">
                  <div class="tl-deleted-title">
                    {{ t('datasource.logDetail.deletedItems') }} ({{ deletedItemsCount(log) }})
                  </div>
                  <div
                    v-for="(item, i) in deletedItems(log)"
                    :key="i"
                    class="tl-deleted-item"
                    :title="formatDeletedItem(item)"
                  >
                    {{ formatDeletedItem(item) }}
                  </div>
                  <div v-if="deletedItemsCount(log) > deletedItems(log).length" class="tl-deleted-more">
                    {{ t('datasource.logDetail.deletedItemsMore', { n: (deletedItemsCount(log) - deletedItems(log).length) }) }}
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>

        <div class="logs-load-more">
          <t-button
            v-if="hasMore"
            variant="outline"
            block
            :loading="loadingMore"
            @click="loadMore"
          >
            {{ t('common.loadMore') }}
          </t-button>
          <span v-else class="logs-load-more-text">{{ t('common.noMoreData') }}</span>
        </div>
      </div>
    </template>
  </t-drawer>
</template>

<style scoped>
.logs-alert {
  margin-bottom: 12px;
}

.logs-loading {
  text-align: center;
  padding: 64px 0;
}

.logs-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 80px 0;
  color: var(--td-text-color-placeholder);
  font-size: var(--app-text-md);
  gap: 12px;
}

/* --- Header --- */
.logs-drawer-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  width: 100%;
  padding-right: 28px;
}

.logs-drawer-title-group {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.logs-drawer-icon {
  color: var(--td-brand-color);
  font-size: 18px;
  flex-shrink: 0;
}

.logs-drawer-title {
  font-size: var(--app-text-xl);
  font-weight: 600;
  color: var(--td-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.logs-refresh-btn {
  flex-shrink: 0;
}

/* --- Summary --- */
.logs-summary {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
  padding-bottom: 16px;
  margin-bottom: 14px;
  border-bottom: 1px solid var(--td-border-level-1-color);
}

.summary-stat {
  text-align: center;
  padding: 12px 8px;
  border-radius: var(--app-radius-lg);
  background: var(--td-bg-color-secondarycontainer);
  border: 1px solid var(--td-border-level-1-color);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.stat-num {
  font-size: 22px;
  font-weight: 700;
  color: var(--td-text-color-primary);
  line-height: 1.2;
  font-variant-numeric: tabular-nums;
}

.stat-num.success { color: var(--td-success-color); }
.stat-num.error { color: var(--td-error-color); }

.stat-label {
  font-size: var(--app-text-xs);
  color: var(--td-text-color-secondary);
}

/* --- Timeline --- */
.timeline {
  display: flex;
  flex-direction: column;
}

.timeline-group {
  margin-bottom: 10px;
}

.timeline-date {
  font-size: var(--app-text-xs);
  font-weight: 600;
  color: var(--td-text-color-placeholder);
  padding: 6px 0 8px 24px;
  position: sticky;
  top: 0;
  background: var(--td-bg-color-container);
  z-index: 2;
  letter-spacing: 0.4px;
}

.timeline-item {
  display: flex;
  position: relative;
  margin-bottom: 10px;
}

.tl-dot-col {
  display: flex;
  flex-direction: column;
  align-items: center;
  width: 24px;
  flex-shrink: 0;
  position: relative;
}

.tl-dot-col::before {
  content: '';
  position: absolute;
  top: 0;
  bottom: -10px;
  left: 50%;
  width: 1.5px;
  background: var(--td-border-level-1-color);
  transform: translateX(-50%);
}

.timeline-group:last-child .timeline-item:last-child .tl-dot-col::before {
  bottom: 50%;
}

.tl-dot {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  flex-shrink: 0;
  position: relative;
  z-index: 1;
  margin-top: 16px;
  box-shadow: 0 0 0 4px var(--td-bg-color-container);
}

.tl-content {
  flex: 1;
  min-width: 0;
  border: 1px solid var(--td-border-level-1-color);
  border-radius: var(--app-radius-lg);
  background: var(--td-bg-color-container);
  transition: border-color var(--app-motion-base) ease, box-shadow var(--app-motion-base) ease;
}

.timeline-item--expanded .tl-content {
  border-color: var(--td-component-border);
  box-shadow: 0 2px 10px rgba(15, 23, 42, 0.04);
}

.tl-card-head {
  padding: 12px 14px;
  cursor: pointer;
}

.tl-card-head:hover {
  background: var(--td-bg-color-secondarycontainer);
  border-radius: var(--app-radius-lg);
}

.tl-header {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.tl-trigger {
  font-size: var(--app-text-xs);
  color: var(--td-text-color-secondary);
  background: var(--td-bg-color-component);
  padding: 1px 6px;
  border-radius: var(--app-radius-xs);
}

.tl-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--app-text-md);
  font-weight: 600;
}

.tl-status-spin {
  animation: ds-logs-spin 1.1s linear infinite;
}

@keyframes ds-logs-spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}

.tl-time {
  font-size: var(--app-text-sm);
  color: var(--td-text-color-placeholder);
  font-variant-numeric: tabular-nums;
}

.tl-duration {
  font-size: var(--app-text-xs);
  font-weight: 500;
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
  background: var(--td-bg-color-component);
  padding: 1px 6px;
  border-radius: var(--app-radius-xs);
}

.tl-expand {
  margin-left: auto;
}

/* --- Pills --- */
.tl-pills {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}

.pill {
  font-size: var(--app-text-xs);
  padding: 2px 8px;
  border-radius: var(--app-radius-xs);
  font-weight: 500;
  line-height: 18px;
  font-variant-numeric: tabular-nums;
}

.pill.created { background: var(--td-success-color-1); color: var(--td-success-color); }
.pill.updated { background: var(--td-brand-color-light); color: var(--td-brand-color); }
.pill.deleted { background: var(--td-warning-color-1); color: var(--td-warning-color); }
.pill.skipped { background: var(--td-bg-color-component); color: var(--td-text-color-secondary); }
.pill.failed { background: var(--td-error-color-1); color: var(--td-error-color); }

/* --- Collapsed preview --- */
.tl-document-preview {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px dashed var(--td-border-level-1-color);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.tl-preview-row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--app-text-xs);
  color: var(--td-text-color-secondary);
  min-width: 0;
}

.tl-preview-tag {
  flex-shrink: 0;
  padding: 0 5px;
  border-radius: 3px;
  background: var(--td-success-color-1);
  color: var(--td-success-color);
}

.tl-preview-tag--failed {
  background: var(--td-error-color-1);
  color: var(--td-error-color);
}

.tl-preview-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* --- Expanded detail --- */
.tl-detail {
  padding: 12px 14px 14px;
  border-top: 1px solid var(--td-border-level-1-color);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.discovery-summary {
  padding: 10px 12px;
  background: var(--td-warning-color-light);
  border-radius: var(--app-radius-sm);
  font-size: var(--app-text-sm);
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.detail-meta-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px 16px;
  padding: 8px 12px;
  border-radius: var(--app-radius-sm);
  background: var(--td-bg-color-secondarycontainer);
}

.detail-meta-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  font-size: var(--app-text-xs);
  line-height: 20px;
}

.detail-label {
  color: var(--td-text-color-placeholder);
  flex-shrink: 0;
}

.detail-value {
  color: var(--td-text-color-primary);
  font-variant-numeric: tabular-nums;
  text-align: right;
}

/* --- Error summary box --- */
.tl-error-box {
  padding: 10px 12px;
  border-radius: var(--app-radius-md);
  background: var(--td-error-color-1);
  border: 1px solid var(--td-error-color-3);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.tl-error-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.tl-error-summary {
  color: var(--td-error-color);
  font-size: var(--app-text-sm);
  font-weight: 600;
  word-break: break-word;
}

.reason-summary-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: 6px;
  border-top: 1px dashed var(--td-error-color-3);
}

.reason-summary-item {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  font-size: var(--app-text-xs);
  line-height: 1.5;
  color: var(--td-text-color-primary);
}

.reason-summary-text {
  flex: 1;
  min-width: 0;
  word-break: break-word;
}

.reason-summary-count {
  flex-shrink: 0;
  color: var(--td-error-color);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

/* --- Filter bar --- */
.doc-filter-bar {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.doc-filter-tab {
  border: 1px solid var(--td-border-level-2-color);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-secondary);
  font-size: var(--app-text-xs);
  padding: 4px 10px;
  border-radius: 999px;
  cursor: pointer;
  transition: all 0.15s ease;
}

.doc-filter-tab:hover {
  border-color: var(--td-brand-color);
  color: var(--td-brand-color);
}

.doc-filter-tab.active {
  background: var(--td-brand-color-light);
  border-color: var(--td-brand-color);
  color: var(--td-brand-color);
  font-weight: 600;
}

/* --- Document sections --- */
.doc-section {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.doc-section-title {
  font-size: var(--app-text-xs);
  font-weight: 600;
}

.doc-section-title--synced {
  color: var(--td-success-color);
}

.doc-section-title--failed {
  color: var(--td-error-color);
}

.doc-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 320px;
  overflow-y: auto;
  padding-right: 4px;
}

.sync-doc-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 10px;
  border-radius: var(--app-radius-sm);
  border: 1px solid var(--td-border-level-1-color);
  background: var(--td-bg-color-container);
}

.sync-doc-main {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
  flex: 1;
}

.doc-action-badge {
  flex-shrink: 0;
  font-size: 11px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 3px;
  line-height: 18px;
  margin-top: 1px;
}

.doc-action-badge--created {
  background: var(--td-success-color-1);
  color: var(--td-success-color);
}

.doc-action-badge--updated {
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
}

.doc-action-badge--unchanged,
.doc-action-badge--read {
  background: var(--td-bg-color-component);
  color: var(--td-text-color-secondary);
}

.sync-doc-info {
  min-width: 0;
  flex: 1;
}

.sync-doc-title {
  font-size: var(--app-text-sm);
  font-weight: 500;
  color: var(--td-text-color-primary);
  word-break: break-word;
  line-height: 1.4;
}

.sync-doc-path {
  font-size: var(--app-text-xs);
  color: var(--td-text-color-placeholder);
  word-break: break-all;
  margin-top: 2px;
}

.sync-doc-side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 2px;
  flex-shrink: 0;
}

.sync-doc-state {
  font-size: 11px;
  color: var(--td-text-color-secondary);
}

.document-link {
  color: var(--td-brand-color);
  font-size: var(--app-text-xs);
  text-decoration: none;
}

.document-link:hover {
  text-decoration: underline;
}

.failed-doc-row {
  padding: 8px 10px;
  border-radius: var(--app-radius-sm);
  border: 1px solid var(--td-border-level-1-color);
  border-left: 3px solid var(--td-error-color);
  background: var(--td-bg-color-container);
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.failed-doc-title {
  font-size: var(--app-text-sm);
  font-weight: 500;
  color: var(--td-text-color-primary);
  word-break: break-word;
  line-height: 1.4;
}

.failed-doc-reason {
  font-size: var(--app-text-xs);
  color: var(--td-error-color);
  line-height: 1.5;
  word-break: break-word;
}

.doc-list-more,
.doc-empty-hint {
  font-size: var(--app-text-xs);
  color: var(--td-text-color-placeholder);
  padding: 4px 2px;
}

/* --- Deleted items --- */
.tl-deleted {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.tl-deleted-title {
  font-size: var(--app-text-xs);
  font-weight: 600;
  color: var(--td-warning-color);
}

.tl-deleted-item {
  font-size: var(--app-text-xs);
  line-height: 1.5;
  color: var(--td-text-color-secondary);
  padding: 3px 8px;
  border-left: 2px solid var(--td-warning-color-3);
  background: var(--td-bg-color-container);
  word-break: break-word;
}

.tl-deleted-more {
  font-size: var(--app-text-xs);
  color: var(--td-text-color-placeholder);
  padding: 2px 8px;
}

.logs-load-more {
  padding: 12px 0 4px;
  text-align: center;
}

.logs-load-more-text {
  font-size: var(--app-text-sm);
  color: var(--td-text-color-placeholder);
}
</style>

<style>
/* Non-scoped overrides because attach="body" teleports the drawer out of component scope. */
.t-drawer.ds-logs-drawer .t-drawer__header {
  padding: 16px 20px;
  border-bottom: 1px solid var(--td-border-level-1-color);
}

.t-drawer.ds-logs-drawer .t-drawer__body {
  padding: 16px 20px 24px;
}

.t-drawer.ds-logs-drawer .t-drawer__close-btn {
  top: 16px;
  right: 16px;
}
</style>
