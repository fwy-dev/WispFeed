import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router'
import './index.css'
import { ApiError, getSession, subscribeSession } from './lib/api'
import { clearReadHistory, flushHistory } from './features/feed/history'
import { router } from './routes'

const client = new QueryClient({
  defaultOptions: {
    queries: {
      // 每分钟请求额度有限，由事件流提示变化，查询缓存一分钟，切回窗口不重复请求
      staleTime: 60_000,
      refetchOnWindowFocus: false,
      // 客户端请求错误不自动重试
      retry: (n, e) =>
        n < 2 && !(e instanceof ApiError && e.status < 500),
    },
  },
})

// 登录、退出或切换账号时清空个人缓存，静默刷新令牌时保持界面无闪烁。
let currentHandle = getSession()?.handle ?? null
subscribeSession(() => {
  const nextHandle = getSession()?.handle ?? null
  if (nextHandle === currentHandle) return
  currentHandle = nextHandle
  clearReadHistory()
  client.clear()
})

window.addEventListener('pagehide', () => void flushHistory())

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
)
