import { onBeforeUnmount, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { post } from '@/utils/request'

const imageTypes = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])

export function useEditorImagePaste(getKB: () => string, onBusy?: (value: boolean) => void) {
  const uploading = ref(false)
  let active = true
  onBeforeUnmount(() => { active = false })

  function paste(event: ClipboardEvent, insert: (reference: string, file: File) => void) {
    const clipboard = event.clipboardData
    if (!clipboard) return false
    const files = Array.from(clipboard.files)
    if (!files.length) {
      for (const item of Array.from(clipboard.items)) {
        const file = item.kind === 'file' && item.getAsFile()
        if (file) files.push(file)
      }
    }
    if (!files.length) return false
    event.preventDefault()
    if (uploading.value) return true
    const kb = getKB()
    if (!kb) {
      MessagePlugin.warning('请先选择目标知识库')
      return true
    }
    if (files.some(file => !imageTypes.has(file.type) || file.size > 10 * 1024 * 1024)) {
      MessagePlugin.warning('请粘贴 10 MB 以内的 PNG、JPEG、GIF 或 WebP 图片')
      return true
    }
    uploading.value = true
    onBusy?.(true)
    const upload = async () => {
      try {
        for (const file of files) {
          const response = await post<{ data: { reference: string } }>(
            `/api/v1/knowledge-bases/${encodeURIComponent(kb)}/knowledge/editor-image`, file,
            { headers: { 'Content-Type': file.type } },
          )
          if (!active || kb !== getKB()) break
          const reference = response.data?.reference
          if (!/^resource:\/\/[A-Za-z0-9_-]{22}$/.test(reference ?? '')) throw new Error()
          insert(reference, file)
        }
      } catch {
        if (active) MessagePlugin.error('图片上传失败，请重新粘贴')
      } finally {
        uploading.value = false
        onBusy?.(false)
      }
    }
    void upload()
    return true
  }

  function pasteMarkdown(event: ClipboardEvent, onInsert?: (reference: string, file: File) => void) {
    const textarea = event.currentTarget as HTMLTextAreaElement
    let start = textarea.selectionStart
    let end = textarea.selectionEnd
    return paste(event, (reference, file) => {
      if (!textarea.isConnected) return
      onInsert?.(reference, file)
      textarea.setRangeText(`![图片](${reference})`, start, end, 'end')
      start = end = textarea.selectionEnd
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  return { uploading, paste, pasteMarkdown }
}
