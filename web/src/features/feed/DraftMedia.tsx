import { Check, ChevronDown, ChevronUp, Play, X } from 'lucide-react'
import { useCallback, useRef, useState } from 'react'
import { MediaViewer } from './MediaViewer'

export type Draft = { key: number; file: File; id?: number }

function Preview({ file }: { file: File }) {
  const url = useRef('')
  const [expanded, setExpanded] = useState('')
  const video = file.type === 'video/mp4'
  const preview = useCallback(
    (node: HTMLImageElement | HTMLVideoElement | null) => {
      if (!node) return
      const src = URL.createObjectURL(file)
      url.current = src
      node.src = src
      return () => URL.revokeObjectURL(src)
    },
    [file],
  )
  return (
    <>
      <button
        type="button"
        aria-label={`预览 ${file.name}`}
        onClick={() => setExpanded(url.current)}
        className="relative h-14 w-16 shrink-0 overflow-hidden rounded-lg bg-hover"
      >
        {video ? (
          <>
            <video
              ref={preview}
              muted
              playsInline
              preload="metadata"
              className="size-full object-cover"
            />
            <span className="absolute inset-0 grid place-items-center bg-black/30 text-white">
              <Play size={16} fill="currentColor" aria-hidden />
            </span>
          </>
        ) : (
          <img
            ref={preview}
            alt=""
            className="size-full object-cover"
          />
        )}
      </button>
      {expanded && (
        <MediaViewer
          src={expanded}
          label={file.name}
          video={video}
          close={() => setExpanded('')}
        />
      )}
    </>
  )
}

const button =
  'rounded-full p-1.5 text-mute hover:bg-hover hover:text-ink disabled:opacity-30'
type Props = {
  files: Draft[]
  edit: (items: Draft[]) => void
  locked: boolean
}
export function DraftMedia({ files, edit, locked }: Props) {
  function move(from: number, to: number) {
    const next = [...files]
    next.splice(to, 0, ...next.splice(from, 1))
    edit(next)
  }
  return (
    <ol
      aria-label="附件"
      className="mb-3 max-h-64 divide-y divide-line overflow-auto rounded-xl border border-line"
    >
      {files.map(({ key, file, id }, i) => (
        <li key={key} className="flex items-center gap-2 p-2 text-sm">
          <Preview file={file} />
          <div className="min-w-0 flex-1">
            <p className="truncate font-medium" title={file.name}>
              {file.name}
            </p>
            <p className="flex items-center gap-1 text-xs text-mute">
              {id && <Check size={14} aria-label="已上传" />}
              {file.type.split('/')[1].toUpperCase()} ·{' '}
              {file.size < 1024 * 1024
                ? `${Math.ceil(file.size / 1024)} KiB`
                : `${(file.size / 1024 / 1024).toFixed(1)} MiB`}
            </p>
          </div>
          <fieldset disabled={locked} className="flex shrink-0">
            {files.length > 1 && (
              <>
                <button
                  className={button}
                  type="button"
                  disabled={i === 0}
                  aria-label={`上移 ${file.name}`}
                  onClick={() => move(i, i - 1)}
                >
                  <ChevronUp size={18} />
                </button>
                <button
                  className={button}
                  type="button"
                  disabled={i === files.length - 1}
                  aria-label={`下移 ${file.name}`}
                  onClick={() => move(i, i + 1)}
                >
                  <ChevronDown size={18} />
                </button>
              </>
            )}
            <button
              className={button}
              type="button"
              aria-label={`移除 ${file.name}`}
              onClick={() => edit(files.filter((f) => f.key !== key))}
            >
              <X size={18} />
            </button>
          </fieldset>
        </li>
      ))}
    </ol>
  )
}
