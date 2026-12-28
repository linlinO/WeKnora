import type { FeedbackReferenceDoc } from '@/api/answer-feedback'

export interface RawReferenceChunk {
  knowledge_id?: string
  knowledge_title?: string
  knowledge_filename?: string
  content?: string
  chunk_id?: string
  score?: number
}

export interface GroupedReferenceChunk {
  chunk_id?: string
  content: string
  score?: number
}

export interface GroupedReferenceDoc {
  key: string
  knowledge_id: string
  title: string
  file_name: string
  folder_path: string
  chunk_count: number
  max_score: number
  is_wecom_synced: boolean
  deleted: boolean
  excluded_from_sync: boolean
  chunks: GroupedReferenceChunk[]
}

export function groupReferencesByDoc(
  references: RawReferenceChunk[] | null | undefined,
  referenceDocs?: FeedbackReferenceDoc[] | null | undefined,
): GroupedReferenceDoc[] {
  const byKey = new Map<string, GroupedReferenceDoc>()
  const order: string[] = []

  for (const doc of referenceDocs || []) {
    const kid = (doc.knowledge_id || '').trim()
    const key = kid || (doc.file_name || doc.title || '').trim()
    if (!key || byKey.has(key)) continue
    order.push(key)
    byKey.set(key, {
      key,
      knowledge_id: kid,
      title: (doc.title || doc.file_name || kid || '引用资料').trim(),
      file_name: (doc.file_name || '').trim(),
      folder_path: (doc.folder_path || '').trim(),
      chunk_count: doc.chunk_count || 0,
      max_score: doc.max_score || 0,
      is_wecom_synced: !!doc.is_wecom_synced,
      deleted: !!doc.deleted,
      excluded_from_sync: !!doc.excluded_from_sync,
      chunks: [],
    })
  }

  for (const raw of references || []) {
    if (!raw) continue
    const kid = (raw.knowledge_id || '').trim()
    const rawTitle = (raw.knowledge_title || raw.knowledge_filename || '').trim()
    const key = kid || rawTitle
    if (!key) continue

    let group = byKey.get(key)
    if (!group) {
      group = {
        key,
        knowledge_id: kid,
        title: rawTitle || kid || '引用资料',
        file_name: (raw.knowledge_filename || '').trim(),
        folder_path: '',
        chunk_count: 0,
        max_score: 0,
        is_wecom_synced: false,
        deleted: false,
        excluded_from_sync: false,
        chunks: [],
      }
      byKey.set(key, group)
      order.push(key)
    }

    const score = typeof raw.score === 'number' && Number.isFinite(raw.score) ? raw.score : 0
    if (score > group.max_score) group.max_score = score
    group.chunks.push({
      chunk_id: raw.chunk_id,
      content: raw.content || '',
      score: score > 0 ? score : undefined,
    })
  }

  const result = order.map(k => {
    const g = byKey.get(k)!
    if (g.chunks.length > 0) {
      g.chunk_count = g.chunks.length
    }
    return g
  })

  result.sort((a, b) => b.max_score - a.max_score)
  return result
}
