<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { useI18n } from 'vue-i18n'
import { useConnectorLabel } from '@/composables/useConnectorLabel'
import {
  listDataSources,
  deleteDataSource,
  triggerSync,
  pauseDataSource,
  resumeDataSource,
  type DataSource,
  type SyncResultDetail,
} from '@/api/datasource'
import { humanizeCron, relativeTime } from '@/utils/cronHumanize'
import DataSourceEditorDialog from './DataSourceEditorDialog.vue'
import WecomDriveDialog from './WecomDriveDialog.vue'
import DataSourceSyncLogs from './DataSourceSyncLogs.vue'
import DataSourceTypeIcon from './DataSourceTypeIcon.vue'
import { useAuthStore } from '@/stores/auth'
import { useAssistantDataChange } from '@/utils/assistantDataChange'

const props = defineProps<{ kbId: string }>()
const emit = defineEmits<{ (e: 'count', value: number): void }>()
const { t } = useI18n()
const authStore = useAuthStore()

// 后端 /datasource 的 list/logs 是 Viewer+，但所有写操作（POST/PUT/DELETE
// 以及 sync/pause/resume/validate）都是 Admin+。低权限用户保留只读视图，
// 增删改和触发同步全部隐藏，而不是按下去再撞 403。
const canManageDataSource = computed(() => authStore.hasRole('admin'))

const dataSources = ref<DataSource[]>([])
const loading = ref(false)
const editorVisible = ref(false)
const wecomVisible = ref(false)
const editingDs = ref<DataSource | null>(null)
const logsVisible = ref(false)
const logsDsId = ref('')
const logsDsName = ref('')
const pollTimer = ref<number | null>(null)
let disposed = false

function stopPolling() {
  if (pollTimer.value !== null) {
    window.clearTimeout(pollTimer.value)
    pollTimer.value = null
  }
}

function schedulePolling(delay = 3000) {
  stopPolling()
  if (disposed) return
  pollTimer.value = window.setTimeout(() => {
    loadList(true)
  }, delay)
}

async function loadList(silent = false) {
  if (!silent) loading.value = true
  try {
    const res = await listDataSources(props.kbId)
    dataSources.value = res?.data || res || []
    if (editingDs.value) {
      const updated = dataSources.value.find(d => d.id === editingDs.value?.id)
      if (updated) editingDs.value = updated
    }
    emit('count', dataSources.value.length)

    const hasRunningSync = dataSources.value.some(ds => ds.latest_sync_log?.status === 'running')
    schedulePolling(hasRunningSync ? 3000 : 15000)
  } catch (e: any) {
    console.error(e)
  } finally {
    if (!silent) loading.value = false
  }
}

function openCreate() {
  editingDs.value = null
  editorVisible.value = true
}

function openEdit(ds: DataSource) {
  editingDs.value = ds
  if (ds.type === 'wecom_drive_im') wecomVisible.value = true
  else editorVisible.value = true
}

function openWecom() { editingDs.value = null; wecomVisible.value = true }

function openLogs(ds: DataSource) {
  logsDsId.value = ds.id
  logsDsName.value = ds.name
  logsVisible.value = true
}

async function removeDataSource(ds: DataSource) {
  try {
    await deleteDataSource(ds.id)
    MessagePlugin.success(t('datasource.deleteSuccess'))
    await loadList()
  } catch (e: any) {
    MessagePlugin.error(e?.message || e?.error || t('datasource.deleteFailed'))
  }
}

async function handleSync(ds: DataSource) {
  try {
    await triggerSync(ds.id)
    MessagePlugin.success(t('datasource.syncTriggered'))
    await loadList(true)
    if (ds.type === 'wecom_drive_im') openLogs(ds)
  } catch (e: any) {
    MessagePlugin.error(e?.message || e?.error || t('datasource.syncFailed'))
  }
}

async function handlePause(ds: DataSource) {
  try {
    await pauseDataSource(ds.id)
    MessagePlugin.success(t('datasource.paused'))
    loadList()
  } catch (e: any) {
    MessagePlugin.error(e?.message || e?.error || t('datasource.pauseFailed'))
  }
}

async function handleResume(ds: DataSource) {
  try {
    await resumeDataSource(ds.id, ds.type)
    MessagePlugin.success(t('datasource.resumed'))
    loadList()
  } catch (e: any) {
    MessagePlugin.error(ds.type === 'wecom_drive' && e?.$httpStatus === 429
      ? t('datasource.wecomDrive.rateLimited')
      : e?.message || e?.error || t('datasource.resumeFailed'))
  }
}

function statusLabel(status: string) {
  return t(`datasource.status.${status}`)
}

// Shared with DataSourceTypeIcon: the icon's alt text and this subtitle have to
// name a connector the same way. The helper moved to a composable because the
// inline `t(key) || type` it replaced never fell back — vue-i18n echoes the key
// back for a missing message — so a connector with no translation (the registry
// ships several) rendered as "datasource.connector.github".
const { connectorLabel: baseConnectorLabel } = useConnectorLabel()

function syncModeLabel(mode: string) {
  return t(`datasource.syncMode.${mode}`)
}

function connectorLabel(type: string) {
  if (type === 'wecom_drive_im') return '企业微信微盘（IM自动同步）'
  return baseConnectorLabel(type)
}
function scheduleLabel(cron: string) {
  const daily = cron.match(/^CRON_TZ=Asia\/Shanghai 0 (\d+) (\d+) \* \* \*$/)
  if (daily) return `每天 ${daily[2].padStart(2, '0')}:${daily[1].padStart(2, '0')}（北京时间）`
  if (cron.startsWith('CRON_TZ=Asia/Shanghai ')) return humanizeCron(cron.replace('CRON_TZ=Asia/Shanghai ', ''), t) + '（北京时间）'
  return humanizeCron(cron, t)
}

function lastSyncTime(ds: DataSource) {
  return relativeTime(ds.last_sync_at, t)
}

function lastSyncFullTime(ds: DataSource) {
  if (!ds.last_sync_at) return ''
  return new Date(ds.last_sync_at).toLocaleString()
}

function syncResultPills(ds: DataSource) {
  const log = ds.latest_sync_log
  if (!log) return []
  const pills: { text: string; cls: string }[] = []
  if (log.items_created > 0) pills.push({ text: `新增 ${log.items_created} 份`, cls: 'created' })
  if (log.items_updated > 0) pills.push({ text: `更新 ${log.items_updated} 份`, cls: 'updated' })
  if (log.items_deleted > 0) pills.push({ text: `-${log.items_deleted}`, cls: 'deleted' })
  if (log.items_failed > 0) pills.push({ text: `${log.items_failed} ${t('datasource.logMetric.failed')}`, cls: 'failed' })
  if (log.items_skipped > 0) pills.push({ text: ds.type === 'wecom_drive_im' ? `未变化 ${log.items_skipped} 份` : `${log.items_skipped} ${t('datasource.logMetric.skipped')}`, cls: 'skipped' })
  return pills
}

function recentDocuments(ds: DataSource) {
  return ds.latest_sync_log?.result?.items || []
}

function documentResult(item: NonNullable<SyncResultDetail['items']>[number]) {
  if (item.status === 'failed') return '失败'
  if (item.status === 'syncing') return '正在入库'
  if (item.status === 'parsing') return '正在解析'
  if (item.action === 'unchanged') return '未变化，已可用'
  if (item.action === 'created') return '新增，解析完成'
  if (item.action === 'updated') return '更新，解析完成'
  return item.status
}

function lastSyncStatusLabel(ds: DataSource) {
  const log = ds.latest_sync_log
  if (!log) return '--'
  return t(`datasource.logStatus.${log.status}`)
}

function isSyncRunning(ds: DataSource) {
  return ds.latest_sync_log?.status === 'running'
}

function onEditorSaved() {
  editorVisible.value = false
  loadList()
}

onMounted(loadList)
watch(logsVisible, (open, wasOpen) => {
  if (!open && wasOpen) void loadList(true)
})
useAssistantDataChange(() => { void loadList(true) }, { areas: ['data_source'] })
onBeforeUnmount(() => { disposed = true; stopPolling() })
</script>

<template>
  <div class="ds-settings">
    <div class="section-header">
      <h2>{{ t('datasource.title') }}</h2>
      <p class="section-description">{{ t('datasource.description') }}</p>
      <t-button v-if="canManageDataSource" variant="outline" style="margin-top:16px" @click="openWecom">添加企业微信微盘</t-button>
    </div>

    <t-loading :loading="loading" size="small" class="ds-list-loading">
      <div
        v-if="!loading && dataSources.length === 0 && !canManageDataSource"
        class="empty-state"
      >
        <t-empty :description="t('datasource.empty')" />
      </div>

      <div v-else-if="!loading" class="ds-grid">
        <component
          :is="canManageDataSource && ds.type !== 'wecom_drive_im' ? 'button' : 'div'"
          v-for="ds in dataSources"
          :key="ds.id"
          :type="canManageDataSource && ds.type !== 'wecom_drive_im' ? 'button' : undefined"
          :class="['ds-card', `ds-card--${ds.type}`, { 'ds-card--clickable': canManageDataSource && ds.type !== 'wecom_drive_im' }]"
          @click="canManageDataSource && ds.type !== 'wecom_drive_im' ? openEdit(ds) : undefined"
        >
          <div class="ds-card__badge">
            <DataSourceTypeIcon :type="ds.type" variant="badge" />
          </div>
          <div class="ds-card__body">
            <div class="ds-card__header">
              <h3 class="ds-card__title" :title="ds.name">{{ ds.name }}</h3>
              <div class="ds-card__actions" @click.stop>
                <t-dropdown trigger="click" :min-column-width="140" attach="body">
                  <t-button
                    variant="text"
                    shape="square"
                    size="small"
                    class="ds-card__action-btn"
                    @click.stop
                  >
                    <template #icon><t-icon name="ellipsis" /></template>
                  </t-button>
                  <template #dropdown>
                    <t-dropdown-menu>
                      <t-dropdown-item v-if="canManageDataSource" @click="openEdit(ds)">
                        <t-icon name="edit" /> {{ t('datasource.edit') }}
                      </t-dropdown-item>
                      <t-dropdown-item
                        v-if="canManageDataSource"
                        :disabled="isSyncRunning(ds)"
                        @click="handleSync(ds)"
                      >
                        <t-icon name="refresh" :class="{ 'ds-icon-spin': isSyncRunning(ds) }" />
                        {{ isSyncRunning(ds) ? t('datasource.logStatus.running') : t('datasource.syncNow') }}
                      </t-dropdown-item>
                      <t-dropdown-item @click="openLogs(ds)">
                        <t-icon name="root-list" /> {{ t('datasource.logs') }}
                      </t-dropdown-item>
                      <t-dropdown-item
                        v-if="canManageDataSource && ds.status === 'active'"
                        @click="handlePause(ds)"
                      >
                        <t-icon name="pause-circle" /> {{ t('datasource.pause') }}
                      </t-dropdown-item>
                      <t-dropdown-item
                        v-else-if="canManageDataSource && ds.status === 'paused'"
                        @click="handleResume(ds)"
                      >
                        <t-icon name="play-circle" /> {{ t('datasource.resume') }}
                      </t-dropdown-item>
                      <t-dropdown-item
                        v-if="canManageDataSource"
                        theme="error"
                        class="ds-dropdown-delete-item"
                      >
                        <t-popconfirm
                          :content="t('datasource.deleteConfirm')"
                          :confirm-btn="{ content: t('datasource.delete'), theme: 'danger' }"
                          :cancel-btn="{ content: t('common.cancel') }"
                          placement="left"
                          attach="body"
                          @confirm="removeDataSource(ds)"
                        >
                          <span class="ds-dropdown-delete-trigger" @click.stop>
                            <t-icon name="delete" />
                            <span>{{ t('datasource.delete') }}</span>
                          </span>
                        </t-popconfirm>
                      </t-dropdown-item>
                    </t-dropdown-menu>
                  </template>
                </t-dropdown>
              </div>
            </div>
            <p class="ds-card__subtitle">
              {{ connectorLabel(ds.type) }} · {{ syncModeLabel(ds.sync_mode) }}
              <span class="ds-card__sep">·</span>
              <span class="ds-card__status" :class="`ds-card__status--${ds.status}`">
                <span class="ds-status-dot" aria-hidden="true" />
                {{ statusLabel(ds.status) }}
              </span>
            </p>
            <p class="ds-card__detail">
              {{ scheduleLabel(ds.sync_schedule) }}
              <span class="ds-card__sep">·</span>
              <t-tooltip :content="lastSyncFullTime(ds)" :disabled="!lastSyncFullTime(ds)">
                <span>{{ lastSyncTime(ds) || '--' }}</span>
              </t-tooltip>
              <template v-if="ds.latest_sync_log">
                <span class="ds-card__sep">·</span>
                <span
                  class="ds-card__sync-result"
                  :class="`ds-card__sync-result--${ds.latest_sync_log.status}`"
                >
                  {{ lastSyncStatusLabel(ds) }}
                </span>
                <span
                  v-for="pill in syncResultPills(ds)"
                  :key="pill.cls"
                  class="ds-card__metric"
                >{{ pill.text }}</span>
              </template>
            </p>
            <div v-if="ds.error_message" class="ds-card__error">
              <t-icon name="error-circle-filled" size="14px" />
              <span>{{ ds.error_message }}</span>
            </div>
            <template v-if="ds.type === 'wecom_drive_im'">
              <div v-if="ds.latest_sync_log" class="wecom-recent">
                <div class="wecom-recent__heading">
                  <strong>最近同步的文档</strong>
                  <span>{{ ds.latest_sync_log.result?.trigger === 'schedule' ? '定时同步' : '手动同步' }} · {{ new Date(ds.latest_sync_log.started_at).toLocaleString() }}</span>
                </div>
                <div v-for="item in recentDocuments(ds).slice(0, 3)" :key="item.external_id" class="wecom-recent__document">
                  <router-link v-if="item.knowledge_id" :to="{ path: `/platform/knowledge-bases/${kbId}`, query: { knowledge_id: item.knowledge_id } }" target="_blank" :title="item.path">{{ item.title }}</router-link>
                  <span v-else>{{ item.title }}</span>
                  <span :class="{ 'wecom-result--failed': item.status === 'failed' }">{{ documentResult(item) }}</span>
                  <div v-if="item.error" class="wecom-recent__error">{{ item.error }}</div>
                </div>
                <p v-if="!recentDocuments(ds).length" class="wecom-recent__hint">{{ isSyncRunning(ds) ? '正在读取目录，文档明细将随进度更新。' : '本次没有文档明细，可在同步记录中查看任务结果。' }}</p>
                <p v-if="recentDocuments(ds).length > 3" class="wecom-recent__hint">共 {{ recentDocuments(ds).length }} 份文档，在「同步记录」中查看全部。</p>
                <p v-if="ds.latest_sync_log.result?.discovery" class="wecom-recent__hint">已确认目录内 {{ ds.latest_sync_log.result.discovery.matched }} 份，其中补搜找回 {{ ds.latest_sync_log.result.discovery.recovered }} 份。搜索不保证目录清单完整，范围核对情况见「同步记录」。</p>
              </div>
              <div class="wecom-actions" @click.stop>
                <t-button variant="outline" @click="openLogs(ds)"><template #icon><t-icon name="root-list" /></template>同步记录</t-button>
                <t-button v-if="canManageDataSource" theme="primary" :disabled="isSyncRunning(ds)" @click="handleSync(ds)"><template #icon><t-icon name="refresh" /></template>{{ isSyncRunning(ds) ? '同步中' : '立即同步' }}</t-button>
                <t-button v-if="canManageDataSource" variant="text" @click="openEdit(ds)">配置目录与时间</t-button>
              </div>
            </template>
          </div>
        </component>

        <button
          v-if="canManageDataSource"
          type="button"
          class="ds-card ds-card--add"
          @click="openCreate"
        >
          <span class="ds-card--add__icon" aria-hidden="true">
            <t-icon name="add" />
          </span>
          <span class="ds-card--add__label">{{ t('datasource.add') }}</span>
        </button>
      </div>
    </t-loading>

    <WecomDriveDialog v-model:visible="wecomVisible" :kb-id="kbId" :data-source="editingDs" @saved="onEditorSaved" />
    <DataSourceEditorDialog
      v-model:visible="editorVisible"
      :kb-id="kbId"
      :data-source="editingDs"
      @refresh="loadList(true)"
      @saved="onEditorSaved"
    />

    <DataSourceSyncLogs
      v-model:visible="logsVisible"
      :data-source-id="logsDsId"
      :data-source-name="logsDsName"
      :knowledge-base-id="kbId"
    />
  </div>
</template>

<style scoped lang="less">
@import './datasource-surface.less';
.ds-settings {
  width: 100%;
}

.section-header {
  margin-bottom: 28px;

  h2 {
    font-size: var(--app-text-3xl);
    font-weight: 600;
    color: var(--td-text-color-primary);
    margin: 0 0 8px 0;
  }

  .section-description {
    font-size: var(--app-text-base);
    color: var(--td-text-color-secondary);
    margin: 0;
    line-height: 1.6;
  }
}

.ds-list-loading {
  min-height: 120px;
}

.empty-state {
  padding: 32px 0;
}

.ds-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 12px;

  .ds-card--add {
    width: 100%;
    height: 100%;
  }
}

.ds-card {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  .ds-surface-card();
  text-align: left;
  font: inherit;
  color: inherit;
  min-width: 0;

  &--clickable {
    cursor: pointer;
    width: 100%;
    .ds-surface-card--interactive();
  }

  &--add {
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 8px;
    min-height: 68px;
    border-style: dashed;
    background: transparent;
    color: var(--td-text-color-placeholder);
    cursor: pointer;
    width: 100%;

    &:hover,
    &:focus-visible {
      color: var(--td-brand-color);
      border-color: var(--td-brand-color);
      background: color-mix(in srgb, var(--td-brand-color) 6%, transparent);
      box-shadow: none;
    }

    &:focus-visible {
      outline: 2px solid var(--td-brand-color);
      outline-offset: 2px;
    }

    &__icon {
      display: flex;
      align-items: center;
      justify-content: center;
      width: 32px;
      height: 32px;
      border-radius: var(--app-radius-md);
      background: color-mix(in srgb, var(--td-brand-color) 10%, transparent);
      color: var(--td-brand-color);
      font-size: var(--app-text-2xl);
    }

    &__label {
      font-size: var(--app-text-md);
      font-weight: 500;
      line-height: 1.4;
    }
  }

  &__badge {
    flex-shrink: 0;
    width: 36px;
    height: 36px;
    border-radius: 9px;
    display: flex;
    align-items: center;
    justify-content: center;
    margin-top: 1px;
    font-size: var(--app-text-lg);
    font-weight: 600;
    letter-spacing: 0.02em;
    background: color-mix(in srgb, var(--td-brand-color) 12%, transparent);
    color: #07c05f;
    overflow: hidden;
  }

  &--feishu .ds-card__badge,
  &--notion .ds-card__badge,
  &--yuque .ds-card__badge,
  &--ima .ds-card__badge,
  &--rss .ds-card__badge {
    background: var(--td-bg-color-container);
    box-shadow: inset 0 0 0 1px var(--td-component-stroke);
  }

  &__body {
    flex: 1;
    min-width: 0;
  }

  &__header {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  &__title {
    flex: 1;
    min-width: 0;
    margin: 0;
    font-size: var(--app-text-base);
    font-weight: 600;
    line-height: 1.4;
    color: var(--td-text-color-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__subtitle {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
    margin: 2px 0 0;
    font-size: var(--app-text-sm);
    line-height: 1.5;
    color: var(--td-text-color-secondary);
    min-width: 0;
  }

  &__status {
    display: inline-flex;
    align-items: center;
    gap: 4px;

    &--active {
      color: var(--td-success-color);
    }

    &--paused {
      color: var(--td-warning-color);
    }

    &--error {
      color: var(--td-error-color);
    }
  }

  &__detail {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
    margin: 4px 0 0;
    font-size: var(--app-text-sm);
    line-height: 1.45;
    color: var(--td-text-color-placeholder);
    min-width: 0;
  }

  &__sync-result {
    font-weight: 500;
    color: var(--td-text-color-secondary);

    &--success {
      color: var(--td-success-color);
    }

    &--failed {
      color: var(--td-error-color);
    }

    &--running {
      color: var(--td-brand-color);
    }

    &--partial {
      color: var(--td-warning-color);
    }
  }

  &__metric {
    font-size: var(--app-text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--td-text-color-disabled);
  }

  &__sep {
    color: var(--td-text-color-disabled);
    user-select: none;
  }

  &__error {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    margin-top: 8px;
    padding: 8px 10px;
    border-radius: var(--app-radius-sm);
    background: var(--td-error-color-1);
    color: var(--td-error-color);
    font-size: var(--app-text-sm);
    line-height: 1.45;
    text-align: left;
  }

  &__actions {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: 2px;
    margin-left: auto;
  }

  &__action-btn {
    flex-shrink: 0;
    padding: 2px;
    opacity: 0;
    color: var(--td-text-color-placeholder);
    transition: opacity var(--app-motion-fast) ease, color var(--app-motion-fast) ease;

    &:hover,
    &:focus-visible {
      background: var(--td-bg-color-secondarycontainer);
      color: var(--td-text-color-primary);
    }
  }

  &:hover .ds-card__action-btn,
  &:focus-within .ds-card__action-btn,
  &__actions:focus-within .ds-card__action-btn {
    opacity: 1;
  }
}

.ds-status-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

.ds-card--wecom_drive_im {
  grid-column: 1 / -1;
  .ds-card__action-btn { opacity: 1; }
  .ds-card__metric { color: var(--td-text-color-secondary); }
}
.wecom-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 16px; }
.wecom-recent { margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--td-border-level-1-color); }
.wecom-recent__heading { display: flex; flex-wrap: wrap; gap: 6px 14px; font-size: var(--app-text-md); margin-bottom: 8px; }
.wecom-recent__heading > span, .wecom-recent__hint { color: var(--td-text-color-secondary); font-size: var(--app-text-sm); }
.wecom-recent__document { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 4px 16px; padding: 6px 0; font-size: var(--app-text-md); overflow-wrap: anywhere; }
.wecom-recent__document > a { color: var(--td-brand-color); text-decoration: none; }
.wecom-recent__document > a:hover { text-decoration: underline; }
.wecom-recent__document > span:last-child { color: var(--td-text-color-secondary); }
.wecom-recent__document .wecom-result--failed, .wecom-recent__error { color: var(--td-error-color); }
.wecom-recent__error { flex-basis: 100%; }

.ds-icon-spin {
  animation: wk-spin 1s linear infinite;
}

:deep(.t-dropdown__item.ds-dropdown-delete-item) {
  border-top: 1px solid var(--td-component-stroke);
  margin-top: 4px;
  padding-top: 4px;

  .t-popup__reference {
    display: block;
    width: 100%;
  }
}

.ds-dropdown-delete-trigger {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  cursor: pointer;
  line-height: 22px;
}
</style>
