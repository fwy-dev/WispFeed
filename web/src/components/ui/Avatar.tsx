import { useState } from 'react'

// 优先展示自定义 MinIO 头像；未设置或加载失败时回落到按用户名生成的对称几何头像。
export function Avatar({
  handle,
  src,
  size = 36,
}: {
  handle: string
  src?: string
  size?: number
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null)
  if (src && failedSrc !== src) {
    return (
      <img
        src={src}
        alt={`@${handle} 的头像`}
        width={size}
        height={size}
        onError={() => setFailedSrc(src)}
        className="shrink-0 rounded-full object-cover"
        style={{ width: size, height: size }}
      />
    )
  }

  let hash = 2166136261
  for (const c of handle) {
    hash = Math.imul(hash ^ c.charCodeAt(0), 16777619) >>> 0
  }
  const color = `oklch(0.62 0.11 ${hash % 360})`
  const cells = []
  for (let i = 0; i < 15; i++) {
    if ((hash >>> (i + 8)) & 1 || i === 7) {
      const x = i % 3
      const y = Math.floor(i / 3)
      cells.push(<rect key={i} x={x} y={y} width="1" height="1" />)
      if (x < 2) {
        cells.push(
          <rect key={`m${i}`} x={4 - x} y={y} width="1" height="1" />,
        )
      }
    }
  }
  return (
    <svg
      viewBox="-1.5 -1.5 8 8"
      width={size}
      height={size}
      fill={color}
      className="shrink-0 rounded-full"
      style={{ background: `oklch(0.62 0.11 ${hash % 360} / 0.14)` }}
      aria-hidden
    >
      {cells}
    </svg>
  )
}
