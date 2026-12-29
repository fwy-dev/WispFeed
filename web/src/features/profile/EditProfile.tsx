import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type ChangeEvent, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import {
  getSession,
  request,
  setSession,
  type Me,
  type Profile,
  type Session,
} from '../../lib/api'
import { errorText, handleHint, passwordHint } from '../../lib/messages'
import { toast } from '../../lib/toast'

const avatarAccept = 'image/jpeg,image/png,image/gif'
const maxAvatarBytes = 5 * 1024 * 1024

type Props = {
  profile: Profile
  onClose: () => void
}

// 本人资料编辑表单：支持修改用户名、编辑简介以及上传/移除 MinIO 头像。
export function EditProfile({ profile, onClose }: Props) {
  const client = useQueryClient()
  const navigate = useNavigate()
  const [handle, setHandle] = useState(profile.handle)
  const [bio, setBio] = useState(profile.bio ?? '')
  const [problem, setProblem] = useState('')
  const [oldPassword, setOldPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [passProblem, setPassProblem] = useState('')

  function refreshQueries(oldHandle: string, nextHandle: string) {
    return Promise.all([
      client.invalidateQueries({ queryKey: ['user', oldHandle] }),
      client.invalidateQueries({ queryKey: ['user', nextHandle] }),
      client.invalidateQueries({ queryKey: ['posts'] }),
      client.invalidateQueries({ queryKey: ['suggestions'] }),
      client.invalidateQueries({ queryKey: ['comments'] }),
    ])
  }

  const save = useMutation({
    mutationFn: () =>
      request<Me>('/me', {
        method: 'PATCH',
        json: { handle: handle.trim(), bio },
      }),
    onSuccess: async (updated) => {
      setProblem('')
      const session = getSession()
      if (session && session.handle !== updated.handle) {
        setSession({ ...session, handle: updated.handle })
      }
      await refreshQueries(profile.handle, updated.handle)
      toast('个人资料已更新')
      onClose()
      if (updated.handle !== profile.handle) {
        navigate(`/u/${updated.handle}`, { replace: true })
      }
    },
    onError: (err) => {
      setProblem(errorText(err, '个人资料更新失败，请重试。'))
    },
  })

  const uploadAvatar = useMutation({
    mutationFn: (file: File) => {
      const form = new FormData()
      form.append('file', file)
      return request<Me>('/me/avatar', { method: 'POST', body: form })
    },
    onSuccess: async (updated) => {
      setProblem('')
      await refreshQueries(profile.handle, updated.handle)
      toast('头像已更新')
    },
    onError: (err) => {
      setProblem(errorText(err, '头像上传失败，请重试。'))
    },
  })

  const removeAvatar = useMutation({
    mutationFn: () => request<Me>('/me/avatar', { method: 'DELETE' }),
    onSuccess: async (updated) => {
      setProblem('')
      await refreshQueries(profile.handle, updated.handle)
      toast('头像已移除')
    },
    onError: (err) => {
      setProblem(errorText(err, '移除头像失败，请重试。'))
    },
  })

  const changePassword = useMutation({
    mutationFn: () =>
      request<Session>(
        '/me/password',
        {
          method: 'POST',
          json: {
            old_password: oldPassword,
            new_password: newPassword,
          },
        },
        0,
      ),
    onSuccess: (next) => {
      setSession({
        handle: next.handle,
        token: next.token,
        expires_at: next.expires_at,
        refresh_token: next.refresh_token,
        refresh_expires_at: next.refresh_expires_at,
      })
      setOldPassword('')
      setNewPassword('')
      setPassProblem('')
      toast('密码已修改，其他设备已退出登录。')
    },
    onError: (err) => {
      setPassProblem(errorText(err, '密码修改失败，请重试。'))
    },
  })

  function pickAvatar(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    if (!avatarAccept.split(',').includes(file.type)) {
      setProblem('请选择 JPEG、PNG 或 GIF 图片。')
      return
    }
    if (file.size === 0 || file.size > maxAvatarBytes) {
      setProblem('头像文件不能为空，大小不能超过 5 MiB。')
      return
    }
    setProblem('')
    uploadAvatar.mutate(file)
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (save.isPending) return
    save.mutate()
  }

  function submitPassword(e: FormEvent) {
    e.preventDefault()
    if (changePassword.isPending) return
    if (
      !newPassword.trim() ||
      new TextEncoder().encode(newPassword).length > 72
    ) {
      setPassProblem(passwordHint)
      return
    }
    setPassProblem('')
    changePassword.mutate()
  }

  const busy =
    save.isPending ||
    uploadAvatar.isPending ||
    removeAvatar.isPending ||
    changePassword.isPending
  const bioChars = [...bio.trim()].length

  return (
    <div className="mt-5 space-y-4">
      <form
        onSubmit={submit}
        aria-label="编辑资料"
        className="space-y-4 rounded-2xl border border-line p-4"
      >
        <div className="flex flex-wrap items-center gap-3">
          <label className="btn-quiet cursor-pointer text-sm">
            {uploadAvatar.isPending ? '上传中…' : '上传头像'}
            <input
              type="file"
              accept={avatarAccept}
              aria-label="上传头像"
              disabled={busy}
              onChange={pickAvatar}
              className="sr-only"
            />
          </label>
          {profile.avatar_url && (
            <button
              type="button"
              disabled={busy}
              onClick={() => removeAvatar.mutate()}
              className="btn-quiet text-sm text-mute"
            >
              移除头像
            </button>
          )}
        </div>

        <label className="block text-sm">
          用户名
          <input
            className="field mt-1"
            name="handle"
            value={handle}
            onChange={(e) => setHandle(e.target.value)}
            pattern="[a-z0-9_]{3,20}"
            title={handleHint}
            required
            disabled={busy}
          />
        </label>

        <label className="block text-sm">
          <span className="flex items-center justify-between">
            <span>个人简介</span>
            <span className="text-xs text-mute tabular-nums">
              {bioChars}/160
            </span>
          </span>
          <textarea
            className="field mt-1 min-h-20 resize-y"
            name="bio"
            value={bio}
            onChange={(e) => setBio(e.target.value)}
            maxLength={160}
            placeholder="简单介绍一下自己…"
            disabled={busy}
          />
        </label>

        {problem && (
          <p
            role="alert"
            className="text-sm text-accent-ink first-letter:uppercase"
          >
            {problem}
          </p>
        )}

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="btn-quiet text-sm"
          >
            取消
          </button>
          <button type="submit" disabled={busy} className="btn text-sm">
            {save.isPending ? '保存中…' : '保存'}
          </button>
        </div>
      </form>

      <form
        onSubmit={submitPassword}
        aria-label="修改密码"
        className="space-y-3 rounded-2xl border border-line p-4"
      >
        <h2 className="text-sm font-semibold">修改密码</h2>
        <label className="block text-sm">
          当前密码
          <input
            className="field mt-1"
            type="password"
            autoComplete="current-password"
            value={oldPassword}
            onChange={(e) => setOldPassword(e.target.value)}
            required
            disabled={busy}
          />
        </label>
        <label className="block text-sm">
          新密码
          <input
            className="field mt-1"
            type="password"
            autoComplete="new-password"
            value={newPassword}
            onChange={(e) => setNewPassword(e.target.value)}
            required
            disabled={busy}
          />
        </label>
        {passProblem && (
          <p
            role="alert"
            className="text-sm text-accent-ink first-letter:uppercase"
          >
            {passProblem}
          </p>
        )}
        <div className="flex justify-end">
          <button
            type="submit"
            disabled={busy}
            className="btn-quiet text-sm"
          >
            {changePassword.isPending ? '修改中…' : '确认修改'}
          </button>
        </div>
      </form>
    </div>
  )
}
