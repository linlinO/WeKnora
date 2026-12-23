<template>
  <div class="ops-inspect-settings">
    <div class="section-header">
      <h2>运维排查设置</h2>
      <p class="section-description">
        配置企业微信群运维机器人的默认只读 SSH 凭据、NPC 允许白名单及步数预算，并管理当前群绑定的 ONES 工单上下文。
      </p>
    </div>

    <div class="intro-box">
      <t-icon name="info-circle" class="intro-icon" />
      <div class="intro-body">
        <p class="intro-title">安全与持久化说明</p>
        <p class="intro-desc">
          默认 SSH 密码在后端使用 AES-256-GCM 加密存储，接口绝不回传明文，也不会落盘到本地工单目录或发给大模型。
          同一企微群内的「纯知识库问答」与「远程只读 Debug」机器人自动共享同一份 ONES/NPC 上下文与
          <code>&lt;项目名&gt;/&lt;单号&gt;/</code> 本地目录。
        </p>
      </div>
    </div>

    <t-loading :loading="loading">
      <div class="settings-group">
        <div class="setting-row">
          <div class="setting-info">
            <label>默认 SSH 用户名</label>
            <p class="desc">群消息未单独指定 SSH 账号时使用的默认登录用户</p>
          </div>
          <div class="setting-control">
            <t-input v-model="form.default_ssh_user" placeholder="root" style="width: 260px" />
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>默认 SSH 密码</label>
            <p class="desc">
              <span v-if="passwordConfigured">已配置加密密码（留空则保持不变）</span>
              <span v-else>尚未配置默认密码，远程只读排查前请配置</span>
            </p>
          </div>
          <div class="setting-control password-control">
            <t-input
              v-model="form.default_ssh_password"
              type="password"
              autocomplete="new-password"
              :placeholder="passwordConfigured ? '输入新密码以覆盖（留空保持原密码）' : '请输入默认 SSH 密码'"
              style="width: 260px"
            />
            <t-button
              v-if="passwordConfigured"
              variant="outline"
              theme="danger"
              size="small"
              :loading="saving"
              @click="handleClearPassword"
            >
              清空密码
            </t-button>
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>默认 SSH 端口</label>
            <p class="desc">当 NPC 地址未显式携带端口时默认使用的 SSH 端口（1-65535）</p>
          </div>
          <div class="setting-control">
            <t-input-number v-model="form.default_ssh_port" :min="1" :max="65535" style="width: 160px" />
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>允许的 NPC 目标白名单</label>
            <p class="desc">
              逗号或换行分隔 CIDR / IP / 通配域名（如 <code>192.168.20.0/24, *.npc.example.com</code>）。留空时默认拦截本机回环与链路本地地址。
            </p>
          </div>
          <div class="setting-control">
            <t-textarea
              v-model="form.allowed_cidrs"
              :autosize="{ minRows: 2, maxRows: 4 }"
              placeholder="例如：192.168.20.0/24, 10.0.0.0/8"
              style="width: 320px"
            />
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>单轮 SSH 步数预算（单机 / 多机集群）</label>
            <p class="desc">限制单轮排查中 AI 可调用只读 SSH 工具的最大次数，防止发散</p>
          </div>
          <div class="setting-control budget-control">
            <span class="budget-label">单机</span>
            <t-input-number v-model="form.max_ssh_calls_single" :min="1" :max="100" style="width: 110px" />
            <span class="budget-label">多机/集群</span>
            <t-input-number v-model="form.max_ssh_calls_multi" :min="1" :max="100" style="width: 110px" />
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>NPC 安装指引文档链接</label>
            <p class="desc">缺少 NPC 入口地址时在企微群智能引导卡片中展示的帮助文档地址</p>
          </div>
          <div class="setting-control">
            <t-input v-model="form.npc_doc_url" placeholder="https://..." style="width: 320px" />
          </div>
        </div>

        <div class="setting-row">
          <div class="setting-info">
            <label>本地工单持久化根目录（服务端只读）</label>
            <p class="desc">由服务端环境变量 <code>OPS_WORKSPACE_ROOT</code> 控制，按 <code>&lt;项目名&gt;/&lt;单号&gt;/</code> 自动归档</p>
          </div>
          <div class="setting-control">
            <t-input :model-value="workspaceRoot" readonly style="width: 320px" />
          </div>
        </div>

        <!-- SSH 只读命令白名单（内置展示 + 动态调整 + 试跑校验） -->
        <div class="whitelist-card">
          <div class="whitelist-header">
            <div>
              <h3>SSH 只读命令白名单（动态调整）</h3>
              <p class="desc">
                查看内置只读命令，按需动态扩展或禁用只读命令（保存后实时热生效，无需重启容器）。
                Shell 语法红线（禁止 <code>;</code> / <code>&amp;&amp;</code> / <code>||</code> / <code>&gt;</code> / <code>$(...)</code>）与高危黑名单命令由 Go 代码层强制锁死，无法放行。
              </p>
            </div>
            <t-button variant="text" size="small" @click="showBuiltinCommands = !showBuiltinCommands">
              {{ showBuiltinCommands ? '收起内置只读清单 ▲' : '展开内置只读清单 ▼' }}
            </t-button>
          </div>

          <div v-if="showBuiltinCommands && builtinWhitelist" class="builtin-panel">
            <div class="builtin-tip">
              点击下方内置命令标签可切换 <strong>启用 / 禁用</strong>（灰色划线表示已禁用，需点击「保存运维排查设置」生效）。
            </div>
            <div v-for="cat in builtinWhitelist.categories" :key="cat.key" class="builtin-category">
              <div class="builtin-category-title">{{ cat.label }}</div>
              <div class="builtin-tags">
                <button
                  v-for="cmd in cat.commands"
                  :key="cmd"
                  type="button"
                  class="cmd-chip"
                  :class="{ disabled: isBuiltinDisabled(cmd) }"
                  :title="isBuiltinDisabled(cmd) ? `点击恢复内置命令 ${cmd}` : `点击禁用内置命令 ${cmd}`"
                  @click="toggleBuiltinCommand(cmd)"
                >
                  <code>{{ cmd }}</code>
                </button>
              </div>
            </div>

            <div class="builtin-subrules">
              <div class="builtin-category-title">内置受限只读子命令 / 参数说明（不可覆盖）</div>
              <div class="subrule-list">
                <div v-for="(vals, key) in builtinWhitelist.subcommand_rules" :key="key" class="subrule-item">
                  <code>{{ key }}</code>
                  <span>{{ vals.join(', ') }}</span>
                </div>
              </div>
            </div>
          </div>

          <div class="whitelist-editor-grid">
            <div class="whitelist-field">
              <label>扩展放行的只读命令（每行一条）</label>
              <p class="desc">
                支持两种格式：<code>命令名</code>（如 <code>ping</code>）或 <code>命令名:子命令1,子命令2</code>（如 <code>monit:summary,status</code>、<code>gs_om:status</code>），支持 <code>#</code> 注释。高危命令与变更子命令（如 <code>restart</code> / <code>rm</code>）会被后端强拦截。
              </p>
              <t-textarea
                v-model="form.extra_readonly_commands"
                :autosize="{ minRows: 4, maxRows: 8 }"
                placeholder="例如：&#10;monit:summary,status,procmatch&#10;gs_om:status&#10;gs_ctl:query&#10;ping"
              />
              <div v-if="builtinWhitelist?.presets?.length" class="preset-bar">
                <span class="preset-label">常用运维预设（点击一键追加）：</span>
                <div class="preset-chips">
                  <button
                    v-for="p in builtinWhitelist.presets"
                    :key="p.rule"
                    type="button"
                    class="preset-chip"
                    :title="p.label"
                    @click="appendPresetRule(p.rule)"
                  >
                    + {{ p.rule }}
                  </button>
                </div>
              </div>
            </div>

            <div class="whitelist-field">
              <label>禁用的内置只读命令（可选）</label>
              <p class="desc">
                逗号或换行分隔要禁用的内置命令名（也可在上方展开内置清单直接点选），例如 <code>curl, mysql</code>。
              </p>
              <t-textarea
                v-model="form.disabled_readonly_commands"
                :autosize="{ minRows: 2, maxRows: 4 }"
                placeholder="留空表示全部内置只读命令保持启用"
              />
            </div>
          </div>

          <div class="cmd-tester">
            <div class="cmd-tester-title">命令白名单试跑校验（按当前页面配置实时测试，不实际连接 SSH）</div>
            <div class="cmd-tester-row">
              <t-input
                v-model="testCmdInput"
                placeholder="输入待测命令，例如：monit summary 或 monit restart all 或 gs_om -t status"
                clearable
                @enter="handleTestCommand"
              />
              <t-button variant="outline" theme="primary" :loading="testingCmd" @click="handleTestCommand">
                校验命令
              </t-button>
            </div>
            <div v-if="testCmdResult" class="cmd-tester-result" :class="testCmdResult.allowed ? 'is-ok' : 'is-blocked'">
              <template v-if="testCmdResult.allowed">
                ✅ <strong>放行</strong>：<code>{{ testCmdResult.normalized_command }}</code>
              </template>
              <template v-else>
                ⛔ <strong>已拦截</strong>：{{ testCmdResult.reason || testCmdResult.policy_error }}
              </template>
            </div>
          </div>
        </div>

        <div class="actions-row">
          <t-button theme="primary" :loading="saving" @click="handleSave">保存运维排查设置</t-button>
          <t-button variant="outline" :loading="loading" @click="loadAll">刷新</t-button>
        </div>
      </div>

      <div class="contexts-section">
        <div class="contexts-header">
          <div>
            <h3>当前绑定的企微群工单上下文</h3>
            <p class="desc">
              同一群内出现新 ONES 单时需手动解绑切换。点击「解绑」仅清除群当前绑定关系，不会删除本地历史目录。
            </p>
          </div>
          <t-button variant="outline" size="small" :loading="loadingContexts" @click="loadContexts">刷新列表</t-button>
        </div>

        <t-table
          row-key="id"
          :data="contexts"
          :columns="contextColumns"
          :loading="loadingContexts"
          size="small"
          hover
          :bordered="false"
        >
          <template #ticket="{ row }">
            <span>{{ row.project_name || '-' }} / {{ row.ticket_no || '-' }}</span>
          </template>
          <template #endpoint="{ row }">
            <span v-if="row.endpoint">{{ row.endpoint }} ({{ row.deploy_mode || 'single' }})</span>
            <span v-else class="muted">未绑定 NPC</span>
          </template>
          <template #workspace="{ row }">
            <code v-if="row.workspace_rel_path">{{ row.workspace_rel_path }}</code>
            <span v-else class="muted">-</span>
          </template>
          <template #updated_at="{ row }">
            {{ formatTime(row.updated_at) }}
          </template>
          <template #operation="{ row }">
            <t-button
              v-if="row.workspace_rel_path"
              variant="text"
              theme="primary"
              size="small"
              @click="openWorkspace(row.workspace_rel_path)"
            >
              查看
            </t-button>
            <t-popconfirm
              content="确认解绑该群当前的 ONES/NPC 上下文？历史本地目录将完整保留。"
              @confirm="handleResetContext(row.chat_id)"
            >
              <t-button variant="text" theme="danger" size="small">解绑</t-button>
            </t-popconfirm>
          </template>
          <template #empty>
            <div class="empty-hint">暂无已绑定的企微群工单上下文</div>
          </template>
        </t-table>
      </div>
    </t-loading>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  getOpsInspectSettings,
  listOpsIncidentContexts,
  resetOpsIncidentContext,
  testOpsReadOnlyCommand,
  updateOpsInspectSettings,
  type OpsBuiltinWhitelistInfo,
  type OpsCommandTestResult,
  type OpsIncidentContext,
} from '@/api/ops-inspect'

const router = useRouter()
const loading = ref(false)
const saving = ref(false)
const loadingContexts = ref(false)
const passwordConfigured = ref(false)
const workspaceRoot = ref('')
const contexts = ref<OpsIncidentContext[]>([])
const builtinWhitelist = ref<OpsBuiltinWhitelistInfo | null>(null)
const showBuiltinCommands = ref(true)
const testCmdInput = ref('')
const testingCmd = ref(false)
const testCmdResult = ref<OpsCommandTestResult | null>(null)

const form = reactive({
  default_ssh_user: 'root',
  default_ssh_password: '',
  default_ssh_port: 22,
  allowed_cidrs: '',
  extra_readonly_commands: '',
  disabled_readonly_commands: '',
  max_ssh_calls_single: 16,
  max_ssh_calls_multi: 24,
  npc_doc_url: '',
})

const disabledBuiltinSet = computed(() => {
  const set = new Set<string>()
  for (const part of form.disabled_readonly_commands.split(/[\s,，;；\n]+/)) {
    const c = part.trim()
    if (c) set.add(c)
  }
  return set
})

function isBuiltinDisabled(cmd: string) {
  return disabledBuiltinSet.value.has(cmd)
}

function toggleBuiltinCommand(cmd: string) {
  const next = new Set(disabledBuiltinSet.value)
  if (next.has(cmd)) {
    next.delete(cmd)
  } else {
    next.add(cmd)
  }
  form.disabled_readonly_commands = Array.from(next).sort().join(', ')
}

function appendPresetRule(rule: string) {
  const lines = form.extra_readonly_commands
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean)
  if (lines.includes(rule)) {
    MessagePlugin.info(`规则 ${rule} 已在列表中`)
    return
  }
  lines.push(rule)
  form.extra_readonly_commands = lines.join('\n')
}

async function handleTestCommand() {
  const cmd = testCmdInput.value.trim()
  if (!cmd) {
    MessagePlugin.warning('请先输入待校验的 SSH 命令')
    return
  }
  testingCmd.value = true
  try {
    const res = await testOpsReadOnlyCommand({
      command: cmd,
      extra_readonly_commands: form.extra_readonly_commands,
      disabled_readonly_commands: form.disabled_readonly_commands,
    })
    testCmdResult.value = res?.data || null
  } catch (err: any) {
    MessagePlugin.error(err?.message || '命令校验失败')
  } finally {
    testingCmd.value = false
  }
}

const contextColumns = [
  { colKey: 'chat_id', title: '企微群 ID', width: 160, ellipsis: true },
  { colKey: 'ticket', title: '项目 / ONES 单号', minWidth: 180, ellipsis: true },
  { colKey: 'endpoint', title: 'NPC 入口', width: 180, ellipsis: true },
  { colKey: 'workspace', title: '本地目录', minWidth: 160, ellipsis: true },
  { colKey: 'round_count', title: '排查轮次', width: 84 },
  { colKey: 'updated_at', title: '更新时间', width: 155 },
  { colKey: 'operation', title: '操作', width: 120, align: 'center' as const },
]

function formatTime(raw?: string) {
  if (!raw) return '-'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  return d.toLocaleString()
}

async function loadSettings() {
  const res = await getOpsInspectSettings()
  const data = res?.data
  if (!data) return
  form.default_ssh_user = data.default_ssh_user || 'root'
  form.default_ssh_password = ''
  form.default_ssh_port = data.default_ssh_port || 22
  form.allowed_cidrs = data.allowed_cidrs || ''
  form.extra_readonly_commands = data.extra_readonly_commands || ''
  form.disabled_readonly_commands = data.disabled_readonly_commands || ''
  form.max_ssh_calls_single = data.max_ssh_calls_single || 16
  form.max_ssh_calls_multi = data.max_ssh_calls_multi || 24
  form.npc_doc_url = data.npc_doc_url || ''
  passwordConfigured.value = Boolean(data.password_configured)
  workspaceRoot.value = data.workspace_root || ''
  builtinWhitelist.value = data.builtin_whitelist || null
}

async function loadContexts() {
  loadingContexts.value = true
  try {
    const res = await listOpsIncidentContexts(50)
    contexts.value = res?.data || []
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载群工单上下文失败')
  } finally {
    loadingContexts.value = false
  }
}

async function loadAll() {
  loading.value = true
  try {
    await Promise.all([loadSettings(), loadContexts()])
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载运维排查设置失败')
  } finally {
    loading.value = false
  }
}

async function handleSave() {
  saving.value = true
  try {
    const res = await updateOpsInspectSettings({
      default_ssh_user: form.default_ssh_user.trim() || 'root',
      default_ssh_password: form.default_ssh_password || undefined,
      default_ssh_port: form.default_ssh_port || 22,
      allowed_cidrs: form.allowed_cidrs.trim(),
      extra_readonly_commands: form.extra_readonly_commands.trim(),
      disabled_readonly_commands: form.disabled_readonly_commands.trim(),
      max_ssh_calls_single: form.max_ssh_calls_single || 16,
      max_ssh_calls_multi: form.max_ssh_calls_multi || 24,
      npc_doc_url: form.npc_doc_url.trim(),
    })
    if (res?.data) {
      passwordConfigured.value = Boolean(res.data.password_configured)
      workspaceRoot.value = res.data.workspace_root || workspaceRoot.value
      form.extra_readonly_commands = res.data.extra_readonly_commands || ''
      form.disabled_readonly_commands = res.data.disabled_readonly_commands || ''
      builtinWhitelist.value = res.data.builtin_whitelist || builtinWhitelist.value
    }
    form.default_ssh_password = ''
    MessagePlugin.success('运维排查设置已保存')
  } catch (err: any) {
    MessagePlugin.error(err?.message || '保存失败')
  } finally {
    saving.value = false
  }
}

async function handleClearPassword() {
  saving.value = true
  try {
    const res = await updateOpsInspectSettings({
      default_ssh_user: form.default_ssh_user.trim() || 'root',
      clear_ssh_password: true,
      default_ssh_port: form.default_ssh_port || 22,
      allowed_cidrs: form.allowed_cidrs.trim(),
      extra_readonly_commands: form.extra_readonly_commands.trim(),
      disabled_readonly_commands: form.disabled_readonly_commands.trim(),
      max_ssh_calls_single: form.max_ssh_calls_single || 16,
      max_ssh_calls_multi: form.max_ssh_calls_multi || 24,
      npc_doc_url: form.npc_doc_url.trim(),
    })
    passwordConfigured.value = Boolean(res?.data?.password_configured)
    form.default_ssh_password = ''
    MessagePlugin.success('已清空默认 SSH 密码')
  } catch (err: any) {
    MessagePlugin.error(err?.message || '清空失败')
  } finally {
    saving.value = false
  }
}

function openWorkspace(relPath: string) {
  const parts = relPath.split('/').filter(Boolean)
  if (parts.length === 2) {
    void router.push(`/platform/ops-workspaces/${encodeURIComponent(parts[0])}/${encodeURIComponent(parts[1])}`)
  } else {
    void router.push('/platform/ops-workspaces')
  }
}

async function handleResetContext(chatId: string) {
  try {
    await resetOpsIncidentContext(chatId)
    MessagePlugin.success('已解绑群工单上下文（历史目录已保留）')
    await loadContexts()
  } catch (err: any) {
    MessagePlugin.error(err?.message || '解绑失败')
  }
}

onMounted(() => {
  void loadAll()
})
</script>

<style scoped lang="less">
.ops-inspect-settings {
  .section-header {
    margin-bottom: 20px;

    h2 {
      margin: 0 0 6px;
      font-size: 18px;
      font-weight: 600;
      color: var(--td-text-color-primary);
    }

    .section-description {
      margin: 0;
      font-size: 13px;
      color: var(--td-text-color-secondary);
    }
  }

  .intro-box {
    display: flex;
    gap: 10px;
    padding: 12px 14px;
    margin-bottom: 20px;
    border-radius: 8px;
    background: var(--td-bg-color-secondarycontainer);
    border: 1px solid var(--td-component-border);

    .intro-icon {
      font-size: 18px;
      color: var(--td-brand-color);
      margin-top: 2px;
      flex-shrink: 0;
    }

    .intro-title {
      margin: 0 0 4px;
      font-size: 13px;
      font-weight: 600;
      color: var(--td-text-color-primary);
    }

    .intro-desc {
      margin: 0;
      font-size: 12px;
      line-height: 1.6;
      color: var(--td-text-color-secondary);
    }
  }

  .settings-group {
    display: flex;
    flex-direction: column;
    gap: 16px;
    margin-bottom: 28px;
  }

  .setting-row {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 24px;
    padding-bottom: 14px;
    border-bottom: 1px solid var(--td-component-stroke);
  }

  .setting-info {
    flex: 1;
    min-width: 0;

    label {
      display: block;
      font-size: 14px;
      font-weight: 500;
      color: var(--td-text-color-primary);
      margin-bottom: 4px;
    }

    .desc {
      margin: 0;
      font-size: 12px;
      line-height: 1.5;
      color: var(--td-text-color-secondary);
    }
  }

  .setting-control {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .password-control,
  .budget-control {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .budget-label {
    font-size: 12px;
    color: var(--td-text-color-secondary);
  }

  .actions-row {
    display: flex;
    gap: 10px;
    padding-top: 4px;
  }

  .whitelist-card {
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding: 16px;
    border-radius: 8px;
    border: 1px solid var(--td-component-border);
    background: var(--td-bg-color-container);

    .whitelist-header {
      display: flex;
      justify-content: space-between;
      align-items: flex-start;
      gap: 12px;

      h3 {
        margin: 0 0 4px;
        font-size: 15px;
        font-weight: 600;
        color: var(--td-text-color-primary);
      }

      .desc {
        margin: 0;
        font-size: 12px;
        line-height: 1.6;
        color: var(--td-text-color-secondary);
      }
    }

    .builtin-panel {
      display: flex;
      flex-direction: column;
      gap: 12px;
      padding: 12px;
      border-radius: 6px;
      background: var(--td-bg-color-secondarycontainer);
      border: 1px solid var(--td-component-stroke);
    }

    .builtin-tip {
      font-size: 12px;
      color: var(--td-text-color-secondary);
    }

    .builtin-category-title {
      font-size: 12px;
      font-weight: 600;
      color: var(--td-text-color-primary);
      margin-bottom: 6px;
    }

    .builtin-tags {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
    }

    .cmd-chip {
      padding: 2px 8px;
      border-radius: 4px;
      border: 1px solid var(--td-brand-color-light-active);
      background: var(--td-brand-color-light);
      color: var(--td-brand-color);
      font-size: 12px;
      cursor: pointer;
      transition: all 0.15s ease;

      &:hover {
        border-color: var(--td-brand-color);
      }

      &.disabled {
        border-color: var(--td-component-border);
        background: var(--td-bg-color-component-disabled);
        color: var(--td-text-color-placeholder);
        text-decoration: line-through;
      }
    }

    .builtin-subrules {
      padding-top: 8px;
      border-top: 1px dashed var(--td-component-stroke);
    }

    .subrule-list {
      display: flex;
      flex-direction: column;
      gap: 4px;
    }

    .subrule-item {
      display: flex;
      gap: 8px;
      font-size: 12px;
      color: var(--td-text-color-secondary);

      code {
        min-width: 110px;
        color: var(--td-text-color-primary);
        font-weight: 500;
      }
    }

    .whitelist-editor-grid {
      display: flex;
      flex-direction: column;
      gap: 14px;
    }

    .whitelist-field {
      label {
        display: block;
        font-size: 13px;
        font-weight: 500;
        color: var(--td-text-color-primary);
        margin-bottom: 4px;
      }

      .desc {
        margin: 0 0 8px;
        font-size: 12px;
        line-height: 1.5;
        color: var(--td-text-color-secondary);
      }
    }

    .preset-bar {
      margin-top: 8px;
      display: flex;
      flex-direction: column;
      gap: 6px;

      .preset-label {
        font-size: 12px;
        color: var(--td-text-color-secondary);
      }

      .preset-chips {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
      }

      .preset-chip {
        padding: 2px 8px;
        border-radius: 4px;
        border: 1px dashed var(--td-component-border);
        background: var(--td-bg-color-secondarycontainer);
        color: var(--td-text-color-primary);
        font-size: 12px;
        cursor: pointer;

        &:hover {
          border-color: var(--td-brand-color);
          color: var(--td-brand-color);
        }
      }
    }

    .cmd-tester {
      padding-top: 12px;
      border-top: 1px solid var(--td-component-stroke);

      .cmd-tester-title {
        font-size: 12px;
        font-weight: 500;
        color: var(--td-text-color-primary);
        margin-bottom: 8px;
      }

      .cmd-tester-row {
        display: flex;
        gap: 8px;
      }

      .cmd-tester-result {
        margin-top: 8px;
        padding: 8px 10px;
        border-radius: 6px;
        font-size: 12px;
        line-height: 1.5;

        &.is-ok {
          background: var(--td-success-color-1);
          color: var(--td-success-color);
          border: 1px solid var(--td-success-color-3);
        }

        &.is-blocked {
          background: var(--td-error-color-1);
          color: var(--td-error-color);
          border: 1px solid var(--td-error-color-3);
        }
      }
    }
  }

  .contexts-section {
    padding-top: 20px;
    border-top: 1px solid var(--td-component-border);

    .contexts-header {
      display: flex;
      justify-content: space-between;
      align-items: flex-start;
      gap: 12px;
      margin-bottom: 14px;

      h3 {
        margin: 0 0 4px;
        font-size: 15px;
        font-weight: 600;
        color: var(--td-text-color-primary);
      }

      .desc {
        margin: 0;
        font-size: 12px;
        color: var(--td-text-color-secondary);
      }
    }
  }

  .muted {
    color: var(--td-text-color-placeholder);
  }

  .empty-hint {
    padding: 20px 0;
    text-align: center;
    font-size: 13px;
    color: var(--td-text-color-placeholder);
  }
}
</style>
