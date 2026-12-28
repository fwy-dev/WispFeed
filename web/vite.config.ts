import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    // 开发服务器代理接口和媒体文件，保持与生产网关相同的同源访问方式
    proxy: {
      '/avatars/': 'http://localhost:8080',
      '/media/': 'http://localhost:8080',
      '/api': {
        target: 'http://localhost:8080',
        rewrite: (path) => path.replace(/^\/api/, ''),
      },
    },
  },
  test: { environment: 'jsdom' },
})
