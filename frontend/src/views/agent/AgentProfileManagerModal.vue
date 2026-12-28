<template>
  <t-dialog
    :visible="visible"
    header="管理公共配置集（版本化 Profile）"
    width="860px"
    :footer="false"
    :z-index="1200"
    @close="emit('update:visible', false)"
  >
    <div class="profile-mgr">
      <div class="profile-mgr__hint">
        每次保存修改都会追加不可变新版本（<code>@vN+1</code>），不会改写历史版本，便于评测对照与按
        <code>config_sha256</code> 追溯。由租户管理员维护，成员可在智能体中直接引用并展开微调覆盖。
      </div>

      <t-tabs v-model="activeTab" class="profile-mgr__tabs">
        <!-- 模型配置集 -->
        <t-tab-panel value="model" label="模型配置集 (ModelProfile)">
          <div class="profile-mgr__split">
            <div class="profile-mgr__list">
              <div class="profile-mgr__list-head">
                <span>已有配置集（{{ modelProfiles.length }}）</span>
                <t-button size="small" theme="primary" @click="startCreateModel">新建</t-button>
              </div>
              <div v-if="modelProfiles.length === 0" class="profile-mgr__empty">
                暂无模型配置集，点击右上角「新建」创建。
              </div>
              <div
                v-for="item in modelProfiles"
                :key="item.id"
                class="profile-mgr__item"
                :class="{ 'is-active': editingModelId === item.id }"
                @click="selectModelProfile(item)"
              >
                <div class="profile-mgr__item-title">
                  <span>{{ item.name }}</span>
                  <t-tag size="small" theme="primary" variant="light">@v{{ item.current_revision }}</t-tag>
                </div>
                <div class="profile-mgr__item-sub">
                  <span>模型: {{ modelDisplayName(item.current?.primary_model_id) }}</span>
                  <span>温度: {{ item.current?.temperature ?? 0.7 }}</span>
                </div>
              </div>
            </div>

            <div class="profile-mgr__form">
              <div class="profile-mgr__form-head">
                <strong>{{ editingModelId ? `编辑配置集（保存将发布 @v${editingModelNextRev}）` : '新建模型配置集（@v1）' }}</strong>
                <t-space size="small">
                  <t-button
                    v-if="editingModelId"
                    size="small"
                    variant="outline"
                    @click="toggleModelRevisions"
                  >
                    {{ showModelRevisions ? '隐藏版本历史' : '版本历史' }}
                  </t-button>
                  <t-popconfirm
                    v-if="editingModelId"
                    content="确定删除该模型配置集吗？历史版本记录将保留用于快照追溯。"
                    @confirm="handleDeleteModel"
                  >
                    <t-button size="small" theme="danger" variant="text">删除</t-button>
                  </t-popconfirm>
                </t-space>
              </div>

              <div class="profile-mgr__field">
                <label>名称 *</label>
                <t-input v-model="modelForm.name" placeholder="例如：mp-fast-qa / mp-ops-flagship" />
              </div>
              <div class="profile-mgr__field">
                <label>描述</label>
                <t-input v-model="modelForm.description" placeholder="用途说明（可选）" />
              </div>
              <div class="profile-mgr__field">
                <label>主对话模型 *</label>
                <t-select v-model="modelForm.primary_model_id" placeholder="选择对话模型" filterable clearable>
                  <t-option v-for="m in chatModels" :key="m.id" :value="m.id" :label="m.name" />
                </t-select>
              </div>
              <div class="profile-mgr__field">
                <label>问题理解模型（可选）</label>
                <t-select v-model="modelForm.query_model_id" placeholder="留空复用主模型" filterable clearable>
                  <t-option v-for="m in chatModels" :key="m.id" :value="m.id" :label="m.name" />
                </t-select>
              </div>
              <div class="profile-mgr__row-2">
                <div class="profile-mgr__field">
                  <label>温度 (0 ~ 2)</label>
                  <t-input-number v-model="modelForm.temperature" :min="0" :max="2" :step="0.1" theme="normal" />
                </div>
                <div class="profile-mgr__field">
                  <label>最大生成 Tokens (0=默认)</label>
                  <t-input-number v-model="modelForm.max_completion_tokens" :min="0" :max="128000" :step="256" theme="normal" />
                </div>
              </div>
              <div class="profile-mgr__row-2">
                <div class="profile-mgr__field">
                  <label>思考强度 (reasoning_effort)</label>
                  <t-select v-model="modelForm.reasoning_effort" clearable placeholder="默认 (off)">
                    <t-option value="off" label="off（关闭）" />
                    <t-option value="auto" label="auto（自动）" />
                    <t-option value="low" label="low（低）" />
                    <t-option value="medium" label="medium（中）" />
                    <t-option value="high" label="high（高）" />
                  </t-select>
                </div>
                <div class="profile-mgr__field">
                  <label>单次调用超时秒数 (0=全局默认)</label>
                  <t-input-number v-model="modelForm.llm_call_timeout_sec" :min="0" :max="3600" :step="10" theme="normal" />
                </div>
              </div>

              <div class="profile-mgr__actions">
                <t-button theme="primary" :loading="saving" @click="handleSaveModel">
                  {{ editingModelId ? `发布新版本 @v${editingModelNextRev}` : '创建并选用' }}
                </t-button>
                <t-button v-if="editingModelId" variant="outline" @click="emitUseModel(editingModelId)">
                  选用此配置集
                </t-button>
              </div>

              <div v-if="showModelRevisions && modelRevisions.length > 0" class="profile-mgr__revs">
                <div class="profile-mgr__revs-title">不可变版本历史（只追加）</div>
                <div v-for="rev in modelRevisions" :key="rev.revision" class="profile-mgr__rev-row">
                  <t-tag size="small" variant="light">@v{{ rev.revision }}</t-tag>
                  <span>模型: {{ modelDisplayName(rev.primary_model_id) }}</span>
                  <span>温度: {{ rev.temperature }}</span>
                  <span>思考: {{ rev.reasoning_effort || 'off' }}</span>
                  <code class="profile-mgr__sha">{{ rev.content_sha256.slice(0, 10) }}</code>
                </div>
              </div>
            </div>
          </div>
        </t-tab-panel>

        <!-- 检索配置集 -->
        <t-tab-panel value="retrieval" label="检索配置集 (RetrievalProfile)">
          <div class="profile-mgr__split">
            <div class="profile-mgr__list">
              <div class="profile-mgr__list-head">
                <span>已有配置集（{{ retrievalProfiles.length }}）</span>
                <t-button size="small" theme="primary" @click="startCreateRetrieval">新建</t-button>
              </div>
              <div v-if="retrievalProfiles.length === 0" class="profile-mgr__empty">
                暂无检索配置集，点击右上角「新建」创建。
              </div>
              <div
                v-for="item in retrievalProfiles"
                :key="item.id"
                class="profile-mgr__item"
                :class="{ 'is-active': editingRetrievalId === item.id }"
                @click="selectRetrievalProfile(item)"
              >
                <div class="profile-mgr__item-title">
                  <span>{{ item.name }}</span>
                  <t-tag size="small" theme="primary" variant="light">@v{{ item.current_revision }}</t-tag>
                </div>
                <div class="profile-mgr__item-sub">
                  <span>形态: {{ item.current?.strategy || 'chunk_rag' }}</span>
                  <span>TopK: {{ item.current?.embedding_top_k ?? 10 }}</span>
                </div>
              </div>
            </div>

            <div class="profile-mgr__form">
              <div class="profile-mgr__form-head">
                <strong>{{ editingRetrievalId ? `编辑配置集（保存将发布 @v${editingRetrievalNextRev}）` : '新建检索配置集（@v1）' }}</strong>
                <t-space size="small">
                  <t-button
                    v-if="editingRetrievalId"
                    size="small"
                    variant="outline"
                    @click="toggleRetrievalRevisions"
                  >
                    {{ showRetrievalRevisions ? '隐藏版本历史' : '版本历史' }}
                  </t-button>
                  <t-popconfirm
                    v-if="editingRetrievalId"
                    content="确定删除该检索配置集吗？历史版本记录将保留用于快照追溯。"
                    @confirm="handleDeleteRetrieval"
                  >
                    <t-button size="small" theme="danger" variant="text">删除</t-button>
                  </t-popconfirm>
                </t-space>
              </div>

              <div class="profile-mgr__row-2">
                <div class="profile-mgr__field">
                  <label>名称 *</label>
                  <t-input v-model="retrievalForm.name" placeholder="例如：rp-hybrid-strict / rp-faq" />
                </div>
                <div class="profile-mgr__field">
                  <label>检索形态 (strategy)</label>
                  <t-select v-model="retrievalForm.strategy">
                    <t-option value="chunk_rag" label="chunk_rag（分块检索）" />
                    <t-option value="wiki" label="wiki（Wiki 导航）" />
                    <t-option value="hybrid_rag_wiki" label="hybrid_rag_wiki（混合）" />
                  </t-select>
                </div>
              </div>

              <div class="profile-mgr__field">
                <label>描述</label>
                <t-input v-model="retrievalForm.description" placeholder="用途说明（可选）" />
              </div>

              <div class="profile-mgr__row-2">
                <div class="profile-mgr__field">
                  <label>ReRank 模型</label>
                  <t-select v-model="retrievalForm.rerank_model_id" placeholder="可选" filterable clearable>
                    <t-option v-for="m in rerankModels" :key="m.id" :value="m.id" :label="m.name" />
                  </t-select>
                </div>
                <div class="profile-mgr__field">
                  <label>问答边界策略</label>
                  <t-select v-model="retrievalForm.boundary_strategy" clearable placeholder="默认">
                    <t-option value="" label="默认" />
                    <t-option value="strict_refuse" label="strict_refuse（严格拒答）" />
                    <t-option value="helpful_clues" label="helpful_clues（给出线索）" />
                    <t-option value="open_fallback" label="open_fallback（开放兜底）" />
                  </t-select>
                </div>
              </div>

              <div class="profile-mgr__row-3">
                <div class="profile-mgr__field">
                  <label>Embedding TopK</label>
                  <t-input-number v-model="retrievalForm.embedding_top_k" :min="1" :max="50" theme="normal" />
                </div>
                <div class="profile-mgr__field">
                  <label>向量阈值</label>
                  <t-input-number v-model="retrievalForm.vector_threshold" :min="0" :max="1" :step="0.05" theme="normal" />
                </div>
                <div class="profile-mgr__field">
                  <label>关键词阈值</label>
                  <t-input-number v-model="retrievalForm.keyword_threshold" :min="0" :max="1" :step="0.05" theme="normal" />
                </div>
              </div>

              <div class="profile-mgr__row-3">
                <div class="profile-mgr__field">
                  <label>Rerank TopK</label>
                  <t-input-number v-model="retrievalForm.rerank_top_k" :min="1" :max="20" theme="normal" />
                </div>
                <div class="profile-mgr__field">
                  <label>Rerank 阈值</label>
                  <t-input-number v-model="retrievalForm.rerank_threshold" :min="-10" :max="10" :step="0.1" theme="normal" />
                </div>
                <div class="profile-mgr__field">
                  <label>兜底策略</label>
                  <t-select v-model="retrievalForm.fallback_strategy">
                    <t-option value="model" label="model（模型生成）" />
                    <t-option value="fixed" label="fixed（固定回复）" />
                  </t-select>
                </div>
              </div>

              <div class="profile-mgr__switches">
                <t-checkbox v-model="retrievalForm.allow_search_without_rerank">无 Rerank 允许检索</t-checkbox>
                <t-checkbox v-model="retrievalForm.faq_priority_enabled">FAQ 优先</t-checkbox>
                <t-checkbox v-model="retrievalForm.enable_query_expansion">查询扩展</t-checkbox>
                <t-checkbox v-model="retrievalForm.enable_rewrite">多轮改写</t-checkbox>
                <t-checkbox v-model="retrievalForm.citation_enabled">输出引用</t-checkbox>
              </div>

              <div class="profile-mgr__actions">
                <t-button theme="primary" :loading="saving" @click="handleSaveRetrieval">
                  {{ editingRetrievalId ? `发布新版本 @v${editingRetrievalNextRev}` : '创建并选用' }}
                </t-button>
                <t-button v-if="editingRetrievalId" variant="outline" @click="emitUseRetrieval(editingRetrievalId)">
                  选用此配置集
                </t-button>
              </div>

              <div v-if="showRetrievalRevisions && retrievalRevisions.length > 0" class="profile-mgr__revs">
                <div class="profile-mgr__revs-title">不可变版本历史（只追加）</div>
                <div v-for="rev in retrievalRevisions" :key="rev.revision" class="profile-mgr__rev-row">
                  <t-tag size="small" variant="light">@v{{ rev.revision }}</t-tag>
                  <span>形态: {{ rev.strategy }}</span>
                  <span>TopK: {{ rev.embedding_top_k }}</span>
                  <span>边界: {{ rev.boundary_strategy || '默认' }}</span>
                  <code class="profile-mgr__sha">{{ rev.content_sha256.slice(0, 10) }}</code>
                </div>
              </div>
            </div>
          </div>
        </t-tab-panel>
      </t-tabs>
    </div>
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import type { ModelConfig } from '@/api/model'
import {
  createModelProfile,
  createRetrievalProfile,
  deleteModelProfile,
  deleteRetrievalProfile,
  listModelProfileRevisions,
  listRetrievalProfileRevisions,
  updateModelProfile,
  updateRetrievalProfile,
  type ModelProfileDetail,
  type ModelProfileRevision,
  type RetrievalProfileDetail,
  type RetrievalProfileRevision,
  type RetrievalStrategy,
} from '@/api/agent-profile'

const props = defineProps<{
  visible: boolean
  initialTab?: 'model' | 'retrieval'
  modelProfiles: ModelProfileDetail[]
  retrievalProfiles: RetrievalProfileDetail[]
  allModels: ModelConfig[]
}>()

const emit = defineEmits<{
  (e: 'update:visible', v: boolean): void
  (e: 'updated'): void
  (e: 'select-model-profile', id: string): void
  (e: 'select-retrieval-profile', id: string): void
}>()

const activeTab = ref<'model' | 'retrieval'>('model')
const saving = ref(false)

const chatModels = computed(() =>
  (props.allModels || []).filter((m) => m.type === 'KnowledgeQA'),
)
const rerankModels = computed(() =>
  (props.allModels || []).filter((m) => m.type === 'Rerank'),
)

const modelDisplayName = (id?: string) => {
  if (!id) return '未设置'
  const found = (props.allModels || []).find((m) => m.id === id)
  return found ? found.name : id
}

// Model profile editor state
const editingModelId = ref('')
const editingModelNextRev = ref(1)
const showModelRevisions = ref(false)
const modelRevisions = ref<ModelProfileRevision[]>([])
const modelForm = ref({
  name: '',
  description: '',
  primary_model_id: '',
  query_model_id: '',
  temperature: 0.7,
  max_completion_tokens: 0,
  reasoning_effort: 'off',
  llm_call_timeout_sec: 0,
})

// Retrieval profile editor state
const editingRetrievalId = ref('')
const editingRetrievalNextRev = ref(1)
const showRetrievalRevisions = ref(false)
const retrievalRevisions = ref<RetrievalProfileRevision[]>([])
const retrievalForm = ref({
  name: '',
  description: '',
  strategy: 'chunk_rag' as RetrievalStrategy,
  rerank_model_id: '',
  allow_search_without_rerank: false,
  embedding_top_k: 10,
  keyword_threshold: 0.3,
  vector_threshold: 0.5,
  rerank_top_k: 5,
  rerank_threshold: 0.5,
  faq_priority_enabled: true,
  faq_direct_answer_threshold: 0.9,
  faq_score_boost: 1.2,
  enable_query_expansion: true,
  enable_rewrite: true,
  boundary_strategy: '' as '' | 'strict_refuse' | 'helpful_clues' | 'open_fallback',
  fallback_strategy: 'model' as 'fixed' | 'model',
  fallback_response: '',
  citation_enabled: true,
})

const startCreateModel = () => {
  editingModelId.value = ''
  editingModelNextRev.value = 1
  showModelRevisions.value = false
  modelRevisions.value = []
  modelForm.value = {
    name: '',
    description: '',
    primary_model_id: chatModels.value[0]?.id || '',
    query_model_id: '',
    temperature: 0.7,
    max_completion_tokens: 0,
    reasoning_effort: 'off',
    llm_call_timeout_sec: 0,
  }
}

const selectModelProfile = (item: ModelProfileDetail) => {
  editingModelId.value = item.id
  editingModelNextRev.value = (item.current_revision || 1) + 1
  showModelRevisions.value = false
  modelRevisions.value = []
  modelForm.value = {
    name: item.name,
    description: item.description || '',
    primary_model_id: item.current?.primary_model_id || '',
    query_model_id: item.current?.query_model_id || '',
    temperature: item.current?.temperature ?? 0.7,
    max_completion_tokens: item.current?.max_completion_tokens ?? 0,
    reasoning_effort: item.current?.reasoning_effort || 'off',
    llm_call_timeout_sec: item.current?.llm_call_timeout_sec ?? 0,
  }
}

const toggleModelRevisions = async () => {
  showModelRevisions.value = !showModelRevisions.value
  if (showModelRevisions.value && editingModelId.value) {
    try {
      const res: any = await listModelProfileRevisions(editingModelId.value)
      modelRevisions.value = Array.isArray(res?.data) ? res.data : []
    } catch (e: any) {
      MessagePlugin.error(e?.message || '加载版本历史失败')
    }
  }
}

const handleSaveModel = async () => {
  if (!modelForm.value.name.trim()) {
    MessagePlugin.warning('请填写模型配置集名称')
    return
  }
  saving.value = true
  try {
    const payload = { ...modelForm.value, name: modelForm.value.name.trim() }
    if (editingModelId.value) {
      const res: any = await updateModelProfile(editingModelId.value, payload)
      const updated = res?.data as ModelProfileDetail | undefined
      MessagePlugin.success(`已发布新版本 @v${updated?.current_revision ?? editingModelNextRev.value}`)
      if (updated) selectModelProfile(updated)
      emit('updated')
    } else {
      const res: any = await createModelProfile(payload)
      const created = res?.data as ModelProfileDetail | undefined
      MessagePlugin.success('模型配置集已创建（@v1）')
      emit('updated')
      if (created?.id) {
        selectModelProfile(created)
        emit('select-model-profile', created.id)
      }
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存模型配置集失败（需租户管理员权限）')
  } finally {
    saving.value = false
  }
}

const handleDeleteModel = async () => {
  if (!editingModelId.value) return
  try {
    await deleteModelProfile(editingModelId.value)
    MessagePlugin.success('已删除模型配置集')
    startCreateModel()
    emit('updated')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '删除失败')
  }
}

const emitUseModel = (id: string) => {
  emit('select-model-profile', id)
  emit('update:visible', false)
}

const startCreateRetrieval = () => {
  editingRetrievalId.value = ''
  editingRetrievalNextRev.value = 1
  showRetrievalRevisions.value = false
  retrievalRevisions.value = []
  retrievalForm.value = {
    name: '',
    description: '',
    strategy: 'chunk_rag',
    rerank_model_id: rerankModels.value[0]?.id || '',
    allow_search_without_rerank: false,
    embedding_top_k: 10,
    keyword_threshold: 0.3,
    vector_threshold: 0.5,
    rerank_top_k: 5,
    rerank_threshold: 0.5,
    faq_priority_enabled: true,
    faq_direct_answer_threshold: 0.9,
    faq_score_boost: 1.2,
    enable_query_expansion: true,
    enable_rewrite: true,
    boundary_strategy: '',
    fallback_strategy: 'model',
    fallback_response: '',
    citation_enabled: true,
  }
}

const selectRetrievalProfile = (item: RetrievalProfileDetail) => {
  editingRetrievalId.value = item.id
  editingRetrievalNextRev.value = (item.current_revision || 1) + 1
  showRetrievalRevisions.value = false
  retrievalRevisions.value = []
  const c = item.current
  retrievalForm.value = {
    name: item.name,
    description: item.description || '',
    strategy: (c?.strategy || 'chunk_rag') as RetrievalStrategy,
    rerank_model_id: c?.rerank_model_id || '',
    allow_search_without_rerank: !!c?.allow_search_without_rerank,
    embedding_top_k: c?.embedding_top_k ?? 10,
    keyword_threshold: c?.keyword_threshold ?? 0.3,
    vector_threshold: c?.vector_threshold ?? 0.5,
    rerank_top_k: c?.rerank_top_k ?? 5,
    rerank_threshold: c?.rerank_threshold ?? 0.5,
    faq_priority_enabled: c?.faq_priority_enabled ?? true,
    faq_direct_answer_threshold: c?.faq_direct_answer_threshold ?? 0.9,
    faq_score_boost: c?.faq_score_boost ?? 1.2,
    enable_query_expansion: c?.enable_query_expansion ?? true,
    enable_rewrite: c?.enable_rewrite ?? true,
    boundary_strategy: c?.boundary_strategy || '',
    fallback_strategy: c?.fallback_strategy || 'model',
    fallback_response: c?.fallback_response || '',
    citation_enabled: c?.citation_enabled ?? true,
  }
}

const toggleRetrievalRevisions = async () => {
  showRetrievalRevisions.value = !showRetrievalRevisions.value
  if (showRetrievalRevisions.value && editingRetrievalId.value) {
    try {
      const res: any = await listRetrievalProfileRevisions(editingRetrievalId.value)
      retrievalRevisions.value = Array.isArray(res?.data) ? res.data : []
    } catch (e: any) {
      MessagePlugin.error(e?.message || '加载版本历史失败')
    }
  }
}

const handleSaveRetrieval = async () => {
  if (!retrievalForm.value.name.trim()) {
    MessagePlugin.warning('请填写检索配置集名称')
    return
  }
  saving.value = true
  try {
    const payload = { ...retrievalForm.value, name: retrievalForm.value.name.trim() }
    if (editingRetrievalId.value) {
      const res: any = await updateRetrievalProfile(editingRetrievalId.value, payload)
      const updated = res?.data as RetrievalProfileDetail | undefined
      MessagePlugin.success(`已发布新版本 @v${updated?.current_revision ?? editingRetrievalNextRev.value}`)
      if (updated) selectRetrievalProfile(updated)
      emit('updated')
    } else {
      const res: any = await createRetrievalProfile(payload)
      const created = res?.data as RetrievalProfileDetail | undefined
      MessagePlugin.success('检索配置集已创建（@v1）')
      emit('updated')
      if (created?.id) {
        selectRetrievalProfile(created)
        emit('select-retrieval-profile', created.id)
      }
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存检索配置集失败（需租户管理员权限）')
  } finally {
    saving.value = false
  }
}

const handleDeleteRetrieval = async () => {
  if (!editingRetrievalId.value) return
  try {
    await deleteRetrievalProfile(editingRetrievalId.value)
    MessagePlugin.success('已删除检索配置集')
    startCreateRetrieval()
    emit('updated')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '删除失败')
  }
}

const emitUseRetrieval = (id: string) => {
  emit('select-retrieval-profile', id)
  emit('update:visible', false)
}

watch(
  () => props.visible,
  (val) => {
    if (val) {
      activeTab.value = props.initialTab || 'model'
      if (props.modelProfiles.length > 0 && !editingModelId.value) {
        selectModelProfile(props.modelProfiles[0])
      } else if (props.modelProfiles.length === 0) {
        startCreateModel()
      }
      if (props.retrievalProfiles.length > 0 && !editingRetrievalId.value) {
        selectRetrievalProfile(props.retrievalProfiles[0])
      } else if (props.retrievalProfiles.length === 0) {
        startCreateRetrieval()
      }
    }
  },
)
</script>

<style scoped lang="less">
.profile-mgr {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.profile-mgr__hint {
  font-size: 12px;
  color: var(--td-text-color-secondary);
  background: var(--td-bg-color-secondarycontainer);
  padding: 8px 12px;
  border-radius: 6px;
  line-height: 1.5;
}

.profile-mgr__split {
  display: grid;
  grid-template-columns: 240px 1fr;
  gap: 16px;
  margin-top: 12px;
  min-height: 360px;
}

.profile-mgr__list {
  border-right: 1px solid var(--td-component-stroke);
  padding-right: 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 440px;
  overflow-y: auto;
}

.profile-mgr__list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 13px;
  font-weight: 500;
}

.profile-mgr__empty {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  padding: 16px 4px;
}

.profile-mgr__item {
  border: 1px solid var(--td-component-stroke);
  border-radius: 6px;
  padding: 8px 10px;
  cursor: pointer;
  transition: border-color 0.15s, background-color 0.15s;

  &:hover {
    border-color: var(--td-brand-color-light-active);
  }

  &.is-active {
    border-color: var(--td-brand-color);
    background: var(--td-brand-color-light);
  }
}

.profile-mgr__item-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 13px;
  font-weight: 500;
}

.profile-mgr__item-sub {
  margin-top: 4px;
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 11px;
  color: var(--td-text-color-secondary);
}

.profile-mgr__form {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.profile-mgr__form-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 13px;
}

.profile-mgr__field {
  display: flex;
  flex-direction: column;
  gap: 4px;

  label {
    font-size: 12px;
    color: var(--td-text-color-secondary);
  }
}

.profile-mgr__row-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}

.profile-mgr__row-3 {
  display: grid;
  grid-template-columns: 1fr 1fr 1fr;
  gap: 10px;
}

.profile-mgr__switches {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  padding: 4px 0;
}

.profile-mgr__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 4px;
}

.profile-mgr__revs {
  margin-top: 8px;
  border-top: 1px dashed var(--td-component-stroke);
  padding-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 150px;
  overflow-y: auto;
}

.profile-mgr__revs-title {
  font-size: 12px;
  font-weight: 500;
  color: var(--td-text-color-secondary);
}

.profile-mgr__rev-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  font-size: 12px;
}

.profile-mgr__sha {
  font-family: monospace;
  font-size: 11px;
  color: var(--td-text-color-placeholder);
}
</style>
