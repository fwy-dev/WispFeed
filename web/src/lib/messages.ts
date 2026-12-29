// 只有界面生成的提示可以直接展示。网络异常、代理页面和未知响应统一使用中文兜底。
export class DisplayError extends Error {}

export function errorText(error: unknown, fallback: string) {
  return error instanceof DisplayError ? error.message : fallback
}

export const handleHint =
  '用户名为 3 至 20 位，只能包含小写英文字母、数字和下划线。'
export const passwordHint =
  '密码不能为空或只含空格，且不能超过 72 字节。'

// 保留服务端协议。fetch 与单文件上传共用这份提示。
const messages = new Map<string, string>([
  ['handle must be 3 to 20 of a-z, 0-9 and _', handleHint],
  [
    'password must not be blank and must be at most 72 bytes',
    passwordHint,
  ],
  ['that handle is taken', '该用户名已被使用。'],
  ['invalid username or password', '用户名或密码错误。'],
  ['invalid credentials format', '请检查用户名和密码格式。'],
  ['invalid password update', '请检查当前密码和新密码。'],
  ['missing bearer token', '请先登录。'],
  ['invalid message recipient', '无法给该用户发送私信。'],
  ['invalid direct message', '私信需要包含 1 至 1000 个字。'],
  ['message key reused', '这条私信已经发送，请检查会话。'],
  [
    'mutual_follow_required',
    '你们还未互相关注，暂时只能发送一条消息。互相关注后即可继续聊天。',
  ],
  ['no such user', '该用户不存在。'],
  ["you can't follow yourself", '不能关注自己。'],
  ['bio must be at most 160 characters', '个人简介不能超过 160 字。'],
  ['provide handle or bio to update', '请填写用户名或个人简介。'],
  [
    'avatar must be a JPEG, PNG or GIF image',
    '请选择 JPEG、PNG 或 GIF 图片。',
  ],
  ['maximum avatar size is 5 MiB', '头像大小不能超过 5 MiB。'],
  ['no such avatar', '头像不存在。'],
  [
    'a post needs text or media, with at most 280 characters',
    '请填写正文或添加图片、视频，正文最多 280 字。',
  ],
  [
    'media must be ready, unused and owned by the author',
    '附件尚未就绪或已被使用，请重新上传自己的文件。',
  ],
  [
    'invalid post request id',
    '发布请求编号无效，请编辑动态后重新发布。',
  ],
  [
    'post request id reused',
    '这次发布的内容与上次不同，请先到个人主页确认是否已发布。',
  ],
  ['target missing or protected', '目标不存在或受保护，请刷新列表。'],
  ['admin required', '此页面仅限管理员访问。'],
  [
    'ops tools disabled',
    '当前环境已关闭 Seed / k6 运维开关（OPS_TOOLS_ENABLED）。',
  ],
  [
    'ops runner not configured',
    '当前环境尚未配置运维执行器（OPS_RUNNER_URL）。',
  ],
  [
    'ops runner unavailable',
    '无法连接内部运维执行器，请检查 ops 容器状态。',
  ],
  ['no such post', '该动态不存在或已删除。'],
  ['a comment needs 1 to 280 characters', '请输入 1 至 280 字的评论。'],
  ['no such comment', '该评论不存在或已删除。'],
  ['not allowed to delete this comment', '你没有权限删除这条评论。'],
  ['no such notification', '该通知不存在。'],
  [
    'maximum size is 10 MiB for images and 100 MiB for videos',
    '图片不能超过 10 MiB，视频不能超过 100 MiB。',
  ],
  [
    'expected a JPEG, PNG, GIF or MP4 video',
    '请选择 JPEG、PNG、GIF 图片或 MP4 视频。',
  ],
  ['no such media', '附件不存在或已删除。'],
  ['media storage unavailable', '媒体服务暂时不可用，请稍后重试。'],
  [
    'invalid chunk upload parameters',
    '分片上传参数有误，请重新选择文件。',
  ],
  [
    'chunk size does not match expected byte length',
    '文件分片大小不符，请重新上传。',
  ],
  ['chunk sha256 checksum mismatch', '文件分片校验失败，请重新上传。'],
  [
    'assembled file sha256 checksum mismatch',
    '合并后的文件校验失败，请重新上传。',
  ],
  [
    'not all chunks have been uploaded',
    '文件尚未上传完毕，请继续上传。',
  ],
  ['no such upload session', '找不到上传任务，请重新选择文件。'],
  ['upload session expired', '上传任务已过期，请重新上传。'],
])

const statusMessages = new Map<number, string>([
  [400, '请求参数有误，请检查后重试。'],
  [401, '登录已过期，请重新登录。'],
  [403, '你没有权限执行此操作。'],
  [404, '找不到相关内容。'],
  [409, '内容已发生变化，请刷新后重试。'],
  [410, '请求的内容已过期。'],
  [413, '文件过大，请选择较小的文件。'],
  [415, '暂不支持这种文件格式。'],
  [429, '请求过于频繁，请稍后重试。'],
])

export function apiMessage(status: number, reason: unknown) {
  const detail =
    typeof reason === 'string' ? messages.get(reason) : undefined
  return (
    detail ??
    statusMessages.get(status) ??
    '服务暂时不可用，请稍后重试。'
  )
}
