import test from 'node:test'
import assert from 'node:assert/strict'
import { groupReferencesByDoc } from './referenceGroups.ts'

test('groupReferencesByDoc merges duplicate chunks into one document and distinguishes same-name files by knowledge_id', () => {
  const chunks = [
    { knowledge_id: 'kn-csv-04', knowledge_title: '完成及时率.xlsx', content: '202504数据', score: 0.58 },
    { knowledge_id: 'kn-manual', knowledge_title: '设备路径与模型继承链数据刷新手册.pdf', content: '步骤一', score: 0.92 },
    { knowledge_id: 'kn-manual', knowledge_title: '设备路径与模型继承链数据刷新手册.pdf', content: '步骤二', score: 1.0 },
    { knowledge_id: 'kn-manual', knowledge_title: '设备路径与模型继承链数据刷新手册.pdf', content: '步骤三', score: 0.85 },
    { knowledge_id: 'kn-csv-12', knowledge_title: '完成及时率.xlsx', content: '202512数据', score: 0.50 },
  ]
  const docs = [
    {
      knowledge_id: 'kn-manual',
      title: '设备路径与模型继承链数据刷新手册.pdf',
      file_name: '设备路径与模型继承链数据刷新手册.pdf',
      folder_path: '技术专项组',
      channel: 'web',
      chunk_count: 3,
      max_score: 1.0,
      is_wecom_synced: false,
      deleted: false,
      excluded_from_sync: false,
    },
    {
      knowledge_id: 'kn-csv-04',
      title: '完成及时率.xlsx',
      file_name: '完成及时率.xlsx',
      folder_path: '禅道/202504',
      channel: 'wecom_drive',
      chunk_count: 1,
      max_score: 0.58,
      is_wecom_synced: true,
      deleted: false,
      excluded_from_sync: false,
    },
    {
      knowledge_id: 'kn-csv-12',
      title: '完成及时率.xlsx',
      file_name: '完成及时率.xlsx',
      folder_path: '禅道/202512',
      channel: 'web',
      chunk_count: 1,
      max_score: 0.50,
      is_wecom_synced: false,
      deleted: true,
      excluded_from_sync: false,
    },
  ]

  const grouped = groupReferencesByDoc(chunks, docs)
  assert.equal(grouped.length, 3)
  assert.equal(grouped[0].knowledge_id, 'kn-manual')
  assert.equal(grouped[0].chunk_count, 3)
  assert.equal(grouped[0].chunks.length, 3)
  assert.equal(grouped[0].max_score, 1.0)
  assert.equal(grouped[0].folder_path, '技术专项组')
  assert.equal(grouped[1].knowledge_id, 'kn-csv-04')
  assert.equal(grouped[1].folder_path, '禅道/202504')
  assert.equal(grouped[1].is_wecom_synced, true)
  assert.equal(grouped[2].knowledge_id, 'kn-csv-12')
  assert.equal(grouped[2].deleted, true)
})
