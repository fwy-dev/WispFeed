import { useEffect, useRef } from 'react'
import type { Attachment, Post } from '../../lib/api'
import { Shorts } from './Shorts'

// 保留底层列表和焦点，关闭时回到打开视频的位置。
export function ImmersiveVideo({
  post,
  video,
  close,
}: {
  post: Post
  video: Attachment
  close: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const el = ref.current!
    const root = document.documentElement
    const overflow = root.style.overflow
    root.style.overflow = 'hidden'
    el.showModal()
    return () => {
      root.style.overflow = overflow
      el.close()
    }
  }, [])
  return (
    <dialog
      ref={ref}
      aria-label="沉浸播放"
      onCancel={(e) => {
        e.preventDefault()
        close()
      }}
      className="fixed inset-0 m-auto h-dvh max-h-none w-full max-w-[38rem] overflow-hidden bg-black p-0 backdrop:bg-black/90"
    >
      <Shorts entry={{ post, video }} close={close} />
    </dialog>
  )
}
