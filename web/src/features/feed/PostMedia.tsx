import { Play } from 'lucide-react'
import { useState } from 'react'
import type { Attachment } from '../../lib/api'
import { MediaViewer } from './MediaViewer'

type Actions = {
  onPlay?: (item: Attachment) => void
  onZoom?: () => void
}

function Slide({
  item,
  label,
  onPlay,
  onZoom,
}: { item: Attachment; label: string } & Actions) {
  const [open, setOpen] = useState(false)
  const [failed, setFailed] = useState(false)
  if (failed)
    return (
      <p className="rounded-xl bg-hover p-4 text-sm text-mute">
        {item.media_type === 'video'
          ? '视频无法播放。'
          : '图片无法显示。'}
        <a
          href={item.url}
          download
          className="text-accent-ink underline"
        >
          下载文件
        </a>
      </p>
    )
  if (item.media_type === 'video' && onPlay)
    return (
      <button
        type="button"
        aria-label={`播放 ${label}`}
        className="group relative grid min-h-40 w-full cursor-pointer place-items-center overflow-hidden rounded-xl bg-black"
        onClick={() => onPlay(item)}
      >
        {item.cover_url ? (
          <img
            alt=""
            src={item.cover_url}
            loading="lazy"
            className="max-h-[min(65dvh,32rem)] min-h-40 w-full object-contain"
            onError={(e) => {
              e.currentTarget.hidden = true
            }}
          />
        ) : (
          <video
            src={item.url}
            muted
            playsInline
            preload="metadata"
            className="pointer-events-none max-h-[min(65dvh,32rem)] min-h-40 w-full object-contain"
          />
        )}
        <span className="absolute grid size-14 place-items-center rounded-full bg-black/55 text-white transition group-hover:bg-black/75">
          <Play size={25} fill="currentColor" aria-hidden />
        </span>
      </button>
    )
  if (item.media_type === 'video')
    return (
      <video
        controls
        playsInline
        aria-label={label}
        src={item.url}
        preload={item.cover_url ? 'none' : 'metadata'}
        poster={item.cover_url}
        onError={() => setFailed(true)}
        className="max-h-[min(65dvh,32rem)] w-full rounded-xl bg-black object-contain"
      />
    )
  return (
    <>
      <button
        type="button"
        className="block w-full cursor-zoom-in overflow-hidden rounded-xl bg-hover"
        aria-label={`放大 ${label}`}
        onClick={() => {
          onZoom?.()
          setOpen(true)
        }}
      >
        <img
          loading="lazy"
          src={item.url}
          alt={label}
          onError={() => setFailed(true)}
          className="max-h-[min(65dvh,32rem)] w-full object-contain"
        />
      </button>
      {open && (
        <MediaViewer
          src={item.url}
          label={label}
          close={() => setOpen(false)}
        />
      )}
    </>
  )
}

// 只为选中的视频创建播放器，缩略图按发布顺序展示
export function PostMedia({
  media,
  handle,
  onPlay,
  onZoom,
}: {
  media: Attachment[]
  handle: string
} & Actions) {
  const [index, setIndex] = useState(0)
  const item = media[index]
  const label = `@${handle} 的${item.media_type === 'video' ? '视频' : '图片'}，第 ${index + 1} 个附件，共 ${media.length} 个`
  return (
    <div className="my-2">
      <Slide
        key={item.url}
        item={item}
        label={label}
        onPlay={onPlay}
        onZoom={onZoom}
      />
      {media.length > 1 && (
        <div className="mt-1.5 flex items-center gap-2">
          <div
            className="flex min-w-0 gap-1 overflow-x-auto p-1"
            role="group"
            aria-label="动态附件"
          >
            {media.map((m, i) => {
              const video = m.media_type === 'video'
              const thumbnail = video ? m.cover_url : m.url
              return (
                <button
                  key={m.media_id}
                  type="button"
                  aria-label={`查看附件 ${i + 1}（${video ? '视频' : '图片'}）`}
                  aria-pressed={i === index}
                  onClick={() => setIndex(i)}
                  className="relative size-12 shrink-0 overflow-hidden rounded-lg bg-hover opacity-70 hover:opacity-100 aria-pressed:opacity-100 aria-pressed:ring-2 aria-pressed:ring-accent"
                >
                  {thumbnail && (
                    <img
                      loading="lazy"
                      className="size-full object-cover"
                      src={thumbnail}
                      alt=""
                    />
                  )}
                  {video && (
                    <span className="absolute inset-0 grid place-items-center bg-black/40 text-white">
                      <Play aria-hidden size={16} fill="currentColor" />
                    </span>
                  )}
                </button>
              )
            })}
          </div>
          <span className="ml-auto shrink-0 text-xs text-mute tabular-nums">
            {index + 1} / {media.length}
          </span>
        </div>
      )}
    </div>
  )
}
