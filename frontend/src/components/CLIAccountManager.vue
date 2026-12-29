<template>
  <div class="cli-account-mgr">
    <div class="cli-account-mgr__header">
      <div class="cli-account-mgr__status-row">
        <t-tag v-if="!status?.configured" theme="warning" variant="light">
          {{ $t('model.cli.notConfigured') }}
        </t-tag>
        <t-tag v-else-if="status?.reachable" theme="success" variant="light">
          {{ $t('model.cli.connected') }} {{ status?.version ? `v${status.version}` : '' }}
        </t-tag>
        <t-tag v-else theme="danger" variant="light">
          {{ $t('model.cli.unreachable') }}
        </t-tag>

        <t-button size="small" variant="text" :loading="loading" @click="refresh">
          <template #icon><t-icon name="refresh" /></template>
          {{ $t('model.cli.refresh') }}
        </t-button>
      </div>

      <div v-if="status?.can_manage_auth" class="cli-account-mgr__toggle">
        <span class="cli-account-mgr__toggle-label">{{ $t('model.cli.allowOnlineLogin') }}</span>
        <t-switch
          :value="status?.setting_allow_online_login"
          :disabled="!status?.env_allow_online_login || !status?.sidecar_allow_online_login || toggling"
          :loading="toggling"
          @change="handleToggleOnlineLogin"
        />
      </div>
    </div>

    <div v-if="status && !status.configured" class="cli-account-mgr__notice">
      {{ $t('model.cli.setupHint') }}
    </div>
    <div v-else-if="status?.configured && !status.reachable" class="cli-account-mgr__notice cli-account-mgr__notice--err">
      {{ status.error || $t('model.cli.unreachable') }}
    </div>
    <div
      v-else-if="status?.can_manage_auth && (!status.env_allow_online_login || !status.sidecar_allow_online_login)"
      class="cli-account-mgr__notice"
    >
      {{ $t('model.cli.envLockedHint') }}
    </div>

    <div class="cli-provider-list">
      <div v-for="item in providers" :key="item.provider" class="cli-provider-card">
        <div class="cli-provider-card__top">
          <div class="cli-provider-card__info">
            <div class="cli-provider-card__title">
              <span>{{ providerTitle(item.provider) }}</span>
              <t-tag v-if="!item.allowed" size="small" theme="default" variant="light">
                {{ $t('model.cli.disabled') }}
              </t-tag>
              <t-tag v-else-if="!item.available" size="small" theme="warning" variant="light">
                {{ $t('model.cli.missingBinary') }}
              </t-tag>
              <t-tag v-else-if="item.logged_in" size="small" theme="success" variant="light">
                {{ $t('model.cli.loggedIn') }}
              </t-tag>
              <t-tag v-else size="small" theme="default" variant="light">
                {{ $t('model.cli.loggedOut') }}
              </t-tag>
              <span v-if="item.version" class="cli-provider-card__ver">{{ item.version }}</span>
            </div>
            <div v-if="item.status_text" class="cli-provider-card__desc">{{ item.status_text }}</div>
          </div>

          <div v-if="status?.can_manage_auth && item.allowed" class="cli-provider-card__actions">
            <template v-if="canStartLogin && !isPending(item)">
              <t-button
                v-if="item.provider === 'claude'"
                size="small"
                :theme="item.logged_in ? 'default' : 'primary'"
                :variant="item.logged_in ? 'outline' : 'base'"
                @click="handleStart(item.provider, 'setup_token')"
              >
                {{ $t('model.cli.claudeSetupToken') }}
              </t-button>
              <t-button
                v-if="item.provider === 'claude' && item.available"
                size="small"
                variant="outline"
                @click="handleStart(item.provider, 'auth_code')"
              >
                {{ $t('model.cli.onlineLogin') }}
              </t-button>
              <t-button
                v-if="item.provider !== 'claude' && item.available"
                size="small"
                :theme="item.logged_in ? 'default' : 'primary'"
                :variant="item.logged_in ? 'outline' : 'base'"
                @click="handleStart(item.provider)"
              >
                {{ item.logged_in ? $t('model.cli.relogin') : $t('model.cli.onlineLogin') }}
              </t-button>
            </template>

            <t-popconfirm
              v-if="item.logged_in"
              :content="$t('model.cli.logoutConfirm', { name: providerTitle(item.provider) })"
              @confirm="handleLogout(item.provider)"
            >
              <t-button size="small" variant="text" theme="danger">
                {{ $t('model.cli.logout') }}
              </t-button>
            </t-popconfirm>
          </div>
        </div>

        <div v-if="isPending(item)" class="cli-flow-panel">
          <div class="cli-flow-panel__msg">{{ flowOf(item)?.message }}</div>

          <div v-if="flowOf(item)?.user_code" class="cli-flow-panel__code-row">
            <code class="cli-flow-panel__code">{{ flowOf(item)?.user_code }}</code>
            <t-button size="small" variant="outline" @click="copyText(flowOf(item)!.user_code!)">
              {{ $t('model.cli.copyCode') }}
            </t-button>
          </div>

          <div class="cli-flow-panel__btns">
            <t-button
              v-if="flowOf(item)?.verification_url"
              size="small"
              theme="primary"
              @click="openExternal(flowOf(item)!.verification_url!)"
            >
              <template #icon><t-icon name="jump" /></template>
              {{ $t('model.cli.openAuthPage') }}
            </t-button>
            <t-button size="small" variant="outline" @click="refresh">
              {{ $t('model.cli.checkNow') }}
            </t-button>
            <t-button size="small" variant="text" @click="handleCancel(item.provider)">
              {{ $t('common.cancel') }}
            </t-button>
          </div>

          <div v-if="flowOf(item)?.needs_code_input" class="cli-flow-panel__input-row">
            <t-input
              v-model="codeInputs[item.provider]"
              :type="flowOf(item)?.mode === 'setup_token' ? 'password' : 'text'"
              :placeholder="flowOf(item)?.mode === 'setup_token' ? $t('model.cli.setupTokenPlaceholder') : $t('model.cli.authCodePlaceholder')"
            />
            <t-button
              size="small"
              theme="primary"
              :loading="submitting[item.provider]"
              @click="handleSubmitCode(item.provider)"
            >
              {{ $t('model.cli.submitCode') }}
            </t-button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  cancelCLILogin,
  getCLIBridgeStatus,
  logoutCLIProvider,
  startCLILogin,
  submitCLILoginCode,
  updateCLIBridgeSettings,
  type CLIBridgeStatus,
  type CLILoginFlowSnapshot,
  type CLIProviderID,
  type CLIProviderStatus,
} from '@/api/cliBridge'

const emit = defineEmits<{
  (e: 'status-change', status: CLIBridgeStatus): void
  (e: 'auth-updated', provider: CLIProviderID): void
}>()

const { t } = useI18n()
const loading = ref(false)
const toggling = ref(false)
const status = ref<CLIBridgeStatus | null>(null)
const localFlows = reactive<Partial<Record<CLIProviderID, CLILoginFlowSnapshot>>>({})
const codeInputs = reactive<Record<string, string>>({ codex: '', agy: '', claude: '' })
const submitting = reactive<Record<string, boolean>>({ codex: false, agy: false, claude: false })
let pollTimer: ReturnType<typeof setInterval> | null = null

const providers = computed<CLIProviderStatus[]>(() => status.value?.providers ?? [])
const canStartLogin = computed(() => Boolean(status.value?.reachable && status.value?.effective_allow_online_login))

const providerTitle = (provider: CLIProviderID) => {
  switch (provider) {
    case 'codex':
      return 'OpenAI Codex'
    case 'agy':
      return 'Antigravity (agy)'
    case 'claude':
      return 'Claude Code'
  }
}

const flowOf = (item: CLIProviderStatus): CLILoginFlowSnapshot | undefined =>
  localFlows[item.provider] || item.active_flow

const isPending = (item: CLIProviderStatus) => flowOf(item)?.state === 'pending'

const syncPolling = () => {
  const hasPending = providers.value.some(isPending)
  if (hasPending && !pollTimer) {
    pollTimer = setInterval(() => {
      void refresh(true)
    }, 2500)
  } else if (!hasPending && pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

const refresh = async (silent = false) => {
  if (!silent) loading.value = true
  try {
    const next = await getCLIBridgeStatus()
    status.value = next
    for (const p of next.providers) {
      const remote = p.active_flow
      const prev = localFlows[p.provider]
      if (remote?.state === 'succeeded') {
        if (prev?.state === 'pending') {
          MessagePlugin.success(t('model.cli.loginSuccess', { name: providerTitle(p.provider) }))
          emit('auth-updated', p.provider)
        }
        delete localFlows[p.provider]
      } else if (remote?.state === 'failed') {
        if (prev?.state === 'pending' && remote.error) {
          MessagePlugin.error(remote.error)
        }
        delete localFlows[p.provider]
      } else if (remote?.state === 'pending') {
        localFlows[p.provider] = remote
      }
    }
    emit('status-change', next)
    syncPolling()
  } catch (err: any) {
    if (!silent) MessagePlugin.error(err?.message || t('model.cli.unreachable'))
  } finally {
    if (!silent) loading.value = false
  }
}

const handleToggleOnlineLogin = async (val: unknown) => {
  toggling.value = true
  try {
    const next = await updateCLIBridgeSettings(Boolean(val))
    status.value = next
    emit('status-change', next)
    MessagePlugin.success(Boolean(val) ? t('model.cli.onlineLoginEnabled') : t('model.cli.onlineLoginDisabled'))
  } catch (err: any) {
    MessagePlugin.error(err?.message || t('common.error'))
  } finally {
    toggling.value = false
  }
}

const handleStart = async (provider: CLIProviderID, mode?: string) => {
  try {
    codeInputs[provider] = ''
    const snap = await startCLILogin(provider, mode)
    localFlows[provider] = snap
    syncPolling()
  } catch (err: any) {
    MessagePlugin.error(err?.message || t('common.error'))
  }
}

const handleSubmitCode = async (provider: CLIProviderID) => {
  const code = (codeInputs[provider] || '').trim()
  if (!code) {
    MessagePlugin.warning(t('model.cli.codeRequired'))
    return
  }
  submitting[provider] = true
  try {
    const snap = await submitCLILoginCode(provider, localFlows[provider]?.flow_id, code)
    if (snap.state === 'succeeded') {
      codeInputs[provider] = ''
      delete localFlows[provider]
      MessagePlugin.success(t('model.cli.loginSuccess', { name: providerTitle(provider) }))
      emit('auth-updated', provider)
      await refresh(true)
    } else if (snap.state === 'failed') {
      delete localFlows[provider]
      MessagePlugin.error(snap.error || t('common.error'))
    } else {
      localFlows[provider] = snap
      syncPolling()
    }
  } catch (err: any) {
    MessagePlugin.error(err?.message || t('common.error'))
  } finally {
    submitting[provider] = false
  }
}

const handleCancel = async (provider: CLIProviderID) => {
  try {
    await cancelCLILogin(provider)
    delete localFlows[provider]
    codeInputs[provider] = ''
    syncPolling()
    await refresh(true)
  } catch (err: any) {
    MessagePlugin.error(err?.message || t('common.error'))
  }
}

const handleLogout = async (provider: CLIProviderID) => {
  try {
    const next = await logoutCLIProvider(provider)
    status.value = next
    delete localFlows[provider]
    emit('status-change', next)
    emit('auth-updated', provider)
    MessagePlugin.success(t('model.cli.logoutSuccess', { name: providerTitle(provider) }))
  } catch (err: any) {
    MessagePlugin.error(err?.message || t('common.error'))
  }
}

const openExternal = (url: string) => {
  window.open(url, '_blank', 'noopener,noreferrer')
}

const copyText = async (text: string) => {
  try {
    await navigator.clipboard.writeText(text)
    MessagePlugin.success(t('common.copied'))
  } catch {
    MessagePlugin.warning(t('model.cli.copyFailed'))
  }
}

onMounted(() => {
  void refresh()
})

onUnmounted(() => {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
})

defineExpose({ refresh })
</script>

<style scoped lang="less">
.cli-account-mgr {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.cli-account-mgr__header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.cli-account-mgr__status-row,
.cli-account-mgr__toggle {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cli-account-mgr__toggle-label {
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

.cli-account-mgr__notice {
  padding: 8px 12px;
  border-radius: 6px;
  font-size: 12px;
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-secondary);
}

.cli-account-mgr__notice--err {
  background: var(--td-error-color-1);
  color: var(--td-error-color);
}

.cli-provider-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.cli-provider-card {
  border: 1px solid var(--td-component-border);
  border-radius: 8px;
  padding: 12px;
  background: var(--td-bg-color-container);
}

.cli-provider-card__top {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
}

.cli-provider-card__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  font-size: 14px;
}

.cli-provider-card__ver {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  font-weight: 400;
}

.cli-provider-card__desc {
  margin-top: 4px;
  font-size: 12px;
  color: var(--td-text-color-secondary);
  word-break: break-word;
}

.cli-provider-card__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.cli-flow-panel {
  margin-top: 10px;
  padding: 10px;
  border-radius: 6px;
  background: var(--td-bg-color-secondarycontainer);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.cli-flow-panel__msg {
  font-size: 12px;
  color: var(--td-text-color-primary);
}

.cli-flow-panel__code-row,
.cli-flow-panel__btns,
.cli-flow-panel__input-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.cli-flow-panel__code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 16px;
  font-weight: 600;
  letter-spacing: 0.12em;
  padding: 4px 10px;
  border-radius: 6px;
  background: var(--td-bg-color-container);
  border: 1px solid var(--td-component-border);
}

.cli-flow-panel__input-row :deep(.t-input__wrap) {
  flex: 1;
  min-width: 220px;
}
</style>
