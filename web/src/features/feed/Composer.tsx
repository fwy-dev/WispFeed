import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ImagePlus } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { assertAccount, getSession, request } from '../../lib/api'
import { DisplayError, errorText } from '../../lib/messages'
import { newRequestId } from '../../lib/requestId'
import { accept, fileProblem, upload } from '../../lib/upload'
import { DraftMedia, type Draft } from './DraftMedia'
import { recommendedKey } from './rank'
import { latestOptions, shortsOptions } from './posts'

const max = 280

export function Composer() {
  const [body, setBody] = useState('')
  const [files, setFiles] = useState<Draft[]>([])
  const [problem, setProblem] = useState('')
  const [progress, setProgress] = useState<{
    index: number
    percent: number
  } | null>(null)
  const picker = useRef<HTMLInputElement>(null)
  const nextKey = useRef(0)
  const requestId = useRef<string | null>(null)
  const active = useRef<AbortController | null>(null)
  const client = useQueryClient()
  const me = getSession()

  useEffect(() => () => active.current?.abort(), [])

  const post = useMutation({
    mutationFn: async (signal: AbortSignal) => {
      const ids: number[] = []
      assertAccount(me)
      // 按当前顺序提交，复用上一次部分成功的上传 ID
      for (const [index, item] of files.entries()) {
        if (item.id) {
          ids.push(item.id)
          continue
        }
        setProgress({ index, percent: 0 })
        try {
          const id = await upload(item.file, signal, (percent) =>
            setProgress({ index, percent }),
          )
          ids.push(id)
          setFiles((current) =>
            current.map((f) => (f.key === item.key ? { ...f, id } : f)),
          )
        } catch (error) {
          if (signal.aborted)
            throw new DisplayError('已取消上传，草稿已保留。')
          const detail = errorText(error, '请检查网络连接后重试。')
          throw new DisplayError(
            `${item.file.name} 上传失败，${detail}`,
          )
        }
      }
      signal.throwIfAborted()
      assertAccount(me)
      setProgress(null)
      // 上传进度变化不代表草稿发生编辑，提交失败时继续沿用原编号和附件 ID。
      requestId.current ??= newRequestId()
      return request('/posts', {
        method: 'POST',
        json: {
          body,
          media_ids: ids.length ? ids : undefined,
          client_request_id: requestId.current,
        },
      })
    },
    onSuccess: () => {
      // 新帖排在最前。下次进入时只取第一页，避免重新加载之前翻过的所有页。
      client.resetQueries({ queryKey: latestOptions.queryKey })
      client.resetQueries({ queryKey: recommendedKey })
      if (files.some(({ file }) => file.type.startsWith('video/'))) {
        client.resetQueries({ queryKey: shortsOptions.queryKey })
      }
      requestId.current = null
      setBody('')
      setFiles([])
      client.invalidateQueries({ queryKey: ['user', me?.handle] })
      client.invalidateQueries({
        queryKey: ['posts', `@${me?.handle}`],
      })
    },
    onSettled: () => {
      active.current = null
      setProgress(null)
    },
  })

  function edit(items: Draft[]) {
    requestId.current = null
    post.reset()
    setProblem('')
    for (const item of files) {
      if (item.id && !items.includes(item)) {
        // 仅撤销明确移除的草稿。失败时由后台按过期时间回收。
        void request(
          `/media/${item.id}`,
          { method: 'DELETE' },
          0,
        ).catch(() => {})
      }
    }
    setFiles(items)
  }
  function add(batch: File[]) {
    if (!batch.length) return
    post.reset()
    for (const file of batch) {
      const error = fileProblem(file)
      if (error) {
        setProblem(`${file.name} 上传失败，${error}`)
        return
      }
    }
    edit([
      ...files,
      ...batch.map((file) => ({ key: nextKey.current++, file })),
    ])
  }
  const left = max - [...body].length
  const disabled =
    (!body.trim() && !files.length) || left < 0 || post.isPending

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (disabled || active.current) return
        setProblem('')
        active.current = new AbortController()
        post.mutate(active.current.signal)
      }}
      className="border-b border-line px-4 py-3"
    >
      <label htmlFor="body" className="sr-only">
        发布新动态
      </label>
      <textarea
        id="body"
        value={body}
        disabled={post.isPending}
        onChange={(e) => {
          requestId.current = null
          post.reset()
          setBody(e.target.value)
        }}
        placeholder="分享一下新鲜事…"
        className="field field-sizing-content min-h-16 resize-none border-0 px-0 text-base outline-offset-4"
      />
      {files.length > 0 && (
        <DraftMedia files={files} edit={edit} locked={post.isPending} />
      )}
      {(problem || post.isError) && (
        <p
          role="alert"
          className="mb-2 text-sm wrap-anywhere text-accent-ink"
        >
          {problem ||
            errorText(
              post.error,
              '未能确认发布结果。可直接重试，修改草稿前请先查看个人主页。',
            )}
        </p>
      )}
      {post.isSuccess && (
        <p role="status" className="mb-2 text-sm text-mute">
          发布成功{' '}
          <Link
            className="font-medium text-accent-ink hover:underline"
            to={`/u/${me?.handle}`}
          >
            去个人主页查看
          </Link>
        </p>
      )}
      {progress && (
        <div className="mb-2 text-sm text-mute">
          <div className="flex flex-wrap justify-between gap-1">
            <span>
              正在上传第 {progress.index + 1} 个文件，共 {files.length}{' '}
              个 · {progress.percent}%
            </span>
            <button
              type="button"
              className="font-medium hover:text-ink"
              onClick={() => active.current?.abort()}
            >
              取消
            </button>
          </div>
          <progress
            className="h-1.5 w-full accent-accent"
            aria-label="上传进度"
            value={progress.percent}
            max={100}
          />
        </div>
      )}
      <div className="flex items-center gap-3 text-sm">
        <input
          hidden
          ref={picker}
          type="file"
          aria-label="选择图片和视频"
          multiple
          accept={accept}
          disabled={post.isPending}
          onChange={(e) => {
            add(Array.from(e.target.files ?? []))
            e.target.value = ''
          }}
        />
        <button
          type="button"
          disabled={post.isPending}
          onClick={() => picker.current?.click()}
          title="JPEG、PNG、GIF 图片最大 10 MiB，MP4 视频最大 100 MiB"
          className="-ml-2 mr-auto flex items-center gap-1.5 rounded-full px-2 py-2 font-medium text-accent-ink hover:bg-hover disabled:text-mute"
        >
          <ImagePlus size={19} aria-hidden />{' '}
          {files.length ? '继续添加' : '图片或视频'}
        </button>
        <span className={left < 0 ? 'text-accent-ink' : 'text-mute'}>
          {left}
        </span>
        <button className="btn" disabled={disabled}>
          {post.isPending ? '发布中…' : '发布'}
        </button>
      </div>
    </form>
  )
}
