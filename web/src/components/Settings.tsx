import { LogOut, Moon, ShieldOff, Sun } from 'lucide-react'
import { signOut, signOutAll, useSession } from '../lib/api'

function toggleTheme() {
  const dark = document.documentElement.classList.toggle('dark')
  localStorage.theme = dark ? 'dark' : 'light'
}

type Props = { className: string; button: string; label?: string }

// 主题切换对游客和登录用户都可用；退出支持单端撤销与全端撤销。
export function Settings({ className, button, label }: Props) {
  const session = useSession()
  async function confirmAll() {
    if (
      !window.confirm(
        '确定退出所有设备吗？本机将立即退出，其他手机和电脑上的这个账号最多还能使用 15 分钟，之后需要重新登录。',
      )
    )
      return
    if ((await signOutAll()) === false) {
      window.alert(
        '本机已退出。未能确认其他设备已退出，请联网后重新登录，再试一次。',
      )
    }
  }
  return (
    <div className={className}>
      <button type="button" onClick={toggleTheme} className={button}>
        <Moon size={20} className="dark:hidden" aria-hidden />
        <Sun size={20} className="hidden dark:block" aria-hidden />
        <span className={label}>切换主题</span>
      </button>
      {session && (
        <>
          <button
            type="button"
            onClick={() => void signOut()}
            className={button}
          >
            <LogOut size={20} aria-hidden />
            <span className={label}>退出登录</span>
          </button>
          <button
            type="button"
            title="让本机和其他设备上的这个账号都需要重新登录"
            onClick={() => void confirmAll()}
            className={button}
          >
            <ShieldOff size={20} aria-hidden />
            <span className={label}>退出所有设备</span>
          </button>
        </>
      )}
    </div>
  )
}
