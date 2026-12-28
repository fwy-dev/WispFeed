import { X } from 'lucide-react'
import { useEffect, useRef } from 'react'

type Props = {
  src: string
  label: string
  video?: boolean
  close: () => void
}

// 原生对话框限制焦点范围并支持 Esc 关闭
export function MediaViewer({ src, label, video, close }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  return (
    <dialog
      ref={dialog}
      aria-label={label}
      onCancel={close}
      onClick={(e) => {
        if (e.target === e.currentTarget) close()
      }}
      className="fixed inset-0 m-auto max-h-dvh max-w-full bg-transparent backdrop:bg-black/85"
    >
      <button
        type="button"
        onClick={close}
        aria-label="关闭预览"
        className="fixed top-4 right-4 z-10 rounded-full bg-black/65 p-2 text-white hover:bg-black"
      >
        <X size={22} aria-hidden />
      </button>
      {video ? (
        <video
          className="max-h-[88dvh] max-w-[96vw]"
          aria-label={label}
          controls
          playsInline
          src={src}
        />
      ) : (
        <img
          className="max-h-[88dvh] max-w-[96vw] object-contain"
          src={src}
          alt={label}
        />
      )}
    </dialog>
  )
}
