import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { createServer } from 'vite'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE || 'playwright')
const server = process.env.EDITOR_TEST_ORIGIN ? null : await createServer({ server: { host: '127.0.0.1', port: 0, open: false } })
await server?.listen()
const origin = process.env.EDITOR_TEST_ORIGIN || `http://127.0.0.1:${server.httpServer.address().port}`
const browser = process.env.EDITOR_TEST_CDP ? await chromium.connectOverCDP(process.env.EDITOR_TEST_CDP) : await chromium.launch()
const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } })
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aSmQAAAAASUVORK5CYII=', 'base64')
const reference = 'resource://abcdefghijklmnopqrstuv'
let saved, uploads = 0, fail = false
async function paste(locator) {
  await locator.evaluate((element, bytes) => {
    const clipboardData = new DataTransfer()
    clipboardData.items.add(new File([new Uint8Array(bytes)], 'screenshot.png', { type: 'image/png' }))
    element.dispatchEvent(new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }))
  }, [...png])
}
try {
  await page.route('**/api/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/knowledge/editor-image')) {
      assert.equal(path, '/api/v1/knowledge-bases/kb/knowledge/editor-image')
      assert.deepEqual(route.request().postDataBuffer(), png)
      uploads++
      return route.fulfill(fail ? { status: 500, json: {message:'test failure'} } : {status: 201, json: {data: {reference}}})
    }
    if (path.endsWith('/knowledge/manual')) saved = route.request().postDataJSON()
    return route.fulfill({json: {success:true, data: path.endsWith('/knowledge-bases') ? [{id:'kb',name:'KB'}] : path.endsWith('/knowledge/manual') ? {id:'doc'} : []}})
  })
  await page.route('**/files?*', route => route.fulfill({body:png,contentType:'image/png'}))
  await page.goto(`${origin}/tests/feedback/index.html?editor`)
  const rich = page.locator('.tiptap')
  await rich.click()
  await paste(rich)
  await page.waitForFunction(() => document.querySelector('.tiptap img')?.naturalWidth === 1)
  assert((await page.getByTestId('serialized-answer').innerText()).includes(reference))
  await page.getByText('Markdown', {exact:true}).click()
  const raw = page.locator('.markdown-source')
  await raw.fill('AB')
  await raw.evaluate(el => el.setSelectionRange(1,1))
  await paste(raw)
  const expected = `A![图片](${reference})B`
  await page.waitForFunction(v => document.querySelector('.markdown-source')?.value === v, expected)
  await page.getByRole('button', {name:'Open manual editor'}).click()
  const manual = page.locator('.editor-textarea')
  await manual.fill('AB')
  await manual.evaluate(el => el.setSelectionRange(1,1))
  await paste(manual)
  await page.waitForFunction(v => document.querySelector('.editor-textarea')?.value === v, expected)
  await page.waitForFunction(() => document.querySelector('.preview-container img')?.naturalWidth === 1)
  fail = true
  await paste(manual)
  await page.waitForFunction(() => !document.querySelector('.editor-textarea')?.readOnly)
  assert.equal(await manual.inputValue(), expected)
  await page.locator('.manual-editor-footer-actions button').nth(1).click()
  await manual.waitFor({state:'hidden'})
  assert.equal(saved.content, expected)
  assert.equal(uploads, 4)
  console.log('Passed rich paste, Markdown paste, manual preview, failure handling and draft payload.')
} finally {
  await browser.close()
  await server?.close()
}
