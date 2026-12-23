import { readFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  resolve: { dedupe: ['vue'] },
  server: { fs: { allow: ['.', '../ui'] } },
  plugins: [
    vue(),
    {
      name: 'echarts-notices',
      generateBundle() {
        const source = ['NOTICE', 'licenses/LICENSE-d3'].map(name =>
          readFileSync('node_modules/echarts/' + name, 'utf8')).join('\n')
        this.emitFile({ type: 'asset', fileName: 'notices.txt', source })
      },
    },
  ],
  build: {
    sourcemap: false, cssCodeSplit: false, target: 'es2022',
    license: { fileName: 'licenses.txt' },
  },
})
