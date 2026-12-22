// Run from the repository with the same local browser used by the UI tests.
// Convert the application's actual served SVG to PNG-compressed ICO entries.
// The runtime needs neither a browser connection nor a file next to the EXE.
import { chromium } from '@playwright/test'
import { createHash } from 'node:crypto'
import { readFile, writeFile } from 'node:fs/promises'

const svg = await readFile(new URL('./public/observer.svg', import.meta.url))
const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
const icon = new URL('../internal/branding/observer.ico', import.meta.url)
const browser = await chromium.launch({ channel: process.env.OBSERVER_TEST_BROWSER || undefined })
try {
  const context = await browser.newContext({ offline: true })
  const page = await context.newPage()
  const pngs = await page.evaluate(async ({source, sizes}) => {
    const image = new Image()
    image.src = 'data:image/svg+xml;base64,' + source
    await image.decode()
    return sizes.map(size => {
      const canvas = document.createElement('canvas')
      canvas.width = canvas.height = size
      const ctx = canvas.getContext('2d')
      ctx.drawImage(image, 0, 0, size, size)
      return canvas.toDataURL('image/png').split(',')[1]
    })
  }, { source: svg.toString('base64'), sizes })
  const images = pngs.map(value => Buffer.from(value, 'base64'))
  const header = Buffer.alloc(6 + 16 * sizes.length)
  header.writeUInt16LE(1, 2)
  header.writeUInt16LE(sizes.length, 4)
  let offset = header.length
  images.forEach((data, i) => {
    const p = 6 + i * 16
    header[p] = header[p+1] = sizes[i] & 255
    header.writeUInt16LE(1,p+4)
    header.writeUInt16LE(32,p+6)
    header.writeUInt32LE(data.length,p+8)
    header.writeUInt32LE(offset,p+12)
    offset += data.length
  })
  const bytes = Buffer.concat([header, ...images])
  const digest = data => createHash('sha256').update(data).digest('hex')
  const normalized = svg.toString().replaceAll('\r\n', '\n')
  await writeFile(icon, bytes)
  await writeFile(new URL('./observer.sha256', icon), digest(normalized) + '  observer.svg\n' + digest(bytes) + '  observer.ico\n')
} finally {
  await browser.close()
}
