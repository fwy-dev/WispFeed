import { createBrowserRouter } from 'react-router'
import { Layout } from './components/Layout'
import { NotFound } from './components/ui/Notice'
import { RequireAuth } from './features/auth/RequireAuth'
import { Welcome } from './features/auth/Welcome'
import { Explore } from './features/feed/Explore'
import { Home } from './features/feed/Home'
import { Inbox } from './features/messages/Inbox'
import { Thread } from './features/messages/Thread'
import { Notifications } from './features/notifications/Notifications'
import { Profile } from './features/profile/Profile'
import { Shorts } from './features/shorts/Shorts'

// 游客可浏览首页探索流、竖屏短视频流和公开主页，通知和私信仅登录后可访问。
export const router = createBrowserRouter([
  {
    path: '/welcome',
    Component: Welcome,
  },
  {
    path: '/admin',
    lazy: async () => ({
      Component: (await import('./features/admin/AdminShell'))
        .AdminShell,
    }),
    children: [
      {
        index: true,
        lazy: async () => ({
          Component: (await import('./features/admin/Admin'))
            .AdminContent,
        }),
      },
      {
        path: 'monitoring',
        lazy: async () => ({
          Component: (await import('./features/admin/MonitoringPage'))
            .MonitoringPage,
        }),
      },
      {
        path: 'seed',
        lazy: async () => ({
          Component: (await import('./features/admin/SeedPage'))
            .SeedPage,
        }),
      },
      {
        path: 'bench',
        lazy: async () => ({
          Component: (await import('./features/admin/BenchPage'))
            .BenchPage,
        }),
      },
    ],
  },
  {
    Component: Layout,
    children: [
      { index: true, Component: Home },
      { path: 'explore', Component: Explore },
      { path: 'shorts', Component: Shorts },
      { path: 'u/:handle', Component: Profile },
      {
        path: 'notifications',
        element: (
          <RequireAuth>
            <Notifications />
          </RequireAuth>
        ),
      },
      {
        path: 'messages',
        element: (
          <RequireAuth>
            <Inbox />
          </RequireAuth>
        ),
      },
      {
        path: 'messages/:peer',
        element: (
          <RequireAuth>
            <Thread />
          </RequireAuth>
        ),
      },
      { path: '*', Component: NotFound },
    ],
  },
])
