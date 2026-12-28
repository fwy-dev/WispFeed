// 对同一个草稿只生成一次，失败重试时由调用者保留编号。
export function newRequestId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
    n.toString(16).padStart(2, '0'),
  ).join('')
}
