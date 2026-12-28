// 统一管理短时提示，界面通过外部存储订阅变化
type Toast = { id: number; text: string }

let toasts: Toast[] = []
let last = 0
const listeners = new Set<() => void>()

function set(next: Toast[]) {
  toasts = next
  listeners.forEach((listener) => listener())
}

export function toast(text: string) {
  if (toasts.some((t) => t.text === text)) return // 相同的提示只显示一次
  const id = ++last
  set([...toasts, { id, text }].slice(-3))
  setTimeout(() => set(toasts.filter((t) => t.id !== id)), 4000)
}

export const getToasts = () => toasts
export function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}
