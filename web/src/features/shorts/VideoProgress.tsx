import { RotateCcw, RotateCw } from 'lucide-react'
import { useEffect, useState, type RefObject } from 'react'

function clock(seconds: number) {
  const whole = Math.floor(seconds)
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, '0')}`
}

function seek(el: HTMLVideoElement | null, seconds: number) {
  if (!el || !Number.isFinite(el.duration) || el.duration <= 0) return
  el.currentTime = Math.max(0, Math.min(seconds, el.duration))
}

// 只有当前视频挂载进度控件。切回预加载的相邻视频时立即读取已到达的元数据。
export function VideoProgress({
  video,
}: {
  video: RefObject<HTMLVideoElement | null>
}) {
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  useEffect(() => {
    const el = video.current
    if (!el) return
    const sync = () => {
      setTime(el.currentTime)
      setDuration(Number.isFinite(el.duration) ? el.duration : 0)
    }
    const events = [
      'loadedmetadata',
      'durationchange',
      'timeupdate',
      'seeking',
      'seeked',
    ]
    events.forEach((event) => el.addEventListener(event, sync))
    sync()
    const keydown = (event: KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.ctrlKey ||
        event.metaKey ||
        event.altKey
      )
        return
      if (
        event.target instanceof HTMLElement &&
        (event.target.isContentEditable ||
          event.target.matches('textarea,input:not([type=range])'))
      )
        return
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight')
        return
      event.preventDefault()
      seek(el, el.currentTime + (event.key === 'ArrowLeft' ? -5 : 5))
    }
    window.addEventListener('keydown', keydown)
    return () => {
      events.forEach((event) => el.removeEventListener(event, sync))
      window.removeEventListener('keydown', keydown)
    }
  }, [video])
  const skip = (seconds: number) => {
    const el = video.current
    if (el) seek(el, el.currentTime + seconds)
  }
  return (
    <div className="absolute inset-x-2 bottom-2 z-10 flex items-center gap-2 rounded-full bg-black/45 px-1 py-0.5 text-xs text-white tabular-nums">
      <button
        type="button"
        aria-label="后退 5 秒"
        title="后退 5 秒（←）"
        disabled={!duration}
        onClick={() => skip(-5)}
        className="relative grid size-10 shrink-0 place-items-center rounded-full hover:bg-white/15 disabled:opacity-40"
      >
        <RotateCcw size={24} aria-hidden />
        <span
          aria-hidden
          className="absolute text-[10px] font-semibold"
        >
          5
        </span>
      </button>
      <span>{clock(time)}</span>
      <input
        type="range"
        min="0"
        max={duration || 1}
        step="0.1"
        disabled={!duration}
        value={Math.min(time, duration)}
        aria-label="视频进度"
        aria-valuetext={`${clock(time)} / ${clock(duration)}`}
        className="h-9 min-w-0 flex-1 cursor-pointer touch-none accent-accent"
        onChange={(e) => {
          const next = e.currentTarget.valueAsNumber
          setTime(next)
          seek(video.current, next)
        }}
      />
      <span>{duration ? clock(duration) : '--:--'}</span>
      <button
        type="button"
        aria-label="快进 5 秒"
        title="快进 5 秒（→）"
        disabled={!duration}
        onClick={() => skip(5)}
        className="relative grid size-10 shrink-0 place-items-center rounded-full hover:bg-white/15 disabled:opacity-40"
      >
        <RotateCw size={24} aria-hidden />
        <span
          aria-hidden
          className="absolute text-[10px] font-semibold"
        >
          5
        </span>
      </button>
    </div>
  )
}
