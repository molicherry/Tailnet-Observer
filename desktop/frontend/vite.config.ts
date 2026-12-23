import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  base: './',
  resolve: { dedupe: ['vue'] },
  server: { fs: { allow: ['.', '../../ui', '../../web/public'] } },
  plugins: [vue()],
  build: { target: 'es2022', sourcemap: false, license: { fileName: 'licenses.txt' } },
})
