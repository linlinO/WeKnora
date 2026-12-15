<script setup lang="ts">
import { ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { listAllIMChannels, type IMChannelOverview } from '@/api/agent'
import { createDataSource, updateDataSource, validateCredentials, type DataSource } from '@/api/datasource'

const props = defineProps<{ kbId: string; dataSource: DataSource | null }>()
const visible = defineModel<boolean>('visible', { default: false })
const emit = defineEmits<{ (e: 'saved'): void }>()
const channels = ref<IMChannelOverview[]>([])
const busy = ref(false)
const error = ref('')
const name = ref('企业微信故障报告')
const channelId = ref('')
const dailyTime = ref('01:00')
const enabled = ref(true)
const searchKeywords = ref('')
const directories = ref<{ source: string; target: string }[]>([])

watch(visible, async (open) => {
  if (!open) return
  error.value = ''
  const ds = props.dataSource
  name.value = ds?.name || '企业微信故障报告'
  channelId.value = ds?.config?.settings?.im_channel_id || ''
  searchKeywords.value = (ds?.config?.settings?.search_keywords || (ds ? [] : ['故障', '报告'])).join('\n')
  directories.value = (ds?.config?.settings?.directories || [{ source: '', target: '故障报告' }]).map((d: { source: string; target: string }) => ({ source: d.source, target: d.target }))
  const parts = ds?.sync_schedule?.replace(/^CRON_TZ=\S+\s+/, '').split(/\s+/)
  dailyTime.value = parts?.length === 6 ? `${parts[2].padStart(2, '0')}:${parts[1].padStart(2, '0')}` : '01:00'
  enabled.value = ds?.status !== 'paused'
  try {
    const res = await listAllIMChannels()
    channels.value = (res.data || []).filter(c => c.platform === 'wecom' && c.mode === 'websocket' && c.enabled)
    if (!channelId.value && channels.value.length === 1) channelId.value = channels.value[0].id
  } catch (e: any) { error.value = e?.message || e?.error || '加载企业微信连接失败' }
})

function settings() {
  if (!name.value.trim()) throw new Error('请填写同步名称')
  if (!channelId.value) throw new Error('请选择企业微信机器人连接')
  if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(dailyTime.value)) throw new Error('请选择有效的同步时间')
  if (!directories.value.length || directories.value.some(d => !d.source.trim() || !d.target.trim())) throw new Error('请填写每个微盘目录及对应知识库目录')
  const keywords = [...new Set(searchKeywords.value.split(/[\n,，]/).map(k => k.trim()).filter(Boolean))]
  if (keywords.length > 20 || keywords.some(k => [...k].length > 100)) throw new Error('最多 20 个关键词，每个不超过 100 个字符')
  return { im_channel_id: channelId.value, search_keywords: keywords, directories: directories.value.map(d => ({ source: d.source.trim(), target: d.target.trim() })) }
}
async function testConnection() {
  busy.value = true; error.value = ''
  try { await validateCredentials('wecom_drive_im', settings()); MessagePlugin.success('机器人连接和目录访问验证通过') }
  catch (e: any) { error.value = e?.error || e?.message || '验证失败，请检查机器人授权' }
  finally { busy.value = false }
}
async function save() {
  busy.value = true; error.value = ''
  try {
    const config = { type: 'wecom_drive_im', resource_ids: [], settings: settings() }
    const [hour, minute] = dailyTime.value.split(':').map(Number)
    const data: Partial<DataSource> = {
      name: name.value.trim(), knowledge_base_id: props.kbId, type: 'wecom_drive_im', config,
      sync_schedule: `CRON_TZ=Asia/Shanghai 0 ${minute} ${hour} * * *`,
      sync_mode: 'incremental', status: enabled.value ? 'active' : 'paused',
      conflict_strategy: 'overwrite', sync_deletions: false,
    }
    if (props.dataSource) await updateDataSource(props.dataSource.id, data)
    else await createDataSource(data)
    MessagePlugin.success('微盘同步配置已保存')
    visible.value = false; emit('saved')
  } catch (e: any) { error.value = e?.error || e?.message || '保存失败' }
  finally { busy.value = false }
}
</script>

<template>
  <t-dialog v-model:visible="visible" header="企业微信微盘同步" width="760px" :footer="false" :close-on-overlay-click="false">
    <div class="wecom-form">
      <p class="help">定期读取指定微盘目录及其子目录，将在线文档、智能文档同步到本知识库，完成解析后即可问答。</p>
      <label>同步名称<t-input v-model="name" :disabled="busy" /></label>
      <label>机器人连接
        <t-select v-model="channelId" :disabled="busy" placeholder="选择已启用的企业微信连接">
          <t-option v-for="ch in channels" :key="ch.id" :value="ch.id" :label="`${ch.name} · ${ch.agent_name}`" />
        </t-select>
      </label>
      <p class="help">使用「设置 → 即时通讯」中配置的机器人。更换机器人后，在此重新选择连接并验证目录权限，已有报告关联和同步历史会保留。</p>
      <div class="directory-label"><strong>同步目录（包含所有子目录）</strong><span>{{ directories.length }}/20</span></div>
      <div v-for="(d, index) in directories" :key="index" class="directory-row">
        <label>微盘目录链接或 ID<t-input v-model="d.source" :disabled="busy" placeholder="https://drive.weixin.qq.com/s?k=…" /></label>
        <label>知识库目标目录<t-input v-model="d.target" :disabled="busy" placeholder="故障报告" /></label>
        <t-button variant="text" theme="danger" :disabled="busy || directories.length === 1" @click="directories.splice(index, 1)">移除</t-button>
      </div>
      <t-button variant="outline" :disabled="busy || directories.length >= 20" @click="directories.push({ source: '', target: '故障报告' })">添加目录</t-button>
      <p class="help">子目录会保留，例如：故障报告 / 2026年10月。重复匹配的文档只处理一次；源文档移除不会自动删除已入库报告。</p>
      <label>补充搜索关键词<t-textarea v-model="searchKeywords" :disabled="busy" placeholder="每行一个，例如：故障、报告；最多 20 个" /></label>
      <p class="help">逐个关键词补搜，并自动按文件名称复查无法定位的结果。只有确认属于所选目录的文件才会入库。企业微信搜索不保证返回目录内全部文件，请结合实际目录核对；漏项可增加相关标题关键词后重新同步。</p>
      <div class="schedule-row"><label>每天同步时间（北京时间）<input v-model="dailyTime" type="time" :disabled="busy" /></label><label>启用定时同步<t-switch v-model="enabled" :disabled="busy" /></label></div>
      <t-alert v-if="error" theme="error" :message="error" />
      <div class="actions"><t-button variant="outline" :loading="busy" @click="testConnection">验证连接与目录</t-button><t-button :loading="busy" @click="save">保存配置</t-button></div>
    </div>
  </t-dialog>
</template>

<style scoped>
.wecom-form{display:flex;flex-direction:column;gap:16px;padding:8px 0 12px;color:var(--td-text-color-primary)}
label{display:flex;flex-direction:column;gap:8px;font-size:var(--app-text-base)}.help{margin:0;color:var(--td-text-color-secondary);line-height:1.7;font-size:var(--app-text-md)}
.directory-label,.schedule-row,.actions{display:flex;justify-content:space-between;align-items:center;gap:16px}
.directory-row{display:grid;grid-template-columns:minmax(0,2fr) minmax(0,1fr) auto;gap:10px;align-items:end;padding:14px;background:var(--td-bg-color-container-hover);border-radius:var(--app-radius-md)}
input[type=time]{padding:8px;border:1px solid var(--td-border-level-2-color);border-radius:var(--app-radius-sm);background:var(--td-bg-color-container);color:inherit}.actions{justify-content:flex-end}
</style>
