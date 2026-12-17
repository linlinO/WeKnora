<template>
  <main class="ops-workspaces-page">
    <aside class="workspace-sidebar">
      <header class="sidebar-header">
        <div class="sidebar-title-row">
          <div>
            <h1>运维项目目录</h1>
            <p class="sidebar-sub" :title="workspaceRoot">按 &lt;项目&gt;/&lt;群会话&gt; 持久化历史记录</p>
          </div>
          <t-button variant="text" size="small" :loading="loadingTree" @click="loadTree">
            <template #icon><t-icon name="refresh" /></template>
          </t-button>
        </div>
        <t-input
          v-model="searchQuery"
          placeholder="搜索项目名 / 单号 / 标题 / NPC..."
          clearable
          size="small"
          @enter="loadTree"
          @clear="loadTree"
        >
          <template #prefix-icon><t-icon name="search" /></template>
        </t-input>
      </header>

      <div class="tree-scroll">
        <t-loading :loading="loadingTree">
          <div v-if="projects.length === 0 && !loadingTree" class="empty-tree">
            <t-icon name="folder-open" size="32px" />
            <p>暂无已落盘的运维项目目录</p>
            <span>在企业微信项目群中 @运维机器人并提供 ONES 信息后，会自动在此归档。</span>
          </div>

          <div v-for="proj in projects" :key="proj.project_slug" class="project-group">
            <button type="button" class="project-row" @click="toggleProject(proj.project_slug)">
              <t-icon :name="expandedProjects.has(proj.project_slug) ? 'chevron-down' : 'chevron-right'" size="14px" />
              <t-icon name="folder" size="15px" class="folder-icon" />
              <span class="project-name" :title="proj.project_name">{{ proj.project_name }}</span>
              <span class="ticket-count">{{ proj.ticket_count }}</span>
            </button>

            <div v-if="expandedProjects.has(proj.project_slug)" class="ticket-list">
              <button
                v-for="tk in proj.tickets"
                :key="tk.ticket_slug"
                type="button"
                class="ticket-row"
                :class="{ active: isSelected(tk.project_slug, tk.ticket_slug) }"
                @click="selectTicket(tk.project_slug, tk.ticket_slug)"
              >
                <div class="ticket-top">
                  <span class="ticket-no" :title="tk.group_name || tk.title || tk.ticket_no">
                    {{ tk.group_name || tk.title || tk.ticket_no }}
                  </span>
                  <t-tag v-if="tk.endpoint" size="small" theme="primary" variant="light">NPC</t-tag>
                </div>
                <div v-if="tk.ticket_no && tk.ticket_no !== (tk.group_name || tk.title)" class="ticket-title">
                  {{ tk.ticket_no }}
                </div>
                <div v-else-if="tk.problem && tk.problem !== (tk.group_name || tk.title)" class="ticket-title">
                  {{ tk.problem }}
                </div>
                <div class="ticket-meta">
                  <span>{{ tk.message_count }} 条消息</span>
                  <span v-if="tk.round_count > 0">· {{ tk.round_count }} 轮排查</span>
                  <span v-if="tk.conflict_count > 0" class="conflict-badge">· {{ tk.conflict_count }} 冲突</span>
                </div>
              </button>
            </div>
          </div>
        </t-loading>
      </div>
    </aside>

    <section class="workspace-detail">
      <div v-if="!selectedKey" class="empty-detail">
        <t-icon name="file-search" size="42px" />
        <h2>选择一个工单目录查看历史记录</h2>
        <p>可浏览历史群聊问答、排查报告、SSH 只读审计、知识库冲突及复盘，并一键在 Web 会话中继续对话。</p>
      </div>

      <t-loading v-else :loading="loadingDetail" class="detail-loading">
        <template v-if="detail">
          <header class="detail-header">
            <div class="detail-title-area">
              <div class="breadcrumb">
                <t-icon name="folder" size="14px" />
                <span>{{ detail.snapshot.project_name }}</span>
                <span class="sep">/</span>
                <strong>{{ detail.snapshot.group_name || detail.snapshot.ones?.group_name || detail.snapshot.ones?.title || detail.snapshot.ticket_no }}</strong>
                <t-tag v-if="detail.snapshot.ones?.status" size="small" variant="light">
                  {{ detail.snapshot.ones.status }}
                </t-tag>
                <t-tag v-if="detail.snapshot.endpoint" size="small" theme="primary" variant="light">
                  NPC: {{ detail.snapshot.endpoint }} ({{ detail.snapshot.deploy_mode || 'single' }})
                </t-tag>
              </div>
              <h2 class="ticket-heading">
                {{ detail.snapshot.group_name || detail.snapshot.ones?.group_name || detail.snapshot.ones?.title || detail.snapshot.problem || detail.snapshot.ticket_no }}
              </h2>
              <div class="meta-line">
                <span>目录：<code>{{ detail.snapshot.workspace_rel_path }}</code></span>
                <span v-if="detail.snapshot.ticket_no">单号：<code>{{ detail.snapshot.ticket_no }}</code></span>
                <span v-if="detail.snapshot.ones?.assignee">负责人：{{ detail.snapshot.ones.assignee }}</span>
                <span v-if="detail.snapshot.ones?.url">
                  <a :href="detail.snapshot.ones.url" target="_blank" rel="noopener noreferrer">ONES 工单链接 ↗</a>
                </span>
                <span>更新：{{ formatTime(detail.snapshot.updated_at) }}</span>
              </div>
            </div>

            <div class="detail-actions">
              <t-select
                v-model="selectedAgentId"
                size="small"
                placeholder="默认自动匹配智能体"
                clearable
                style="width: 210px"
                :options="agentSelectOptions"
              />
              <t-button theme="primary" :loading="continuing" @click="handleContinueInWeb">
                <template #icon><t-icon name="chat" /></template>
                在 Web 会话中继续对话
              </t-button>
            </div>
          </header>

          <t-tabs v-model="activeTab" class="detail-tabs">
            <t-tab-panel value="messages" :label="`对话历史 (${detail.messages.length})`">
              <div class="panel-scroll">
                <div v-if="detail.messages.length === 0" class="panel-empty">暂无对话记录</div>
                <div v-for="(m, idx) in detail.messages" :key="idx" class="msg-card" :class="`role-${m.role}`">
                  <div class="msg-meta">
                    <span class="msg-role">{{ roleLabel(m) }}</span>
                    <t-tag size="small" variant="light" :theme="botRoleTheme(m.bot_role)">
                      {{ botRoleLabel(m.bot_role) }}
                    </t-tag>
                    <span class="msg-time">{{ formatTime(m.timestamp) }}</span>
                  </div>
                  <div class="md-body" v-html="renderMarkdown(m.content)" />
                </div>
              </div>
            </t-tab-panel>

            <t-tab-panel value="reports" :label="`排查报告 (${detail.reports.length})`">
              <div class="reports-layout">
                <div class="report-picker" v-if="detail.reports.length > 0">
                  <button
                    v-for="r in detail.reports"
                    :key="r.name"
                    type="button"
                    class="report-pill"
                    :class="{ active: activeReportName === r.name }"
                    @click="selectReport(r.name)"
                  >
                    {{ r.name }}
                  </button>
                </div>
                <div class="panel-scroll">
                  <t-loading :loading="loadingReport">
                    <div v-if="!activeReportContent" class="panel-empty">暂无远程排查报告</div>
                    <div v-else class="md-body report-doc" v-html="renderMarkdown(activeReportContent)" />
                  </t-loading>
                </div>
              </div>
            </t-tab-panel>

            <t-tab-panel value="audits" :label="`SSH 审计 (${detail.audits.length})`">
              <div class="panel-scroll">
                <t-table
                  row-key="timestamp"
                  :data="detail.audits"
                  :columns="auditColumns"
                  size="small"
                  hover
                  :bordered="false"
                >
                  <template #timestamp="{ row }">{{ formatTime(row.timestamp) }}</template>
                  <template #status="{ row }">
                    <t-tag size="small" variant="light" :theme="auditTheme(row.status)">{{ row.status }}</t-tag>
                  </template>
                  <template #command="{ row }"><code class="cmd-code">{{ row.command }}</code></template>
                  <template #duration_ms="{ row }">{{ row.duration_ms }} ms</template>
                  <template #empty><div class="panel-empty">暂无只读 SSH 审计日志</div></template>
                </t-table>
              </div>
            </t-tab-panel>

            <t-tab-panel value="conflicts" :label="`知识库冲突 (${detail.conflicts.length})`">
              <div class="panel-scroll">
                <div v-if="detail.conflicts.length === 0" class="panel-empty">排查过程中未上报知识库冲突</div>
                <div v-for="(c, idx) in detail.conflicts" :key="idx" class="conflict-card">
                  <div class="conflict-head">
                    <strong>{{ c.conflict_summary }}</strong>
                    <div class="conflict-head-right">
                      <span class="msg-time">{{ formatTime(c.timestamp) }}</span>
                      <t-button
                        v-if="c.feedback_id"
                        size="small"
                        variant="outline"
                        theme="primary"
                        @click="openFeedbackDetail(c.feedback_id)"
                      >
                        前往审核入库
                      </t-button>
                    </div>
                  </div>
                  <div class="conflict-grid">
                    <div><label>知识库原有描述</label><p>{{ c.kb_claim }}</p></div>
                    <div><label>现场实测证据</label><p>{{ c.live_evidence }}</p></div>
                    <div><label>建议知识库修订</label><p>{{ c.suggested_fix }}</p></div>
                  </div>
                </div>
              </div>
            </t-tab-panel>

            <t-tab-panel value="review" label="复盘记录">
              <div class="panel-scroll">
                <div v-if="detail.review" class="md-body review-box" v-html="renderMarkdown(detail.review)" />
                <div v-else class="panel-empty">暂无复盘记录，可在下方补充保存。</div>
                <div class="review-editor">
                  <t-textarea
                    v-model="reviewNote"
                    placeholder="输入复盘结论、根因总结或后续改进项..."
                    :autosize="{ minRows: 3, maxRows: 6 }"
                  />
                  <div class="review-actions">
                    <t-button theme="primary" size="small" :loading="savingReview" @click="handleAppendReview">
                      追加复盘记录
                    </t-button>
                  </div>
                </div>
              </div>
            </t-tab-panel>
          </t-tabs>
        </template>
      </t-loading>
    </section>
  </main>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import { listAgents, type CustomAgent } from '@/api/agent'
import {
  appendOpsWorkspaceReview,
  continueOpsWorkspaceSession,
  getOpsWorkspaceDetail,
  getOpsWorkspaceReport,
  listOpsWorkspaces,
  type OpsMessageRecord,
  type ProjectWorkspaceNode,
  type TicketWorkspaceDetail,
} from '@/api/ops-inspect'

const route = useRoute()
const router = useRouter()

const loadingTree = ref(false)
const loadingDetail = ref(false)
const loadingReport = ref(false)
const continuing = ref(false)
const savingReview = ref(false)

const searchQuery = ref('')
const workspaceRoot = ref('')
const projects = ref<ProjectWorkspaceNode[]>([])
const expandedProjects = ref<Set<string>>(new Set())

const selectedProject = ref('')
const selectedTicket = ref('')
const detail = ref<TicketWorkspaceDetail | null>(null)
const activeTab = ref('messages')
const activeReportName = ref('')
const activeReportContent = ref('')
const reviewNote = ref('')

const agents = ref<CustomAgent[]>([])
const selectedAgentId = ref('')

const selectedKey = computed(() =>
  selectedProject.value && selectedTicket.value ? `${selectedProject.value}/${selectedTicket.value}` : '',
)

const agentSelectOptions = computed(() =>
  agents.value.map((a) => {
    const modeTag =
      a.config?.ops_mode === 'remote_debug'
        ? ' [远程排查]'
        : a.config?.ops_mode === 'qa_only'
          ? ' [知识库问答]'
          : ''
    return { label: `${a.name}${modeTag}`, value: a.id }
  }),
)

const auditColumns = [
  { colKey: 'timestamp', title: '时间', width: 155 },
  { colKey: 'status', title: '状态', width: 92 },
  { colKey: 'node', title: '节点', width: 85 },
  { colKey: 'command', title: '只读命令', minWidth: 260 },
  { colKey: 'exit_code', title: 'Exit', width: 65 },
  { colKey: 'duration_ms', title: '耗时', width: 85 },
]

function isSelected(p: string, t: string) {
  return selectedProject.value === p && selectedTicket.value === t
}

function toggleProject(slug: string) {
  const next = new Set(expandedProjects.value)
  if (next.has(slug)) next.delete(slug)
  else next.add(slug)
  expandedProjects.value = next
}

function formatTime(raw?: string) {
  if (!raw) return '-'
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString()
}

function renderMarkdown(text?: string) {
  if (!text) return ''
  const html = marked.parse(text, { async: false, breaks: true }) as string
  return DOMPurify.sanitize(html)
}

function roleLabel(m: OpsMessageRecord) {
  if (m.role === 'user') return m.sender || '用户'
  if (m.role === 'assistant') return 'AI 助手'
  return '系统'
}

function botRoleLabel(role?: string) {
  if (role === 'remote_debug') return '远程只读 Debug'
  if (role === 'qa_only') return '纯知识库问答'
  return '系统'
}

function botRoleTheme(role?: string) {
  if (role === 'remote_debug') return 'warning'
  if (role === 'qa_only') return 'primary'
  return 'default'
}

function auditTheme(status?: string) {
  if (status === 'OK' || status === 'PREFLIGHT') return 'success'
  if (status === 'BLOCKED') return 'danger'
  return 'warning'
}

async function loadAgents() {
  try {
    const res = await listAgents()
    agents.value = (res?.data || []).filter((a) => !a.is_builtin || a.id === 'builtin-smart-reasoning' || a.id === 'builtin-quick-answer')
  } catch {
    agents.value = []
  }
}

async function loadTree() {
  loadingTree.value = true
  try {
    const res = await listOpsWorkspaces(searchQuery.value)
    projects.value = res?.data || []
    workspaceRoot.value = res?.workspace_root || ''
    const nextExpanded = new Set(expandedProjects.value)
    for (const p of projects.value) {
      nextExpanded.add(p.project_slug)
    }
    expandedProjects.value = nextExpanded

    const routeProj = typeof route.params.project === 'string' ? route.params.project : ''
    const routeTicket = typeof route.params.ticket === 'string' ? route.params.ticket : ''
    if (routeProj && routeTicket) {
      await selectTicket(routeProj, routeTicket, false)
    } else if (!selectedKey.value && projects.value.length > 0 && projects.value[0].tickets.length > 0) {
      const first = projects.value[0].tickets[0]
      await selectTicket(first.project_slug, first.ticket_slug, false)
    }
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载运维项目目录失败')
  } finally {
    loadingTree.value = false
  }
}

async function selectTicket(projectSlug: string, ticketSlug: string, syncUrl = true) {
  selectedProject.value = projectSlug
  selectedTicket.value = ticketSlug
  if (syncUrl) {
    void router.replace(`/platform/ops-workspaces/${encodeURIComponent(projectSlug)}/${encodeURIComponent(ticketSlug)}`)
  }
  loadingDetail.value = true
  try {
    const res = await getOpsWorkspaceDetail(projectSlug, ticketSlug)
    detail.value = res?.data || null
    activeReportName.value = detail.value?.reports?.[0]?.name || ''
    activeReportContent.value = detail.value?.latest_report || ''
    if (activeReportName.value && activeReportName.value !== 'latest.md' && !activeReportContent.value) {
      await selectReport(activeReportName.value)
    }
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载工单详情失败')
  } finally {
    loadingDetail.value = false
  }
}

async function selectReport(name: string) {
  if (!selectedProject.value || !selectedTicket.value) return
  activeReportName.value = name
  loadingReport.value = true
  try {
    const res = await getOpsWorkspaceReport(selectedProject.value, selectedTicket.value, name)
    activeReportContent.value = res?.data?.content || ''
  } catch (err: any) {
    MessagePlugin.error(err?.message || '读取报告失败')
  } finally {
    loadingReport.value = false
  }
}

async function handleAppendReview() {
  if (!reviewNote.value.trim() || !selectedProject.value || !selectedTicket.value) return
  savingReview.value = true
  try {
    const res = await appendOpsWorkspaceReview(selectedProject.value, selectedTicket.value, reviewNote.value.trim())
    if (detail.value && res?.data) {
      detail.value.review = res.data.review
    }
    reviewNote.value = ''
    MessagePlugin.success('已追加复盘记录')
  } catch (err: any) {
    MessagePlugin.error(err?.message || '保存复盘失败')
  } finally {
    savingReview.value = false
  }
}

async function handleContinueInWeb() {
  if (!selectedProject.value || !selectedTicket.value) return
  continuing.value = true
  try {
    const res = await continueOpsWorkspaceSession(
      selectedProject.value,
      selectedTicket.value,
      selectedAgentId.value || undefined,
    )
    const sessionId = res?.data?.session_id
    if (!sessionId) {
      MessagePlugin.error('未获取到可用会话 ID')
      return
    }
    MessagePlugin.success(
      res.data.reused ? '已恢复该工单的 Web 续聊会话' : `已创建 Web 续聊会话并同步 ${res.data.seeded_count} 条历史记录`,
    )
    await router.push(`/platform/chat/${encodeURIComponent(sessionId)}`)
  } catch (err: any) {
    MessagePlugin.error(err?.message || '创建 Web 续聊会话失败')
  } finally {
    continuing.value = false
  }
}

function openFeedbackDetail(feedbackId: string) {
  void router.push(`/platform/answer-feedback/${encodeURIComponent(feedbackId)}`)
}

watch(
  () => [route.params.project, route.params.ticket],
  ([p, t]) => {
    if (typeof p === 'string' && typeof t === 'string' && p && t && !isSelected(p, t)) {
      void selectTicket(p, t, false)
    }
  },
)

onMounted(() => {
  void Promise.all([loadAgents(), loadTree()])
})
</script>

<style scoped lang="less">
.ops-workspaces-page {
  display: flex;
  flex: 1;
  min-width: 0;
  height: 100%;
  background: var(--td-bg-color-container);
  overflow: hidden;
}

.workspace-sidebar {
  width: 300px;
  flex-shrink: 0;
  border-right: 1px solid var(--td-component-border);
  display: flex;
  flex-direction: column;
  background: var(--td-bg-color-secondarycontainer);
}

.sidebar-header {
  padding: 16px 14px 12px;
  border-bottom: 1px solid var(--td-component-stroke);

  .sidebar-title-row {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    margin-bottom: 10px;
  }

  h1 {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
    color: var(--td-text-color-primary);
  }

  .sidebar-sub {
    margin: 2px 0 0;
    font-size: 12px;
    color: var(--td-text-color-secondary);
  }
}

.tree-scroll {
  flex: 1;
  overflow-y: auto;
  padding: 10px 8px;
}

.empty-tree {
  padding: 40px 16px;
  text-align: center;
  color: var(--td-text-color-placeholder);

  p {
    margin: 10px 0 6px;
    font-size: 14px;
    color: var(--td-text-color-secondary);
  }

  span {
    font-size: 12px;
    line-height: 1.5;
  }
}

.project-group {
  margin-bottom: 8px;
}

.project-row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 8px;
  border: none;
  border-radius: 6px;
  background: transparent;
  cursor: pointer;
  color: var(--td-text-color-primary);
  font-size: 13px;
  font-weight: 600;
  text-align: left;

  &:hover {
    background: var(--td-bg-color-container-hover);
  }

  .folder-icon {
    color: var(--td-brand-color);
    flex-shrink: 0;
  }

  .project-name {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ticket-count {
    font-size: 11px;
    padding: 1px 6px;
    border-radius: 10px;
    background: var(--td-bg-color-component);
    color: var(--td-text-color-secondary);
  }
}

.ticket-list {
  padding-left: 16px;
  margin-top: 2px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.ticket-row {
  width: 100%;
  text-align: left;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid transparent;
  background: transparent;
  cursor: pointer;
  transition: background 0.15s;

  &:hover {
    background: var(--td-bg-color-container);
  }

  &.active {
    background: var(--td-bg-color-container);
    border-color: var(--td-brand-color-light);
    box-shadow: 0 1px 4px rgba(0, 0, 0, 0.05);
  }

  .ticket-top {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 6px;
  }

  .ticket-no {
    font-size: 13px;
    font-weight: 600;
    color: var(--td-text-color-primary);
  }

  .ticket-title {
    margin-top: 3px;
    font-size: 12px;
    color: var(--td-text-color-secondary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ticket-meta {
    margin-top: 4px;
    font-size: 11px;
    color: var(--td-text-color-placeholder);
  }

  .conflict-badge {
    color: var(--td-warning-color);
  }
}

.workspace-detail {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.detail-loading {
  flex: 1;
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}

.empty-detail {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  color: var(--td-text-color-placeholder);
  padding: 40px;
  text-align: center;

  h2 {
    margin: 14px 0 8px;
    font-size: 17px;
    color: var(--td-text-color-primary);
  }

  p {
    margin: 0;
    font-size: 13px;
    max-width: 440px;
    line-height: 1.6;
  }
}

.detail-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  padding: 18px 24px 14px;
  border-bottom: 1px solid var(--td-component-stroke);
  flex-wrap: wrap;

  .breadcrumb {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 13px;
    color: var(--td-text-color-secondary);
    flex-wrap: wrap;

    .sep {
      color: var(--td-text-color-placeholder);
    }
  }

  .ticket-heading {
    margin: 6px 0 6px;
    font-size: 18px;
    font-weight: 600;
    color: var(--td-text-color-primary);
  }

  .meta-line {
    display: flex;
    flex-wrap: wrap;
    gap: 14px;
    font-size: 12px;
    color: var(--td-text-color-secondary);

    a {
      color: var(--td-brand-color);
      text-decoration: none;
    }
  }

  .detail-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-shrink: 0;
  }
}

.detail-tabs {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  padding: 0 24px;

  :deep(.t-tabs__content) {
    flex: 1;
    overflow: hidden;
  }

  :deep(.t-tab-panel) {
    height: 100%;
    overflow: hidden;
  }
}

.panel-scroll {
  height: 100%;
  overflow-y: auto;
  padding: 16px 0 28px;
}

.panel-empty {
  padding: 36px 0;
  text-align: center;
  font-size: 13px;
  color: var(--td-text-color-placeholder);
}

.msg-card {
  padding: 14px 16px;
  margin-bottom: 12px;
  border-radius: 10px;
  border: 1px solid var(--td-component-stroke);
  background: var(--td-bg-color-container);

  &.role-user {
    background: var(--td-bg-color-secondarycontainer);
  }

  .msg-meta {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
    font-size: 12px;

    .msg-role {
      font-weight: 600;
      color: var(--td-text-color-primary);
    }

    .msg-time {
      margin-left: auto;
      color: var(--td-text-color-placeholder);
    }
  }
}

.reports-layout {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}

.report-picker {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  padding: 12px 0 4px;
}

.report-pill {
  padding: 4px 10px;
  border-radius: 6px;
  border: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
  cursor: pointer;
  font-size: 12px;
  color: var(--td-text-color-secondary);

  &.active {
    border-color: var(--td-brand-color);
    color: var(--td-brand-color);
    background: var(--td-brand-color-light);
  }
}

.md-body {
  font-size: 13.5px;
  line-height: 1.65;
  color: var(--td-text-color-primary);
  word-break: break-word;

  :deep(pre) {
    background: var(--td-bg-color-secondarycontainer);
    padding: 10px 12px;
    border-radius: 6px;
    overflow-x: auto;
    font-size: 12px;
  }

  :deep(code) {
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 12.5px;
  }

  :deep(h2), :deep(h3) {
    margin: 14px 0 8px;
  }
}

.cmd-code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  word-break: break-all;
}

.conflict-card {
  padding: 14px 16px;
  margin-bottom: 12px;
  border-radius: 8px;
  border: 1px solid var(--td-warning-color-light);
  background: var(--td-bg-color-container);

  .conflict-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 10px;
    margin-bottom: 10px;
  }

  .conflict-head-right {
    display: flex;
    align-items: center;
    gap: 10px;
  }

  .conflict-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
    gap: 12px;

    label {
      display: block;
      font-size: 12px;
      font-weight: 600;
      color: var(--td-text-color-secondary);
      margin-bottom: 4px;
    }

    p {
      margin: 0;
      font-size: 13px;
      line-height: 1.55;
      white-space: pre-wrap;
    }
  }
}

.review-box {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-secondarycontainer);
  margin-bottom: 16px;
}

.review-editor {
  margin-top: 12px;

  .review-actions {
    margin-top: 10px;
    display: flex;
    justify-content: flex-end;
  }
}
</style>
