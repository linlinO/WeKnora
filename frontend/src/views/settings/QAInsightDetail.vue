<template>
  <main v-if="auth.hasRole('admin')" class="detail-page">
    <header><div><t-button variant="text" @click="back">‹ 返回列表</t-button><h1>{{route.query.compare?'回答对比':'问答详情'}}</h1><p>展示当次实际生成的回答与引用。不同答案的差异不自动认定为错误。</p></div></header>
    <t-alert v-if="error" theme="error" :message="error"/>
    <t-loading :loading="loading"><div class="panels" :class="{compare:panels.length>1}">
      <article v-for="(panel,index) in panels" :key="panel.data.id">
        <section><div class="meta">{{qaSource(panel.data.source)}} · {{panel.data.chat_type==='group'?'群聊':panel.data.chat_type==='direct'?'私聊':'网页 / API'}} · {{qaTime(panel.data.created_at)}}</div><h2>{{panel.data.question}}</h2><p>提问人：{{panel.data.user_name || panel.data.user_id}}</p></section>
        <section v-if="!panel.answers.length"><t-empty description="问题已记录，尚无回答记录"/></section>
        <template v-else>
          <section class="answer-meta"><label>回答记录<t-select v-model="selected[index]"><t-option v-for="(a,i) in panel.answers" :key="a.id" :value="a.id" :label="`第 ${i+1} 次 · ${qaStatus(a.generation_status)}`"/></t-select></label><div v-if="answer(panel,index)"><p>模型：{{answer(panel,index)?.model_name || answer(panel,index)?.model_id || '未记录'}}<br>生成：{{qaStatus(answer(panel,index)!.generation_status)}} · 耗时 {{Math.round((answer(panel,index)?.duration_ms||0)/1000)}} 秒<br>发送：{{qaStatus(answer(panel,index)!.delivery_status)}}<br>使用个人记忆：{{answer(panel,index)?.memory_count||0}} 条（此处不展示私人内容）</p></div></section>
          <section v-if="answer(panel,index)"><h3>记忆调用诊断</h3><p>{{memoryReason(answer(panel,index)?.memory_diagnostic)}}</p><p v-if="answer(panel,index)?.memory_diagnostic">候选记忆 {{answer(panel,index)?.memory_diagnostic?.candidates || 0}} 条 · 本次使用 {{answer(panel,index)?.memory_diagnostic?.used || 0}} 条</p><t-button theme="primary" variant="text" @click="router.push('/platform/qa-insights/memory')">查看员工记忆状态</t-button></section>
          <section v-if="answer(panel,index)"><div class="section-title"><h3>实际回答</h3><t-button :loading="reviewing===answer(panel,index)?.id" :disabled="answer(panel,index)?.generation_status==='generating'" @click="review(answer(panel,index)!.id)">转入纠错</t-button></div><div class="markdown" v-html="render(answer(panel,index)!.answer)"/></section>
          <section>
            <div class="section-title"><h3>当次引用资料（{{groupedDocs(panel,index).length}} 篇文档）</h3></div>
            <p v-if="!groupedDocs(panel,index).length">未记录引用资料</p>
            <div v-else class="ref-doc-list">
              <div v-for="doc in groupedDocs(panel,index)" :key="doc.key" class="ref-doc-card" :class="{'is-deleted': doc.deleted}">
                <div class="ref-doc-head">
                  <t-checkbox
                    v-if="doc.knowledge_id"
                    :checked="selectedDeleteIds(panel,index).includes(doc.knowledge_id)"
                    :disabled="deleting || doc.deleted"
                    @change="(checked:boolean)=>toggleDeleteDoc(panel,index,doc.knowledge_id,checked)"
                  />
                  <div class="ref-doc-info">
                    <div class="ref-doc-title-row">
                      <strong>{{doc.file_name || doc.title}}</strong>
                      <t-tag v-if="doc.deleted" theme="danger" variant="light" size="small">已删除</t-tag>
                      <t-tag v-if="doc.excluded_from_sync" theme="warning" variant="light" size="small">已屏蔽企微重同步</t-tag>
                      <t-tag v-else-if="doc.is_wecom_synced" theme="primary" variant="light" size="small">企业微信同步</t-tag>
                      <t-tag v-else-if="doc.knowledge_id" variant="light" size="small">手动上传</t-tag>
                    </div>
                    <div class="ref-doc-meta">
                      <span v-if="doc.folder_path">目录：{{doc.folder_path}}</span>
                      <span>命中 {{doc.chunk_count || doc.chunks.length}} 段</span>
                      <span v-if="doc.max_score > 0">最高相关度 {{doc.max_score.toFixed(2)}}</span>
                    </div>
                  </div>
                </div>
                <details v-if="doc.chunks.length" class="ref-doc-chunks">
                  <summary>展开查看命中的 {{doc.chunks.length}} 段原文</summary>
                  <div v-for="(ch,ci) in doc.chunks" :key="ch.chunk_id || ci" class="ref-chunk-item">
                    <div class="ref-chunk-label">片段 {{ci+1}}<span v-if="ch.score"> · 相关度 {{ch.score.toFixed(2)}}</span></div>
                    <p class="reference">{{ch.content || '本条引用没有保存片段内容；不能据此还原文档全文版本。'}}</p>
                  </div>
                </details>
              </div>
              <div v-if="hasDeletableDocs(panel,index)" class="ref-cleanup-bar">
                <t-checkbox v-model="excludeFromSync" :disabled="deleting">若来源于企业微信同步，同时加入防重同步屏蔽名单（防止再次同步拉回）</t-checkbox>
                <t-input v-model="deleteNote" :disabled="deleting" placeholder="可选：删除原因（如：文档过时 / 历史工单噪声 / 不适用现场）" :maxlength="200"/>
                <div class="ref-cleanup-actions">
                  <t-button theme="danger" variant="outline" :disabled="deleting || !selectedDeleteIds(panel,index).length" @click="confirmDeleteKey=answerKey(panel,index)">从知识库删除所选文档（{{selectedDeleteIds(panel,index).length}}）</t-button>
                </div>
                <div v-if="confirmDeleteKey===answerKey(panel,index)" class="inline-confirm">
                  <p>确认从知识库永久删除所选的 {{selectedDeleteIds(panel,index).length}} 篇文档？{{excludeFromSync?'其中企业微信同步来源的文档将同步加入屏蔽名单，后续增量/全量同步均不会再次拉回。':''}}</p>
                  <div class="ref-cleanup-actions">
                    <t-button theme="danger" :loading="deleting" @click="confirmDeleteDocs(panel,index)">确认删除</t-button>
                    <t-button variant="outline" :disabled="deleting" @click="confirmDeleteKey=''">取消</t-button>
                  </div>
                </div>
              </div>
            </div>
          </section>
          <section><h3>用户反馈与审核</h3><p v-if="!panel.feedback.length">暂无反馈。没有反馈不代表答案正确。</p><div v-for="f in panel.feedback" :key="f.id" class="feedback"><t-tag>{{f.source==='admin_review'?'管理员审核':f.rating==='useful'?'有用':'无用'}}</t-tag><span>{{feedbackStatus(f.status)}}</span><p>{{f.reason||'无补充说明'}}</p><t-button variant="text" @click="router.push(`/platform/answer-feedback/${f.id}`)">查看处理记录</t-button></div></section>
        </template>
      </article>
    </div></t-loading>
  </main>
</template>
<script setup lang="ts">
import {onMounted,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {MessagePlugin} from 'tdesign-vue-next'
import {marked} from 'marked'
import DOMPurify from 'dompurify'
import {useAuthStore} from '@/stores/auth'
import {memoryReason} from '@/api/memory-admin'
import {insightDetail,insightReview,qaSource,qaStatus,qaTime,type QADetail} from '@/api/qa-insights'
import {deleteKnowledgeBatch} from '@/api/answer-feedback'
import {groupReferencesByDoc} from './referenceGroups'
import {qaQuery,qaState} from './qaInsightsState'
const auth=useAuthStore(),route=useRoute(),router=useRouter(),panels=ref<QADetail[]>([]),selected=ref<string[]>([]),loading=ref(false),error=ref(''),reviewing=ref('')
const deleteSelection=ref<Record<string,string[]>>({}),excludeFromSync=ref(true),deleteNote=ref(''),deleting=ref(false),confirmDeleteKey=ref('')
let request=0
function answer(panel:QADetail,index:number){return panel.answers.find(a=>a.id===selected.value[index]) || panel.answers.at(-1)}
function answerKey(panel:QADetail,index:number){return `${panel.data.id}:${answer(panel,index)?.id||''}`}
function groupedDocs(panel:QADetail,index:number){const a=answer(panel,index);if(!a)return [];return groupReferencesByDoc(a.references,panel.reference_docs_by_answer?.[a.id])}
function hasDeletableDocs(panel:QADetail,index:number){return groupedDocs(panel,index).some(d=>!!d.knowledge_id&&!d.deleted)}
function selectedDeleteIds(panel:QADetail,index:number){return deleteSelection.value[answerKey(panel,index)]||[]}
function toggleDeleteDoc(panel:QADetail,index:number,kid:string,checked:boolean){const k=answerKey(panel,index);const cur=deleteSelection.value[k]||[];deleteSelection.value={...deleteSelection.value,[k]:checked?(cur.includes(kid)?cur:[...cur,kid]):cur.filter(x=>x!==kid)};if(!deleteSelection.value[k].length&&confirmDeleteKey.value===k)confirmDeleteKey.value=''}
async function confirmDeleteDocs(panel:QADetail,index:number){const k=answerKey(panel,index);const ids=selectedDeleteIds(panel,index);if(!ids.length)return;deleting.value=true;try{const res=await deleteKnowledgeBatch({knowledge_ids:ids,exclude_from_sync:excludeFromSync.value,note:deleteNote.value.trim(),scope_type:'qa_insight',scope_id:panel.data.id});const excludedCount=(res.deleted||[]).filter(d=>d.excluded_from_sync).length;MessagePlugin.success(excludedCount>0?`已删除 ${res.deleted.length} 篇文档，其中 ${excludedCount} 篇已加入企微防重同步屏蔽名单`:`已删除 ${res.deleted.length} 篇文档`);deleteSelection.value={...deleteSelection.value,[k]:[]};confirmDeleteKey.value='';deleteNote.value='';await load()}catch(e:any){MessagePlugin.error(e.message||'删除知识文档失败')}finally{deleting.value=false}}
function render(s:string){return DOMPurify.sanitize(marked.parse(s||'暂无回答正文',{async:false}) as string)}
function feedbackStatus(s:string){return ({pending:'待处理',correcting:'纠错中',reviewed:'已阅',resolved:'已发布',ignored:'已忽略',withdrawn:'已撤回'} as Record<string,string>)[s]||s}
function back(){const topic=typeof route.query.fromTopic==='string'?route.query.fromTopic:'';return router.push({path:topic?`/platform/qa-insights/topics/${topic}`:'/platform/qa-insights',query:{...qaQuery(qaState(route.query)),...(typeof route.query.parent==='string'?{parent:route.query.parent}:{})}})}
async function load(){const id=++request;loading.value=true;error.value='';try{const ids=[String(route.params.id)];if(typeof route.query.compare==='string'&&route.query.compare!==ids[0])ids.push(route.query.compare);const result=await Promise.all(ids.map(insightDetail));if(id!==request)return;panels.value=result;selected.value=result.map(p=>p.answers.at(-1)?.id||'')}catch(e:any){if(id===request)error.value=e.message||'读取问答失败'}finally{if(id===request)loading.value=false}}
async function review(id:string){reviewing.value=id;try{const result=await insightReview(id);await router.push(`/platform/answer-feedback/${result.feedback_id}`)}catch(e:any){MessagePlugin.error(e.message||'创建纠错记录失败')}finally{reviewing.value=''}}
watch(()=>route.fullPath,load);watch(()=>auth.effectiveTenantId,()=>{request++;panels.value=[];router.replace('/platform/qa-insights')});onMounted(load)
</script>
<style scoped>
.detail-page{flex:1;min-width:0;height:100%;overflow:auto;box-sizing:border-box;padding:24px 32px;background:var(--td-bg-color-container)}h1{font-size:24px;margin:8px 0}header p,.meta,p{color:var(--td-text-color-secondary);font-size:13px;line-height:1.8}.panels{display:grid;grid-template-columns:minmax(0,1fr);gap:22px;max-width:1280px;margin:22px auto}.panels.compare{grid-template-columns:repeat(2,minmax(0,1fr));max-width:none}article{border:1px solid var(--td-component-border);border-radius:12px;overflow:hidden}section{padding:22px;border-bottom:1px solid var(--td-component-border)}section:last-child{border:0}h2{font-size:18px;line-height:1.7;white-space:pre-wrap;overflow-wrap:anywhere}h3{font-size:15px;margin:0 0 14px}.section-title{display:flex;justify-content:space-between;gap:12px;align-items:center;margin-bottom:16px}.section-title h3{margin:0}.answer-meta{background:var(--td-bg-color-secondarycontainer)}label{display:flex;gap:12px;align-items:center;font-size:13px}label :deep(.t-select__wrap){max-width:280px}.markdown{font-size:14px;line-height:1.9;overflow-wrap:anywhere}.markdown :deep(pre){background:var(--td-bg-color-secondarycontainer);padding:16px;border-radius:8px;overflow:auto}.markdown :deep(img){max-width:100%}.markdown :deep(table){display:block;overflow:auto;border-collapse:collapse}.markdown :deep(td),.markdown :deep(th){padding:8px;border:1px solid var(--td-component-border)}details{padding:12px 0}summary{cursor:pointer;font-size:14px}.reference{white-space:pre-wrap;max-height:350px;overflow:auto}.feedback{padding:12px 0}.feedback span{margin-left:10px;font-size:12px}@media(max-width:1000px){.panels.compare{grid-template-columns:1fr}}
.ref-doc-list{display:flex;flex-direction:column;gap:12px}.ref-doc-card{border:1px solid var(--td-component-border);border-radius:8px;padding:12px 14px;background:var(--td-bg-color-container)}.ref-doc-card.is-deleted{opacity:.65;background:var(--td-bg-color-secondarycontainer)}.ref-doc-head{display:flex;gap:10px;align-items:flex-start}.ref-doc-info{flex:1;min-width:0}.ref-doc-title-row{display:flex;flex-wrap:wrap;gap:8px;align-items:center;font-size:14px}.ref-doc-meta{display:flex;flex-wrap:wrap;gap:12px;margin-top:4px;font-size:12px;color:var(--td-text-color-secondary)}.ref-doc-chunks{margin-top:8px;padding:6px 0 0;border-top:1px dashed var(--td-component-border)}.ref-doc-chunks summary{font-size:13px;color:var(--td-brand-color)}.ref-chunk-item{margin-top:10px;padding:8px 10px;border-radius:6px;background:var(--td-bg-color-secondarycontainer)}.ref-chunk-label{font-size:12px;font-weight:600;color:var(--td-text-color-secondary);margin-bottom:4px}.ref-cleanup-bar{display:flex;flex-direction:column;gap:10px;margin-top:8px;padding:14px;border:1px solid var(--td-component-border);border-radius:8px;background:var(--td-bg-color-secondarycontainer)}.ref-cleanup-actions{display:flex;gap:10px;flex-wrap:wrap}.inline-confirm{padding:12px;border-radius:8px;border:1px solid var(--td-error-color-3);background:var(--td-error-color-1)}
</style>
